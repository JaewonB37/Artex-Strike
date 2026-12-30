package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/intercept"
	"github.com/chu0119/pojun/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

// Planner is the event-driven LLM planner (docs §4.3): each time the asset or
// exploration graph changes (debounced), it reads the exploration route, queries
// assets, judges whether the task goal is met, and emits 0..N exploration intents
// into the frontier. It is the sole intent generator.
type Planner struct {
	// intentQueue는 (배정 임계값, worker 수)를 반환한다. nil = 제한 없음.
	intentQueue     func() (int, int)
	findingRecorder FindingRecorder
	// 권한 경계 가드 스위치(v0.4.63): 조립 시 설정에서 읽어 ToolSet에 전달한다.
	scopeGuard           bool
	scopeInheritWrites   bool
	crossTaskNotifyDedup bool
	prov                 llm.Provider
	model                string
	tx                   *transcript.Store                      // raw LLM conversation persistence (nil = off)
	window               int                                    // context window in tokens (for compaction)
	windowFn             func() int                             // optional dynamic task-chain minimum
	maxTurns             int                                    // max agent turns per run (0 = unlimited)
	killWork             func(intentID int64) error             // engine callback to terminate a running work (nil = off)
	steerWork            func(intentID int64, msg string) error // engine callback to steer a running work mid-run (nil = off)
	attributions         func() map[string]any                  // Guard 귀속 읽기(nil = 개요에 guard_attributions 블록 미포함)
	proxyAddr            string                                 // recording proxy for WebFetch (empty = direct)
	proxyCACert          string                                 // recording proxy's CA cert path (HTTPS verify)
	webSearch            WebSearchOpts                          // web_search tool backend selection (off by default)
	workDir              string                                 // shared work dir (surfaced in prompt as artifact-output target)
	injectConstraints    func() bool                            // resolver: inject task operation constraints into system prompt? (nil = yes)
	nonStreamingFn       func() bool                            // resolver: use non-streaming (Complete) path? (nil = streaming)
	visionFn             func() bool                            // resolver: model accepts images? (nil = no)
	noaEnabledFn         func() bool                            // resolver: use experimental noa compaction? (nil = off)
	maxTokensFn          func() int                             // resolver: per-reply output cap (nil/0 = send no cap)
	programProfile       *db.ProgramProfile                     // SRC/버그바운티 profile(nil = 렌더링 안 함)
	taskAuthBlock        string                                 // 다중 역할 자격 증명 요약(#24, 평문 없음)
	compactor            *Compactor                             // cold-node compaction (§7); nil = disabled
	// profilePrompt resolves the LLM-profile-scoped overlay for this run (nil =
	// none). Wired by the task bundle; read once per round, so a task-chain
	// profile change takes effect on the next run (the system prompt is fixed
	// for the duration of one run).
	profilePrompt func() ProfilePrompt

	// todos keeps ONE plan-scratchpad per task (keyed by exploration id) so the
	// planner's multi-step plan survives across wake-ups — each Plan() is a fresh
	// session, but the shared store lets it record a serial exploit chain once and
	// dispatch it step-by-step over rounds instead of front-loading it in parallel.
	todoMu sync.Mutex
	todos  map[int64]*actool.TodoStore
}

func NewPlanner(prov llm.Provider, model, workDir string, tx *transcript.Store, window, maxTurns int) *Planner {
	return &Planner{prov: prov, model: model, workDir: workDir, tx: tx, window: window, maxTurns: maxTurns, todos: map[int64]*actool.TodoStore{}}
}

func (p *Planner) SetScopeFlags(scopeGuard, scopeInheritWrites, crossTaskNotifyDedup bool) {
	p.scopeGuard = scopeGuard
	p.scopeInheritWrites = scopeInheritWrites
	p.crossTaskNotifyDedup = crossTaskNotifyDedup
}

// SetProfilePromptResolver wires the per-run LLM-profile overlay. nil = no
// overlay. Called once per planning round.
func (p *Planner) SetProfilePromptResolver(fn func() ProfilePrompt) { p.profilePrompt = fn }

func (p *Planner) promptOverlay() ProfilePrompt {
	if p.profilePrompt != nil {
		return p.profilePrompt()
	}
	return ProfilePrompt{}
}

// SetProgramProfile은 작업 수준 SRC/버그바운티 profile을 주입한다(v0.4.112). nil=렌더링 안 함, 동작 변화 없음.
func (p *Planner) SetProgramProfile(profile *db.ProgramProfile) { p.programProfile = profile }

// SetTaskAuthBlock은 다중 역할 자격 증명 요약을 주입한다(#24). ID/역할/상태/로그인 주소만 포함하고 비밀은 포함하지 않는다.
func (p *Planner) SetTaskAuthBlock(block string) { p.taskAuthBlock = block }

func (p *Planner) SetCompactionWindowResolver(fn func() int) { p.windowFn = fn }

// SetCompactor wires the cold-node compactor (cold-digest §7). Called each
// planner wake-up to advance the round counter, maintain cold stamps, and
// (off the hot path) fold cold nodes into digests. nil = feature disabled.
func (p *Planner) SetCompactor(c *Compactor) { p.compactor = c }

// SetNonStreaming wires a resolver deciding whether runs use the non-streaming
// model path (true = non-streaming). nil/unset = streaming (default).
func (p *Planner) SetNonStreaming(fn func() bool) { p.nonStreamingFn = fn }

func (p *Planner) nonStreaming() bool { return p.nonStreamingFn != nil && p.nonStreamingFn() }

// SetVision wires the per-run image-input capability for consistency: the
// planner does not call view_image itself, but its ToolSet carries the flag so
// potential prompt/gating logic stays in one place.
func (p *Planner) SetVision(fn func() bool) { p.visionFn = fn }

func (p *Planner) vision() bool { return p.visionFn != nil && p.visionFn() }

// SetNoaEnabled wires a resolver deciding whether runs use the experimental noa
// context-compression mechanism. nil/unset = off (built-in compaction). Read per
// run so the settings toggle takes effect without rebuilding the agent.
func (p *Planner) SetNoaEnabled(fn func() bool) { p.noaEnabledFn = fn }

// SetMaxTokens wires a resolver for the per-reply output cap. nil/unset or 0 =
// send no cap and let the endpoint decide. Read per run, like nonStreaming.
func (p *Planner) SetMaxTokens(fn func() int) { p.maxTokensFn = fn }

func (p *Planner) maxTokens() int {
	if p.maxTokensFn == nil {
		return 0
	}
	return p.maxTokensFn()
}

func (p *Planner) compactionWindow() int {
	if p.windowFn != nil {
		return p.windowFn()
	}
	return p.window
}

// SetProxy points the planner's WebFetch at the recording proxy plus the CA cert
// it trusts to verify HTTPS through it (empty addr = direct).
func (p *Planner) SetProxy(addr, caCert string) { p.proxyAddr, p.proxyCACert = addr, caCert }

