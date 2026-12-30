package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// telegramTextLimit는 Telegram sendMessage의 text 필드 상한(문자 수).
const telegramTextLimit = 4096

// telegramChannel은 Telegram Bot API를 구현한다.
//
// 플랫폼 특성:
//   - 인증은 모두 URL path에 있고(/bot<token>/sendMessage) 서명이 필요 없다.
//   - MarkdownV2가 아니라 HTML 파싱 모드를 쓴다: MarkdownV2는 `_*[]()~`>#+-=|{}.!`
//     18개 문자를 이스케이프해야 하고 하나라도 빠지면 메시지 전체가 거부된다. HTML은 & < > 셋만.
//   - 업무 오류는 역시 HTTP 200에 숨어 있어 ok 필드로 판단.
type telegramChannel struct{}

func (telegramChannel) Kind() string { return KindTelegram }

// Telegram은 1:1 채팅 약 1건/초, 그룹 20건/분. 보수적인 값을 취한다.
func (telegramChannel) DefaultRatePerMin() int { return 20 }

// Bot Token은 완전한 자격 증명. chat_id는 수신자일 뿐 비밀이 아니다(Token 없이는 메시지를 못 보낸다).
func (telegramChannel) SecretKeys() []string { return []string{"bot_token"} }

// base_url은 Token을 어느 API 엔드포인트(자체 리버스 프록시 등)로 보낼지 정하므로 바꾸면 Token을 다시 명시해야 한다.
func (telegramChannel) DestinationKeys() []string { return []string{"base_url"} }

func (telegramChannel) Validate(cfg map[string]any) error {
	if cfgString(cfg, "bot_token") == "" {
		return errors.New("Bot Token이 없습니다")
	}
	if cfgString(cfg, "chat_id") == "" {
		return errors.New("Chat ID가 없습니다")
	}
	if base := cfgString(cfg, "base_url"); base != "" {
		if err := validateHTTPURL(base); err != nil {
			return fmt.Errorf("API 주소가 잘못되었습니다: %w", err)
		}
	}
	return nil
}

