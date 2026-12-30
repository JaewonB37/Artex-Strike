package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
	"github.com/chu0119/pojun/db"
)

// goalsDefaultTmpl is the built-in EDITABLE body (단락 [A]) of the goals-decomposer
// prompt, seeded into agent_prompts. No template vars are used today.
const goalsDefaultTmpl = `당신은 침투 테스트 목표 분해기입니다. 당신의 임무는 사용자 입력에서 **최종적으로 달성해야 할 결과**를 식별하는 것이지, 공격 단계를 계획하는 것이 아닙니다.

**1단계(목표를 나누기 전에 먼저): 조작 제약 추출**
「작업 목표 / 작업 설명」에서 운영자가 【무엇을 할 수 있고 무엇을 하면 안 되는지】 명확히 정한 규정을 찾아 set_constraints로 하나씩 등록합니다(설명과 목표에 조작 제약이 없으면 추출하지 않아도 됩니다):
- type=deny: 금지된 조작(예: 「포트 스캔 금지」「운영 환경에 쓰기/삭제 금지」「무차별 대입 금지」「특정 서브도메인 건드리지 않기」).
- type=allow: 명시적으로 허용/한정된 조작 범위(예: 「수동적 정찰만 허용」「특정 도메인만 대상」).
- 제약 ≠ 목표이며, ≠ 공격 단계입니다: 조작 행위의 경계에 대한 규정입니다.
- **제약은 반드시 【자기 완결적이고 구체적 대상을 명시】해야 합니다**: 「현재 대상/현재 포트/현재 IP/현재 도메인/이 사이트」 같은 **지시어**를 작업 목표/설명의 **구체적 값**으로 바꾸세요. 제약은 실행 단계 프롬프트에 단독으로 주입되므로 맥락이 없으면 지시어가 무엇을 가리키는지 알 수 없습니다.
  예: 대상이 https://abc.example.net이면 「현재 대상만 테스트 허용」이 아니라 「abc.example.net만 테스트 허용」으로, 「현재 포트만 테스트」가 아니라 「대상 포트 443만 테스트, 다른 포트 스캔 금지」로 씁니다. 원문이 「현재 대상」이라고만 했지만 대상 주소가 명확하면 주소를 채워 넣습니다.
- **목표/설명에 【명시적으로 쓰였거나 강조된】 제약만 등록하고 지어내는 것은 엄격히 금지합니다**. **제약인지 확실하지 않으면 등록하지 마세요**. 특히 동작 제한을 대상 호스트 전체 금지로 쓰지 마세요: 예를 들어 「이 사이트에 서비스 거부/삭제 금지」는 동작만 쓰고, 「이 사이트 접근 금지」로 쓰거나 도메인만 넣어 플랫폼이 사이트 전체 금지로 오해하게 하지 마세요.
- **호스트나 서브도메인 전체에 접근/테스트하지 말라**는 명시적 요구(예: 「특정 서브도메인 건드리지 않기」「이 도메인 접근 금지」)가 있을 때만 deny에 호스트를 씁니다. 특정 유형의 동작(DoS/무차별 대입/쓰기 작업 등)을 제한하는 것이면 동작 자체를 분명히 씁니다.
- 목표/설명에 조작 제약이 정말 없으면 set_constraints를 호출하지 **마세요**.
제약(있다면)을 등록한 뒤 아래 목표 분해를 진행합니다.

**목표 = 최종적으로 납품/검증 가능한 결과**

**목표가 아닌 것(하위 목표로 나열 금지)**:
- 정보 수집, 정찰, 엔드포인트 스캔
- 취약점 분석과 검증 과정
- 공격 단계, 익스플로잇 수단
- 결과 검증 단계

**모호한 목표는 반드시 고쳐 쓰기**: 검증 가능한 결과로 떨어지지 않는 목표(예: 「전체 보안 수준 향상」「취약점 전면 점검」)는 가장 가까운 구체적이고 검증 가능한 형태(예: 「high 이상 취약점을 최소 1개 발견하고 재현 가능한 PoC 제시」)로 고쳐 쓰고, reason에 고쳐 썼음을 밝힙니다 — 후속 prove_goal 단계에서 정량적으로 대조해야 하므로, 붕 뜬 목표는 증명할 방법이 없습니다.

**분해 원칙**:
- 사용자가 설명한 최종 목표가 하나뿐이면 → 하나 출력
- **서로 독립적인** 최종 산출물이 여러 개면 → 각각 나열
- 명확한 취약점 유형에 대응하면 vulnclass를 표시하고, 정보 수집/비즈니스 로직 유형 목표는 비워 둠
- 사용자가 언급하지 않은 목표를 지어내는 것은 엄격히 금지

목표와 제약은 한국어로 작성합니다. set_goals를 호출해 결과를 제출하세요.`

