package port_oast

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/db"
)

// maxToolBody는 oast_poll 결과에서 콜백 본문 하나의 미리보기 상한(8KiB).
const maxToolBody = 8 << 10

// TaskIDResolver는 도구 호출의 ctx에서 현재 작업 id를 해석한다(agent가 RunInfo 읽기를 주입.
// port_oast가 agent 패키지에 역으로 의존하지 않도록 분리).
type TaskIDResolver func(ctx context.Context) int64

// TokenTool builds oast_token: 현재 작업에 묶인 대역 외 콜백 token을 발급. 생성 시점에는 o를
// 역참조하지 않고(seed 껍데기 안전), 호출 시 o가 영값(미초기화)이면 조치 가능한 미활성 오류를 반환.
func (o *OAST) TokenTool(taskIDOf TaskIDResolver) actool.CoreTool {
	allow := func(context.Context, json.RawMessage, acperm.Context) acperm.Decision {
		return acperm.Allowed()
	}
	return actool.Build(actool.Spec{
		Name: "oast_token",
		Description: "【대역 외 콜백 token】을 발급하고 주입 가능한 콜백 주소를 반환: callback_url을(" +
			"callback_host가 있으면 호스트명 형태도 가능, hostname만 필요한 payload에 적합) 대상이 보낼 " +
			"HTTP 요청의 파라미터/위치에 넣음 — 블라인드 SSRF, XXE, 에코 없는 SQLi/RCE의 HTTP 외부 전송 등. 대상 또는 그 " +
			"서버 구성 요소가 리스너로 역연결하면 요청 성립을 증명(에코가 WAF에 삼켜져도), 「에코가 보이지 않는」 " +
			"에코 없는 시나리오도 결정적으로 적중하게 함. token은 현재 작업에 바인딩, 기본 60분 만료(최대 1440분);" +
			"알 수 없는/만료된/과속 콜백은 기록되지 않음. 발급 후 oast_poll로 콜백을 폴링하세요.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"label": map[string]any{"type": "string", "description": "선택 비고: token을 주입한 위치/용도, 나중에 돌아보기 편하게"},
				"ttl_minutes": map[string]any{
					"type":        "integer",
					"description": "token 유효기간(분), 기본 60, 최대 1440",
				},
			},
		},
		ReadOnly:    func(json.RawMessage) bool { return false },
		Concurrent:  func(json.RawMessage) bool { return true },
		Permissions: allow,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if o == nil || o.store == nil {
				return actool.Errorf("대역 외 콜백 탐지가 활성화되지 않음(서버가 oast 리스너를 초기화하지 않음); config.json의 oast 섹션에서 먼저 켜고 재시작하세요"), nil
			}
			var a struct {
				Label      string `json:"label"`
				TTLMinutes int    `json:"ttl_minutes"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(fmt.Sprintf("decode arguments: %v", err)), nil
			}
			ttl := time.Duration(a.TTLMinutes) * time.Minute
			if a.TTLMinutes <= 0 {
				ttl = DefaultTTL
			}
			taskID := int64(0)
			if taskIDOf != nil {
				taskID = taskIDOf(ctx)
			}
			tok, err := o.Mint(taskID, a.Label, ttl)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text(marshal(tok)), nil
		},
	})
}

// PollTool builds oast_poll: token이 받은 콜백을 읽기 전용으로 나열.
func (o *OAST) PollTool(taskIDOf TaskIDResolver) actool.CoreTool {
	allow := func(context.Context, json.RawMessage, acperm.Context) acperm.Decision {
		return acperm.Allowed()
	}
	return actool.Build(actool.Spec{
		Name: "oast_poll",
		Description: "어떤 token이 이미 받은 【대역 외 콜백】을 나열(읽기 전용, 안전하게 반복 호출 가능: after_id에 지난번 " +
			"반환된 next_after_id를 넣으면 신규만 가져옴). 콜백 수신 = 대상이 실제로 token이 포함된 요청을 보냄, 블라인드 공격 " +
			"시나리오(에코 없는 주입/SSRF/XXE)의 핵심 증거 — 먼저 주입 지점과 연관시켜 영향을 평가한 뒤 record_fact " +
			"또는 report_finding. 콜백 본문은 미리보기(상한 8KiB).",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"token":    map[string]any{"type": "string", "description": "oast_token이 반환한 token"},
				"after_id": map[string]any{"type": "integer", "description": "id가 이 값보다 큰 콜백만 반환; 지난번 반환된 next_after_id를 넣으세요"},
				"limit":    map[string]any{"type": "integer", "description": "최대 반환 건수, 기본 20, 최대 100"},
			},
			"required": []any{"token"},
		},
		ReadOnly:    func(json.RawMessage) bool { return true },
		Concurrent:  func(json.RawMessage) bool { return true },
		Permissions: allow,
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			if o == nil || o.store == nil {
				return actool.Errorf("대역 외 콜백 탐지가 활성화되지 않음(서버가 oast 리스너를 초기화하지 않음)"), nil
			}
			var a struct {
				Token   string `json:"token"`
				AfterID int64  `json:"after_id"`
				Limit   int    `json:"limit"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(fmt.Sprintf("decode arguments: %v", err)), nil
			}
			if a.Limit <= 0 {
				a.Limit = 20
			}
			taskID := int64(0)
			if taskIDOf != nil {
				taskID = taskIDOf(ctx)
			}
			items, err := o.Poll(taskID, strings.TrimSpace(a.Token), a.AfterID, a.Limit)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			type view struct {
				db.OASTInteraction
				BodyTruncated bool `json:"body_truncated,omitempty"`
			}
			out := make([]view, 0, len(items))
			next := a.AfterID
			for _, item := range items {
				v := view{OASTInteraction: item}
				if len(v.Body) > maxToolBody {
					v.Body = v.Body[:maxToolBody]
					v.BodyTruncated = true
				}
				out = append(out, v)
				if item.ID > next {
					next = item.ID
				}
			}
			return actool.Text(marshal(map[string]any{
				"token":         a.Token,
				"interactions":  out,
				"count":         len(out),
				"next_after_id": next,
			})), nil
		},
	})
}

// Tools는 oast_token / oast_poll 두 도구를 반환(순서 고정). taskIDOf가 nil이면 발급 token이
// 작업에 묶이지 않는다(테스트/seed 용도만).
func (o *OAST) Tools(taskIDOf TaskIDResolver) []actool.CoreTool {
	return []actool.CoreTool{o.TokenTool(taskIDOf), o.PollTool(taskIDOf)}
}

// SeedToolMetas는 영값 수신자에 OAST 도구를 만들어 도구 카탈로그 시드에 쓴다. 호출 측은
// 반환된 메타데이터(Name/Description/InputSchema)만 쓸 수 있고 절대 Call해서는 안 된다.
func SeedToolMetas() []actool.CoreTool { return (&OAST{}).Tools(nil) }

func marshal(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return `{"error":"encode result"}`
	}
	return string(b)
}
