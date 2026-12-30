package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

// allowLocalTargets는 루프백 / 링크 로컬 주소로의 메시지 전달을 허용할지 정한다.
//
// 기본 거부. 이 대역은 IM 봇이나 공인 메일 서버가 있을 곳이 아니며, 닿을 수 있는 것이 민감하다:
// 같은 장비 다른 서비스의 관리 포트, 클라우드의 메타데이터 엔드포인트(169.254.169.254, 인스턴스
// 자격 증명 읽기 가능). 전달 주소는 관리자가 설정하지만, XSS/CSRF에 빌려 쓰인 관리 세션이나 같은
// JWT를 공유하는 두 번째 사람도 설정을 바꿔 응답을 읽어올 수 있다 — doJSON은 4xx/5xx 응답 body 앞
// 200바이트를 last_error에 쓰고 전달 이력 API가 돌려주므로 반맹 읽기 원시 기능이 된다.
//
// 하지만 「로컬 SMTP 릴레이」(127.0.0.1:25의 postfix)는 자체 메일의 흔한 구성이라 일괄 차단하면 막힌다.
// 하드코드 허용 대신 명시 탈출구를 둔다: POJUN_NOTIFY_ALLOW_LOCAL=1이면 허용.
//
// AllowLocalTargetsEnv로 export한 것은 테스트가 명확히 켤 수 있게 하기 위해서다 — 이 패키지와 server
// 패키지의 테스트는 127.0.0.1의 httptest 가짜 수신기를 많이 써서 켜지 않으면 모두 가드에 막힌다.
const AllowLocalTargetsEnv = "POJUN_NOTIFY_ALLOW_LOCAL"

func allowLocalTargets() bool {
	v := strings.TrimSpace(os.Getenv(AllowLocalTargetsEnv))
	return v == "1" || strings.EqualFold(v, "true")
}

// isBlockedDialIP는 대상 IP가 「기본 전달 불허」 대역인지 알려준다.
//
// 루프백, 링크 로컬(클라우드 메타데이터 169.254.169.254 포함), 미지정, 멀티캐스트만 거부.
// RFC1918 사설망은 **거부하지 않는다**: 내부망 자체 Mattermost / SMTP 릴레이는 흔한 합법 용도라
// 함께 막으면 실제 환경에서 기능을 바로 못 쓴다. 의도적 선택이다 — 방어는 정말 민감한 대상을 막으면서
// 정상 배포를 함께 망가뜨리지 않아야 한다.
func isBlockedDialIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	// IPv4-mapped IPv6(::ffff:127.0.0.1)는 IPv4로 복원해 판정해야 우회되지 않는다.
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

// blockInternalDial은 http.Transport 다이얼러의 Control 훅으로 **연결 수립 때** 대상 주소를 검사한다.
//
// 설정 저장 때만 검사하지 않고 다이얼 단계에 두는 이유: 여기가 최종 효력 지점이다.
// 설정 검사를 우회하는 두 경우를 함께 덮는다 — DNS 리바인딩(검사 때는 공인 IP, 실제 연결 때는 내부망)과
// 리다이렉트(호스트 간 이동은 거부하지만 같은 호스트 이동이 경로를 다른 곳으로 돌릴 수 있음).
func blockInternalDial(_, address string, _ syscall.RawConn) error {
	if allowLocalTargets() {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("대상 주소 %q을(를) 해석할 수 없습니다", host)
	}
	if isBlockedDialIP(ip) {
		return fmt.Errorf("이 머신/링크 로컬 주소 %s(으)로의 투입을 거부함(정말 이 머신 서비스로 투입해야 하면 %s=1로 설정)", ip, AllowLocalTargetsEnv)
	}
	return nil
}

// notifyTransport는 기본 Transport에 다이얼 가드만 더한다. Clone으로 기본 튜닝(연결 풀, HTTP/2,
// 타임아웃 등)을 모두 유지해, 검사 하나를 더하려다 다른 동작을 바꾸지 않는다.
//
// Proxy는 명시적으로 비워야 한다: http.DefaultTransport는 환경 변수 HTTP_PROXY / HTTPS_PROXY를
// 읽는데 서비스 프로세스가 이 변수를 갖고 시작하면 복제한 transport도 프록시를 갖는다 — 그러면
// 「IM 알림은 직접 연결」 주석이 거짓이 되고 알림이 대상 네트워크 터널로 들어간다.
// agent/provider.go의 quotaAwareHTTPClient도 원래 이렇게 처리한다.
var notifyTransport = func() *http.Transport {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Transport{Proxy: nil}
	}
	clone := t.Clone()
	clone.Proxy = nil
	clone.DialContext = (&net.Dialer{Timeout: 10 * time.Second, Control: blockInternalDial}).DialContext
	return clone
}()