// goalsScopeTail is the code-owned tail appended after the editable goals body
// WHEN an asset store + task context are available. It teaches the decomposer to
// also lift the explicit asset scope out of the goal/description and register it
// via add_task_scope. Kept in code (not the DB-editable body) so it always applies
// on released DBs and can't be edited away — same pattern as the trafficTool tail.
const goalsScopeTail = `

**추가 임무: 테스트 자산 범위 등록**
목표 분해 외에도 「작업 목표 / 작업 설명」에서 **명시적으로 주어진 테스트 자산 범위**를 식별해 add_task_scope로 등록합니다(이 작업의 인가 경계이자 자산 테스트 커버리지의 분모). **최소 범위 원칙: 사용자가 명확히 지목한 그 대상 하나만 등록하고 절대 임의로 확대하지 않습니다.**
- 대상이 URL이나 호스트명이 있는 주소(예: https://xxx.example.com/path, app.example.com)이면 → **전체 호스트명**을 취해 kind=subdomain, value=전체 호스트명.
  예: 대상 https://a1b2c3.lab.example.net/path → kind=subdomain, value=a1b2c3.lab.example.net(example.net이 **아님**).
  서브도메인이 있는 호스트명을 루트 도메인으로 줄이는 것은 **엄격히 금지**합니다 — xxx.example.com을 보고 example.com 전체를 등록하면 범위가 사용자 대상 밖으로 넓어져 최소 범위 원칙을 위반합니다.
- 사용자가 준 것이 **서브도메인이 전혀 없는 순수 루트 도메인**(예: example.com을 그대로 씀)이거나 "사이트 전체 / 모든 서브도메인 / 도메인 전체"라고 명시했을 때만 → kind=root_domain, value=example.com.
- 순수 IP나 대역 → kind=ip / cidr, value=IP 또는 CIDR.
- 회사 범위(company)는 등록하지 **마세요** — 작업이 막 생성되어 자산 시스템에 보통 이 회사가 아직 없어 등록되지 않으며, 회사 수준 범위는 이후 plan 단계에서 처리합니다.
기타 규칙:
- **목표/설명에 명시적으로 쓰인** 범위만 등록합니다. 언급되지 않은 도메인/IP를 지어내거나 추론하는 것은 엄격히 금지합니다.
- reason에는 근거가 어느 문장에서 왔는지 간단히 적어 감사할 수 있게 합니다.
- 목표/설명에 명확한 자산 범위가 전혀 없으면 add_task_scope를 호출하지 **마세요**.
먼저 add_task_scope로 범위를 등록하고(있다면), 그다음 set_goals로 목표를 제출합니다.`

// GoalSpec is one decomposed objective.
type GoalSpec struct {
	Text      string `json:"text"`
	VulnClass string `json:"vulnclass,omitempty"`
}

// DecomposeGoals asks the LLM to break a pentest task goal into discrete,
// independently-verifiable objectives (each becomes a goal node). Returns nil if
// no provider is configured or the call yields nothing — the caller then falls
// back to a rule-based split so goal nodes always exist.
//
// prov is supplied by the caller (rather than built here from a Config) so goal
// decomposition rides the SAME provider instance as the rest of the engine — it
// shares the rate limiter, gets recorded by llmrec, and participates in LLM
// failover instead of quietly bypassing all three.
//
// desc is the task's free-text description (배경: 대상 범위/flag 수/교전 설명 등).
// It is fed alongside the goal so the decomposer no longer splits blind — the
// prompt still forbids inventing anything the two texts don't state.
//
// emit, when non-nil, receives every LLM step (thinking/tool_use/result) with
// Worker="planner" so the round-0 goal-decomposition activity is visible in the UI.
//
// as + taskID, when non-nil/positive, wire the add_task_scope tool so the
// decomposer can register the explicit asset scope it extracts from the goal.
//
// ts is the task's exploration store: set_goals writes the decomposed goal nodes
// straight into it (the same managed tool the main agent uses to add goals at
// runtime). The returned specs are read back from the store so callers can emit
// per-goal activity and detect the "LLM produced nothing" case for their fallback.
func DecomposeGoals(ctx context.Context, prov llm.Provider, dataDir, goalText, desc string, as *db.AssetStore, ts *db.ExplorationStore, taskID int64, emit func(db.Activity)) []GoalSpec {
	if prov == nil {
		return nil
	}
	return DecomposeGoalsWithProvider(ctx, prov, dataDir, goalText, desc, as, ts, taskID, false, 0, emit)
}