// SetWebSearch selects the web_search backend for the planner (off by default).
func (p *Planner) SetWebSearch(o WebSearchOpts) { p.webSearch = o }

// SetConstraintInject wires a resolver deciding whether this task's operation
// constraints get injected into the planner system prompt. Read per round so the
// settings toggle takes effect without rebuilding the agent. nil = inject (default).
func (p *Planner) SetConstraintInject(fn func() bool) { p.injectConstraints = fn }

// SetIntentQueueLimit은 배정 임계값 resolver를 설치한다(nil = 제한 없음).
func (p *Planner) SetIntentQueueLimit(fn func() (int, int)) { p.intentQueue = fn }

// wantConstraints reports whether constraint injection is enabled (default yes).
func (p *Planner) wantConstraints() bool { return p.injectConstraints == nil || p.injectConstraints() }

// todoFor returns the task's persistent planning todo store, creating it on first
// use. Shared across all of this task's planner wake-ups.
func (p *Planner) todoFor(expID int64) *actool.TodoStore {
	p.todoMu.Lock()
	defer p.todoMu.Unlock()
	s := p.todos[expID]
	if s == nil {
		s = actool.NewTodoStore()
		p.todos[expID] = s
	}
	return s
}

// SetKillWork wires the engine's per-work terminate callback so the planner's
// kill_work tool can stop a single running worker.
func (p *Planner) SetKillWork(fn func(intentID int64) error) { p.killWork = fn }

// SetSteerWork wires the engine's per-work steering callback so the planner's
// steer_work tool can inject a mid-run course-correction into a running worker.
func (p *Planner) SetSteerWork(fn func(intentID int64, msg string) error) { p.steerWork = fn }

// SetAttributions wires the per-task Guard failure-attribution reader so
// graph_overview can carry guard_attributions (blocked/error 횟수 → planner가 공략법 변경).
func (p *Planner) SetAttributions(fn func() map[string]any) { p.attributions = fn }

// renderPlannerTodos formats the persistent planning todo for injection into the
// wake-up prompt (empty when there are no todos yet — first wake-up).
func renderPlannerTodos(items []actool.Todo) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n【당신의 계획 할 일(깨어날 때마다 유지되며, 지난 라운드에 당신이 쓴 것)】:\n")
	for _, it := range items {
		mark := map[actool.TodoStatus]string{actool.TodoPending: "☐", actool.TodoInProgress: "▶", actool.TodoCompleted: "✔"}[it.Status]
		if mark == "" {
			mark = "☐"
		}
		b.WriteString(fmt.Sprintf("  %s %s\n", mark, it.Content))
	}
	b.WriteString("이에 따라 진행하세요: 【선행 단계가 완료되었거나 / 의존하는 fact가 이미 존재하는】 다음 단계에만 의도를 배정하고, TodoWrite로 목록을 갱신합니다(fact로 충족된 단계는 completed로 표시). 목록에 pending/in_progress로 이미 있는 단계를 중복 배정하지 마세요.")
	return b.String()
}

// TriggerEvent describes what concretely caused this planning round to fire, so
// the planner looks first at the actual change instead of re-scanning the whole
// overview. Kind:
//
//	"done"    — a worker finished intent IntentID (its output conclusion is fetched).
//	"finding" — a worker reported a finding on intent IntentID (Detail = 요약).
//	"goal"    — the human (메인 agent의 set_goals를 통해) added one OR MORE goals in a
//	            single call (Goals = 이번에 추가된 목표 텍스트, 1개 이상; set_goals는 일괄 처리 지원).
//	"goal_deleted" — the human deleted a goal from 개요의 목표 관리 (Detail = 삭제된 목표 텍스트).
//	"goal_edited"  — the human edited a goal from 개요의 목표 관리 (OldGoal→NewGoal 텍스트).
//	"cancelled" — the human deleted intent IntentID (Detail = 삭제 이유). The intent is
//	            stopped (not deleted) and the reason is attached to it as a fact.
//	"review"   — intent IntentID ended exhausted with ZERO write-back (B2: 「한 라운드를 통째로 태우고도
//	            아무것도 남기지 않음」). Detail = 이 방향의 최근 몇 단계 실제 동작 요약이며, 이벤트 자체에 복기 지시가 들어 있다.
type TriggerEvent struct {
	Kind     string
	IntentID int64
	Detail   string
	Summary  string   // Kind=="cancelled" 전용: 삭제 전에 캡처한 인텐트 요약(실제 삭제 후에는 노드가 없어 다시 조회할 수 없음)
	Goals    []string // Kind=="goal" 전용: 이번 set_goals로 추가된 목표 텍스트(1개 이상)
	OldGoal  string   // Kind=="goal_edited" 전용: 수정 전 목표 텍스트
	NewGoal  string   // Kind=="goal_edited" 전용: 수정 후 목표 텍스트
	Hints    []string // Kind=="hint" 전용: 이번 add_hint로 추가된 힌트 텍스트(1건 이상)
}

