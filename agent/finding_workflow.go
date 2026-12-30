package agent

import (
	"encoding/json"
	"fmt"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/db"
)

const findingIDGuidance = "\n\n**취약점 번호 규칙**: finding_id는 독립된 취약점 레코드 ID이고, finding_node_id는 탐색 노드 ID입니다. list_findings / list_task_findings / node_detail / get_task_node_detail의 id는 탐색 노드 ID로 유지되며, 독립 번호는 같은 반환값의 finding_id에서 읽어야 합니다. get_finding_traffic / bind_finding_traffic은 독립 finding_id를 씁니다. 기존 update_finding_report의 finding_id 파라미터에는 여전히 finding_node_id를 넘깁니다. report_finding 첫 줄의 숫자를 증거 도구에 쓰지 말고, 번호 오류가 나면 다른 숫자를 추측하지 마세요."

// evidenceDisciplineGuidance 증거 등급과 보고 문턱(Shannon의 L1–L4 증거
// 사다리와 "보안 메커니즘 vs 외부 제약" 판정 질문을 참고, v0.4.5). DB prompt가 아니라
// tool guidance에 두는 이유: 업그레이드 즉시 적용되고, 사용자가 직접 편집한 agent prompt를 덮어쓰지 않는다.
const evidenceDisciplineGuidance = `

**증거 등급과 보고 문턱(report_finding 전에 자체 점검)**:
- 증거는 네 등급입니다: L1 API가 응답하고 파라미터가 백엔드에서 처리됨; L2 입력이 백엔드 로직에 실제로 영향을 줌을 증명(따옴표 닫힘, 조건 차이, 오류 차이); L3 실제 영향 달성(데이터 유출, 권한 우회로 타인 데이터 읽기, 명령 실행 반향, 로그인 우회); L4 핵심 영향(전체 데이터, 시스템 장악).
- **L3에 도달해야만 critical / high로 보고할 수 있습니다**. L2는 최대 medium이며 evidence에 익스플로잇 조건을 적습니다. L1은 취약점으로 보고하지 않고 TodoWrite의 의심 항목에 기록합니다.
- 막혔을 때는 먼저 자문하세요: **막은 것이 "보안 메커니즘"(입력 검증, 권한 판정, 프레임워크/ORM 보호, 파라미터화 쿼리)인가, "외부 운영 제약"(게이트웨이, WAF, IP 화이트리스트, 컴포넌트 미배포, 네트워크 격리)인가?** 보안 메커니즘이 막았다 = 취약점이 아님(기껏해야 강화 권고) → 보고하지 않음. 외부 제약이 막았다 = 보고할 수 있지만 evidence에 그 전제 조건을 반드시 적고, severity는 "그 제약을 우회한 뒤 실제로 무엇을 얻을 수 있는가"로 평가해 명시합니다.
- 관찰 ≠ 추론: evidence에는 **직접 본** 요청/응답 원문과 명령 출력만 적습니다. 응답에서 "추론한" 결론은 summary나 분석에 적고 증거로 삼지 않습니다.
- severity 자체 점검: critical / high를 주기 전에 "결국 누가 피해를 입고, 공격자는 원래 얻으면 안 되는 무엇을 얻었는가?"를 자문하세요. 이유에 "관리자 협조 필요 / 영향 제한적 / 원래 볼 수 있음"이 나오면 고위험으로 평가하면 안 됩니다 — **당신의 이유가 당신의 등급을 반박하면 안 됩니다**. critical은 권한 없음 또는 전제 조건 없이 민감 데이터를 직접 얻거나 명령을 실행하는 경우에만 씁니다.`

