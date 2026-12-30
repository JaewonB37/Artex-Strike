package notify

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// emailDialTimeout / emailSessionTimeout은 연결 수립과 SMTP 세션 전체를 각각 제한한다.
// net/smtp에는 타임아웃 장치가 없어, 이 둘이 없으면 멈춘 상대가 전달 goroutine을 영원히 붙잡는다 —
// dispatcher는 단일 goroutine 직렬 처리라 알림 시스템 전체가 멈춘다.
const (
	emailDialTimeout    = 10 * time.Second
	emailSessionTimeout = 45 * time.Second
)

// emailChannel은 SMTP 메일 전달을 구현한다.
type emailChannel struct{}

func (emailChannel) Kind() string { return KindEmail }

// 메일에는 플랫폼 속도 제한이 없지만 도배에 써서는 안 되므로 느슨한 기본값을 준다.
func (emailChannel) DefaultRatePerMin() int { return 60 }

// 비밀번호만 마스킹. SMTP 호스트, 계정, 수신자는 비밀이 아니며 마스킹하면 편집만 번거롭다.
func (emailChannel) SecretKeys() []string { return []string{"password"} }

// host/port는 비밀번호를 어느 서버에 넘길지, tls는 암호화 전송 여부를 정한다. 셋 중 하나라도 바뀌면
// 비밀번호를 다시 명시해야 한다 — 「TLS 끄기」 단계도 자격 증명을 명시적으로 함께 주게 되어
// 무심코 바꿀 수 없다.
func (emailChannel) DestinationKeys() []string { return []string{"host", "port", "tls"} }

func (emailChannel) Validate(cfg map[string]any) error {
	if cfgString(cfg, "host") == "" {
		return errors.New("SMTP 서버 주소가 없습니다")
	}
	port := cfgInt(cfg, "port")
	if port <= 0 || port > 65535 {
		return errors.New("SMTP 포트가 잘못됨(1-65535여야 함)")
	}
	if cfgString(cfg, "from") == "" {
		return errors.New("발신자 주소가 없습니다")
	}
	if len(cfgStrings(cfg, "to")) == 0 {
		return errors.New("최소 하나의 수신자 주소가 필요합니다")
	}
	return nil
}

