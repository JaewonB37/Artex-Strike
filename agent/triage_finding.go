package agent

// 출하 전 Triage 게이트(v0.9.86, A1-2).
//
// ## 이유
//
// ARTEMIS의 방식은 보고 전에 독립된 triager를 먼저 거치는 것이며(관련성/범위/중복/재현 가능성),
// 그래서 보고서의 82%가 유효한 취약점이다. 우리의 현재 상태는 report_finding이 "써 넣는 것"만 맡아
// 증거 부족, 범위 이탈, 같은 근본 원인의 중복 기록이 그대로 목록과 보고서에 들어가고 사람이 검토할 때에야 발견된다.
//
// ## 결정적인 이유
//
// audit_finding과 같은 기준이다: **모델을 호출하지 않는다**. LLM 판정자는 "전문적으로 보이는" 텍스트를
// 진짜 취약점으로 판정하고 재현도 되지 않는다. 여기서는 열거 가능한 사실(증거, 트래픽, 검토, 중복 후보,
// 자산 귀속)만 검사하므로 결론을 설명할 수 있고 회귀 테스트할 수 있다.
//
// ## 알리기만 하고 막지 않는 이유
//
// v0.9.85의 'evidence_warnings는 경고만 하고 거부하지 않음'과 일치시킨다: 진짜 취약점도 대상 환경 때문에
// 완전한 증거를 얻지 못하는 일이 많다(반향 없는 RCE, TCP 서비스, 인가가 필요한 쓰기 작업). 막으면 취약점을 잃으므로
// 알림 + 보고서에 "검증 대기" 표시가 올바른 절충이다. verdict는 report_finding 회신과
// triage_finding 결과에 들어가고, reporter는 보고서를 쓸 때 verdict에 따라 표시 여부를 정한다.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/chu0119/pojun/db"

	actool "github.com/Autumn-27/norma/tool"
)

// TriageCheck는 점검 항목 하나의 결론이다: pass / warn / fail.
type TriageCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// TriageResult는 finding 하나의 출하 전 점검 결론이다.
type TriageResult struct {
	FindingID  int64         `json:"finding_id"`
	Verdict    string        `json:"verdict"` // pass|review|needs_evidence|duplicate
	Checks     []TriageCheck `json:"checks"`
	Missing    []string      `json:"missing,omitempty"`
	Duplicates []int64       `json:"duplicate_candidates,omitempty"`
	Note       string        `json:"note,omitempty"`
}

const (
	TriagePass          = "pass"
	TriageReview        = "review"
	TriageNeedsEvidence = "needs_evidence"
	TriageDuplicate     = "duplicate"
)

// triageCore는 호출자가 이미 가져온 데이터에만 의존한다(finding 행, verification_strategy,
// 트래픽 수, 같은 작업의 병합 후보). 보고 회신과 triage_finding 도구가 이 로직을 공유하여
// 두 곳의 기준이 어긋나지 않게 한다. 순수 함수이며 단위 테스트가 가능하다.
func triageCore(f *db.DBFinding, payload map[string]any, trafficCount int, mergeCandidates []int64) TriageResult {
	out := TriageResult{FindingID: f.ID, Duplicates: mergeCandidates}
	add := func(name, status, detail string) {
		out.Checks = append(out.Checks, TriageCheck{Name: name, Status: status, Detail: detail})
		if status == "fail" {
			out.Missing = append(out.Missing, name)
		}
	}
	ev := strings.TrimSpace(f.Evidence)
	switch {
	case ev == "":
		add("evidence_present", "fail", "증거가 비어 있습니다: 요청/응답이나 명령 출력이 전혀 없어 납품할 수 없습니다")
	default:
		runes := len([]rune(ev))
		if runes < 120 {
			add("evidence_depth", "warn", fmt.Sprintf("증거가 %d자뿐이라 검토자가 독립적으로 재생할 수 없습니다. 원본 요청/응답을 보충하는 것을 권장합니다(≥120자)", runes))
		} else {
			add("evidence_depth", "pass", fmt.Sprintf("%d자", runes))
		}
	}
	audit := auditFindingPayload(f, payload, trafficCount)
	switch audit.Status {
	case "pass":
		add("verification", "pass", "정책="+audit.Strategy)
	case "needs_human":
		add("verification", "warn", "정책=manual: "+audit.Note)
	default:
		add("verification", "fail", "정책="+audit.Strategy+" 미통과: "+strings.Join(audit.Missing, "、"))
	}
	if trafficCount > 0 {
		add("traffic_bound", "pass", fmt.Sprintf("%d건", trafficCount))
	} else {
		add("traffic_bound", "warn", "트래픽이 연결되지 않았습니다. HTTP 취약점은 취약점 페이지에서 원본 교환을 연결하세요. TCP/패킷 없음은 무시해도 됩니다")
	}
	if len(mergeCandidates) > 0 {
		ids := make([]string, 0, len(mergeCandidates))
		for _, id := range mergeCandidates {
			ids = append(ids, fmt.Sprintf("#%d", id))
		}
		add("duplicate", "warn", "같은 작업에 근본 원인이 같다고 의심되는 기록이 있습니다: "+strings.Join(ids, "、")+"; 납품 전에 확인하고, 같은 출처면 병합하세요")
	} else {
		add("duplicate", "pass", "같은 근본 원인 후보 없음")
	}
	// 판정 순서: 이미 병합됨/중복 상태 → 증거의 치명적 공백 → 나머지 안내.
	switch {
	case f.Status == db.FindingDuplicate:
		out.Verdict = TriageDuplicate
		out.Note = "이 기록은 이미 중복/병합 상태입니다: 다시 보고하지 말고, 납품 시 대상 기록을 기준으로 하세요."
	case len(out.Missing) > 0:
		out.Verdict = TriageNeedsEvidence
		out.Note = "증거 필수 결함: " + strings.Join(out.Missing, "、") + ". 보충한 뒤 납품하세요. 보고서에 확인됨으로 쓰지 마세요."
	default:
		out.Verdict = TriagePass
		for _, c := range out.Checks {
			if c.Status == "warn" {
				out.Verdict = TriageReview
				break
			}
		}
		if out.Verdict == TriageReview {
			out.Note = "기록할 수는 있지만, 납품 전에 warn 항목을 보충하는 것을 권장합니다. 보고서에서 「확인됨」과 「증거 보충 대기」를 구분하세요."
		} else {
			out.Note = "결정적 검사 통과(인간 최종 심사를 뜻하지는 않음)."
		}
	}
	return out
}

