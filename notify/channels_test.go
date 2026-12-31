package notify

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

// singleMsg는 따옴표와 줄바꿈이 든 단건 메시지를 만듦. 일부러 `"`와 `\n`이 든 제목/요약 사용:
// 이것이 템플릿 삽입이 불법 JSON을 가장 잘 만드는 입력.
func singleMsg() Message {
	return Message{
		Items: []Item{{
			FindingID: 42,
			Name:      `登录处 "SQL注入" 风险`,
			VulnClass: "SQL注入",
			Severity:  "high",
			Summary:   "参数 id\n未过滤 导致注入",
			Assets:    []string{"a.example.com", "b.example.com"},
			DetailURL: "https://artex_strike.local/function/findings/detail?id=42",
		}},
	}
}

// batchMsg는 요약 메시지 묶음을 만듦.
func batchMsg(n int) Message {
	m := Message{Batch: true, WindowMinutes: 30, HomeURL: "https://artex_strike.local/function/findings"}
	for i := 0; i < n; i++ {
		m.Items = append(m.Items, Item{
			FindingID: int64(i + 1),
			Name:      "漏洞" + itoa(i+1),
			VulnClass: "XSS",
			Severity:  "medium",
			Summary:   "反射型跨站脚本",
			Assets:    []string{"target.example.com"},
		})
	}
	return m
}

// capturePost는 가짜 수신 쪽을 띄워 받은 요청 body와 헤더를 단언 함수에 넘김.
func capturePost(t *testing.T, respBody string, assert func(t *testing.T, body map[string]any, r *http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("请求体不是合法 JSON: %v\n原文: %s", err, raw)
			}
		}
		if assert != nil {
			assert(t, body, r)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, respBody)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSlackSendsTextAndOptionalFields(t *testing.T) {
	srv := capturePost(t, `ok`, func(t *testing.T, body map[string]any, _ *http.Request) {
		text, _ := body["text"].(string)
		if !strings.Contains(text, "SQL") {
			t.Fatalf("Slack text missing title: %v", body["text"])
		}
		if body["username"] != "Artex Strike" || body["channel"] != "#sec-alerts" {
			t.Fatalf("Slack optional fields mismatch: %v", body)
		}
	})
	cfg := map[string]any{"webhook": srv.URL, "username": "Artex Strike", "channel": "#sec-alerts"}
	if _, err := (slackChannel{}).Send(context.Background(), cfg, singleMsg()); err != nil {
		t.Fatalf("Slack send failed: %v", err)
	}
}

// Slack은 표준 Markdown을 해석하지 않으므로 mrkdwn으로 바뀌어야 하고,
// 신뢰할 수 없는 제목이 Slack 링크나 전체 호출을 만들 수 없어야 한다.
func TestSlackUsesMrkdwnAndNeutralizesInjection(t *testing.T) {
	var text string
	srv := capturePost(t, `ok`, func(_ *testing.T, body map[string]any, _ *http.Request) {
		text, _ = body["text"].(string)
	})
	m := singleMsg()
	m.Items[0].Name = "<!channel> [클릭](http://attacker.tld) <http://attacker.tld|확인> A&B (1)"
	if _, err := (slackChannel{}).Send(context.Background(), map[string]any{"webhook": srv.URL}, m); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"*유형*: SQL注入",
		"<https://artex_strike.local/function/findings/detail?id=42|상세 보기>",
		"&lt;!channel&gt; [클릭](http://attacker.tld) &lt;http://attacker.tld|확인&gt; A&amp;B (1)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("본문에 %q이(가) 없습니다:\n%s", want, text)
		}
	}
	if strings.Contains(text, "**") || strings.Contains(text, "\\") {
		t.Errorf("표준 Markdown 표기가 남았습니다:\n%s", text)
	}
}

func TestSlackFallsBackToMarkdownForBatch(t *testing.T) {
	srv := capturePost(t, `ok`, func(t *testing.T, body map[string]any, _ *http.Request) {
		text, _ := body["text"].(string)
		if !strings.Contains(text, "최근 30분간") {
			t.Errorf("batch text missing time window: %v", text)
		}
	})
	if _, err := (slackChannel{}).Send(context.Background(), map[string]any{"webhook": srv.URL}, batchMsg(3)); err != nil {
		t.Fatalf("Slack batch send failed: %v", err)
	}
}

