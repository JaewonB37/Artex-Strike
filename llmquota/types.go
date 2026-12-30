// Package llmquota는 각 LLM 공급자의 할당량/잔액을 조회해 설정 카드에 보여준다.
//
// 설계 경계:
//   - 읽기 전용 표시: 라우팅에 관여하지 않고 요청을 바꾸지 않으며, 조회 실패는 카드 문구에만 영향;
//   - 엔드포인트/응답 형태는 CC Switch의 실측 구현(v4.x)에서 왔고 대부분 문서화되지 않은 경로라
//     창마다 방어적으로 해석하며, 모르는 형태면 명확히 오류를 내고 빈 카드를 절대 렌더하지 않는다;
//   - 오류 메시지는 상태 코드/분류만 남기고 상위 body를 돌려주지 않는다(계정 정보가 있을 수 있음);
//   - 토큰은 스냅샷에 남기지 않고 로그에 넣지 않으며, 호출 측이 vault에서 꺼내 메모리에서만 쓴다.
package llmquota

import (
	"context"
	"time"
)

// Window는 할당량 창 하나(5시간 / 주 / 월 …). Utilization은 사용한 비율(0–100)이며
// 카드는 CC Switch 기준으로 「남음 = 100 - utilization」을 보여준다.
type Window struct {
	Key           string     `json:"key"`
	Label         string     `json:"label"`
	Utilization   float64    `json:"utilization"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
	UsedValueUSD  *float64   `json:"used_value_usd,omitempty"`
	LimitValueUSD *float64   `json:"limit_value_usd,omitempty"`
}

// Balance는 계정 잔액이다(DeepSeek/OpenRouter/NewAPI 등 종량 과금 공급자).
type Balance struct {
	Remaining *float64 `json:"remaining,omitempty"`
	Used      *float64 `json:"used,omitempty"`
	Total     *float64 `json:"total,omitempty"`
	Unit      string   `json:"unit,omitempty"`
}

// Snapshot은 성공한 조회의 민감정보 제거 결과이며 그대로 JSONB로 저장하고 프런트엔드에 내려보낸다.
type Snapshot struct {
	Plan    string   `json:"plan,omitempty"`
	Windows []Window `json:"windows,omitempty"`
	Balance *Balance `json:"balance,omitempty"`
}

// Profile은 식별과 조회에 필요한 설정 뷰다(실제 Key 외의 개인정보 필드 없음).
type Profile struct {
	ID       int64
	Name     string
	PresetID string
	BaseURL  string
	Model    string
	Proxy    string
}

// Credentials는 실행 시점 자격 증명: APIKey는 profile 자체, Token/AccountID는 할당량 설정의
// 선택 덮어쓰기(OAuth / NewAPI)에서 온다.
type Credentials struct {
	APIKey    string
	Token     string
	AccountID string
	Proxy     string
}

// Meta는 템플릿 하나를 기술하며 프런트엔드 드롭다운과 관리 API가 쓴다.
type Meta struct {
	ID                 string `json:"id"`
	Label              string `json:"label"`
	NeedsCredential    bool   `json:"needs_credential"`
	CredentialLabel    string `json:"credential_label,omitempty"`
	NeedsAccountID     bool   `json:"needs_account_id"`
	AccountIDLabel     string `json:"account_id_label,omitempty"`
	AutoDetect         bool   `json:"auto_detect"`
	ShowBalance        bool   `json:"show_balance"`
	UsesProfileAPIKey  bool   `json:"uses_profile_api_key"`
	CredentialRequired bool   `json:"credential_required"`
}

// Template은 할당량 조회 구현 하나.
type Template struct {
	Meta
	Detect func(Profile) bool
	Query  func(ctx context.Context, p Profile, c Credentials) (Snapshot, error)
}

var registry []*Template

func register(t *Template) { registry = append(registry, t) }

// List는 모든 템플릿 메타데이터를 반환한다(고정 순서라 드롭다운이 안정적).
func List() []Meta {
	out := make([]Meta, 0, len(registry))
	for _, t := range registry {
		out = append(out, t.Meta)
	}
	return out
}

// Find는 템플릿 ID로 찾는다. 비었거나 모르면 nil.
func Find(id string) *Template {
	for _, t := range registry {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// Detect는 preset/base_url로 템플릿을 자동 식별한다. 못 하면 빈 문자열.
func Detect(p Profile) string {
	if id := presetTemplate(p.PresetID); id != "" && Find(id) != nil {
		return id
	}
	for _, t := range registry {
		if t.AutoDetect && t.Detect != nil && t.Detect(p) {
			return t.ID
		}
	}
	return ""
}

// WindowLabel은 범용 창 키에 표시 이름을 준다(프런트엔드도 덮어쓸 수 있음).
func WindowLabel(key string) string {
	switch key {
	case "five_hour", "rolling", "session":
		return "5시간"
	case "weekly", "weekly_limit", "seven_day":
		return "매주"
	case "monthly", "30_day":
		return "매월"
	case "seven_day_opus":
		return "매주 Opus"
	case "seven_day_sonnet":
		return "매주 Sonnet"
	case "seven_day_fable":
		return "매주 Fable"
	default:
		return key
	}
}
