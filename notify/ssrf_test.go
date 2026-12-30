package notify

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

// 이 파일은 관련 보강 두 가지를 덮음:
//   ① 전달 주소가 서버를 발판으로 내부망 / 클라우드 메타데이터를 치면 안 됨(SSRF)
//   ② 주소 검증의 오류 메시지가 주소의 자격 증명을 담으면 안 됨
//
// 테스트 환경: 이 패키지의 많은 사례가 127.0.0.1의 httptest 가짜 수신 쪽을 쓰는데 가드가 기본으로 막음.
// 그래서 TestMain에서 일괄 AllowLocalTargetsEnv를 켜고 아래 SSRF 사례는 각각
// 명시적으로 지워 **기본 거부** 동작을 단언.

func TestMain(m *testing.M) {
	// 일반 사례가 로컬 가짜 수신 쪽에 연결하게 함. SSRF 사례는 스스로 임시로 지움.
	_ = os.Setenv(AllowLocalTargetsEnv, "1")
	os.Exit(m.Run())
}

// TestDialGuardRejectsLoopbackByDefault는 SSRF 방어의 핵심 단언:
// 기본 설정에서 루프백 전달은 **연결 계층**에서 거부해야 함.
func TestDialGuardRejectsLoopbackByDefault(t *testing.T) {
	var hit bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		_, _ = io.WriteString(w, `{"errcode":0}`)
	}))
	defer srv.Close()

	t.Setenv(AllowLocalTargetsEnv, "") // 탈출구 끔 = 기본 동작
	_, err := (slackChannel{}).Send(context.Background(),
		map[string]any{"webhook": srv.URL + "/robot/send"}, Message{Items: []Item{{Severity: "high"}}})
	if err == nil {
		t.Fatal("默认不应允许投递到环回地址")
	}
	if hit {
		t.Fatal("请求已经打到了本机服务——守卫没生效")
	}
	// 오류 메시지는 푸는 법을 안내해야 함(로컬 SMTP 중계는 합법 설정).
	if !strings.Contains(err.Error(), AllowLocalTargetsEnv) {
		t.Errorf("拒绝信息应说明如何显式放开: %v", err)
	}
}

// TestDialGuardAllowsLoopbackWhenOptedIn 반대 사례: 명시적으로 켜면 써야 함.
// 아니면 로컬 postfix / 내부망 중계 같은 합법 배포가 일괄 폐기됨.
func TestDialGuardAllowsLoopbackWhenOptedIn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer srv.Close()

	t.Setenv(AllowLocalTargetsEnv, "1")
	if _, err := (slackChannel{}).Send(context.Background(),
		map[string]any{"webhook": srv.URL + "/robot/send"}, Message{Items: []Item{{Severity: "high"}}}); err != nil {
		t.Fatalf("显式放开后应可投递: %v", err)
	}
}

func TestIsBlockedDialIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.1.2.3", "::1",
		"169.254.169.254", // 클라우드 메타데이터 엔드포인트 — 이 함수의 주된 존재 이유
		"169.254.1.1", "fe80::1",
		"0.0.0.0", "::",
		"224.0.0.1", "ff02::1",
		"::ffff:127.0.0.1", // IPv4-mapped 형태는 되돌린 뒤 판정해야 함. 아니면 우회구
		"",
	}
	for _, s := range blocked {
		if !isBlockedDialIP(net.ParseIP(s)) {
			t.Errorf("%s 应被拒绝", s)
		}
	}
	// RFC1918 사설망은 **일부러 통과**: 내부망 자체 Mattermost / SMTP 중계는 흔한 합법 용법.
	// 이 단언은 절충을 고정 — 나중에 누가 사설망 판단을 덧붙이면 여기서 실패해
	// 의식적 결정을 강제(배포 묶음을 조용히 폐기하지 않음).
	allowed := []string{"10.0.0.5", "172.16.3.4", "192.168.1.10", "8.8.8.8", "2606:4700::1111"}
	for _, s := range allowed {
		if isBlockedDialIP(net.ParseIP(s)) {
			t.Errorf("%s 应被放行（私网是常见的合法投递目标）", s)
		}
	}
}

// TestValidateHTTPURLRejectsLiteralPrivateTargets는 설정 단계의 사전 안내를 덮음:
// 리터럴 IP는 첫 전달 실패를 기다리지 말고 저장 때 거부.
func TestValidateHTTPURLRejectsLiteralPrivateTargets(t *testing.T) {
	t.Setenv(AllowLocalTargetsEnv, "")
	for _, raw := range []string{
		"http://127.0.0.1:8080/hook",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]:8080/hook",
	} {
		if err := validateHTTPURL(raw); err == nil {
			t.Errorf("%s 应在配置阶段被拒绝", raw)
		}
	}
	// 공인 주소와 사설 주소는 그대로 통과(사설망은 다이얼 단계에 맡기며 거기서도 안 막음).
	for _, raw := range []string{"https://oapi.slack.com/robot/send", "http://10.0.0.9/hook"} {
		if err := validateHTTPURL(raw); err != nil {
			t.Errorf("%s 应通过校验: %v", raw, err)
		}
	}
}