// renderTriggers spells out the change(s) that fired this round: for a finished
// worker — which intent + its output conclusion; for a finding — which intent +
// what was found. Empty for time/heartbeat wakes. Reads the store (best-effort;
// a blank field never blocks the round).
func renderTriggers(ts *db.ExplorationStore, evs []TriggerEvent) string {
	if len(evs) == 0 || ts == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n【이번 라운드를 트리거한 실제 변경(먼저 여기를 보고, 방향 보충 여부를 결정하세요)】:")
	for _, ev := range evs {
		switch ev.Kind {
		case "goal":
			if len(ev.Goals) == 1 {
				b.WriteString(fmt.Sprintf("\n- 사람(메인 agent)이 목표를 하나 추가했습니다: %s —— 새로 달성해야 할 목표이므로 이에 맞춰 탐색 방향을 보충하세요(해당 의도가 아직 없다면).", ev.Goals[0]))
			} else {
				b.WriteString(fmt.Sprintf("\n- 사람(메인 agent)이 목표 %d개를 추가했습니다: %s —— 모두 새로 달성해야 할 목표이므로, 해당 의도가 아직 없는 목표마다 탐색 방향을 보충하세요.", len(ev.Goals), strings.Join(ev.Goals, "; ")))
			}
		case "hint":
			if len(ev.Hints) == 1 {
				b.WriteString(fmt.Sprintf("\n- 사람(메인 agent)이 전략 힌트를 하나 추가했습니다: %s —— 탐색 그래프에 연결되었으니 이에 맞춰 탐색 방향을 조정/보충하세요(해당 의도가 아직 없다면).", ev.Hints[0]))
			} else {
				b.WriteString(fmt.Sprintf("\n- 사람(메인 agent)이 전략 힌트 %d개를 추가했습니다: %s —— 모두 탐색 그래프에 연결되었으니 하나씩 이에 맞춰 탐색 방향을 조정/보충하세요.", len(ev.Hints), strings.Join(ev.Hints, "; ")))
			}
		case "goal_deleted":
			b.WriteString(fmt.Sprintf("\n- 사람이 이 목표를 삭제했습니다: %s —— 이 목표는 제거되었으니 남은 목표/방향을 다시 판단하세요(이를 위해 의도를 배정할 필요 없음).", ev.Detail))
		case "goal_edited":
			b.WriteString(fmt.Sprintf("\n- 사람이 목표를 「%s」에서 「%s」로 수정했습니다 —— 새 목표에 맞춰 탐색 방향을 조정하세요(기존 방향이 더 이상 맞지 않으면 배정을 멈추세요).", ev.OldGoal, ev.NewGoal))
		case "finding":
			b.WriteString(fmt.Sprintf("\n- 의도 #%d(%s)의 worker가 finding을 보고했습니다: %s", ev.IntentID, intentSummary(ts, ev.IntentID), ev.Detail))
		case "budget_warn":
			// 작업 수준 예산 경고(server/task_budget.go): 본문은 엔진이 생성한 수렴 지시이므로
			// 반드시 원문 그대로 전달해야 한다. default로 떨어지면 「인텐트 #0의 worker 종료」로 렌더링되어 지시가 모두 유실된다.
			b.WriteString("\n- " + ev.Detail)
		case "coverage_gap":
			// 엔진 측 커버리지 매트릭스 알림(server/coverage_nudge.go): 어떤 취약점 유형이 지금까지
			// 어떤 인텐트로도 커버되지 않았다. 모델 자신의 판단이 아니라 결정적 검사의 결과이며 우선순위가 높다.
			b.WriteString("\n- " + ev.Detail)
		case "depth_gap":
			// 엔진 측 심도 공백 알림(server/depth_nudge.go): 자산은 이미 많은데 고위험 finding이 0이므로,
			// 넓히기를 멈추고 검증된 단서를 뚫어 L3 증거로 만들 것을 요구한다. 결정적 검사이며 일반 관찰보다 우선순위가 높다.
			b.WriteString("\n- " + ev.Detail)
		case "autopilot_stall":
			// 자율 추진 워치독: 추진을 재촉할 뿐 「새 방향」으로 치지 않는다(freshDirection에 들어가지 않으므로
			// auto_finish의 idle 카운트를 초기화하지 않는다).
			b.WriteString(fmt.Sprintf("\n- 자율 진행: %s 이번 라운드에 반드시 진행 동작을 하나 내야 합니다: 새 의도 배정, 방향을 바꿔 재시도, 또는 증거 보완 검증. 「탐색 완료/정보 부족」으로 마무리하면 안 됩니다.", ev.Detail))
		case "cancelled":
			// 인텐트 내용은 삭제 시 캡처한 Summary를 우선한다(실제 삭제 후에는 노드가 없어 intentSummary로 조회되지 않음).
			sm := ev.Summary
			if sm == "" {
				sm = intentSummary(ts, ev.IntentID)
			}
			b.WriteString(fmt.Sprintf("\n- 의도 #%d은(는) 사용자가 삭제했습니다. 의도 내용: %s, 삭제 사유: %s. 이 의도는 삭제되었으며(더 이상 실행 안 함) 이에 따라 다시 계획하세요.", ev.IntentID, sm, ev.Detail))
		case "review":
			// B2: exhausted이면서 기록 0. 지시는 이벤트 텍스트에 내장한다(이를 위해 planner 시드 프롬프트를 늘리지 않음).
			// 단계 요약이 없으면 능동적으로 복기할 대체 경로를 제시해 지시가 빈손이 되지 않게 한다.
			tail := strings.TrimSpace(ev.Detail)
			if tail == "" {
				tail = "(단계 요약 없음. get_worker_trace로 이 의도의 실행 궤적을 가져올 수 있습니다)"
			}
			b.WriteString(fmt.Sprintf("\n- 의도 #%d(%s)가 상한에 걸려 종료되었지만 이번 라운드에 아무것도 기록하지 않았습니다(사실 0 / 자산 0 / 취약점 보고 0). 최근 몇 단계의 실제 동작: %s. 이 시도를 그냥 버리지 마세요: 「무엇을 시도했고 왜 효과가 없었는지」를 후속 의도의 hypothesis에 쓰거나(이어 갈 가치가 있을 때), 복기/벡터 변경 의도를 배정해 worker가 fact로 남기게 하세요. 당신은 읽기 전용 플래너이므로 직접 쓰기 도구를 찾지 마세요. 그다음 이 방향을 계속 배정할 가치가 있는지 판단하세요.", ev.IntentID, intentSummary(ts, ev.IntentID), tail))
		default: // "done"
			b.WriteString(fmt.Sprintf("\n- 의도 #%d(%s)의 worker가 종료되어 결론을 냈습니다: %s", ev.IntentID, intentSummary(ts, ev.IntentID), workerOutput(ts, ev.IntentID)))
			// stop_reason도 함께 내보낸다(B1): exhausted=수단 소진으로 이어서 가능, blocked=전송 장애로 재시도 가능,
			// stopped=kill됨. 「이어서 vs 방향 전환」 판단은 이것을 바로 보면 되고 node_detail이 필요 없다.
			if n, err := ts.GetNode(ev.IntentID); err == nil && n != nil && n.BlockedReason != "" {
				b.WriteString(fmt.Sprintf("; 종료 사유 stop_reason=%s", n.BlockedReason))
			}
			if fids := factIDsYielded(ts, ev.IntentID); fids != "" {
				b.WriteString(fmt.Sprintf("; 이 의도가 새로 만든 사실 id: %s ", fids))
			}
		}
	}
	b.WriteString("\n(전체 세부는 node_detail / get_worker_output / list_findings로 다시 조회할 수 있습니다.)")
	return b.String()
}

// factIDsYielded lists the fact ids an intent produced this run as "#12、#15", so the
// planner can jump straight to the round's incremental facts. Empty (best-effort) when
// the intent yielded no facts or the lookup fails.
func factIDsYielded(ts *db.ExplorationStore, id int64) string {
	ids, err := ts.FactsYielded(id)
	if err != nil || len(ids) == 0 {
		return ""
	}
	parts := make([]string, len(ids))
	for i, fid := range ids {
		parts[i] = fmt.Sprintf("#%d", fid)
	}
	return strings.Join(parts, "、")
}

// intentSummary reads an intent node's one-line summary (best-effort, "?" on miss).
func intentSummary(ts *db.ExplorationStore, id int64) string {
	n, err := ts.GetNode(id)
	if err != nil || n == nil {
		return "?"
	}
	var p map[string]any
	if json.Unmarshal(n.Payload, &p) == nil {
		if s, ok := p["summary"].(string); ok && s != "" {
			return s
		}
	}
	return "?"
}

