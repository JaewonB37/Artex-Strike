package agent

import (
	"context"
	"encoding/json"

	actool "github.com/Autumn-27/norma/tool"
)

// 이 파일은 '내장 도구'를 순수 코드에서 열거 가능하고 DB로 덮어쓸 수 있는 카탈로그로 바꾼다:
//   - BuiltinToolSeeds(): 실행 agent 세 개의 내장 도구 세트를 seed 레코드(key +
//     설명 + 인자 schema + 기본 바인딩 agent)로 펼쳐, 서버가 부팅 시 멱등하게 tools 테이블에 심게 한다.
//   - ToolResolve 훅: 런타임에 DB의 tools 행에 따라 조립된 도구를 'agent별 필터링 +
//     설명/schema 덮어쓰기 + 인자 기본값 주입' 처리한다. key/handler는 여전히 코드 계층에 있고 DB는 '산문과 기본값'만 바꾼다.
// handler(Call 동작)는 항상 코드에서 온다. DB로는 바꿀 수 없고 모델이 보는 설명과 기본 입력 인자만 바꿀 수 있다.

// ToolSeed는 심을 수 있는 내장 도구 하나의 스냅샷이다: key는 곧 CoreTool.Name()이고(handler와 고정 결합,
// UI에서는 읽기 전용), Desc/Schema는 코드의 도구 정의에서 가져오며, Agents는 코드가 기본으로 부여한 agent 목록이다.
type ToolSeed struct {
	Key    string         // = CoreTool.Name(), 기본 키, 변경 불가
	Desc   string         // 최상위 설명(UI에서 덮어쓸 수 있음)
	Schema map[string]any // 인자 JSON-Schema(구조는 읽기 전용, description/default는 UI에서 변경 가능)
	Agents []string       // 기본 바인딩 agent key(worker/planner/mainagent)
}

// builtinToolsByAgent는 '읽기 전용 빈 껍데기' ToolSet(nil stores)으로 실행 agent마다의
// 도메인 도구 세트를 구성한다. 도구 생성 함수는 클로저를 Spec에 넣을 뿐 생성 시점에 store를 역참조하지 않으므로 nil이어도 안전하다.
// 이 도구들은 여기서 Name()/Description()/InputSchema()를 읽는 데만 쓰며 절대 Call하지 않는다.
//
// SDK 범용 도구 actool.DefaultTools()(Read/Write/Edit/MultiEdit/LS/Glob/
// Grep/Bash)는 의도적으로 【포함하지 않는다】: 모든 agent가 고정으로 가지므로 '누구에게 바인딩할지' 고를 일이 없고, 설명도 대부분 Prompt()
// 안에 있다(이 테이블은 Description()만 덮으므로 절반만 덮어쓴 오해를 낳는다). seed하지 않음 → DB 행 없음 → ToolResolve가
// 그대로 통과시키고 덮어쓰지 않아 동작이 예전과 같다. artex-strike 자체의 도메인 도구만 테이블에 넣어 관리한다.
func builtinToolsByAgent() map[string][]actool.CoreTool {
	ts := NewToolSet(nil, "")
	return map[string][]actool.CoreTool{
		"mainagent": ts.MainAgentTools(),
		"planner":   ts.PlannerTools(),
		"worker":    ts.WorkerTools(),
		// goals(목표 분해기)는 기본으로 set_goals + set_constraints에 바인딩된다: 이들로 분해한 목표와
		// 추출한 작업 제약을 DB에 쓴다. mainagent와 같은 관리 대상 도구를 공유하며, web에서 설명/schema를 바꾸고 agent별로 선택할 수 있다.
		"goals": {ts.setGoals(), ts.setConstraints()},
		// auto는 기본으로 취약점 보고 + 자산 관리 도구에 바인딩되고, 다른 도메인 도구는 UI에서 필요에 따라 선택한다.
		// 새 DB는 이 seed로 기록하고, 기존 DB는 seedAutoDefaultBindings가 마이그레이션한다.
		"auto": {ts.addFinding(), ts.insertAssets(), ts.addCompanyScope(), ts.listAssets(), ts.listCompanies()},
		// pentest(독립 침투 agent)의 기본 바인딩: 자산 조회 / 자산 삽입 / 취약점 보고 / 취약점 조회 / 기업 조회.
		// 새 DB는 이 seed로 기록하고, 기존 DB는 seedPentestDefaultBindings가 마이그레이션한다.
		"pentest": {ts.listAssets(), ts.insertAssets(), ts.addFinding(), ts.listFindings(), ts.listCompanies(), ts.evidenceCheck(), ts.validateFinding(), ts.miniappAudit(), ts.oastToken(), ts.oastPoll(), ts.tagFindingAttack(), ts.getAttackPath(), ts.credentialVaultList(), ts.credentialVaultRecord(), ts.getRoEPolicy()},
		// hostfix(AI 환경 복구, issue #104)는 기본으로 호스트 환경 도구 3종에 바인딩된다. hostenv 페이지에서 원클릭으로
		// 명시적으로 실행한다. 작업/메인 대화 agent의 seed에는 이들이 없다. 범위를 좁혀 승인 게이트를 대신한다.
		"hostfix": ts.HostEnvTools(),
	}
}