// reporterEvidenceAnnex 보고서 구조 보충(reporter에만 주입, v0.4.5부터).
const reporterEvidenceAnnex = `

**보고서 구조 보충**:
- 「재현 절차」 뒤에 ` + "`## 전제 조건`" + `: 재현에 필요한 계정/권한/네트워크 위치/특수 설정. 정말 없으면 "없음"이라고 씁니다.
- ` + "`## 영향 증명`" + `: "실제로 달성한 검증 가능한 영향"을 번호를 매겨 항목별로 나열합니다(예: 주민등록번호를 포함한 사용자 데이터 2731건 조회, admin 세션 탈취). 각 항목은 증거 출처와 대응해야 하며, 이것이 심각도의 근거입니다. 추측은 쓰지 않습니다.
- ` + "`## 증거`" + ` 에는 직접 본 원문(요청/응답/명령 출력)만 넣습니다. 추론은 ` + "`## 근본 원인 분석`" + `에 적고 증거와 섞지 마세요.
- 소제목에는 "무엇이 결함이고 어디에 있는지"만 쓰고 **결과는 쓰지 않으며**, "존재할 수 있음 / 의심 / 이론상" 같은 표현을 쓰지 마세요.
- 환경 제약(내부망 없음, 계정 없음, 컴포넌트 도달 불가)으로 일부 검증을 수행하지 못했다면 보고서 끝에 ` + "`## 미검증 범위`" + ` 를 추가해 사실대로 설명합니다. 검증할 수 없는 부분을 확인된 것으로 쓰면 안 됩니다.
- 등록된 severity가 당신의 판단과 다르면 「영향 및 위험」에 "X 등급으로 재검토 권장"이라고 쓰고 이유를 설명하되, **등록 값을 임의로 고쳐 쓰지 마세요**.
- 현장 스크린샷: 먼저 ` + "`list_artifacts`" + ` 로 이 작업의 증거 첨부를 조회합니다(reporter에는 작업 컨텍스트가 없으므로 호출 시 **현재 finding_id를 반드시 함께 넘겨야** 합니다. 예: ` + "`list_artifacts {\"finding_id\": 123}`" + `, 도구가 소속 작업을 역조회합니다). 이 취약점과 관련된(finding_id 일치) 이미지를 ` + "`![구체적 설명](artifact:<id>)`" + ` 로 「증거」 절에 삽입합니다. 그림 설명에는 "어떤 시스템의 어떤 페이지이며 무엇을 증명하는지"를 분명히 쓰고, 무관한 이미지를 인용하거나 이미지가 없는데 지어내지 마세요.
- **스토리지 버킷 / 파일 읽기 / 업로드 유형 취약점은 반드시 이미지가 있어야 합니다**: 첨부에 bucket/API에서 내려받은 파일 샘플(특히 사진)이 있으면 「증거」 절에 반드시 삽입하고(콜라주 또는 단일 이미지), 그림 설명에 bucket/경로, 샘플 수, 파일명(콜라주는 워터마크 기준)을 적습니다. 텍스트 설명만 있고 샘플 이미지가 없으면 「미검증 범위」에 "파일 샘플 증거를 보관하지 않음"이라고 사실대로 쓰고, "읽을 수 있음/접근 가능"을 "데이터를 획득함"으로 쓰면 안 됩니다.
- **SQL 인젝션은 반드시 「재테스트 명령」 절이 있어야 합니다**: 이번 worker가 실제로 성공시킨 전체 sqlmap 명령(코드 블록, --batch --flush-session, 실제 URL/파라미터/--data/--cookie 포함)을 제시하고 예상 출력(Parameter/Type/DBMS)을 적습니다. 명령은 증거나 실행 기록에서만 가져와야 하며 지어내면 안 됩니다. worker가 sqlmap을 실행하지 않았다면 "sqlmap 재테스트 명령을 확보하지 못함"이라고 사실대로 쓰고 명령을 꾸며내지 마세요.`

// The server supplies the persisted setting. A missing setting/host is off.
// Consulted at assembly and again on writes so an already-running session
// cannot keep binding after the user switches the feature off.
var FindingTrafficBindingEnabled func() bool

func findingTrafficBindingEnabled() bool {
	return FindingTrafficBindingEnabled != nil && FindingTrafficBindingEnabled()
}

