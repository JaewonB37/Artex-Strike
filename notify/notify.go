// Package notify는 취약점 발견의 IM / 메일 알림 채널 어댑터 계층을 구현한다.
//
// 계층: 이 패키지는 **리프 패키지**이며 표준 라이브러리에만 의존한다. DB도 server도 모른다. 채널
// 설정은 map[string]any(notification_channels.config JSONB 열)로, 알릴 내용은 Message로 받는다.
// 이렇게 분리하면 서명 계산, UTF-8 절단, 필터 매칭처럼 정말 틀리기 쉬운 부분을 PostgreSQL 없이
// 단위 테스트할 수 있고 호스트는 server 쪽에서 조율만 하면 된다.
//
// 동시성 규약: Channel 구현은 **상태가 없어야** 한다. 같은 Channel 인스턴스를 여러 채널 설정
// (같은 채널의 봇 인스턴스 여럿 포함)이 동시에 재사용하며, 모든 자격 증명은 cfg 인자로 넘어오고
// webhook URL 같은 것을 구현 자체의 필드에 캐시해서는 안 된다.
package notify

// 채널 유형 식별자. notification_channels.kind의 유효 값 집합이며 server 쪽 화이트리스트가 검사한다
// (findings.status처럼 채널 추가를 쉽게 하려고 DB CHECK를 쓰지 않는다).
const (
	KindSlack    = "slack"    // Slack Incoming Webhook
	KindDiscord  = "discord"  // Discord Incoming Webhook
	KindTeams    = "teams"    // Microsoft Teams Workflows / Webhook
	KindWebhook  = "webhook"  // 일반 Webhook: 사용자 정의 메서드/헤더/JSON 템플릿
	KindTelegram = "telegram" // Telegram Bot API
	KindEmail    = "email"    // SMTP 메일
)

// 이벤트 유형이며 notification_events.kind에 대응.
const (
	EventFindingCreated       = "finding_created"
	EventFindingStatusChanged = "finding_status_changed"
)

// InitKind는 config의 kind가 빈 경우의 대비값.
const InitKind = KindSlack

// severityRank는 취약점 등급을 비교 가능한 순서값으로 매핑한다. 모르는 등급은 0이라 어떤
// min_severity 설정이든 모르는 등급은 막힌다 — 의심스러우면 보내지 않아 오탐 도배를 피한다.
var severityRank = map[string]int{
	"low":      1,
	"medium":   2,
	"high":     3,
	"critical": 4,
}

// SeverityRank는 등급의 순서값을 반환한다. 모르는 등급은 0.
func SeverityRank(severity string) int { return severityRank[severity] }

// SeverityLabel은 emoji가 붙은 중국어 등급 이름을 반환하며 메시지 제목과 카드 색상에 쓴다.
// 모르는 등급은 그대로 표시하고 지어내지 않는다.
func SeverityLabel(severity string) string {
	switch severity {
	case "critical":
		return "🔴 치명"
	case "high":
		return "🟠 높음"
	case "medium":
		return "🟡 중간"
	case "low":
		return "🔵 낮음"
	default:
		return severity
	}
}

// StatusLabel은 처리 상태를 한국어로 바꾸며 상태 변경 메시지에 쓴다.
func StatusLabel(status string) string {
	switch status {
	case "pending":
		return "처리 대기"
	case "in_progress":
		return "처리 중"
	case "confirmed":
		return "확인됨"
	case "resolved":
		return "처리됨"
	case "fixed":
		return "수정됨"
	case "false_positive":
		return "오탐"
	case "ignored":
		return "무시"
	case "duplicate":
		return "중복"
	case "risk_accepted":
		return "위험 수용"
	default:
		return status
	}
}

// AtLeast는 severity가 min 문턱에 도달했는지 판단한다. min이 비면 문턱 없음, 모두 통과.
// 모르는 severity의 순서값은 0이라 비어 있지 않은 min에 모두 거부된다(severityRank 주석 참조).
func AtLeast(severity, min string) bool {
	if min == "" {
		return true
	}
	return SeverityRank(severity) >= SeverityRank(min)
}