// defaultUnbound: 이 system 도구들은 평소처럼 카탈로그에 들어가지만(web에서 보이고 agent별로 수동 선택 가능),
// 기본으로는 【어떤 agent에도 바인딩되지 않는다】. ToolResolve는 바인딩이 빈 도구를 모든 agent에서 일괄 버리므로 명시적 opt-in이 필요하다.
// 그래도 어떤 agent의 base 도구 세트에 남겨 두는 이유(예: goal_met이 PlannerTools에 있음): 첫째, seed가
// 이를 구성해 desc/schema를 얻을 수 있어야 하고, 둘째, 사용자가 수동으로 다시 바인딩했을 때 런타임 base에 있어야 ToolResolve가 남길 수 있다.
//
// goal_met은 이제 기본으로 【planner에 바인딩】한다: 종료 문턱이 도입된 뒤(goal 한계 수익 상황 + 프롬프트 가드레일)
// 헛돌며 token을 태우는 대가가 잘못된 종료의 대가보다 훨씬 크다(사용자 실측: 14억 token짜리 작업은 종료에 정량 기준이 없던 것이
// 주원인). 오판 폴백: goal_met의 reason은 프롬프트로 제약되며, 사람이 보관/수정 완료 상태에서 재테스트를 다시 시작해 뒤집을 수 있다.
var defaultUnbound = map[string]bool{}

// unseededTools는 tools 테이블에 넣지 않는 '역량형' 도구다: DB 바인딩이 아니라 코드가 실행 설정(현재
// profile의 비전 지원 여부)에 따라 agent마다 조립 여부를 정한다.
// 일단 테이블에 들어가면 ToolResolve의 '이 agent에 바인딩되지 않으면 버림' 규칙이 chat의 사용자 정의
// agent(auto/pentest/reporter/임의의 key)에 막 추가한 view_image를 모두 버린다. 그런 key는
// 어떤 seed의 Agents에도 나타나지 않기 때문이다. DB 행이 없음 = ToolResolve가 그대로 통과시킴이며,
// SDK DefaultTools와 같은 처리 방식이다. 도구 자체는 비전 설정이 아니면 조치 가능한 오류를 준다.
var unseededTools = map[string]bool{
	"view_image": true,
}

// BuiltinToolSeeds는 agent마다의 내장 도구 세트를 중복 제거하고 합쳐 seed 목록을 만든다: 이름이 같은 도구(예: list_assets는
// 여러 agent가 가짐)는 한 건으로 합치고 Agents는 합집합을 쓴다. defaultUnbound에 있는 도구는 바인딩을 강제로 비운다.
func BuiltinToolSeeds() []ToolSeed {
	byAgent := builtinToolsByAgent()
	order := []string{"mainagent", "goals", "planner", "worker", "auto", "pentest", "hostfix"}

	type acc struct {
		tool   actool.CoreTool
		agents []string
	}
	m := map[string]*acc{}
	var keys []string
	for _, ak := range order {
		for _, t := range byAgent[ak] {
			if unseededTools[t.Name()] {
				continue
			}
			a, ok := m[t.Name()]
			if !ok {
				a = &acc{tool: t}
				m[t.Name()] = a
				keys = append(keys, t.Name())
			}
			a.agents = append(a.agents, ak)
		}
	}

	out := make([]ToolSeed, 0, len(keys))
	for _, k := range keys {
		a := m[k]
		agents := a.agents
		if defaultUnbound[k] {
			agents = []string{} // 카탈로그에 들어가고 수동 바인딩도 되지만 기본으로는 어떤 agent에도 주지 않는다(다른 도구와 맞춰 null이 아닌 []로 저장)
		}
		out = append(out, ToolSeed{
			Key:    k,
			Desc:   a.tool.Description(),
			Schema: a.tool.InputSchema(),
			Agents: agents,
		})
	}
	return out
}