// Applied after ToolResolve: user descriptions and prompts remain intact, while
// all actual reporters (including Planner and custom chat agents) see the same
// API contract. Disabled/unbound tools are never reintroduced here.
func findingWorkflowTools(agentKey string, tools []actool.CoreTool) ([]actool.CoreTool, string) {
	if !findingTrafficBindingEnabled() {
		out := make([]actool.CoreTool, 0, len(tools))
		for _, tool := range tools {
			if tool.Name() == "bind_finding_traffic" {
				continue
			}
			if agentKey == "reporter" && (tool.Name() == "traffic_search" || tool.Name() == "traffic_get" || tool.Name() == "traffic_blob") {
				continue
			}
			switch tool.Name() {
			case "report_finding", "add_hint", "add_task_hint":
				// Work on a copy: toggling back on must restore the original schema.
				raw, _ := json.Marshal(tool.InputSchema())
				var schema map[string]any
				if json.Unmarshal(raw, &schema) == nil {
					stripTrafficParameters(schema)
					tool = DecorateTool(tool, tool.Description(), schema)
				}
			}
			out = append(out, tool)
		}
		// 증거 규율은 트래픽 바인딩 스위치와 무관하다. 자동 바인딩을 꺼도 보고자는 똑같이 증거 문턱을 넘어야 한다.
		return out, evidenceGuidanceFor(agentKey, out)
	}
	out := append([]actool.CoreTool(nil), tools...)
	has := map[string]bool{}
	for i, tool := range out {
		has[tool.Name()] = true
		note := ""
		switch tool.Name() {
		case "report_finding":
			note = "\n기본적으로 보고서 Agent가 보고서를 쓰기 전에 트래픽을 대조하고 연결합니다. 보고자는 evidence에 검증 명령, 핵심 출력, 이미 있는 실제 트래픽 ID와 그 용도를 남겨 보고서 Agent가 실행 기록과 대조해 확인할 수 있게 합니다. 연결을 위해 따로 패킷을 조회할 필요는 없습니다. 명시적 즉시 연결도 호환됩니다: traffic_refs 또는 evidence_hint_id로 확인된 참조를 제출할 수 있으며, 후자는 이 작업에서 지정한 hint의 구조화 참조를 읽습니다. 참조의 트래픽 ID가 없더라도 이번 보고는 성공하며(취약점은 사라지지 않음), 적용되지 않은 ID는 반환값 skipped_traffic_refs에 나열됩니다. traffic_get으로 실제 ID를 확인한 뒤 bind_finding_traffic으로 추가 연결하세요. TCP/패킷 없음의 경우 이 선택 파라미터는 필요 없습니다. 반환되는 finding_id와 finding_node_id는 각각 독립 레코드와 탐색 노드를 뜻합니다."
		case "add_hint", "add_task_hint":
			note = "\n확인된 취약점을 인계할 때는 해당 hint의 traffic_refs에 확인된 트래픽의 ID, 용도, 설명, 순서를 유지하고(단일 항목은 최상위, 일괄은 해당 hints 요소에), text에 그것이 증명하는 구체적 취약점을 설명합니다. 호출자는 텍스트만 인계하고 기존 트래픽 참조를 버리면 안 됩니다. 확인되지 않은 후보는 증거로 전달할 수 없습니다."
		case "get_finding_traffic", "bind_finding_traffic", "list_findings", "list_task_findings", "node_detail", "get_task_node_detail", "update_finding_report":
			note = findingIDGuidance
		}
		if note != "" {
			out[i] = DecorateTool(tool, tool.Description()+note, tool.InputSchema())
		}
	}
	guidance := ""
	if has["report_finding"] || has["add_task_hint"] || has["add_hint"] {
		guidance = "\n\n**트래픽 증거 인계(선택)**: 자동 연결은 기본적으로 보고서 Agent가 취약점 등록 후 보고서 작성 전에 수행합니다. 보고자는 evidence에 검증 명령, 핵심 출력, 이미 있는 실제 트래픽 ID와 그 용도를 남기고, 작업에 intent_id를 포함해 보고서 Agent가 추적할 수 있게 해야 합니다. 연결을 위해 따로 패킷을 조회할 필요는 없습니다. Auto / Planner가 대신 보고할 때 실행자가 가진 참조를 버리지 마세요. add_hint / add_task_hint는 traffic_refs로 인계할 수 있으며, 명시적 즉시 연결은 report_finding의 traffic_refs / evidence_hint_id와도 여전히 호환됩니다. TCP나 패킷이 없으면 정상 등록하고, ID를 추측하거나 패킷을 보충하려고만 탐지를 반복하지 마세요."
		if has["add_task_hint"] && !has["add_hint"] {
			guidance += "\n플랫폼 대화에 작업 컨텍스트가 없으면 report_finding을 직접 호출하지 말고, add_task_hint로 해당 기존 작업에 인계해 작업 Agent가 등록하게 하고 list_task_findings로 결과를 확인합니다."
		}
		if has["prove_goal"] || has["goal_met"] {
			guidance += "\n목표 완료를 판정하기 전에 이번에 확보한 증거의 보고/인계를 먼저 마치세요. 증거 인계가 끝나지 않았는데 텍스트 취약점이 등록됐다는 이유만으로 작업을 끝내거나 Worker를 취소하지 마세요. 패킷이 없으면 기다리거나 억지로 캡처할 필요는 없습니다."
		}
	}
	if has["update_finding_report"] && has["bind_finding_traffic"] && has["get_finding_traffic"] {
		guidance += "\n\n**보고서 작성 전 트래픽 자동 연결(켜짐)**: 이번에 트리거된 취약점의 트래픽을 대조·연결한 뒤 보고서를 작성하는 것이 당신의 책임입니다. 먼저 report_finding 반환 JSON 또는 get_task_node_detail / list_task_findings에서 명확한 finding_id와 finding_node_id를 얻습니다. 취약점 상세, 해당 의도의 실행 기록, 기존 증거 목록을 읽고 보고자가 인계한 실제 ID를 우선 사용합니다. 이번 검증이 HTTP이고 트래픽 도구를 쓸 수 있으면 traffic_search로 후보를 거른 뒤 traffic_get으로 요청/응답이 실제로 이 취약점을 뒷받침하는지 하나씩 확인합니다. 도메인과 시간은 선별에만 쓰며 귀속을 증명하지 않습니다. 확인된 증거는 재현 순서대로 bind_finding_traffic(finding_id, traffic_refs)로 연결하고 baseline / proof / verification / supporting 중에서 골라 용도를 설명합니다. 이번 취약점만 다루며 취약점을 중복 생성하거나 대상을 다시 탐지하지 마세요. 연결에 성공하면 get_finding_traffic을 다시 호출해 최신 version을 얻고, 필요한 본문을 읽은 뒤 실제로 읽은 version을 evidence_version으로 update_finding_report에 넘깁니다(파라미터는 finding_node_id). 이미 있는 연결은 중복 추가할 필요가 없습니다. TCP, 미수집, 도구 사용 불가, 정확한 일치 없음의 경우 자동 연결을 건너뛰고 텍스트/명령 증거로 보고서를 정상 작성하며 이유를 설명합니다. 트래픽을 맞추려고 추측하지 마세요. 연결에 실패했으면 성공했다고 주장하지 말고, 기존 증거를 유지한 채 보고서에 연결하지 못한 이유를 설명합니다."
	}
	if guidance != "" || has["get_finding_traffic"] || has["update_finding_report"] {
		guidance += findingIDGuidance
	}
	return out, guidance + evidenceGuidanceFor(agentKey, out)
}

