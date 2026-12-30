package notify

import (
	"context"
	"errors"
	"fmt"
)

// teamsChannel은 Microsoft Teams Workflows / Incoming Webhook 알림 채널을 구현한다.
//
// 플랫폼 특성:
//   - Webhook URL(서명 쿼리 포함) 자체가 자격 증명 전부다 -> SecretKeys/DestinationKeys 모두 webhook.
//   - Power Automate Workflows 및 Teams 커넥터와 호환되는 Adaptive Card 1.4 형식으로 전송한다.
//   - 성공 시 보통 HTTP 200 또는 202를 반환한다.
type teamsChannel struct{}

func (teamsChannel) Kind() string { return KindTeams }

func (teamsChannel) DefaultRatePerMin() int { return 30 }

func (teamsChannel) SecretKeys() []string { return []string{"webhook"} }

func (teamsChannel) DestinationKeys() []string { return []string{"webhook"} }

func (teamsChannel) Validate(cfg map[string]any) error {
	hook := cfgString(cfg, "webhook")
	if hook == "" {
		return errors.New("Webhook 주소가 없습니다")
	}
	if err := validateHTTPURL(hook); err != nil {
		return fmt.Errorf("Webhook 주소가 잘못됨: %w", err)
	}
	return nil
}

func (c teamsChannel) Send(ctx context.Context, cfg map[string]any, m Message) (int, error) {
	if err := c.Validate(cfg); err != nil {
		return 0, Permanent(err)
	}
	text, kept := markdownBody(m, 20000)
	cardContent := map[string]any{
		"$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
		"type":    "AdaptiveCard",
		"version": "1.4",
		"body": []map[string]any{
			{
				"type":   "TextBlock",
				"text":   markdownTitle(m),
				"weight": "Bolder",
				"size":   "Medium",
				"wrap":   true,
			},
			{
				"type": "TextBlock",
				"text": text,
				"wrap": true,
			},
		},
	}
	if !m.Batch && kept == 1 && m.Items[0].DetailURL != "" {
		cardContent["actions"] = []map[string]any{
			{
				"type":  "Action.OpenUrl",
				"title": "상세 보기",
				"url":   m.Items[0].DetailURL,
			},
		}
	}
	payload := map[string]any{
		"type": "message",
		"attachments": []map[string]any{
			{
				"contentType": "application/vnd.microsoft.card.adaptive",
				"content":     cardContent,
			},
		},
	}
	if _, err := doJSON(ctx, "POST", cfgString(cfg, "webhook"), nil, payload); err != nil {
		return 0, err
	}
	return kept, nil
}