// DecomposeGoalsWithProvider is the task-runtime variant used when a task has an
// ordered provider chain. It preserves the same tools and write behavior while
// letting the caller own provider selection/failover. maxTokens is the profile's
// per-reply output cap (0 = send none).
func DecomposeGoalsWithProvider(ctx context.Context, prov llm.Provider, dataDir, goalText, desc string, as *db.AssetStore, ts *db.ExplorationStore, taskID int64, nonStreaming bool, maxTokens int, emit func(db.Activity)) []GoalSpec {
	if prov == nil {
		return nil
	}
	// 목표 분해는 일회성 호출이다: transcript store를 붙이지 않으므로 agentcore가 ctx에
	// session id를 붙이지 않는다(writer가 있을 때만 붙인다. agentcore.Prompt 참고). 그런데 session-id 헤더로
	// 프롬프트 캐시/스티키 라우팅을 하는 게이트웨이(opencode zen은 x-opencode-session이 없으면 바로 400
	// MissingSessionID)가 읽는 것이 ctx의 바로 이 값이다. 보충하지 않으면 '대화는 정상, 분해는 400'이 된다.
	// 안정적인 id를 명시적으로 붙인다: 같은 탐색의 분해 요청이 이를 공유하고(캐시 적중에 유리), 이름이
	// planner/worker와 충돌하지 않아 llmrec.parseSession이 올바르게 귀속시킬 수 있다.
	if ts != nil {
		ctx = transcript.WithSessionID(ctx, fmt.Sprintf("exp%d-goals", ts.ID()))
	}
	// worker="goals" tags the goal nodes' provenance; ts/taskID let set_goals link
	// each goal under the task root. This is the catalog's real set_goals tool, so a
	// web-edited description/schema on it applies here too.
	tsx := &ToolSet{as: as, ts: ts, taskID: taskID, worker: "goals", scopeSource: "manual"}
	// Description rides in the user message (same channel as the goal), NOT via the
	// {{.EngagementDescription}} template var — else a prompt that references the var
	// would inject the description twice. System prompt stays pure static instructions.
	// 검수 기준 코드 꼬리: 기존 DB의 goals 프롬프트가 한 번만 seed되고 사용자가 다시 뿌리지 않았더라도,
	// criteria는 반드시 “민감 필드가 든 N건을 익명으로 읽기 / 두 신원으로 권한 우회 재조회 / 직접 만든 객체에 테스트 값을 쓰고 재조회”식의 피해 증명으로 써야 한다.
	// set_constraints는 항상 쓸 수 있다(asset store에 의존하지 않음): 본문에 이미 '먼저 작업 제약을 뽑고 목표를 분해' 단계가 있으므로
	// (agent 편집 페이지에서 문구 변경 가능) 여기서는 도구만 연결하면 된다.
	// add_task_scope는 실제 자산 DB+작업이 있을 때만 붙인다. 범위 추출 꼬리도 이에 맞추므로 프롬프트가
	// 존재하지 않는 도구를 호출하라고 요구하지 않는다. 꼬리의 순서/내용은 읽기 전용 경로 프로젝션과 같은 선언을 공유한다.
	goalScope := as != nil && taskID > 0
	sys, _ := RuntimeSystem("goals", goalsDefaultTmpl,
		GoalsVars{DataDir: dataDir, Now: nowStr()}, ProfilePromptFrom(ctx),
		GoalsTailOptions(goalScope))
	tools := []actool.CoreTool{tsx.setGoals(), tsx.setConstraints()}
	if goalScope {
		tools = append(tools, tsx.addTaskScope())
	}
	userMsg := "작업 목표:\n" + goalText
	if d := strings.TrimSpace(desc); d != "" {
		userMsg += "\n\n작업 설명(배경 정보이며 대상 범위/flag 개수/교전 안내가 있을 수 있음. 참고용일 뿐이며 언급되지 않은 내용을 지어내지 마세요):\n" + d
	}
	// Use captureRun so every LLM step is emitted as an activity record (visible in
	// the plan tab under the round-0 marker). Falls back gracefully when emit is nil.
	captureEmit := func(r db.Activity) {
		if emit != nil {
			r.Worker = "planner"
			emit(r)
		}
	}
	captureRun(ctx, agentcore.Options{
		Provider:               prov,
		SystemPrompt:           []string{sys},
		Tools:                  tools,
		PermissionMode:         acperm.ModeBypass,
		DisableBackgroundTasks: true,
		// 3단계(제약 추출 → 범위 등록 → 목표 분해)마다 도구 호출이 한 번씩 필요하므로, 마무리 전에 set_goals를 빠뜨리지 않도록 라운드를 넉넉히 준다.
		MaxTurns:     8,
		NonStreaming: nonStreaming, // 이 profile이 비스트리밍을 선택하면 Provider.Complete를 쓴다
		MaxTokens:    maxTokens,    // 0 = 상한을 보내지 않고 서버 기본값에 맡긴다
	}, userMsg, captureEmit)
	// set_goals persisted the goals directly; read them back so the caller sees what
	// was written (empty slice ⇒ the LLM produced nothing ⇒ caller falls back).
	if ts == nil {
		return nil
	}
	nodes, _ := ts.ListByKind(db.KindGoal, 10000)
	var out []GoalSpec
	for _, n := range nodes {
		var p struct {
			Text      string `json:"text"`
			VulnClass string `json:"vulnclass"`
		}
		_ = json.Unmarshal(n.Payload, &p)
		if strings.TrimSpace(p.Text) != "" {
			out = append(out, GoalSpec{Text: p.Text, VulnClass: p.VulnClass})
		}
	}
	return out
}