func (c telegramChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	endpoint, err := telegramEndpoint(cfg)
	if err != nil {
		return 0, Permanent(err)
	}
	text, kept := telegramHTML(m)
	payload := map[string]any{
		"chat_id":                  cfgString(cfg, "chat_id"),
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": false,
	}
	raw, err := doJSON(ctx, "POST", endpoint, nil, payload)
	if err != nil {
		return 0, err
	}
	var res struct {
		OK          bool   `json:"ok"`
		ErrorCode   int    `json:"error_code"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return 0, fmt.Errorf("Telegram 응답 파싱 실패: %w (%s)", err, snippet(raw))
	}
	if res.OK {
		return kept, nil
	}
	// 429는 속도 제한이라 백오프 재시도가 유효. 나머지(400 파라미터 오류, 401 token 오류, 403 차단,
	// 404 chat 없음)는 설정 문제라 재시도로 낫지 않는다.
	if res.ErrorCode == 429 {
		return 0, fmt.Errorf("Telegram 속도 제한: %s", res.Description)
	}
	return 0, Permanent(fmt.Errorf("Telegram이 오류 반환 %d: %s", res.ErrorCode, res.Description))
}

// telegramEndpoint는 sendMessage 주소를 만든다. base_url이 비면 공식 API,
// 아니면 자체 Bot API 리버스 프록시용(중국 내 네트워크에서 흔한 요구).
func telegramEndpoint(cfg map[string]any) (string, error) {
	base := cfgString(cfg, "base_url")
	if base == "" {
		base = "https://api.telegram.org"
	}
	base = strings.TrimSuffix(base, "/")
	token := cfgString(cfg, "bot_token")
	raw := base + "/bot" + token + "/sendMessage"
	u, err := url.Parse(raw)
	if err != nil {
		// err를 전달하지 않는다: 주소에 Bot Token이 있고 이때는 addr도 돌려주지 않는다.
		return "", fmt.Errorf("API 주소 조합 실패(API 주소: %s)", redactRequestTarget(base))
	}
	return u.String(), nil
}

// telegramHTML은 HTML 본문을 렌더해 본문과 실제로 넣은 항목 수를 반환한다(Channel.Send 참조).
func telegramHTML(m Message) (string, int) {
	var b strings.Builder
	b.WriteString("<b>" + telegramEscape(markdownTitle(m)) + "</b>\n")
	if m.Batch {
		// Telegram의 상한은 **문자 수**라 담는 것도 문자로 계량(runeSize).
		footer := ""
		if m.HomeURL != "" {
			footer = fmt.Sprintf("\n\n<a href=\"%s\">플랫폼에서 전체 보기</a>", telegramEscapeAttr(m.HomeURL))
		}
		kept := packItemCount(m.Items, telegramTextLimit, telegramReservedRunes, footer, runeSize, func(it Item, idx int) string {
			return telegramBatchLine(it, idx+1)
		})
		items := m.Items[:kept]
		b.Reset()
		b.WriteString("<b>" + telegramEscape(telegramBatchTitle(m, items, len(m.Items))) + "</b>")
		for i, it := range items {
			b.WriteString("\n" + telegramEscape(telegramBatchLine(it, i+1)))
		}
		b.WriteString(footer)
		return TruncateHTML(b.String(), telegramTextLimit), kept
	}
	if len(m.Items) == 0 {
		return b.String(), 0
	}
	it := m.Items[0]
	if it.IsStatusChange() {
		b.WriteString(fmt.Sprintf("\n<b>상태 변경</b>: %s → %s",
			telegramEscape(StatusLabel(it.FromStatus)), telegramEscape(StatusLabel(it.ToStatus))))
	}
	if it.VulnClass != "" && it.VulnClass != it.Title() {
		b.WriteString("\n<b>유형</b>: " + telegramEscape(it.VulnClass))
	}
	if a := assetLine(it.Assets, maxAssetsShown); a != "" {
		b.WriteString("\n<b>자산</b>: " + telegramEscape(a))
	}
	if s := OneLine(it.Summary, maxSummaryRunes); s != "" {
		b.WriteString("\n<b>요약</b>: " + telegramEscape(s))
	}
	if it.DetailURL != "" {
		b.WriteString(fmt.Sprintf("\n\n<a href=\"%s\">상세 보기</a>", telegramEscapeAttr(it.DetailURL)))
	}
	return TruncateHTML(b.String(), telegramTextLimit), 1
}

// telegramReservedRunes는 메시지 제목과 있을 수 있는 절단 안내를 위한 예약(문자 기준).
const telegramReservedRunes = 160

// telegramBatchLine은 요약의 항목 하나를 렌더한다(이스케이프하지 않음, 호출 측이 일괄 처리).
func telegramBatchLine(it Item, idx int) string {
	if a := assetLine(it.Assets, maxAssetsShown); a != "" {
		return fmt.Sprintf("%d. %s · %s — %s", idx, SeverityLabel(it.Severity), it.Title(), a)
	}
	return fmt.Sprintf("%d. %s · %s", idx, SeverityLabel(it.Severity), it.Title())
}

// telegramBatchTitle은 요약 메시지의 제목 줄을 렌더한다. 건수는 배치 전체가 아니라 **이 메시지에 실제
// 포함된** 수를 쓴다 — 아니면 읽는 사람은 머리의 숫자가 전부라고 생각한다.
func telegramBatchTitle(m Message, items []Item, total int) string {
	title := fmt.Sprintf("취약점 요약 · 총 %d건", total)
	if extra := total - len(items); extra > 0 {
		title += fmt.Sprintf("(앞 %d건 표시, 나머지 %d건은 다음에 이어짐)", len(items), extra)
	}
	if m.WindowMinutes > 0 {
		title = fmt.Sprintf("최근 %d분 · %s", m.WindowMinutes, title)
	}
	return title
}

// telegramEscape는 HTML 텍스트를 이스케이프한다.
// Telegram은 이 세 엔티티만 인정해, 이스케이프 후 &amp; 같은 기존 엔티티는 두 번 이스케이프된다 — 바로
// 원하는 동작이다: 사용자가 HTML을 주입하게 하지 않고 원래 문자를 표시해야 한다.
func telegramEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}

// telegramEscapeAttr는 HTML 속성 값을 이스케이프한다. 텍스트 이스케이프 외에 따옴표도 처리해야 한다 —
// URL의 따옴표는 href 속성을 일찍 닫아 뒤 내용을 주입 지점으로 만든다.
func telegramEscapeAttr(s string) string {
	s = telegramEscape(s)
	s = strings.ReplaceAll(s, "\"", "&quot;")
	return s
}
