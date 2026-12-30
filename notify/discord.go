package notify

import (
	"context"
	"errors"
	"fmt"
)

// discordEmbedLimit는 Discord Embed description 상한(4096자)에 맞춘 보수적 안전 상한.
// 요약 배치 분할 시 이 값 기준으로 항목 단위 분할이 유지된다.
const discordEmbedLimit = 4000

// discordChannel은 Discord Incoming Webhook 알림 채널을 구현한다.
//
// 플랫폼 특성:
//   - Webhook URL(id + token) 자체가 자격 증명 전부다 -> SecretKeys/DestinationKeys 모두 webhook.
//   - 성공 시 보통 HTTP 204(본문 없음) 또는 200을 반환한다.
//   - Embed 색상은 심각도별로 매핑한다.
type discordChannel struct{}

func (discordChannel) Kind() string { return KindDiscord }

func (discordChannel) DefaultRatePerMin() int { return 30 }

func (discordChannel) SecretKeys() []string { return []string{"webhook"} }

func (discordChannel) DestinationKeys() []string { return []string{"webhook"} }

func (discordChannel) Validate(cfg map[string]any) error {
	hook := cfgString(cfg, "webhook")
	if hook == "" {
		return errors.New("Webhook 주소가 없습니다")
	}
	if err := validateHTTPURL(hook); err != nil {
		return fmt.Errorf("Webhook 주소가 잘못됨: %w", err)
	}
	return nil
}

func discordSeverityColor(severity string) int {
	switch severity {
	case "critical":
		return 0xDC2626
	case "high":
		return 0xEA580C
	case "medium":
		return 0xCA8A04
	case "low":
		return 0x2563EB
	default:
		return 0x6B7280
	}
}

func (c discordChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	description, kept := markdownBody(m, discordEmbedLimit)
	sev := ""
	detailURL := ""
	for _, it := range m.Items[:kept] {
		if SeverityRank(it.Severity) > SeverityRank(sev) {
			sev = it.Severity
		}
	}
	if !m.Batch && kept == 1 && m.Items[0].DetailURL != "" {
		detailURL = m.Items[0].DetailURL
	}
	embed := map[string]any{
		"title":       markdownTitle(m),
		"description": description,
		"color":       discordSeverityColor(sev),
	}
	if detailURL != "" {
		embed["url"] = detailURL
	}
	payload := map[string]any{
		"embeds": []map[string]any{embed},
	}
	if u := cfgString(cfg, "username"); u != "" {
		payload["username"] = u
	}
	if _, err := doJSON(ctx, "POST", cfgString(cfg, "webhook"), nil, payload); err != nil {
		return 0, err
	}
	return kept, nil
}