// httpClient는 모든 채널 전달이 공유하는 클라이언트.
//
// 프로젝트의 전역 아웃바운드 프록시(server의 GlobalProxy)를 일부러 **재사용하지 않는다**: 그 프록시는
// 침투 대상 트래픽용으로 불안정한 터널이 흔하며, 알림의 가용성이 대상 네트워크 흔들림에 묶여서는 안 된다.
// IM 알림은 직접 연결하면 된다. 타임아웃 15초 — 이보다 느린 상대는 사실상 장애 상태다.
//
// 호스트 간 리다이렉트 거부: 이 기능의 전달 주소는 「고정 endpoint 하나」라 정상이면 다른 호스트로
// 가지 않으며, 채널 자격 증명(slack access_token, discord key, Telegram bot token)이 **URL에 있어**
// 호스트 간 이동을 따라가면 자격 증명을 이동 대상에 넘기는 것과 같다. 같은 호스트의 이동(끝 슬래시
// 보충 등)은 허용.
var httpClient = &http.Client{
	Timeout:   15 * time.Second,
	Transport: notifyTransport,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("리다이렉트 횟수가 너무 많습니다")
		}
		if len(via) > 0 && req.URL.Host != via[0].URL.Host {
			return fmt.Errorf("호스트 간 리다이렉트 거부(%s → %s)", via[0].URL.Host, req.URL.Host)
		}
		return nil
	},
}

// respBodyLimit은 응답 body 읽기 크기를 제한한다. 상대 이상 시 초대형 내용이 올 수 있는데 우리는
// 전달 이력에 보일 오류 코드와 짧은 설명만 필요하다.
const respBodyLimit = 8 << 10

// doJSON은 요청을 한 번 보내고 응답 body(길이 제한됨)를 반환한다.
//
// payload가 nil이면 빈 body(GET이나 body가 필요 없는 플랫폼용).
// headers는 그대로 붙이며 일반 Webhook의 사용자 정의 헤더용.
//
// 오류 분류가 이 함수의 핵심 책임이다: 네트워크 계층 실패와 5xx/408/429는 「재시도 가능」,
// 나머지 4xx는 「영구 실패」 — 403을 재시도해도 같은 오류를 로그에 3번 찍을 뿐이다.
func doJSON(ctx context.Context, method, url string, headers map[string]string, payload any) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			// 직렬화 실패는 로컬 버그(설정 필드 타입 오류)이며 재시도해도 낫지 않는다.
			return nil, Permanent(fmt.Errorf("요청 본문 구성 실패: %w", err))
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		// URL 오류 — 대개 사용자가 주소를 잘못 넣은 것이라 영구 실패.
		// 여기서도 err를 그대로 전달하지 않는다: url.Parse 오류 텍스트에 전체 주소가 있다.
		return nil, Permanent(fmt.Errorf("요청 주소가 잘못되었습니다: %s", redactRequestTarget(url)))
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		// 연결 거부, DNS 실패, 타임아웃 — 대개 일시 장애라 백오프 재시도에 맡긴다.
		//
		// 오류 텍스트는 민감정보를 제거하고 내보낸다. http.Client.Do가 반환하는 *url.Error의 Error()는
		// `Op "전체URL": 하부 오류`인데 이 채널들의 자격 증명이 **URL에 있다**
		// (slack access_token, discord key, teams hook id, Telegram /bot<token>/).
		// 제거하지 않으면 자격 증명이 오류 문자열을 따라 네 곳으로 흐른다: notification_deliveries의
		// last_error(평문 저장), 전달 이력 API 응답(**채널 설정 마스킹 우회**), 서버 로그, 테스트 발송 API가
		// 프런트엔드에 돌려주는 502 텍스트.
		return nil, fmt.Errorf("요청 실패: %s", redactTransportError(err))
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, respBodyLimit))
	if readErr != nil {
		return nil, fmt.Errorf("응답 읽기 실패: %w", readErr)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return raw, nil
	}
	// 429(속도 제한)와 408(타임아웃)은 재시도할 만하다. 나머지 4xx는 설정/권한 문제라 재시도 무의미.
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout {
		return nil, fmt.Errorf("상대가 속도 제한 또는 타임아웃 (HTTP %d): %s", resp.StatusCode, snippet(raw))
	}
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("상대 서비스 이상 (HTTP %d): %s", resp.StatusCode, snippet(raw))
	}
	return nil, Permanent(fmt.Errorf("상대가 요청을 거부함 (HTTP %d): %s", resp.StatusCode, snippet(raw)))
}

// snippet은 응답 body를 오류 메시지용 짧은 한 줄로 압축한다. 응답에는 줄바꿈과 공백이 많을 수 있어
// 그대로 last_error에 넣으면 전달 이력 페이지 레이아웃이 깨진다.
func snippet(raw []byte) string {
	return OneLine(string(raw), 200)
}