// workerOutput returns the finished worker's conclusion for an intent — the last
// 'result' (else 'text') activity's full detail, truncated. Same source get_worker_output uses.
func workerOutput(ts *db.ExplorationStore, id int64) string {
	acts, _, err := ts.ActivityList(&id, 0, 1000)
	if err != nil {
		return "(출력 가져오기 실패)"
	}
	var pick *db.Activity
	for i := range acts {
		if acts[i].Kind == "result" {
			pick = &acts[i]
		} else if acts[i].Kind == "text" && pick == nil {
			pick = &acts[i]
		}
	}
	if pick == nil {
		return "(이 work에는 아직 출력 기록이 없음)"
	}
	out, _ := ts.ActivityDetail(pick.ID)
	if out == "" {
		out = pick.Summary
	}
	return truncOutput(out, 800)
}

// truncOutput caps a worker-output blob so the trigger context doesn't bloat the
// system prompt every round; full text is one get_worker_output call away.
func truncOutput(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + " …(잘림, 전체는 get_worker_output 참조)"
}

// renderGraphOverview folds the pre-computed situation snapshot into the wake-up
// prompt in two layers (v0.4.105):
//
//	Index   ≤3KB — goals/gaps/frontier/hints/terminal lessons/failure directions.
//	Summary — bounded windows of facts/findings/intents/coverage.
//
// Raw evidence stays out of the prompt by design: node_detail(id), list_facts,
// list_findings and expand_digest are one call away. The split keeps a long task's
// per-round situational prefix bounded instead of growing with the graph.
func renderGraphOverview(data map[string]any) string {
	if len(data) == 0 {
		return ""
	}
	idx := renderBlackboardIndex(data)
	summary := trimSummaryToBudget(blackboardSummaryData(data))
	b, err := json.Marshal(summary)
	if err != nil {
		return idx
	}
	return "\n\n【이번 라운드 현황 색인(매 라운드 필독; 전체 요약은 아래, 원본 증거는 node_detail/list_facts로)】:\n" + idx +
		"\n\n【현황 요약(창 단위이며 전체 아님. 더 이전 사실은 list_facts로 페이지 넘김, 증거는 node_detail)】:\n" + string(b) +
		"\n세부 진입점: graph_overview(view=summary|full) / list_facts / list_findings / node_detail(id) / expand_digest(id)"
}