// TestValidateHTTPURLErrorNeverLeaksCredentials는 감사가 지적한 지난 회차 누락 분기.
//
// url.Parse가 **실패**하면 *url.Error를 반환하고 Error()에 완전한 원 주소가 있음. 지난 회차에는
// http.Client.Do의 반환 오류만 마스킹하고 여기를 놓침. 그때 보충한 「영구 실패 경로」 사례
// （file://, gopher://, ftp://)는 모두 url.Parse가 성공해 scheme 분기를 타
// 전부 초록이어도 이 경로의 안전을 증명 못 함 — 거짓 보증이었음.
func TestValidateHTTPURLErrorNeverLeaksCredentials(t *testing.T) {
	cases := []string{
		"http://127.0.0.1/%zz?access_token=" + leakProbeToken,         // 불법 퍼센트 이스케이프
		"https://a.example.com:port/x?access_token=" + leakProbeToken, // 포트가 숫자 아님
		"http://[::1?access_token=" + leakProbeToken,                  // 괄호 불일치
	}
	for _, raw := range cases {
		// 이 입력이 **정말** url.Parse를 실패시키는지 먼저 확인. 안 하면 사례가
		// 모르는 새 다른 분기를 탈 수 있음(지난 회차 거짓 보증이 이렇게 생김).
		if _, err := url.Parse(raw); err == nil {
			t.Errorf("%q 本应解析失败，否则这条用例没有覆盖到目标分支", raw)
			continue
		}
		err := validateHTTPURL(raw)
		if err == nil {
			t.Errorf("%q 应校验失败", raw)
			continue
		}
		assertNoSecret(t, err.Error(), leakProbeToken)
	}
	// 채널 계층의 감싸기도 주소를 안 냄을 확인.
	t.Setenv(AllowLocalTargetsEnv, "")
	err := (slackChannel{}).Validate(map[string]any{"webhook": cases[0]})
	if err == nil {
		t.Fatal("非法地址应校验失败")
	}
	assertNoSecret(t, err.Error(), leakProbeToken)
}

// TestEmailDialGuardRejectsLoopbackByDefault는 SMTP 채널의 다이얼 가드를 덮음.
//
// 메일 채널은 과거 맨 net.Dialer를 써 SSRF 방어 전체의 유일한 구멍: host를
// 169.254.169.254나 127.0.0.1로 넣으면 바로 연결되고 smtp.NewClient 핸드셰이크 실패 때
// 상대가 보낸 그 줄을 오류에 감싸 last_error로 전달 이력 API에 재표시 — 다른 채널은
// 이미 막은 반맹 읽기 원어. 「연결 거부 대 타임아웃」의 시간 차로 포트 탐지도 가능.
//
// 이 패키지의 TestMain이 전역 AllowLocalTargetsEnv를 켜므로(많은 사례가 127.0.0.1의
// 가짜 수신 쪽 사용) 이 사례는 스스로 지워야 함 — 아니면 가드 유무와 무관하게 통과하며
// 이것이 당시 구멍이 어떤 테스트에도 안 걸린 이유.
func TestEmailDialGuardRejectsLoopbackByDefault(t *testing.T) {
	f := newFakeSMTP(t)
	cfg := emailCfg(t, f, nil)

	t.Setenv(AllowLocalTargetsEnv, "") // 탈출구 끔 = 기본 동작
	_, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg())
	if err == nil {
		t.Fatal("默认不应允许把邮件投递到环回地址")
	}
	// 연결이 아예 성립하면 안 됨: 가드가 Control 훅에서 막아 EHLO는 영영 안 나감.
	if f.sawCommand("EHLO") || f.sawCommand("HELO") {
		t.Fatal("SMTP 会话已经建立——守卫没生效")
	}
	// 오류 메시지는 푸는 법을 안내해야 함(로컬 postfix 중계는 합법 설정).
	if !strings.Contains(err.Error(), AllowLocalTargetsEnv) {
		t.Errorf("拒绝信息应说明如何显式放开: %v", err)
	}
}

// TestEmailDialGuardAllowsLoopbackWhenOptedIn은 짝이 되는 반대 사례: 명시적으로 켠 뒤
// 정상 전달돼야 함. 내부망 자체 SMTP / 로컬 중계는 매우 흔한 배포라 가드가 일괄 차단하면 안 됨.
func TestEmailDialGuardAllowsLoopbackWhenOptedIn(t *testing.T) {
	f := newFakeSMTP(t)
	cfg := emailCfg(t, f, nil)

	t.Setenv(AllowLocalTargetsEnv, "1")
	if _, err := (emailChannel{}).Send(context.Background(), cfg, singleMsg()); err != nil {
		t.Fatalf("显式放开后本机 SMTP 应可投递: %v", err)
	}
	if !f.sawCommand("EHLO") {
		t.Fatal("未看到 EHLO——会话没真正建立")
	}
}