func (c emailChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	host := cfgString(cfg, "host")
	port := cfgInt(cfg, "port")
	from := cfgString(cfg, "from")
	to := cfgStrings(cfg, "to")
	username := cfgString(cfg, "username")
	password := cfgString(cfg, "password")
	implicitTLS := cfgBool(cfg, "tls")

	msg, err := buildEmailMessage(from, to, m)
	if err != nil {
		return 0, Permanent(err)
	}

	addr := net.JoinHostPort(host, strconv.Itoa(port))
	client, err := emailDial(ctx, addr, host, implicitTLS)
	if err != nil {
		return 0, err
	}
	defer client.Close()

	// STARTTLS: 상대가 지원하면 업그레이드. 평문 세션에서는 자격 증명을 보낼 수 없다(아래 auth 설명).
	if !implicitTLS {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
				return 0, fmt.Errorf("STARTTLS 실패: %w", err)
			}
		}
	}
	if username != "" {
		if err := client.Auth(smtp.PlainAuth("", username, password, host)); err != nil {
			// smtp.PlainAuth는 암호화되지 않은 연결에서 자격 증명 전송을 거부한다(대상이 localhost가 아니면).
			// 이는 **올바른** 보안 동작이라 우회할 수 없지만 이유를 분명히 풀어줘야 한다 —
			// 아니면 사용자는 「unencrypted connection」만 보고 어찌할지 모른다.
			if strings.Contains(err.Error(), "unencrypted connection") {
				return 0, Permanent(fmt.Errorf("자격 증명 발송 거부: 연결이 암호화되지 않음. TLS를 활성화하거나, 465 포트(암시적 TLS)를 쓰거나, 「TLS 활성화」를 체크하세요 (%w)", err))
			}
			return 0, Permanent(fmt.Errorf("SMTP 인증 실패: %w", err))
		}
	}
	if err := client.Mail(from); err != nil {
		return 0, smtpStageError(fmt.Sprintf("발신자 %s이(가) 거부됨", from), err)
	}
	for _, rcpt := range to {
		if err := client.Rcpt(rcpt); err != nil {
			return 0, smtpStageError(fmt.Sprintf("수신자 %s이(가) 거부됨", rcpt), err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return 0, fmt.Errorf("SMTP DATA 실패: %w", err)
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		return 0, fmt.Errorf("메일 본문 쓰기 실패: %w", err)
	}
	if err := w.Close(); err != nil {
		return 0, fmt.Errorf("메일 제출 실패: %w", err)
	}
	// Quit 실패는 「서버가 메일을 받음」이라는 사실에 영향이 없어 오류를 무시한다.
	_ = client.Quit()
	// 메일에는 길이 절단이 없어(HTML 본문 전부 발송) 배치 전체를 전달로 친다.
	return len(m.Items), nil
}

// emailDial은 SMTP 연결을 만든다.
//
// implicitTLS=true는 465처럼 「연결하면 바로 TLS」, false는 25/587에서 평문 연결 후
// STARTTLS. 섞으면 안 된다: 465 포트에 평문 greeting을 보내면 바로 끊긴다.
//
// 세션 기한은 **연결 생성 지점**에서 설정한다(사후 설정 아님). net/smtp의 Client가 하부 연결을
// 비공개 필드에 숨겨 밖에서 못 얻으므로, 연결을 넘긴 뒤에는 미리 둔 deadline으로만 대비할 수 있다.
// 덤으로 핸드셰이크 단계의 블로킹도 덮는다.
// Control에 blockInternalDial을 걸어 HTTP 계열 채널과 같은 가드를 쓴다. 안 걸면 SMTP가 SSRF 방어
// 전체의 구멍이 된다: host에 169.254.169.254나 127.0.0.1을 넣으면 바로 연결되고,
// smtp.NewClient 핸드셰이크 실패 시 상대가 돌려준 줄이 오류에 담겨 last_error를 거쳐
// 전달 이력 API로 돌아와 반맹 읽기 원시 기능이 된다. 「연결 거부 vs 타임아웃」 시간 차로 포트
// 탐지도 가능하다. 다이얼 단계가 최종 효력 지점이며 DNS 리바인딩도 덮는다.
func emailDial(ctx context.Context, addr, host string, implicitTLS bool) (*smtp.Client, error) {
	d := &net.Dialer{Timeout: emailDialTimeout, Control: blockInternalDial}
	var conn net.Conn
	var err error
	if implicitTLS {
		conn, err = tls.DialWithDialer(d, "tcp", addr, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, fmt.Errorf("SMTP 서버 연결 실패: %w", err)
	}
	_ = conn.SetDeadline(time.Now().Add(emailSessionTimeout))
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("SMTP 핸드셰이크 실패: %w", err)
	}
	return client, nil
}

// smtpStageError는 SMTP 응답 코드로 어떤 단계의 실패를 「재시도 가능」과 「영구 실패」로 나눈다.
//
// 구분해야 하는 이유: SMTP 4xx와 5xx는 의미가 완전히 다르다 —
//   - 4xx(450 그레이리스트, 451 로컬 오류, 452 저장 부족)는 **일시** 거부라 나중에 재시도가 정석이며,
//     특히 그레이리스트는 거의 모든 첫 전달에서 만난다.
//   - 5xx(550 사용자 없음, 553 주소 오류)는 영구 거부라 재시도가 무의미.
//
// 모두 영구 실패로 판정하면 그레이리스트를 쓰는 메일 서버에서는 **모든** 알림이 첫 시도 뒤 failed가
// 된다 — 이런 실패야말로 자동 재시도가 가장 효과를 내야 할 상황이다.
// 응답 코드는 오류 텍스트의 앞 세 자리 숫자이며, 못 얻으면 재시도 가능으로 처리한다(해석 못 했다고
// 일시 장애를 죽이느니 한 번 더 시도).
func smtpStageError(what string, err error) error {
	code := smtpReplyCode(err.Error())
	if code >= 500 && code < 600 {
		return Permanent(fmt.Errorf("%s: %w", what, err))
	}
	return fmt.Errorf("%s: %w", what, err)
}

// smtpReplyCode는 SMTP 오류 텍스트의 앞 세 자리 응답 코드를 얻는다. 못 얻으면 0.
// net/smtp는 오류 코드 필드를 export하지 않아 텍스트에서만 얻을 수 있다. 형식 「450 4.7.1 ...」.
func smtpReplyCode(text string) int {
	if len(text) < 3 {
		return 0
	}
	n, err := strconv.Atoi(text[:3])
	if err != nil {
		return 0
	}
	return n
}

// buildEmailMessage는 완전한 RFC 5322 메일을 조립한다.
//
// 본문을 base64로 인코딩하는 이유 둘: SMTP는 한 줄 1000바이트 이하를 규정하는데 HTML 본문
// (특히 요약 메일)은 긴 줄이 생기기 쉽고, base64는 "."으로 시작하는 줄이 생기지 않아
// SMTP 점 이스케이프가 필요 없다.
func buildEmailMessage(from string, to []string, m Message) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\n", from)
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(to, ", "))
	// 중국어 제목은 RFC 2047 인코딩이 필요하며 아니면 클라이언트에 깨져 보인다.
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", htmlTitle(m)))
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/html; charset=\"UTF-8\"\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	// 메일에는 길이 강한 상한이 없어 본문을 자르지 않는다.
	b.WriteString("\r\n")
	encoded := base64.StdEncoding.EncodeToString([]byte(htmlBody(m, 0)))
	// base64는 RFC 2045에 따라 76자에서 줄바꿈.
	for len(encoded) > 76 {
		b.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	b.WriteString(encoded + "\r\n")
	return b.String(), nil
}
