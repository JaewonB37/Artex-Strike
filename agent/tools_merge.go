package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/chu0119/pojun/db"

	actool "github.com/Autumn-27/norma/tool"
)

// MergeFindingsFn is wired by the server to db.MergeFindings. Kept as a callback
// so the agent package never holds a *db.DB directly (same pattern as the
// capability ledger callbacks).
var MergeFindingsFn func(ctx context.Context, taskID, targetID int64, sourceIDs []int64, reason string) (*db.DBFinding, error)

// mergeFindings lets the planner consolidate duplicate findings after the
// workers finished (report_finding's merge_into_finding_id only applies to a
// NEW report; an already-recorded duplicate otherwise had no agent-side path to
// merge and stayed as a separate finding/report).
func (t *ToolSet) mergeFindings() actool.CoreTool {
	return t.writeExpTool("merge_findings",
		"같은 작업 내 중복 취약점 기록을 병합합니다: source_ids를 target_id로 합칩니다(target 유지, source는 duplicate/merged_into_id로 기록; 증거, 자산, 심각도는 합집합/상향, 트래픽 연결과 탐색 노드는 플랫폼 병합 로직에 따라 이전)."+
			"report_finding의 중복 의심 후보를 받았거나 report 집계 전에 중복을 점검할 때 호출하세요. 같은 작업의 활성 취약점만 병합할 수 있으며 작업 간/종료 상태는 거부됩니다. 대상과 출처가 같은 근본 원인임을 확인해야 합니다.",
		obj(map[string]any{
			"target_id":  idp("유지할 대상 취약점 기록 ID(report_finding이 반환한 finding_id)"),
			"source_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "target으로 합칠 중복 취약점 기록 ID 목록"},
			"reason":     str("병합 이유(예: 같은 Laravel APP_DEBUG/Ignition 근본 원인, 서로 다른 worker가 중복 보고)"),
		}, "target_id", "source_ids", "reason"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			if t.taskID <= 0 {
				return actool.Errorf("merge_findings에는 작업 컨텍스트가 필요합니다"), nil
			}
			if MergeFindingsFn == nil {
				return actool.Errorf("취약점 병합 비활성"), nil
			}
			var a struct {
				TargetID  json.RawMessage   `json:"target_id"`
				SourceIDs []json.RawMessage `json:"source_ids"`
				Reason    string            `json:"reason"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("merge_findings 입력을 파싱할 수 없습니다: " + err.Error()), nil
			}
			target := pid(a.TargetID)
			sources := pidList(a.SourceIDs)
			if target <= 0 {
				return actool.Errorf("target_id는 필수이며 양의 정수 취약점 기록 ID여야 합니다"), nil
			}
			if len(sources) == 0 {
				return actool.Errorf("source_ids는 필수이며 병합할 취약점 기록 ID를 최소 하나 포함해야 합니다"), nil
			}
			reason := strings.TrimSpace(a.Reason)
			if reason == "" {
				return actool.Errorf("reason은 필수입니다: 감사를 위해 병합 이유를 쓰세요"), nil
			}
			f, err := MergeFindingsFn(ctx, t.taskID, target, sources, "planner 병합: "+reason)
			if err != nil {
				return actool.Errorf("취약점 병합 실패: " + err.Error()), nil
			}
			out := map[string]any{
				"ok": true, "target_id": target, "source_ids": sources, "reason": reason,
			}
			if f != nil {
				out["finding_id"] = f.ID
				out["name"] = f.Name
				out["severity"] = f.Severity
					out["evidence_version"] = f.EvidenceVersion
			}
			return jsonResult(out)
		})
}

// formatMergeCandidateHint is shared by report_finding receipts/notifications.
func formatMergeCandidateHint(ids []int64) string {
	if len(ids) == 0 {
		return ""
	}
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, fmt.Sprintf("#%d", id))
	}
	return strings.Join(parts, ",")
}