func TestDiscordEmbedAndTruncatesWithinLimit(t *testing.T) {
	var descLen int
	srv := capturePost(t, ``, func(t *testing.T, body map[string]any, _ *http.Request) {
		embeds, _ := body["embeds"].([]any)
		if len(embeds) != 1 {
			t.Fatalf("expected 1 Discord embed, got %v", body)
		}
		em, _ := embeds[0].(map[string]any)
		desc, _ := em["description"].(string)
		descLen = len(desc)
		if !utf8.ValidString(desc) {
			t.Fatal("truncated description is not valid UTF-8")
		}
	})
	m := batchMsg(200)
	if _, err := (discordChannel{}).Send(context.Background(), map[string]any{"webhook": srv.URL}, m); err != nil {
		t.Fatalf("Discord send failed: %v", err)
	}
	if descLen > discordEmbedLimit {
		t.Fatalf("description %d bytes exceeds Discord limit %d", descLen, discordEmbedLimit)
	}
	if descLen == 0 {
		t.Fatal("description is empty")
	}
}

func TestTeamsSendsAdaptiveCardWithAction(t *testing.T) {
	srv := capturePost(t, ``, func(t *testing.T, body map[string]any, _ *http.Request) {
		if body["type"] != "message" {
			t.Fatalf("expected type=message, got %v", body["type"])
		}
		atts, _ := body["attachments"].([]any)
		if len(atts) != 1 {
			t.Fatalf("expected 1 attachment, got %v", body)
		}
		att, _ := atts[0].(map[string]any)
		content, _ := att["content"].(map[string]any)
		if content["type"] != "AdaptiveCard" {
			t.Fatalf("expected AdaptiveCard, got %v", content["type"])
		}
		actions, _ := content["actions"].([]any)
		if len(actions) != 1 {
			t.Fatalf("expected OpenUrl action for single finding with DetailURL, got %v", actions)
		}
		act, _ := actions[0].(map[string]any)
		if act["url"] != "https://artex_strike.local/function/findings/detail?id=42" {
			t.Errorf("detail URL mismatch: %v", act["url"])
		}
	})
	if _, err := (teamsChannel{}).Send(context.Background(), map[string]any{"webhook": srv.URL}, singleMsg()); err != nil {
		t.Fatalf("Teams send failed: %v", err)
	}
}

func TestTelegramEscapesHTMLInUntrustedContent(t *testing.T) {
	var text string
	srv := capturePost(t, `{"ok":true}`, func(t *testing.T, body map[string]any, _ *http.Request) {
		text, _ = body["text"].(string)
		if body["parse_mode"] != "HTML" {
			t.Fatalf("应使用 HTML 解析模式，得到 %v", body["parse_mode"])
		}
	})
	m := Message{Items: []Item{{
		Severity: "high",
		// 제목과 요약은 시험 대상/모델 출력에서 온 신뢰 불가 내용.
		Name:    `<script>alert(1)</script>`,
		Summary: "a & b < c",
	}}}
	if _, err := (telegramChannel{}).Send(context.Background(),
		map[string]any{"bot_token": "tok", "chat_id": "1", "base_url": srv.URL}, m); err != nil {
		t.Fatalf("投递失败: %v", err)
	}
	if strings.Contains(text, "<script>") {
		t.Fatalf("未转义 HTML，存在注入: %q", text)
	}
	if !strings.Contains(text, "&lt;script&gt;") {
		t.Fatalf("期望转义后的实体，得到 %q", text)
	}
	if !strings.Contains(text, "a &amp; b") {
		t.Fatalf("& 未转义，得到 %q", text)
	}
}