// triageFindingTool: planner/main이 사용할 수 있다(audit_finding과 같은 기준, worker에는 주지 않음).
func (t *ToolSet) triageFindingTool() actool.CoreTool {
	return t.readExpTool(
		"triage_finding",
		"독립 읽기 전용 출고 전 점검(결정적, 모델 호출 없음, DB 변경 없음): 증거 재생 가능 여부, verification 정책 통과 여부,"+
			"트래픽 연결 여부, 같은 근본 원인 중복 존재 여부, 자산이 이 작업에 속하는지. verdict=pass/review/needs_evidence/duplicate를 반환하며,"+
			"missing 목록과 중복 후보도 함께 반환합니다.\n"+
			"용도: 납품/보고서 작성 전에 critical/high를 하나씩 실행하세요. verdict는 거부가 아니며, 보고서에 「확인됨」인지 「증거 보충 대기」인지 사실대로 표시해야 합니다.",
		obj(map[string]any{
			"finding_id": idp("취약점 기록의 독립 ID(findings.id, 그래프 노드 ID가 아님)"),
		}, "finding_id"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				FindingID int64 `json:"finding_id"`
			}
			if uErr := json.Unmarshal(in, &a); uErr != nil {
				return actool.Errorf(fmt.Sprintf("파라미터가 올바른 JSON이 아닙니다: %v", uErr)), nil
			}
			if a.FindingID <= 0 {
				return actool.Errorf("finding_id는 필수입니다(findings.id)"), nil
			}
			pg := t.pg()
			if pg == nil {
				return actool.Errorf("triage_finding에는 데이터베이스 컨텍스트가 필요합니다"), nil
			}
			f, err := pg.GetFinding(a.FindingID)
			if err != nil {
				return actool.Errorf(fmt.Sprintf("finding 읽기 실패: %v", err)), nil
			}
			if f == nil {
				return actool.Errorf("finding이 없습니다"), nil
			}
			if f.TaskID == nil || (t.taskID > 0 && *f.TaskID != t.taskID) {
				return actool.Errorf("이 취약점은 이 작업에 속하지 않습니다(작업 간 triage는 의미 없음)"), nil
			}
			payload := map[string]any{}
			if f.NodeID != nil && t.ts != nil {
				if n, nErr := t.ts.GetNode(*f.NodeID); nErr == nil && n != nil {
					_ = json.Unmarshal(n.Payload, &payload)
				}
			}
			trafficCount := 0
			if ft, tErr := pg.GetFindingTraffic(ctx, f.ID); tErr == nil && ft != nil {
				trafficCount = len(ft.Bindings)
			}
			cands, _ := pg.FindingMergeCandidates(ctx, f.ID)
			ids := make([]int64, 0, len(cands))
			for _, c := range cands {
				ids = append(ids, c.ID)
			}
			out := triageCore(f, payload, trafficCount, ids)
			// 자산 귀속: triage 도구에만 있는 점검이다(보고 회신에는 asset store 컨텍스트가 없다).
			if len(f.AssetIDs) == 0 {
				out.Checks = append(out.Checks, TriageCheck{Name: "scope_asset", Status: "warn", Detail: "finding이 어떤 자산에도 고정되지 않았습니다"})
				if out.Verdict == TriagePass {
					out.Verdict = TriageReview
				}
			} else if t.as != nil {
				assets, aErr := t.as.GetByIDs(f.AssetIDs)
				if aErr == nil {
					inScope := 0
					for _, asset := range assets {
						for _, tid := range asset.TaskIDs {
							if tid == *f.TaskID {
								inScope++
								break
							}
						}
					}
					if inScope == 0 {
						out.Checks = append(out.Checks, TriageCheck{Name: "scope_asset", Status: "warn", Detail: "고정된 자산이 작업 범위와 연결되지 않았습니다(범위를 벗어났을 수 있음)"})
						if out.Verdict == TriagePass {
							out.Verdict = TriageReview
						}
					} else {
						out.Checks = append(out.Checks, TriageCheck{Name: "scope_asset", Status: "pass", Detail: fmt.Sprintf("자산 %d개가 이 작업에 속함", inScope)})
					}
				}
			}
			return jsonResult(out)
		})
}

// pg는 도구 세트 뒤의 DB를 가져온다(테스트에서는 nil일 수 있다).
func (t *ToolSet) pg() *db.DB {
	if t.as != nil {
		return t.as.DB()
	}
	if t.ts != nil {
		return t.ts.DB()
	}
	return nil
}