// ToolResolve, if set, post-processes an agent's fully-assembled tool list against
// the DB tools table: it drops tools not bound to this agent (or globally disabled)
// and wraps the rest so the model sees the DB-overridden description/schema and
// 기본 입력 인자 get injected. Tools with no matching DB row (MCP/skill/host tools like
// traffic) pass through untouched. nil = tools unchanged. Wired in server/assembly.go.
var ToolResolve func(ctx context.Context, agentKey string, tools []actool.CoreTool) []actool.CoreTool

// DecorateTool wraps t so Description()/InputSchema() report the DB overrides and
// Call() injects scalar parameter defaults (from schema's "default" props) whenever
// the model omitted them. Name/Prompt/permission/scheduler flags delegate to t, so
// the tool's identity and handler are unchanged. Empty desc/schema fall back to t's.
func DecorateTool(t actool.CoreTool, desc string, schema map[string]any) actool.CoreTool {
	if desc == "" {
		desc = t.Description()
	}
	if len(schema) == 0 {
		schema = t.InputSchema()
	}
	return &overriddenTool{CoreTool: t, desc: desc, schema: schema}
}

// overriddenTool is a CoreTool decorator: it embeds the original (so all behavioral
// methods — Prompt/IsReadOnly/IsConcurrencySafe/CheckPermissions/Name — delegate)
// and overrides only the model-facing description/schema plus default injection.
type overriddenTool struct {
	actool.CoreTool
	desc   string
	schema map[string]any
}

func (o *overriddenTool) AcceptsRawInput() bool {
	if r, ok := o.CoreTool.(interface{ AcceptsRawInput() bool }); ok {
		return r.AcceptsRawInput()
	}
	return false
}

func (o *overriddenTool) Description() string         { return o.desc }
func (o *overriddenTool) InputSchema() map[string]any { return o.schema }

func (o *overriddenTool) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	return o.CoreTool.Call(ctx, injectDefaults(in, o.schema), tc)
}

// injectDefaults fills scalar parameter defaults declared in the (possibly edited)
// schema into the input JSON whenever the model omitted the field or left it empty/
// null. Structure (names/types/required) is untouched — only 기본값 are merged in.
func injectDefaults(in json.RawMessage, schema map[string]any) json.RawMessage {
	defs := scalarDefaults(schema)
	if len(defs) == 0 {
		return in
	}
	m := map[string]json.RawMessage{}
	if len(in) > 0 {
		if err := json.Unmarshal(in, &m); err != nil {
			return in // non-object input: don't touch it
		}
	}
	changed := false
	for k, dv := range defs {
		if cur, ok := m[k]; !ok || isEmptyJSON(cur) {
			m[k] = dv
			changed = true
		}
	}
	if !changed {
		return in
	}
	b, err := json.Marshal(m)
	if err != nil {
		return in
	}
	return b
}

// scalarDefaults extracts properties[k]["default"] for scalar params (string/
// integer/number/boolean). Array/object defaults are skipped: merging them is
// ambiguous and not worth the surprise.
func scalarDefaults(schema map[string]any) map[string]json.RawMessage {
	props, _ := schema["properties"].(map[string]any)
	if len(props) == 0 {
		return nil
	}
	out := map[string]json.RawMessage{}
	for name, raw := range props {
		p, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		dv, ok := p["default"]
		if !ok || dv == nil {
			continue
		}
		switch p["type"] {
		case "string", "integer", "number", "boolean":
			if b, err := json.Marshal(dv); err == nil {
				out[name] = b
			}
		}
	}
	return out
}

func isEmptyJSON(raw json.RawMessage) bool {
	s := string(raw)
	return s == "null" || s == `""`
}