// evidenceGuidanceFor는 agent에게 실제로 보이는 도구 집합에 따라 증거 규율(보고자)과 보고서 구조
// 보충(reporter)을 조립한다. 독립 함수로 둔 이유는 "자동 트래픽 바인딩 끄기" 분기에도 규율 단락이 들어가게 하기 위함이다.
func evidenceGuidanceFor(agentKey string, tools []actool.CoreTool) string {
	has := map[string]bool{}
	for _, t := range tools {
		has[t.Name()] = true
	}
	var g string
	if has["report_finding"] || has["add_task_hint"] || has["add_hint"] {
		g += evidenceDisciplineGuidance
	}
	// reporter의 보고서 구조 보충은 실제로 보고서 작성 도구가 있을 때만 주입한다.
	// update_finding_report가 없는 조립(예: 자동 바인딩을 끈 테스트 시나리오)에는 주입하지 않아
	// "보고서 도구 없음 → 보고서 지침 없음" 계약을 유지한다.
	if agentKey == "reporter" && has["update_finding_report"] {
		g += reporterEvidenceAnnex
	}
	return g
}

func stripTrafficParameters(schema map[string]any) {
	props, _ := schema["properties"].(map[string]any)
	delete(props, "traffic_refs")
	delete(props, "evidence_hint_id")
	if required, ok := schema["required"].([]any); ok {
		kept := required[:0]
		for _, key := range required {
			if key != "traffic_refs" && key != "evidence_hint_id" {
				kept = append(kept, key)
			}
		}
		schema["required"] = kept
	}
	if hints, ok := props["hints"].(map[string]any); ok {
		if items, ok := hints["items"].(map[string]any); ok {
			stripTrafficParameters(items)
		}
	}
}

// HintTrafficSchema is shared by the task-local and cross-task hint tools.
func HintTrafficSchema() map[string]any {
	return map[string]any{"type": "array", "description": "선택: 확인되었고 이 hint의 구체적 취약점에 해당하는 트래픽 참조이며 순서를 유지합니다. 인계 후 report_finding은 evidence_hint_id로 이 참조를 가져갈 수 있습니다.", "items": obj(map[string]any{"traffic_id": str("실제 트래픽 ID"), "role": str("baseline / proof / verification / supporting"), "note": str("이 트래픽이 어떤 결론을 뒷받침하는지")}, "traffic_id")}
}

func (t *ToolSet) findingRefsFromHint(hintID int64, explicit []db.TrafficRef) ([]db.TrafficRef, error) {
	if hintID <= 0 {
		return db.NormalizeTrafficRefs(explicit)
	}
	n, err := t.ts.GetNode(hintID) // local store only: inherited hints cannot supply evidence
	if err != nil {
		return nil, err
	}
	if n == nil || n.Kind != db.KindHint {
		return nil, fmt.Errorf("evidence_hint_id=%d는 이 작업의 hint 노드여야 합니다(상속된 hint는 연결에 직접 쓸 수 없음)", hintID)
	}
	var payload struct {
		Refs []db.TrafficRef `json:"traffic_refs"`
	}
	if err := json.Unmarshal(n.Payload, &payload); err != nil {
		return nil, err
	}
	return db.NormalizeTrafficRefs(append(append([]db.TrafficRef{}, explicit...), payload.Refs...))
}
