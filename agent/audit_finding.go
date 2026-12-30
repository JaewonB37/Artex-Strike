package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/chu0119/pojun/db"

	actool "github.com/Autumn-27/norma/tool"
)

// VerificationAudit is the deterministic, read-only auditor result (v0.4.102).
// It is deliberately not an LLM self-assessment: the same evidence a reviewer
// would see is checked against the declared verification strategy.
type VerificationAudit struct {
	FindingID int64              `json:"finding_id"`
	Strategy  string             `json:"strategy"`
	Status    string             `json:"status"` // pass|fail|needs_human
	Checks    []VerificationStep `json:"checks,omitempty"`
	Missing   []string           `json:"missing,omitempty"`
	Note      string             `json:"note,omitempty"`
}

type VerificationStep struct {
	Name   string `json:"name"`
	Status string `json:"status"` // pass|fail|skip
	Detail string `json:"detail,omitempty"`
}

var verificationStrategies = map[string]bool{
	"http_diff": true, "dual_identity": true, "effect_proof": true,
	"poc_replay": true, "oracle": true, "manual": true,
}

// deriveVerificationStrategy picks a strategy from the evidence when the model
// omitted it. It is conservative: unknown → manual (needs human).
func deriveVerificationStrategy(evidence string, trafficCount int) string {
	if trafficCount >= 2 {
		return "http_diff"
	}
	low := strings.ToLower(evidence)
	switch {
	case containsAny(low, "oracle", "validator", "阴性", "对照组", "control group", "음성", "대조군"):
		return "oracle"
	case containsAny(low, "账号a", "账号b", "用户a", "用户b", "双账号", "different user", "another account", "a/b", "계정a", "계정b", "사용자a", "사용자b", "이중 계정", "이중계정"):
		return "dual_identity"
	case containsAny(low, "curl ", "sqlmap", "nuclei", "python ", "http_request", "payload") &&
		containsAny(low, "200", "响应", "回显", "output", "response", "응답", "반향", "출력"):
		return "poc_replay"
	case containsAny(low, "读取", "数据", "订单", "余额", "文件", "命令", "权限", "影响", "읽기", "데이터", "주문", "잔액", "파일", "명령", "권한", "영향"):
		return "effect_proof"
	}
	return "manual"
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// auditFindingPayload is pure and unit-tested. trafficCount is the number of
// bound traffic records (baseline+proof etc.).
func auditFindingPayload(f *db.DBFinding, payload map[string]any, trafficCount int) VerificationAudit {
	strategy := strings.ToLower(strings.TrimSpace(fmt.Sprint(payload["verification_strategy"])))
	if strategy == "<nil>" {
		strategy = ""
	}
	if strategy == "" {
		strategy = deriveVerificationStrategy(f.Evidence, trafficCount)
	}
	out := VerificationAudit{FindingID: f.ID, Strategy: strategy}
	add := func(name string, ok bool, detail string) {
		st := "pass"
		if !ok {
			st = "fail"
			out.Missing = append(out.Missing, name)
		}
		out.Checks = append(out.Checks, VerificationStep{Name: name, Status: st, Detail: detail})
	}
	add("evidence_present", strings.TrimSpace(f.Evidence) != "", "검증 가능한 요청/응답 또는 명령 출력을 반드시 포함해야 합니다")
	switch strategy {
	case "http_diff":
		add("traffic_pair", trafficCount >= 2, fmt.Sprintf("트래픽이 최소 2건(baseline+proof) 필요합니다. 현재 %d건", trafficCount))
	case "dual_identity":
		add("dual_identity", containsAny(strings.ToLower(f.Evidence), "账号a", "账号b", "用户a", "用户b", "双账号", "different user", "another account", "a/b", "계정a", "계정b", "사용자a", "사용자b", "이중 계정", "이중계정"),
			"A/B 이중 신원 대조(두 계정의 요청/응답)가 필요합니다")
	case "effect_proof":
		runes := len([]rune(strings.TrimSpace(f.Evidence)))
		add("impact_evidence", runes >= 120 && containsAny(strings.ToLower(f.Evidence), "读取", "数据", "订单", "余额", "文件", "命令", "权限", "影响", "읽기", "데이터", "주문", "잔액", "파일", "명령", "권한", "영향"),
			fmt.Sprintf("피해를 증명할 수 있는 영향 증거가 필요합니다(120자 이상이며 영향 필드 포함). 현재 %d자", runes))
	case "poc_replay":
		low := strings.ToLower(f.Evidence)
		add("replayable_command", containsAny(low, "curl ", "sqlmap", "nuclei", "python ", "http_request", "payload") &&
			containsAny(low, "200", "响应", "回显", "output", "response", "응답", "반향", "출력"),
			"재실행 가능한 명령/요청과 그에 대응하는 출력이 필요합니다")
	case "oracle":
		add("oracle_evidence", containsAny(strings.ToLower(f.Evidence), "oracle", "validator", "阴性", "对照组", "control", "음성", "대조군"),
			"oracle/음성 대조 결과가 필요합니다")
	case "manual":
		out.Status = "needs_human"
		out.Note = "검증 전략이 manual입니다: 증거를 수동으로 재검토해야 합니다"
		return out
	default:
		add("known_strategy", false, "알 수 없는 전략입니다. 선택 가능: "+strings.Join([]string{"http_diff", "dual_identity", "effect_proof", "poc_replay", "oracle", "manual"}, "/"))
	}
	for _, c := range out.Checks {
		if c.Status == "fail" {
			out.Status = "fail"
			out.Note = "독립 재검토 실패: missing에 따라 증거를 보완한 뒤 보고/보고서를 작성하세요"
			return out
		}
	}
	out.Status = "pass"
	out.Note = "독립 재검토 통과(결정적 검사이며 최종 수동 심사를 뜻하지 않음)"
	return out
}

// auditFindingTool is a read-only auditor available to planner/main agent (not
// worker): the worker that produced the finding should not be the only reviewer.
func (t *ToolSet) auditFindingTool() actool.CoreTool {
	return readTool(
		"audit_finding",
		"등록된 취약점 하나를 독립적으로 읽기 전용 재검토합니다(결정적, 모델 호출 없음, DB 변경 없음): finding 증거와 verification_strategy를 읽고,"+
			"해당 전략을 충족하는지 검사합니다(http_diff는 baseline+proof 두 트래픽, dual_identity는 A/B 이중 신원,"+
			"effect_proof는 영향 증거, poc_replay는 재실행 가능한 명령, oracle은 대조 결과가 필요)."+
			"pass/fail/needs_human + missing을 반환합니다. critical/high 보고 후, prove_goal/보고서 작성 전에 호출하세요.",
		obj(map[string]any{"finding_id": idp("취약점 레코드 ID(report_finding이 반환한 finding_id)")}, "finding_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.ts == nil {
				return actool.Errorf("audit_finding에는 작업 컨텍스트가 필요합니다"), nil
			}
			var a struct {
				FindingID int64 `json:"finding_id"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if a.FindingID <= 0 {
				return actool.Errorf("finding_id는 양의 정수여야 합니다"), nil
			}
			f, err := t.ts.Finding(a.FindingID)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if f == nil {
				return actool.Errorf(fmt.Sprintf("finding %d이(가) 존재하지 않거나 이 작업에 속하지 않습니다", a.FindingID)), nil
			}
			if f.TaskID == nil || *f.TaskID != t.taskID {
				return actool.Errorf(fmt.Sprintf("finding %d은(는) 현재 작업에 속하지 않습니다. 작업 간 재검토는 금지됩니다", a.FindingID)), nil
			}
			var payload map[string]any
			if f.NodeID != nil {
				if n, err := t.ts.GetNode(*f.NodeID); err == nil && n != nil {
					_ = json.Unmarshal(n.Payload, &payload)
				}
			}
			audit := auditFindingPayload(f, payload, f.TrafficCount)
			return jsonResult(audit)
		})
}