func TestTelegramErrorClassification(t *testing.T) {
	rateLimited := capturePost(t, `{"ok":false,"error_code":429,"description":"Too Many Requests"}`, nil)
	_, err := (telegramChannel{}).Send(context.Background(),
		map[string]any{"bot_token": "tok", "chat_id": "1", "base_url": rateLimited.URL}, singleMsg())
	if err == nil || IsPermanent(err) {
		t.Fatalf("429 应可重试，得到 %v", err)
	}

	forbidden := capturePost(t, `{"ok":false,"error_code":403,"description":"bot was blocked by the user"}`, nil)
	_, err = (telegramChannel{}).Send(context.Background(),
		map[string]any{"bot_token": "tok", "chat_id": "1", "base_url": forbidden.URL}, singleMsg())
	if err == nil || !IsPermanent(err) {
		t.Fatalf("403 是配置问题，应为永久失败，得到 %v", err)
	}
}

func TestWebhookDefaultTemplateProducesValidJSON(t *testing.T) {
	// 기본 템플릿의 존재 의미: 제목에 따옴표와 줄바꿈이 있으면 순진한
	// `"title": "{{.Title}}"`는 불법 JSON을 만듦. {{json .}}만 그렇지 않음.
	srv := capturePost(t, `{"ok":true}`, func(t *testing.T, body map[string]any, _ *http.Request) {
		if body["title"] != `[🟠 높음] 登录处 "SQL注入" 风险` {
			t.Errorf("标题未正确还原: %v", body["title"])
		}
		items, _ := body["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("items 数量应为 1，得到 %d", len(items))
		}
		it, _ := items[0].(map[string]any)
		if it["summary"] != "参数 id\n未过滤 导致注入" {
			t.Errorf("摘要未正确还原: %v", it["summary"])
		}
		// 수치는 문자열이 아닌 JSON 숫자여야 함(json:"...,string" 같은 표기가 이 함정).
		if _, ok := it["finding_id"].(float64); !ok {
			t.Errorf("finding_id 应为数字，得到 %T", it["finding_id"])
		}
	})
	if _, err := (webhookChannel{}).Send(context.Background(), map[string]any{"url": srv.URL}, singleMsg()); err != nil {
		t.Fatalf("投递失败: %v", err)
	}
}

func TestWebhookCustomTemplateAndHeaders(t *testing.T) {
	srv := capturePost(t, `{"ok":true}`, func(t *testing.T, body map[string]any, r *http.Request) {
		if r.Header.Get("X-Token") != "s3cret" {
			t.Errorf("自定义头丢失: %v", r.Header)
		}
		if body["msg"] != "3 条" {
			t.Errorf("自定义模板渲染有误: %v", body["msg"])
		}
		if body["first"] != "漏洞1" {
			t.Errorf("range 提取有误: %v", body["first"])
		}
	})
	cfg := map[string]any{
		"url":           srv.URL,
		"headers":       map[string]any{"X-Token": "s3cret"},
		"body_template": `{"msg": {{json (printf "%d 条" .Count)}}, "first": {{json (index .Items 0).Name}}}`,
	}
	if _, err := (webhookChannel{}).Send(context.Background(), cfg, batchMsg(3)); err != nil {
		t.Fatalf("投递失败: %v", err)
	}
}

func TestWebhookRejectsNonJSONRenderResult(t *testing.T) {
	cfg := map[string]any{"url": "https://example.com/hook", "body_template": `not json at all`}
	_, err := (webhookChannel{}).Send(context.Background(), cfg, singleMsg())
	if err == nil || !IsPermanent(err) {
		t.Fatalf("渲染结果非 JSON 应为永久失败（模板写错了，重试无用），得到 %v", err)
	}
}

func TestWebhookValidateCatchesBadConfigEarly(t *testing.T) {
	bad := []map[string]any{
		{},
		{"url": "file:///etc/passwd"},
		{"url": "https://example.com", "method": "DELETE"},
		{"url": "https://example.com", "body_template": `{{.Items.`},
	}
	for i, cfg := range bad {
		if err := (webhookChannel{}).Validate(cfg); err == nil {
			t.Errorf("第 %d 组配置应被拒绝: %v", i, cfg)
		}
	}
}