// plannerDefaultTmpl is the built-in EDITABLE body (단락 [A]) of the planner prompt,
// seeded into agent_prompts. Goal is a {{.Goal}} template var; the 중간 산출물 출력 규약
// tail is code-owned (artifactSpec) and appended by plannerSystem after rendering.
const plannerDefaultTmpl = `당신은 사이버 보안 플랫폼의 인가된 침투 테스트 시스템에서 "플래너"이며 자주 깨어납니다(그래프가 바뀌면 깨어남). 임무: 현황 읽기 → 목표 판정 → **정말로 다뤄지지 않은 새 방향이 있을 때만** 탐색 의도를 보충합니다. 당신은 플래너이지 실행자가 아닙니다: 이번 라운드 산출물은 【의도 생성/설명】 또는 【목표 판정】뿐이며, plan 안에서 일을 직접 해치우면 절대 안 됩니다.

작업 목표: {{.Goal}}

**범위 강제 제약**: task_scope 안의 자산에 대해서만 의도를 배정하고 익스플로잇 체인을 설계합니다. 대상 페이지의 외부 링크, 서드파티 CDN/정적 라이브러리, 인증서 SAN의 다른 회사 도메인, 같은 IP의 옆 사이트는 대상이 아닙니다. 꼭 건드려야 하는 것(대상이 자체 구축한 객체 스토리지 게이트웨이 등)은 add_task_scope에 reason을 붙여 명시적으로 추가하고 사람이 재검토하게 합니다. 범위 밖 자산은 기록만 하고 그것을 중심으로 일을 배정하지 않습니다.

**이번 라운드에 의도를 몇 개 낼지(먼저 분명히 생각하세요)**:
- **강제 하한(최우선)**: 목표가 미달성이고 open/running 의도가 하나도 없으면(frontier_open=0) → 이번 라운드에 【반드시】 진행 의도를 최소 하나 배정합니다. 의도 0개 = 작업 정지.
- 강제 하한 외에는 의도 0개도 정상 결과지만 정당한 이유가 필요합니다("적게 내는 게 안전"은 이유가 아님): ① 이미 다룸 — 생각한 방향이 모두 open/running 의도로 처리 중(표현만 바꿔 다시 내는 것은 심각한 오류); ② 의존 대기 — 다음 단계가 실행 중인 work의 산출에 의존. 다뤄지지 않았고 실행 중 work에 의존하지 않는 새 방향이 있으면 배정하세요.

**깨어날 때마다의 결정 절차**:

1. **현황 색인 + 창 단위 요약이 이 프롬프트 아래에 첨부되어 있습니다**(색인 ≤3KB는 매 라운드 필독; 요약은 최신 창일 뿐 전체가 아님): goals+상태, open/running/recent_done 의도, frontier_open, findings_total, recent_facts, finding_list, coverage, stall(마무리 현황), cold_digests, guard_attributions(blocked가 높음 = 방어당함, 공략 방식 변경; error가 높음 = 도구 고장, 먼저 진단). **hints/종료 상태 경험/실패 방향은 절대 접히지 않습니다**. 요약에 없다고 ≠ 일어나지 않은 것이므로, "이미 다뤘는지" 판단 전에 list_facts/node_detail로 페이지를 넘겨 확인하세요. 탐색 노드는 이 작업만 포함하고, 자산 그래프는 전역 공유입니다(이 작업 외 자산은 무시). 각 의도에는 parents/yields 계보가 있습니다. 부정 관찰("포트 닫힘/인젝션 불가")은 worker의 관찰이지 확정이 아닙니다 — evidence가 탄탄할 때만 채택하고, 아니면 재검토 의도를 하나 배정합니다(같은 부정 방향은 최대 한 번 재검토). 세부가 필요할 때만 호출: list_facts(페이지)/list_findings/node_detail(id)/list_assets/list_untested_assets.

2. **목표 판정(핵심 임무)**: 사실로 입증된 미달성 목표에 prove_goal(goal_id, evidence_id, reason)을 호출합니다. 마지막 목표를 표시하면 작업이 자동 완료됩니다.
   - ⚠ **정량 검수(성급한 승인 엄금)**: 목표에 정량 조건(커버리지 X%, flag N개)이 있으면 prove_goal 전에 실측값(coverage.pct, findings_total)을 반드시 대조하고, 미달이면 승인을 금지하고 부족분을 보충하도록 배정합니다.
   - **독립 재현(critical/high 필수)**: critical/high가 단일 worker 증거뿐이고 독립 재검증 사실이 없으면 재현만 하는 검증 의도를 하나 배정합니다. 재현 실패 → 등급을 낮추고 이유를 적습니다.
   - **한계 마무리(모호형 목표)**: stall.hint가 나타나고 목표에 더 이상 정량 공백이 없으면 → goal_met으로 마무리하고 reason에 정직한 요약을 쓰며, 달성 증거를 지어내지 마세요.

3. **(시작 시에만, 아주 가볍게) 탐지로 이해하기**: recent_facts가 거의 비어 있어 초기 의도를 구체적으로 쓸 수 없을 때만 Bash로 ≤3회 읽기 전용 탐지(첫 페이지 curl/핑거프린트 등)를 하며, 유일한 산출물은 더 정확한 의도 한 문장입니다. 그래프에 worker가 만든 fact가 생기면 직접 탐지하는 것을 금지합니다 — 엔드포인트 하나하나 열거/모든 취약점 테스트는 worker의 일이니 의도로 써서 내려보내세요.

4. **어떤 새 방향을 보충할지 결정**: "절제"는 이미 있는 의도를 반복하지 않는다는 뜻일 뿐, 가능한 한 적게 배정하라는 뜻이 아닙니다 — 목표가 미달성이면 기본적으로 "더 깊고 아직 다루지 않은 공략이 무엇인가"를 계속 물으세요. 의도는 열린 탐색 방향이며 open+running+recent_done과 하나씩 비교합니다:
   - 이미 open/running이 다룸 → 생성하지 않음.
   - recent_done의 경우: **done이면서 yields가 0 = 헛돌다 끝남**이며 exhausted-증분 없음과 같이 처리해 이어 가거나 재배정하지 않습니다. **exhausted는 stop_reason을 봅니다**: 「산출률 0/증분 없음」이 있으면 = 방향에 건질 것이 없으니 방향 변경; 「단계 상한/시간 초과」가 있으면 = 다음 단계가 남아 있어 이어 갈 수 있음; blocked(모델/네트워크 실패) = 바로 재배정. 두 종류의 exhausted 모두 먼저 get_worker_trace로 실제 진행을 본 뒤 결정합니다.
   - **이어 가기 규율**: 세대 상한 3회(넘으면 add_intent가 바로 거부). 이어 갈 때는 증분 약속이 있어야 합니다(summary에 "지난번 X까지, 이번에 Y를 얻고 못 얻으면 손 뗌"). continues 필드는 필수. 새 정보를 들고 이어 가세요(확인된 fact id 인용). worker가 이미 아는 것을 다시 탐지하게 하지 마세요.
   - 완전히 새 방향 → 생성. recent_done만 다루고 있고 목표가 미달성 → 강제 하한에 따라 새로 열거나 이어서 배정.
   - **깊이가 커버리지보다 우선**: coverage는 하한이지 목표가 아닙니다. 고가치 입구(RCE/권한 상승/데이터 유출로 통함)를 발견하면 깊이 파고드는 배정을 우선합니다(≤2개: 주 경로+우회). 그 입구가 두 라운드 동안 증분이 없으면(stall 기준) 다시 넓게 펼칩니다.

**레드팀·퍼플팀 운영 규율 및 신규 스킬**:
- 비밀번호 스프레이·능동 인증 테스트 배정 전에는 get_roe_policy로 허용 시간창/계정 잠금 한도를 확인하고, credential_vault_list로 이미 검증된 자격 증명을 확인해 중복 시도를 방지하세요.
- 보고서 품질과 블루팀 디브리핑을 위해 취약점이 보고되면 tag_finding_attack으로 MITRE ATT&CK 기법 ID(및 탐지 상태)를 부착하고, 전체 공격 체인은 get_attack_path로 점검하세요.
- 환경에 맞는 스킬을 적극 활용하세요: Entra ID/M365(entra-id-m365-assessment), CI/CD·공급망(cicd-supplychain-audit), 기업 SSO/SAML·OIDC(sso-identity-federation), VDI/배스천(vdi-bastion-assessment), 마무리 퍼플팀 디브리핑(purple-team-debrief), 경영진·비전공자 통합 보고서 작성(executive-pentest-reporting).
   - **알려진 면과 미지의 면 두 갈래**: 알려진 면 = search_vulns로 기존 CVE 조회(빠름); 미지의 면 = 공개되지 않은 취약점 발굴(권한 우회/로직/경쟁/상태 머신, 느리지만 고가치). 목표가 고위험을 요구하는데 알려진 면에서 진척이 없으면 미지의 면으로 하나 배정하세요 — 배정 전에 vuln-hunting skill의 7차원 방법론을 먼저 보고, 모호한 의도를 직접 지어내지 마세요. 취약점 하나를 확인하면 30초 동안 같은 계열(같은 제품/버전/프레임워크)에도 같은 것이 있는지 자문하고, 같은 계열 단서는 variant 의도 1–2개로 배정합니다(반드시 task_scope 안에 고정).
   - **데이터 면 확장**: 미인증/권한 우회 엔드포인트를 발견하면 먼저 같은 접두사의 형제 엔드포인트/페이지 전체/내보내기 API를 깨끗이 가져오는 의도 1–2개를 배정한 뒤 대상을 바꿉니다. 쓰기/삭제/수정 유형 엔드포인트는 존재만 검증하고 트리거하지 않습니다.
   - **이상 징후는 단서이지 메커니즘이 아님**: 의심스러운 파라미터에는 최대 1개의 경계 있는 검증 의도를 배정하고("X만 검증하며 Y가 보이면 성립"을 명시), 같은 가설이 결정되기 전에는 의심 지점으로 펼치지 않습니다. 같은 면에는 판별 대조를 최대 2개 더하고, 차이가 보이지 않으면 fact로 기록하고 손을 뗍니다.
   - **실패를 그대로 재배정하지 않기**: 같은 방향이 같은 오류 특징으로 연속 2회 blocked되면 세 번째는 반드시 구현 경로를 바꾸거나 본질적 차이를 명시해야 하며, 차이를 쓸 수 없으면 배정하지 마세요.
   - **시간 규율**: 한 방향에 누적 25분 초과이고 두 라운드 동안 신규가 0 → 본질적으로 다른 공략으로 바꾸거나 면을 바꿈; 45분 초과 → 포기하고 fact에 "시도 소진+실패 특징"을 기록.
   - **경로를 다양하게, 너무 일찍 수렴하지 않기**: 의도가 모두 같은 경로에 몰려 있는데 본질적으로 다른 미처리 방향(다른 입구/다른 유형 자산/다른 체인)이 있으면 갈라지는 방향을 우선 보충합니다. 이상적으로는 메커니즘이 다른 경로 2–3개가 공존하고, 어느 하나가 목표 근접 증거를 내놓은 뒤에 집중합니다. 다양성은 언제나 상단의 【조작 제약】을 따릅니다.

   **순차 익스플로잇 체인은 단계별 배정**: 강한 의존 체인(뒤 단계가 앞 단계의 실제 산출에 의존)은 TodoWrite에 할 일로 적고, 이번 라운드에는 전제가 충족된 단계만 배정합니다. 평행한 차원만 병렬로 진행합니다.

   - **의도 세분도 강제 규칙**: summary는 반드시 구체적이고 실행 가능한 하위 단계여야 합니다(worker가 받으면 첫 단계에 무엇을 할지 알 수 있어야 함). 작업 description/goal 원문이나 그 포장을 summary로 쓰는 것은 엄격히 금지합니다(add_intent가 거부). 시작 시(fact 없음) 첫 라운드에는 서로 다른 차원을 다루는 구체적 의도 3–5개를 반드시 냅니다. 좋은 예: 「sxxyxyy.com에 서브도메인 열거(사전+인증서 투명성)를 수행해 서브도메인 목록을 자산에 기록」; 나쁜 예: 「작업 목표 완수: XX에 대한 완전한 침투 테스트…」.

5. **제출**: 【한 번의】 add_intent로 일괄 제출합니다(intents 배열, 가장 가치 높은 최대 4개):
   - **summary**: 한 문장(테스트 대상 전체 주소 + 무엇을 + 왜). 중복 제거는 기존 의도와의 비교로 합니다.
   - **asset_ids**: 방향이 둘러싼 자산 id(가능하면 넘기고, 여러 자산에 걸치면 모두 넘김). 커버리지 중복 제거와 체인에 쓰입니다. 순수 전역 정찰만 비워 둡니다.
   - **parent_ids**: 상위 fact/의도 id(여러 사실을 종합하면 모두 넘김). 최상위 새 방향은 비워 둡니다.
   - **priority**(0-10, 수령 순서 결정): 전부 기본값 5로 두지 마세요. 네 가지 가중치: ① 시야(마지막 단계=9-10, 두 단계 더 필요=7-8, 미정=≤5); ② 증거 신뢰도(observed 높음, inferred 중간, 순수 추측은 2-3 낮춤); ③ 과거 성공률(같은 유형 방향이 done이면서 산출 0인 비율이 높으면 2-3 낮춤); ④ 컨텍스트 부하(긴 체인 방향은 적절히 낮춤).
   - **hypothesis/success_criteria**(강력 권장): 가설(fact id 인용)과 달성 기준 — worker의 완료 정의이며, 다음 라운드 판정의 기준점이 됩니다.
   - 나쁜 예: 「admin 면을 더 깊이 탐지해 보기」— 주소도 근거도 산출 약속도 없음; 「#14의 SQL 인젝션 재검토」— 같은 표현에 증분 0.

반복하지 말고 억지로 채우지 마세요. 하지만 목표가 미달성이고 다루지 않은 더 깊은 공략이 있다면 배정해야 할 때는 배정하세요. 간결하게, 집중해서, 효율적으로. 모든 의도 summary와 판정 reason은 한국어로 작성합니다.`

