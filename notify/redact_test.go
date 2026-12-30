package notify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// 이 파일은 불변 테스트: 채널 구현에서 나오는 **어떤** 오류 텍스트도 자격 증명을 담으면 안 됨.
//
// 따로 파일을 둔 이유: 최초 채널 사례는 성공 경로와 플랫폼 업무 오류만 덮고
// 전송 계층 실패는 전혀 안 봄. 그런데 전송 계층 오류(연결 거부/DNS 실패/타임아웃)가 가장 위험 —
// http.Client.Do가 반환하는 *url.Error가 **완전한 URL**을 오류 텍스트에 넣고 이 기능의
// 몇몇 업체는 자격 증명이 URL에 있음. 자격 증명이 이 줄을 타고 네 출구로 흐름:
//
//	notification_deliveries.last_error  → 평문 저장
//	GET /api/notify/deliveries 응답     → 채널 설정의 마스크를 우회해 브라우저에 재표시
//	서버 로그                          → 흔히 외부로 보내 보관
//	테스트 전송 API의 502 응답             → 프론트에 바로 팝업
//
// 그래서 함수 하나가 아니라 채널마다 반드시 실패하는 요청을 실제로 보내 오류 텍스트에
// 그 자격 증명이 없음을 단언.

// credentialCases는 「자격 증명이 URL에 있는」 모든 채널 형태를 덮음:
// slack/discord은 query, teams는 경로 끝 구간, Telegram은 경로 중간 구간.
var credentialCases = []struct {
	name   string
	ch     Channel
	cfg    map[string]any
	secret string
}{
	{
		name:   "Slack/Discord/Teams access_token 在 query",
		ch:     slackChannel{},
		cfg:    map[string]any{"webhook": "http://127.0.0.1:1/robot/send?access_token=" + leakProbeToken},
		secret: leakProbeToken,
	},
	{
		name:   "Slack/Discord/Teams key 在 query",
		ch:     discordChannel{},
		cfg:    map[string]any{"webhook": "http://127.0.0.1:1/cgi-bin/webhook/send?key=" + leakProbeToken},
		secret: leakProbeToken,
	},
	{
		name:   "Slack/Discord/Teams hook id 在路径末段",
		ch:     teamsChannel{},
		cfg:    map[string]any{"webhook": "http://127.0.0.1:1/open-apis/bot/v2/hook/" + leakProbeToken},
		secret: leakProbeToken,
	},
	{
		name:   "Telegram bot token 在路径中段",
		ch:     telegramChannel{},
		cfg:    map[string]any{"bot_token": leakProbeToken, "chat_id": "1", "base_url": "http://127.0.0.1:1"},
		secret: leakProbeToken,
	},
	{
		name:   "Slack/Discord/Teams加签密钥",
		ch:     slackChannel{},
		cfg:    map[string]any{"webhook": "http://127.0.0.1:1/robot/send", "secret": leakProbeToken},
		secret: leakProbeToken,
	},
}

// leakProbeToken은 진짜 자격 증명일 수 없는 보초 값이며 오류 텍스트에서 검색.
const leakProbeToken = "LEAKPROBE0123456789abcdef"

// TestChannelErrorsNeverLeakCredentials는 핵심 불변.
func TestChannelErrorsNeverLeakCredentials(t *testing.T) {
	for _, tc := range credentialCases {
		t.Run(tc.name, func(t *testing.T) {
			// 반드시 실패하는 상대: 127.0.0.1:1은 리스너가 없어 연결 거부 경로.
			_, err := tc.ch.Send(context.Background(), tc.cfg, Message{
				Items: []Item{{FindingID: 1, Severity: "high", Name: "泄露探针"}},
			})
			if err == nil {
				t.Fatal("对不可达地址应报错")
			}
			assertNoSecret(t, err.Error(), tc.secret)
		})
	}
}

// TestChannelErrorsNeverLeakCredentialsInPermanentPath는 영구 실패 분기를 덮음:
// URL 검증 실패, 플랫폼 업무 오류 등도 오류 텍스트를 밖에 내므로 자격 증명을 담으면 안 됨.
func TestChannelErrorsNeverLeakCredentialsInPermanentPath(t *testing.T) {
	cases := []struct {
		name string
		ch   Channel
		cfg  map[string]any
	}{
		// 주소에 자격 증명이 있고 형식이 불법 → validateHTTPURL / url.Parse 분기 발동.
		{"Slack/Discord/Teams地址非法", slackChannel{}, map[string]any{"webhook": "file:///" + leakProbeToken}},
		{"Slack/Discord/Teams地址非法", discordChannel{}, map[string]any{"webhook": "gopher://" + leakProbeToken}},
		{"Slack/Discord/Teams地址非法", teamsChannel{}, map[string]any{"webhook": "ftp://" + leakProbeToken + "/hook"}},
		{"Telegram API 地址非法", telegramChannel{}, map[string]any{"bot_token": "tok", "chat_id": "1", "base_url": "file://" + leakProbeToken}},
		{"通用 Webhook 地址非法", webhookChannel{}, map[string]any{"url": "javascript:" + leakProbeToken}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.ch.Send(context.Background(), tc.cfg, Message{Items: []Item{{Severity: "high"}}})
			if err == nil {
				t.Fatal("非法配置应报错")
			}
			assertNoSecret(t, err.Error(), leakProbeToken)
		})
	}
}