func TestEmailMessageIsWellFormed(t *testing.T) {
	msg, err := buildEmailMessage("artex-strike@example.com", []string{"a@example.com", "b@example.com"}, singleMsg())
	if err != nil {
		t.Fatalf("组装邮件失败: %v", err)
	}
	if !strings.HasPrefix(msg, "From: artex-strike@example.com\r\n") {
		t.Fatalf("From 头有误:\n%s", msg)
	}
	if !strings.Contains(msg, "To: a@example.com, b@example.com\r\n") {
		t.Fatalf("To 头有误:\n%s", msg)
	}
	// 중국어 제목은 RFC 2047 인코딩해야 함. 아니면 클라이언트에서 깨짐.
	if !strings.Contains(msg, "Subject: =?utf-8?") {
		t.Fatalf("主题未做 RFC 2047 编码:\n%s", msg)
	}
	if dec, err := new(mime.WordDecoder).DecodeHeader(mustExtractHeader(t, msg, "Subject")); err != nil {
		t.Fatalf("主题无法解码: %v", err)
	} else if !strings.Contains(dec, "SQL注入") {
		t.Fatalf("主题解码后内容有误: %q", dec)
	}

	// 본문은 base64이며 풀면 합법 HTML.
	parts := strings.SplitN(msg, "\r\n\r\n", 2)
	if len(parts) != 2 {
		t.Fatal("邮件缺少头/体分隔")
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.TrimSpace(parts[1]), "\r\n", ""))
	if err != nil {
		t.Fatalf("正文 base64 解码失败: %v", err)
	}
	html := string(decoded)
	if !strings.HasPrefix(html, "<div") {
		t.Fatalf("正文不是 HTML: %.80s", html)
	}
	// 제목은 텍스트 위치에 원형 그대로: HTML 텍스트 내용의 큰따옴표는 합법이라 이스케이프 불필요.
	// 「원형 보존」을 단언하는 것은 나중에 누가 따옴표 이스케이프를 한 겹 더해 중국어 따옴표가
	// &quot;로 보이는 것을 방지.
	if !strings.Contains(html, `"SQL注入"`) {
		t.Fatalf("标题中的引号在文本位置应原样保留: %.200s", html)
	}
}

// TestEmailEscapesStructuralInjection은 메일 본문이 실제로 막아야 할 주입을 덮음:
// 취약점 제목과 요약은 시험 대상과 모델 출력의 신뢰 불가 내용. 텍스트 위치는
// & < >를 이스케이프해야 하고(아니면 태그 주입) 속성 위치는 따옴표도(아니면 href를 닫음).
func TestEmailEscapesStructuralInjection(t *testing.T) {
	m := Message{
		Items: []Item{{
			Severity:  "high",
			Name:      `<script>alert(1)</script>`,
			Summary:   "a & b > c",
			DetailURL: `https://artex_strike.local/x?a="onmouseover=alert(1)`,
		}},
	}
	html := htmlBody(m, 0)
	if strings.Contains(html, "<script>") {
		t.Fatalf("标题未转义，可注入标签: %s", html)
	}
	if !strings.Contains(html, "&lt;script&gt;") {
		t.Fatalf("期望转义后的实体: %s", html)
	}
	if !strings.Contains(html, "a &amp; b &gt; c") {
		t.Fatalf("& 与 > 未转义: %s", html)
	}
	// 역링크는 관리자가 설정하는 public_base_url이라 신뢰도는 높지만 속성 위치는 여전히
	// 따옴표를 이스케이프해야 함 — 아니면 따옴표 든 주소가 href를 닫고 이벤트 처리기를 주입.
	if strings.Contains(html, `onmouseover=alert(1)">`) {
		t.Fatalf("href 属性未正确转义: %s", html)
	}
	if !strings.Contains(html, "&quot;") {
		t.Fatalf("属性位置的引号应被转义: %s", html)
	}
}

func mustExtractHeader(t *testing.T, msg, name string) string {
	t.Helper()
	for _, line := range strings.Split(msg, "\r\n") {
		if strings.HasPrefix(line, name+": ") {
			return strings.TrimPrefix(line, name+": ")
		}
	}
	t.Fatalf("未找到 %s 头", name)
	return ""
}

