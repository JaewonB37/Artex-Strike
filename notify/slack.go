package notify

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// slackChannel은 Slack Incoming Webhook 알림 채널을 구현한다.
//
// 플랫폼 특성:
//   - Webhook URL 자체가 자격 증명 전부다(비밀 경로 포함) -> SecretKeys/DestinationKeys 모두 webhook.
//   - 성공 시 HTTP 200과 평문 "ok"를 반환한다(JSON이 아님). HTTP 2xx 여부로 성공을 판정한다.
type slackChannel struct{}

func (slackChannel) Kind() string { return KindSlack }

func (slackChannel) DefaultRatePerMin() int { return 60 }

func (slackChannel) SecretKeys() []string { return []string{"webhook"} }

func (slackChannel) DestinationKeys() []string { return []string{"webhook"} }

func (slackChannel) Validate(cfg map[string]any) error {
	hook := cfgString(cfg, "webhook")
	if hook == "" {
		return errors.New("Webhook 주소가 없습니다")
	}
	if err := validateHTTPURL(hook); err != nil {
		return fmt.Errorf("Webhook 주소가 잘못됨: %w", err)
	}
	return nil
}

// slackMrkdwn은 markdownBody의 출력을 Slack 고유 문법(mrkdwn)으로 바꾼다.
//
// Slack은 표준 Markdown을 해석하지 않는다. 그대로 보내면 `**굵게**`, `[상세 보기](URL)`,
// 이스케이프용 백슬래시가 글자 그대로 보인다. 반대로 `<URL|글자>`와 `<!channel>`은 Slack에서만
// 살아 있는 문법이라 markdownEscape가 막지 못한다. 취약점 제목은 신뢰할 수 없는 입력이므로
// & < >를 엔티티로 바꿔 링크 위조와 전체 호출을 막는다.
//
// markdownBody가 외부 내용의 메타 문자를 모두 이스케이프하므로, 이스케이프되지 않은 `**`와 `[`는
// 이 패키지가 직접 만든 강조와 링크뿐이다.
func slackMrkdwn(md string) string {
	var b strings.Builder
	for i := 0; i < len(md); {
		rest := md[i:]
		switch {
		case rest[0] == '\\' && len(rest) > 1:
			writeSlackByte(&b, rest[1])
			i += 2
			continue
		case strings.HasPrefix(rest, "**"):
			b.WriteByte('*')
			i += 2
			continue
		case rest[0] == '[':
			if mid := strings.Index(rest, "]("); mid > 0 {
				if end := strings.IndexByte(rest[mid:], ')'); end > 0 {
					fmt.Fprintf(&b, "<%s|%s>", slackEscape(rest[mid+2:mid+end]), slackEscape(rest[1:mid]))
					i += mid + end + 1
					continue
				}
			}
		}
		writeSlackByte(&b, rest[0])
		i++
	}
	return b.String()
}

func writeSlackByte(b *strings.Builder, c byte) {
	switch c {
	case '&':
		b.WriteString("&amp;")
	case '<':
		b.WriteString("&lt;")
	case '>':
		b.WriteString("&gt;")
	default:
		b.WriteByte(c)
	}
}

func slackEscape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		writeSlackByte(&b, s[i])
	}
	return b.String()
}

func (c slackChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	text, kept := markdownBody(m, 30000)
	payload := map[string]any{
		"text": slackMrkdwn(text),
	}
	if u := cfgString(cfg, "username"); u != "" {
		payload["username"] = u
	}
	if ch := cfgString(cfg, "channel"); ch != "" {
		payload["channel"] = ch
	}
	if _, err := doJSON(ctx, "POST", cfgString(cfg, "webhook"), nil, payload); err != nil {
		return 0, err
	}
	return kept, nil
}