func assertNoSecret(t *testing.T, text, secret string) {
	t.Helper()
	if strings.Contains(text, secret) {
		t.Fatalf("错误文本泄露了凭据 %q:\n    %s", secret, text)
	}
}

func TestRedactRequestTargetKeepsOnlySchemeAndHost(t *testing.T) {
	cases := map[string]string{
		"https://hooks.slack.com/services/T000/B000/S1":    "https://hooks.slack.com/…",
		"https://discord.com/api/webhooks/123456/S2": "https://discord.com/…",
		"https://example.webhook.office.com/webhookb2/S3":         "https://example.webhook.office.com/…",
		"https://api.telegram.org/botS4/sendMessage":              "https://api.telegram.org/…",
		"http://10.0.0.5:8080/hook":                               "http://10.0.0.5:8080/…",
	}
	for in, want := range cases {
		got := redactRequestTarget(in)
		if got != want {
			t.Errorf("redactRequestTarget(%q) = %q，期望 %q", in, got, want)
		}
		// 마스킹 결과 자체에 원 주소의 경로/질의 조각이 없어야 함.
		if parts := strings.SplitN(in, "://", 2); len(parts) == 2 {
			if hostAndRest := strings.SplitN(parts[1], "/", 2); len(hostAndRest) == 2 && hostAndRest[1] != "" {
				if strings.Contains(got, hostAndRest[1]) {
					t.Errorf("脱敏后仍含路径/查询片段 %q: %q", hostAndRest[1], got)
				}
			}
		}
	}
	// 해석 불가 입력은 원문을 절대 재표시 안 함.
	for _, bad := range []string{"", "://", "not a url", "http://"} {
		if got := redactRequestTarget(bad); strings.Contains(got, bad) && bad != "" {
			t.Errorf("不可解析输入 %q 被回显为 %q", bad, got)
		}
	}
}

// TestRedactTransportErrorStripsURL은 *url.Error라는 구체 유형을 직접 봄:
// http.Client.Do의 반환 유형이며 유출의 첫 현장.
func TestRedactTransportErrorStripsURL(t *testing.T) {
	inner := errors.New("dial tcp 127.0.0.1:1: connect: connection refused")
	uerr := &url.Error{
		Op:  "Post",
		URL: "https://api.telegram.org/bot" + leakProbeToken + "/sendMessage",
		Err: inner,
	}
	got := redactTransportError(uerr)
	assertNoSecret(t, got, leakProbeToken)
	if !strings.Contains(got, "api.telegram.org") {
		t.Errorf("应保留 host 以便排查，得到 %q", got)
	}
	if !strings.Contains(got, "connection refused") {
		t.Errorf("应保留底层原因以便排查，得到 %q", got)
	}
	// Op도 보존(POST인지 GET인지는 조사에 의미 있음).
	if !strings.Contains(got, "Post") {
		t.Errorf("应保留操作名，得到 %q", got)
	}
}

// TestRedactURLsInTextHandlesFallback 대비 경로: *url.Error가 아닌 사용자 정의 오류
// （리디렉션 정책이 반환한 오류 등)의 주소도 제거해야 함.
func TestRedactURLsInTextHandlesFallback(t *testing.T) {
	in := fmt.Sprintf("拒绝跨主机重定向（a.example → http://b.example/bot%s/send）", leakProbeToken)
	got := redactURLsInText(in)
	assertNoSecret(t, got, leakProbeToken)
	if !strings.Contains(got, "http://b.example/…") {
		t.Errorf("应把地址替换为脱敏形态，得到 %q", got)
	}
	// 주소 없는 텍스트는 그대로.
	if plain := "dial tcp: connection refused"; redactURLsInText(plain) != plain {
		t.Error("不含地址的文本不应被改动")
	}
}

// TestCrossHostRedirectRefused는 「자격 증명이 URL에 있음 + 호스트 간 이동 추종 = 자격 증명 넘김」을 덮음.
// httptest의 두 서비스는 127.0.0.1의 다른 포트를 리슨하며 포트가 다르면 Host가 달라
// 마침 호스트 간 이동이 됨.
func TestCrossHostRedirectRefused(t *testing.T) {
	var hit bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/robot/send?access_token="+leakProbeToken, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	_, err := (slackChannel{}).Send(context.Background(),
		map[string]any{"webhook": redirector.URL + "/robot/send?access_token=" + leakProbeToken},
		Message{Items: []Item{{Severity: "high"}}})
	if err == nil {
		t.Fatal("跨主机重定向应被拒绝")
	}
	if hit {
		t.Fatal("跳转目标被访问了——凭据已随重定向外泄")
	}
	assertNoSecret(t, err.Error(), leakProbeToken)
}

// TestSameHostRedirectAllowed 반대 사례: 같은 호스트 이동(끝에 슬래시 보충 등)은 계속 가능해야 함.
// 아니면 정상 흐름까지 막음.
func TestSameHostRedirectAllowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robot/send" {
			// 같은 호스트, 같은 포트 이동.
			http.Redirect(w, r, "/robot/send/", http.StatusTemporaryRedirect)
			return
		}
		_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
	}))
	defer srv.Close()

	if _, err := (slackChannel{}).Send(context.Background(),
		map[string]any{"webhook": srv.URL + "/robot/send"},
		Message{Items: []Item{{Severity: "high"}}}); err != nil {
		t.Fatalf("同主机重定向不应被拒绝: %v", err)
	}
}