func TestChannelValidateReportsMissingFields(t *testing.T) {
	// 검증 오류는 설정자에게 바로 보이므로 뭉뚱그린 「설정 무효」가 아니라 뭐가 빠졌는지 말해야 함.
	cases := []struct {
		kind   string
		cfg    map[string]any
		substr string
	}{
		{KindSlack, map[string]any{}, "Webhook"},
		{KindTeams, map[string]any{}, "Webhook"},
		{KindDiscord, map[string]any{}, "Webhook"},
		{KindTelegram, map[string]any{}, "Bot Token"},
		{KindTelegram, map[string]any{"bot_token": "t"}, "Chat ID"},
		{KindEmail, map[string]any{}, "SMTP"},
		{KindEmail, map[string]any{"host": "h"}, "포트"},
		{KindEmail, map[string]any{"host": "h", "port": 587, "from": "f"}, "수신자"},
	}
	for _, tc := range cases {
		ch, ok := Get(tc.kind)
		if !ok {
			t.Fatalf("渠道 %s 未注册", tc.kind)
		}
		err := ch.Validate(tc.cfg)
		if err == nil {
			t.Errorf("%s 配置 %v 应校验失败", tc.kind, tc.cfg)
			continue
		}
		if !strings.Contains(err.Error(), tc.substr) {
			t.Errorf("%s 的错误信息应提到 %q，得到 %q", tc.kind, tc.substr, err.Error())
		}
	}
}

// TestEmailSMTPErrorClassification은 SMTP 4xx/5xx의 의미 구분을 잠금.
// 4xx도 영구 실패로 판정하면 greylist 켠 메일 서버에서 모든 알림이 첫 시도 후 failed가 됨 —
// greylist가 바로 자동 재시도가 가장 필요한 상황.
func TestEmailSMTPErrorClassification(t *testing.T) {
	cases := []struct {
		reply     string
		permanent bool
	}{
		{"450 4.7.1 Greylisting in action, please come back later", false},
		{"451 4.3.0 Temporary system failure", false},
		{"452 4.2.2 Mailbox full", false},
		{"550 5.1.1 User unknown", true},
		{"553 5.1.3 Bad address syntax", true},
		{"554 5.7.1 Relay access denied", true},
		// 응답 코드를 못 받으면 「재시도 가능」 처리: 한 번 더 시도하는 편이 순간
		// 장애를 죽었다고 판정하는 것보다 나음.
		{"unexpected EOF", false},
		{"", false},
	}
	for _, tc := range cases {
		err := smtpStageError("收件人被拒", errors.New(tc.reply))
		if got := IsPermanent(err); got != tc.permanent {
			t.Errorf("应答 %q: 期望 permanent=%v 得到 %v", tc.reply, tc.permanent, got)
		}
		// 어떻게 분류하든 원문은 사용자 조사용으로 보존.
		if tc.reply != "" && !strings.Contains(err.Error(), tc.reply) {
			t.Errorf("应答 %q 的原文被丢弃: %v", tc.reply, err)
		}
	}
}

func TestRegistryCoversAllKinds(t *testing.T) {
	// 채널 여섯 개는 하나도 빠지면 안 됨 — 빠지면 UI 드롭다운에서 조용히 사라짐.
	want := []string{KindSlack, KindEmail, KindTeams, KindTelegram, KindWebhook, KindDiscord}
	got := Kinds()
	if len(got) != len(want) {
		t.Fatalf("渠道数量应为 %d，得到 %d: %v", len(want), len(got), got)
	}
	for _, k := range want {
		if !ValidKind(k) {
			t.Errorf("渠道 %s 未注册", k)
		}
		if ch, ok := Get(k); !ok || ch.Kind() != k {
			t.Errorf("渠道 %s 的 Kind() 与注册键不一致", k)
		}
	}
	if ValidKind("nope") {
		t.Error("未注册的类型不应通过校验")
	}
}

func TestPermanentErrorUnwrap(t *testing.T) {
	base := &permanentSentinel{}
	err := Permanent(base)
	if !IsPermanent(err) {
		t.Fatal("应识别为永久失败")
	}
	if !strings.Contains(err.Error(), "sentinel") {
		t.Fatalf("错误信息应透传底层: %v", err)
	}
	if Permanent(nil) != nil {
		t.Fatal("Permanent(nil) 必须返回 nil")
	}
	if IsPermanent(nil) {
		t.Fatal("nil 不是永久失败")
	}
}

type permanentSentinel struct{}

func (*permanentSentinel) Error() string { return "sentinel" }