// redactRequestTarget은 전달 주소를 「scheme://host/…」로 줄여 오류 메시지에 쓴다.
//
// 이 패키지의 유일한 주소 마스킹 기준이며 일부러 **충분히 거칠게** 만들었다: scheme과 host 외는
// 모두 버린다. URL의 어느 부분이 자격 증명인지 「범용이며 안전하게」 판단할 방법이 없기 때문이다:
//
//	slack   자격 증명이 query      /robot/send?access_token=xxx
//	discord   자격 증명이 query      /cgi-bin/webhook/send?key=xxx
//	teams   자격 증명이 **경로 마지막** /open-apis/bot/v2/hook/<hook_id>
//	Telegram 자격 증명이 **경로 중간** /bot<token>/sendMessage
//
// 「쓸모 있는 부분만 남기기」는 채널마다 패치가 필요하고 하나만 빠져도 자격 증명 유출이다.
// host만 남겨도 문제 해결에 충분하다(DNS 해석 불가, 연결 불가, 인증서 오류를 모두 짚을 수 있음).
// 어느 봇인지는 채널 설정의 마스킹 끝자리 안내로 알아본다.
//
// 해석 실패 시 고정 자리표시자를 반환하며 원본 문자열은 절대 돌려주지 않는다.
func redactRequestTarget(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(주소를 해석할 수 없음)"
	}
	return u.Scheme + "://" + u.Host + "/…"
}

// redactTransportError는 전송 계층 오류에서 주소를 벗기고 하부 원인만 남긴다.
//
// *url.Error는 {Op, URL, Err} 구조라 Error()가 URL을 함께 출력한다.
// 여기서는 Err 필드를 명시적으로 취해 Error()를 피한다 — 사후 문자열 치환보다 믿을 만하다.
// 치환은 URL 인코딩/이스케이프된 변형을 모두 다뤄야 해 빠뜨리기 쉽다.
func redactTransportError(err error) string {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		host := ""
		if u, parseErr := url.Parse(uerr.URL); parseErr == nil {
			host = u.Host
		}
		if uerr.Err != nil {
			return fmt.Sprintf("%s %s: %s", uerr.Op, host, uerr.Err)
		}
		return fmt.Sprintf("%s %s: 알 수 없는 오류", uerr.Op, host)
	}
	// *url.Error가 아닌 오류(리다이렉트 정책 오류 등)도 주소를 담을 수 있어 함께 마스킹한다.
	return redactURLsInText(err.Error())
}

// redactURLsInText는 텍스트 안의 http(s) 주소를 마스킹 형태로 바꾼다.
//
// 구조화 필드를 못 얻는 오류(리다이렉트 정책 오류, 서드파티의 사용자 정의 오류)의 대비용.
// http/https 접두만 인식하고 공백과 따옴표로 나눈다 — 주소에는 이 두 부류 문자가 없다.
func redactURLsInText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		rest := s[i:]
		if strings.HasPrefix(rest, "http://") || strings.HasPrefix(rest, "https://") {
			end := len(rest)
			if j := strings.IndexAny(rest, " \t\n\"'"); j >= 0 {
				end = j
			}
			b.WriteString(redactRequestTarget(rest[:end]))
			i += end
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// validateHTTPURL은 주소를 쓸 수 있는지, 프로토콜이 지원되는지 검증하고 리터럴 IP 대상은 내부망 여부를 판단한다.
//
// 두 가지 유의점:
//
//  1. **오류 정보는 반드시 마스킹해야 한다**. url.Parse가 돌려주는 것은 *url.Error이고 그 Error()에는
//     **원본 주소 전체**가 들어 있는데, 이 기능이 다루는 업체들의 주소에는 자격 증명이 박혀 있다(DingTalk access_token,
//     WeCom key, Telegram의 bot token, Feishu hook id). 예전에는 여기서 바로 `return err`를 해서
//     "주소 형식이 잘못됨"이라는 오류가 자격 증명을 밖으로 실어 날라 테스트 인터페이스의 400 응답,
//     전달마다 DB에 저장되는 last_error, 서버 로그, 전달 이력 인터페이스로 흘러갔다.
//
//  2. **리터럴 IP는 바로 내부망 여부를 판정**하고, 도메인은 연결(dial) 단계로 미룬다(blockInternalDial이 최종
//     적용 지점이며 DNS 리바인딩도 막음). 여기서 한 번 하는 것은 첫 전달이 실패할 때까지 기다리지 않고
//     설정을 저장할 때 바로 안내를 받게 하기 위해서다.
//
// 프로토콜 제한은 방어적 조치다. file:///gopher:// 같은 것은 http.Client가 예상치 못한
// 동작을 하게 만든다(이미 scheme 검사로 막히지만 이 면을 열어 둘 이유가 없음).
func validateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("주소를 해석할 수 없음(%s)", redactRequestTarget(raw))
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("http/https만 지원, %q 받음", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("호스트 이름이 없습니다")
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && isBlockedDialIP(ip) && !allowLocalTargets() {
		return fmt.Errorf("이 머신/링크 로컬 주소 %s(으)로의 투입을 거부함(정말 이 머신 서비스로 투입해야 하면 %s=1로 설정)", ip, AllowLocalTargetsEnv)
	}
	return nil
}