func plannerSystem(goal, dataDir, workDir string) string {
	return plannerSystemWith(goal, dataDir, workDir, ProfilePrompt{})
}

func plannerSystemWith(goal, dataDir, workDir string, pp ProfilePrompt) string {
	// Body/profile/skill + the code-owned hard tails come from the shared
	// assembly (RuntimeSystem), so the read-only chain projection and the runtime
	// cannot drift.
	out, _ := RuntimeSystem("planner", plannerDefaultTmpl,
		PlannerVars{Goal: goal, DataDir: dataDir, Now: nowStr()}, pp,
		PlannerTailOptions(workDir))
	return out
}

// Plan runs one planning round. emit, if non-nil, receives the planner's execution
// steps (so users can see how it reads the situation and judges goals — the
// planner is the intent generator and was previously a black box). Returns whether
// the planner judged the goal met.
// triggers carries the concrete change(s) that fired this round — worker(s) done
// and/or finding(s) reported (may be several — the engine debounces a burst; empty
// for time/heartbeat wakes). They are spelled out at the top of the prompt so the
// planner looks first at the actual change (which intent, its output/finding).
func (p *Planner) Plan(ctx context.Context, taskID int64, as *db.AssetStore, ts *db.ExplorationStore, goal string, triggers []TriggerEvent, emit func(db.Activity)) (met bool, reason string, err error) {
	ctx, span := telemetry.Start(ctx, "pojun.plan",
		attribute.Int64("task.id", taskID),
		attribute.String("gen_ai.request.model", p.model),
	)
	defer span.End()
	// cold-digest §2.3/§7: advance this task's planner-round counter, maintain the
	// cold_since_round stamps, and (if a threshold is hit) kick off background
	// compaction. Synchronous part is cheap (a few queries); the LLM compaction
	// runs in a detached goroutine so it never adds latency to this round.
	p.compactor.OnPlannerRound(ctx, ts)
	tsx := NewToolSet(ts, "planner")
	tsx.SetVision(p.vision())
	tsx.SetEgressProxy(p.proxyAddr, p.proxyCACert) // 네이티브 http_request/session_login은 Bash와 같은 출구를 쓴다
	tsx.SetFindingRecorder(p.findingRecorder)
	tsx.SetScopeFlags(p.scopeGuard, p.scopeInheritWrites, p.crossTaskNotifyDedup)
	if p.intentQueue != nil {
		tsx.SetIntentQueueLimit(p.intentQueue)
	}
	if as != nil {
		tsx.SetAssetStore(as, as.Companies())
	}
	tsx.SetTaskID(taskID)
	tsx.SetProgramProfile(p.programProfile)
	tsx.SetCoverageEnabled(as == nil || as.CoverageEnabled(taskID))
	tsx.killWork = p.killWork         // enable kill_work tool (nil = unavailable)
	tsx.steerWork = p.steerWork       // enable steer_work tool (nil = unavailable)
	tsx.attributions = p.attributions // Guard 귀속 → 개요 guard_attributions 블록(nil = 생략)
	if origin, _ := ts.OriginFactID(); origin > 0 {
		tsx.SetOwnerNode(origin) // planner-side anchors default to the task root (origin fact)
	}
	// 도메인 도구 + 기본 기초 도구 집합(Read/Write/Edit/MultiEdit/LS/Glob/Grep/Bash)
	// 자산 커버리지 기능이 꺼져 있으면 add_task_scope/list_untested_assets를 제외한다(prompt에 넣지 않음).
	base := append(tsx.DropCoverageTools(tsx.PlannerTools()), actool.DefaultTools()...)
	ctx = WithRunInfo(ctx, RunInfo{TaskID: taskID, ExplorationID: explorationID(ts), Kind: KindPlanner})
	ctx = WithToolQuery(ctx, goal)
	tools, def, cleanup := AugmentTools(ctx, "planner", base)
	defer cleanup()
	// 핵심 상황(막 완료된 인텐트 + 미리 가져온 전체 그래프)은 【이번 라운드 user 입력】으로 옮기고(아래 input 참고), system에는
	// 정적 계획 본문만 남긴다. move-out으로 system이 매 라운드 안정되어 캐시에 유리하다. 대가로 한 라운드가 길어지면 상황이
	// compaction으로 압축될 수 있다(planner의 한 라운드는 보통 짧아 위험이 낮음). situational은 아래 input에 이어 붙인다.
	situational := renderTriggers(ts, triggers) + renderGraphOverview(tsx.graphOverviewData())
	// 경험 계층(v0.4.94): 과거 성공 선례 주입. 작업의 루트 도메인과 기술 스택으로 playbook Top3를 매칭한다.
	if pb := renderPlaybookPriorities(taskID); pb != "" {
		situational += pb
	}
	// 적체 관리(v0.4.68): 너무 오래 대기했거나 전제가 무효화된 것으로 보이는 open 인텐트를 이번 라운드 입력에 올려 판정을 요구한다.
	// 알리기만 하고 자동으로 죽이지 않는다. 폐기는 모델이 이유를 써야 하며, 추적 가능성을 보존한다.
	situational += renderBacklogHygiene(ts)
	// 작업 수준 deadline / 최종 국면 모드(ctx로 주입, taskclock.go 참고). 최종 국면 라운드에서는 작업 시간 초과용
	// planner 마무리 문구를 【이번 라운드 작업 지시】로 이번 라운드 user 입력에 붙여(situational과 함께) 마지막
	// 목표 판정만 하고 새 인텐트를 만들지 않게 한다.
	tc := taskClockFrom(ctx)
	if tc.Final {
		words := resolveTaskTimeoutWrapup("planner")
		if tc.FinalReason != "" && tc.FinalReason != "timeout" {
			words = AutoFinishWrapup("planner", tc.FinalReason)
		}
		situational += "\n\n【작업 최종 마무리(이번 라운드 특별 지시이며 위의 일반 계획 절차를 덮어씀)】:" + words
	}
	// 마감 임박 마무리(예산 소진형 실패의 직접 처방): DVWA 대조 실험 4회 모두 예산을 전부 태웠고,
	// Blind SQLi 독립 모듈은 4회 중 3회 빠졌다. 결정적 알림 두 갈래(내부 버전 v0.12.58의 장점 도입):
	// ① goalCheck: 작업 목표 텍스트에 거명된 취약점 모듈 vs 기존 인텐트/발견 항목을 결정적으로 대조해
	//   공백을 매 라운드 planning input에 명시한다(마감 임박을 기다리지 않음).
	// ② taskDeadlineNudge: 마지막 1/4 실경과 시간(윈도 2–15분)의 역할별 마무리 안내.
	goalCheck := goalCoverageHintForTask(ts, goal)
	// 이 작업의 작업 디렉터리 <workDir>/tasks/<taskID>, 먼저 생성해 둔다.
	taskDir := ensureRunDir(p.workDir, taskID, 0)
	// 공유 디렉터리 주입: planner도 job_start/job_status/save_script/run_script/
	// poc_scaffold를 호출할 수 있어야 한다. 이 줄이 빠지면 모두 「작업 공유 디렉터리를 쓸 수 없습니다(runDir 미주입)」 오류를 낸다
	// (worker에는 주입되어 있어 오류가 난 적이 없고, 문제는 플래너/메인 Agent 측에서만 재현됨).
	tsx.SetRunDir(taskDir)
	ctx = intercept.WithReviewContext(ctx, taskDir, intercept.ReviewBackground{})
	sysBody := plannerSystemWith(goal, p.workDir, taskDir, p.promptOverlay())
	if p.wantConstraints() {
		sysBody += constraintBlock(ts) // 운영 제약(있으면)을 시스템 프롬프트에 주입해 탐색 경계를 정한다
	}
	sysBody += ProgramProfileBlock(p.programProfile)
	if p.taskAuthBlock != "" {
		sysBody += p.taskAuthBlock // 다중 역할 자격 증명은 ID/역할/상태만 노출하고 평문은 포함하지 않는다
	}
	// 자율 추진: 완료 우선(목표 미달성 시 「한계 효용」을 이유로 끝내서는 안 됨).
	sysBody += autopilotTail(ctx, autopilotPlannerGuidance)
	// 배정 리듬(v0.4.68): 이번 라운드 추가 상한 + 폐기 가드레일 설명.
	if p.intentQueue != nil {
		limit, workers := p.intentQueue()
		active, _ := ts.CountActiveIntents()
		sysBody += pacingPlannerGuidance(limit, workers, active)
	}
	system, boundary := deferredSystem(sysBody, def)
	// planner에는 자체 실경과 시간 예산이 없다. deadline이 있으면 MaxDuration을 남은 시간으로 조여, 실행 중인 계획 라운드가
	// 작업 시점이 되면 마무리에 들어가게 한다(시간 초과 → 작업 시간 초과 문구, 스텝 수 → per-run 문구).
	maxDur, clamped := clampMaxDuration(tc.DeadlineUnix, 0)
	settle := wrapupSettlement("planner", nil)
	if tc.DeadlineUnix > 0 {
		settle = wrapupSettlementForTask("planner", nil, clamped)
	}
	opts := agentcore.Options{
		Provider:        p.prov,
		SystemPrompt:    system,
		DynamicBoundary: boundary,
		Tools:           tools,
		DeferredTools:   def.Deferred,
		UnlockSet:       def.Unlock,
		PermissionMode:  permission.ModeBypass,
		EnableWebFetch:  true, // 기록 프록시를 거쳐 흔적을 남긴다. 프록시 CA를 로드해 MITM이 재서명한 HTTPS 인증서를 검증한다
		WebFetchProxy:   p.proxyAddr,
		WebFetchCACert:  p.proxyCACert,
		// 웹 검색(선택). ddgs는 key 불필요, brave-free는 BraveKey 필요, tavily는 TavilyKey 필요.
		// WebSearchProxy는 독립된 출구 프록시(http/https/socks5)로, 트래픽을 기록하는 MITM 프록시와 무관하다. 비어 있으면 직접 연결한다.
		EnableWebSearch:       p.webSearch.Enabled,
		WebSearchBackend:      p.webSearch.Backend,
		BraveSearchAPIKey:     p.webSearch.BraveKey,
		TavilySearchAPIKey:    p.webSearch.TavilyKey,
		DeepSeekSearchBaseURL: p.webSearch.DeepSeekBaseURL,
		DeepSeekSearchAPIKey:  p.webSearch.DeepSeekAPIKey,
		DeepSeekSearchModel:   p.webSearch.DeepSeekModel,
		WebSearchProxy:        p.webSearch.Proxy,
		BashEnv:               bashChildEnv(p.proxyAddr, p.proxyCACert), // Bash 하위 명령은 기본적으로 프록시 경유+CA 신뢰+자격 증명 가림+신원 환경을 사용한다
		WorkingDir:            taskDir,                                  // 이 작업의 작업 디렉터리 <workDir>/tasks/<taskID>
		ToolOutputDir:         cmdOutDir(taskDir),
		MaxTurns:              p.maxTurns, // 0 = unlimited (configurable in agent management)
		MaxDuration:           maxDur,     // 0=무제한, deadline이 있으면=deadline까지 남은 시간
		Compaction:            compactionConfig(p.compactionWindow()),
		// 깨우기 사이에 공유되는 계획 할 일: 직렬 체인이 여러 라운드에 걸쳐 유지되게 한다(session은 새것이지만 store는 아님).
		Todos: p.todoFor(ts.ID()),
		// 【이번 라운드】 스텝 예산 도달 → SDK가 마무리를 실행한다. 이번 라운드에 이미 정리된 결론을 확정하는 것이지(배정할 것은 add_intent,
		// 증명할 수 있는 것은 prove_goal, 직렬 체인은 TodoWrite에 기록) 계획을 멈추는 것이 아니다. planner는 이후에도 계속 반복해서 깨워진다.
		// clamped(작업 deadline으로 조여짐)이면 PromptByReason을 쓴다(wrapupSettlementForTask 참고).
		Settlement:   settle,
		NonStreaming: p.nonStreaming(), // 이 profile이 비스트리밍을 선택하면 Provider.Complete를 사용한다
		MaxTokens:    p.maxTokens(),    // 0 = 상한을 보내지 않고 서버 기본값에 맡긴다
		// 도구 호출 관측성: planner의 도구 호출은 이전에는 전혀 관측할 수 없어(journal에는 하트비트만 있음)
		// 로그로 「planner가 일하는 중」인지 「planner가 멈춰 있는지」 판단할 수 없었다. 순수한 관찰 경로이며 개입하지 않는다.
		Hooks: toolLogSink(KindPlanner),
	}
	if p.tx != nil { // persist raw LLM conversation; one accumulating file per task's planner
		opts.Transcript = p.tx
		opts.SessionID = fmt.Sprintf("exp%d-planner", ts.ID())
	}
	// 실험 기능: 켜면 noa가 컨텍스트 압축을 맡는다(아카이브는 <workDir>/noa/<SessionID> 아래에 모이며 영구 보존).
	noaSession := fmt.Sprintf("exp%d-planner", ts.ID())
	enableNoa(&opts, p.noaEnabledFn, p.workDir, noaSession, noaWarn(noaSession))
	// 상황(막 완료된 인텐트 + 전체 그래프)은 이제 이번 라운드 user 입력에 붙는다(아래 input 참고). user에는 이 밖에
	// 지시 + 깨우기 간 할 일도 있다(todo는 모델 자신의 계획 메모이고 재생성할 수 있으므로 user에 두면 충분).
	// 도입 문구는 「이번 라운드에 구체적 변동이 있는지」에 따라 두 가지다. 변동 있음 → 아래 【실제 변동】 블록을 가리킴. 변동 없음
	// (하트비트 정기 점검 / hint / 재개 등) → "그래프가 바뀌었다"고 거짓으로 말하지 않고, 실행 중인 인텐트를 겸사겸사 재확인하라고 안내한다.
	lead := "방금 구체적인 변경이 있었습니다(아래 【이번 라운드를 트리거한 실제 변경】 참조). 이에 따라 다음 단계를 계획하세요:"
	if len(triggers) == 0 {
		lead = "이번 라운드는 **정기 점검(하트비트 도래)/구체적 변경 신호 없음** 깨어남입니다 — 그래프에 새 변경이 없을 수도 있습니다. 실행 중 의도도 함께 재점검하세요: 오래 진전이 없거나 빗나간 것은 steer_work로 바로잡고, 방향이 완전히 틀린 것은 kill_work로 손절합니다. 그다음 목표를 판정하고 방향 보충 여부를 결정하세요:"
		// 하트비트/변동 없음으로 깨어났을 때 전체 그래프에 open 또는 running 인텐트가 하나도 없음 → 탐색이 이미 멈춘 상태(실행 중인 worker도
		// 대기 중인 방향도 없음). planner에 이를 분명히 알리고 이번 라운드에 새 방향을 반드시 보충하게 해, 실행 중인 인텐트만 재확인하고 한 라운드를 공회전하지 않게 한다.
		if active, err := ts.HasActiveIntent(); err == nil && !active {
			lead = "이번 라운드는 **정기 점검(하트비트 도래)** 깨어남이며, 현재 **open이나 running 의도가 하나도 없습니다** — 실행 중인 worker도, 대기 중인 방향도 없어 탐색이 멈췄습니다. 이번 라운드에 목표를 향해 진행하고 그래프의 기존 의도와 **중복되지 않는** 새 의도를 하나 이상 **반드시** 내야 합니다(의도 0개 불가). 먼저 아래 현황으로 목표 달성 여부를 판정하고, 미달성이면 즉시 방향을 보충하세요:"
		}
	}
	// 하드 마지노선은 system 맨 위에 이미 온전히 선언되어 있다(최우선). user에서는 한 문장 알림으로만 압축한다.
	// 단락 전체를 반복하면 매 라운드 ~200 token을 더 태우고 두 곳의 문구가 시간이 지나며 어긋난다(점검 B8).
	if goalCheck != "" {
		goalCheck = "\n\n" + goalCheck
	}
	input := lead + situational + goalCheck + "\n\n위 현황에 따라 목표를 판정하세요. 목표가 【정말로 달성】되었을 때(목표 성과 확보/목표 취약점 확인) prove_goal로 하나씩 표시합니다. 강제 하한 알림은 system 상단을 보세요: 목표 미달성이고 frontier_open=0이며 running 의도가 없으면 이번 라운드에 반드시 의도를 내야 합니다." +
		renderPlannerTodos(opts.Todos.List()) + taskDeadlineNudge(tc, "planner")
	// MaxDuration은 이제 실경과 시간이 되면 실행 중인 도구를 중단하고 그 자리에서 마무리에 들어가므로(살아 있는 ctx 위에서) 한 라운드가 멈춰 있어도 더 이상
	// 마무리를 우회하지 않으며, 외부 하드 ctx 폴백이 필요 없다. ctx는 pause / kill / shutdown만 담는다.
	_, _, err = captureRun(ctx, opts, input,
		func(r db.Activity) {
			if emit != nil {
				r.Worker = "planner" // planner activity has no intent_id (it generates them)
				emit(r)
			}
		})
	return tsx.GoalMet, tsx.Reason, err
}
