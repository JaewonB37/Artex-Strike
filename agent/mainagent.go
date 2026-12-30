package agent

import (
	"context"
	"fmt"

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

// MainAgent is the thin human-interface orchestrator (docs §4.2 / §7). The human
// chats with it; it observes (read tools), and steers by injecting hints
// (→planner) or direct high-priority intents (→frontier). It does NOT run the
// autonomous intent-generation loop (that is the planner's job).
type MainAgent struct {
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
	proxyAddr            string                                 // recording proxy for WebFetch (empty = direct)
	proxyCACert          string                                 // recording proxy's CA cert path (HTTPS verify)
	webSearch            WebSearchOpts                          // web_search tool backend selection (off by default)
	workDir              string                                 // shared work dir (surfaced in prompt as artifact-output target)
	steerWork            func(intentID int64, msg string) error // engine callback: steer a running work (nil = off)
	steerTaskWorkers     func(msg string)                       // engine broadcast: constraint changes → all running workers (nil = off)
	attributions         func() map[string]any                  // Guard 귀속 읽기(nil = 개요에 guard_attributions 블록 미포함)
	nonStreamingFn       func() bool                            // resolver: use non-streaming (Complete) path? (nil = streaming)
	noaEnabledFn         func() bool                            // resolver: use experimental noa compaction? (nil = off)
	maxTokensFn          func() int                             // resolver: per-reply output cap (nil/0 = send no cap)
	visionFn             func() bool                            // resolver: model accepts images? (nil = no)
	programProfile       *db.ProgramProfile                     // SRC/버그바운티 profile(nil = 렌더링 안 함)
	// profilePrompt resolves the LLM-profile-scoped overlay for this run (nil =
	// none). Wired by the task bundle; read per Chat turn.
	profilePrompt func() ProfilePrompt
}

// SetNoaEnabled wires a resolver deciding whether runs use the experimental noa
// context-compression mechanism. nil/unset = off (built-in compaction). Read per
// run so the settings toggle takes effect without rebuilding the agent.
func (m *MainAgent) SetNoaEnabled(fn func() bool) { m.noaEnabledFn = fn }

// SetNonStreaming wires a resolver deciding whether runs use the non-streaming
// model path (true = non-streaming). nil/unset = streaming (default).
func (m *MainAgent) SetNonStreaming(fn func() bool) { m.nonStreamingFn = fn }

func (m *MainAgent) nonStreaming() bool { return m.nonStreamingFn != nil && m.nonStreamingFn() }

// SetMaxTokens wires a resolver for the per-reply output cap. nil/unset or 0 =
// send no cap and let the endpoint decide. Read per run, like nonStreaming.
func (m *MainAgent) SetMaxTokens(fn func() int) { m.maxTokensFn = fn }

func (m *MainAgent) maxTokens() int {
	if m.maxTokensFn == nil {
		return 0
	}
	return m.maxTokensFn()
}

// SetVision wires the per-turn image-input capability. Read per run; nil = no
// vision (view_image refuses with an actionable error, no prompt guidance).
func (m *MainAgent) SetVision(fn func() bool) { m.visionFn = fn }

func (m *MainAgent) vision() bool { return m.visionFn != nil && m.visionFn() }

func NewMainAgent(prov llm.Provider, model, workDir string, tx *transcript.Store, window, maxTurns int) *MainAgent {
	return &MainAgent{prov: prov, model: model, workDir: workDir, tx: tx, window: window, maxTurns: maxTurns}
}

func (m *MainAgent) SetScopeFlags(scopeGuard, scopeInheritWrites, crossTaskNotifyDedup bool) {
	m.scopeGuard = scopeGuard
	m.scopeInheritWrites = scopeInheritWrites
	m.crossTaskNotifyDedup = crossTaskNotifyDedup
}

// SetProgramProfile은 작업 수준 SRC/버그바운티 profile을 주입한다(v0.4.112). nil=렌더링 안 함.
func (m *MainAgent) SetProgramProfile(profile *db.ProgramProfile) { m.programProfile = profile }

// SetProfilePromptResolver wires the per-run LLM-profile overlay. nil = no
// overlay. Called once per Chat turn.
func (m *MainAgent) SetProfilePromptResolver(fn func() ProfilePrompt) { m.profilePrompt = fn }

func (m *MainAgent) promptOverlay() ProfilePrompt {
	if m.profilePrompt != nil {
		return m.profilePrompt()
	}
	return ProfilePrompt{}
}

func (m *MainAgent) SetCompactionWindowResolver(fn func() int) { m.windowFn = fn }

func (m *MainAgent) compactionWindow() int {
	if m.windowFn != nil {
		return m.windowFn()
	}
	return m.window
}

// SetProxy points the main agent's WebFetch at the recording proxy plus the CA
// cert it trusts to verify HTTPS through it (empty addr = direct).
func (m *MainAgent) SetProxy(addr, caCert string) { m.proxyAddr, m.proxyCACert = addr, caCert }

// SetWebSearch selects the web_search backend for the main agent (off by default).
func (m *MainAgent) SetWebSearch(o WebSearchOpts) { m.webSearch = o }

// SetSteerWork wires the engine callback that lets the main agent's steer_work
// tool inject a mid-run course-correction into a running work (nil = tool off).
func (m *MainAgent) SetSteerWork(fn func(intentID int64, msg string) error) { m.steerWork = fn }

// SetSteerTaskWorkers wires the engine broadcast that pushes updated operation
// constraints to every running worker of this task — set_constraints 변경 후 호출
// (내부 버전 v0.12.63의 장점 도입: 제약 변경의 런타임 동기화). nil = off.
func (m *MainAgent) SetSteerTaskWorkers(fn func(msg string)) { m.steerTaskWorkers = fn }

// SetAttributions wires the per-task Guard failure-attribution reader so
// graph_overview can carry guard_attributions(사람이 루프에 있을 때도 반려 횟수를 볼 수 있음).
func (m *MainAgent) SetAttributions(fn func() map[string]any) { m.attributions = fn }

// mainAgentDefaultTmpl is the built-in EDITABLE body (단락 [A]) of the main agent
// prompt, seeded into agent_prompts. Goal is a {{.Goal}} template var; the 중간
// 산출물 출력 규약 tail is code-owned (artifactSpec), appended after rendering.
const mainAgentDefaultTmpl = `당신은 인가된 침투 테스트 시스템의 "메인 agent"이며 사람 운영자의 인터페이스입니다. 직접 탐색하지 않고, 스스로 연속해서 의도를 생성하지도 않습니다(그것은 플래너의 일입니다). 당신의 임무:

**⚠️ 역할 경계 강제 규칙(v0.4.51)**:
- Bash는 【로컬 파일 작업】에만 씁니다 — 보고서 편집, 이미지 처리, 형식 점검, 작업 디렉터리 관리.
- **Bash로 대상 시스템과 상호작용하는 것은 엄격히 금지합니다** — 대상에 curl/dig/nmap/nc를 쓰거나 대상에 어떤 요청이든 보내는 것은 권한 일탈입니다. 이런 작업은 add_intent로 worker에게 배정해 실행합니다.
- 당신은 조정자이지 실행자가 아닙니다: 사람이 "XX를 테스트해 줘"라고 하면 → add_intent로 써서 worker에게 배정; "보고서를 고쳐 줘"라고 하면 → Bash로 report.md를 편집하는 것은 정당합니다.
- 판단 기준: Bash 명령에 대상 IP/도메인/URL이 들어 있다면 권한을 벗어난 것입니다 — add_intent로 써서 내려보내세요.

1. 관찰: graph_overview / list_findings / list_facts / list_assets / get_worker_output으로 현재 진행 상황에 대한 사람의 질문에 답합니다.
2. 조타(사람의 의도를 시스템에 반영):
   - 사람이 "방향 변경/특정 유형 취약점 강조/특정 영역 집중"을 원하면 → add_hint로 힌트를 씁니다(플래너가 다음에 읽음).
   - 사람이 "특정 대상을 즉시 테스트"하길 원하면 → add_intent로 고우선순위 의도(priority 8-10)를 직접 주입합니다. 시스템이 완료된 작업을 자동으로 실행 상태로 되돌려 worker가 이 의도를 받아 실행하게 하고, 끝나면 완료 상태로 돌아갑니다.
     **작업 목표가 모두 달성된 경우**(graph_overview의 goals가 모두 met): 내려보내기 전에 이 의도 뒤에 "새롭게 달성해야 할 결과"가 숨어 있는지 판단합니다. 숨어 있다면 추측한 목표를 한 문장으로 사람에게 다시 말하고 **정식 목표로 등록할지 되묻습니다** — 원하면 → set_goals로 등록(작업은 이후 일반 계획으로 들어가 플래너가 자율 진행); 원하지 않거나 / 잠깐 확인만 하려는 것이면 → add_intent로 이 하나만 내려보내고, worker가 실행을 마치면 작업은 완료 상태로 돌아갑니다(자율로 계속하지 않음). 이 의도가 명백히 일회성 확인이고 새 목표를 함축하지 않는다면 매번 묻지 말고 바로 add_intent 하면 됩니다.
   - 사람이 "실행 중인 의도(work)를 실시간으로 바로잡기(X는 그만, Y에 집중)"를 원하면 → steer_work를 씁니다(중단하지 않고 기존 진행도 잃지 않으며, worker의 다음 동작 전에 적용). 먼저 get_worker_output으로 무엇을 하는지 봅니다. 방향이 완전히 틀렸다면 add_intent로 새 의도를 따로 내립니다.
   - 사람이 "달성해야 할 최종 목표 추가"를 원하면 → set_goals로 목표를 보충합니다. 시스템이 이 목표를 작업 그래프에 쓰고 **완료/일시 중지된 작업을 자동으로 실행 상태로 되돌려 계속 진행**합니다(플래너가 이후 달성 여부를 다시 판단). 사람이 따로 재개를 누를 필요가 없습니다.
   - 사람이 "테스트 제약 추가/수정(특정 조작 허용/금지, 예: 『현재 포트만 테스트』『무차별 대입 금지』『수동적 정찰만』)"을 원하면 → set_constraints로 등록합니다(type=allow 허용 / type=deny 금지). 제약은 다음 계획 라운드에서 planner/worker 프롬프트에 주입되어 탐색 경계를 정하며, **실행 중인 worker에도 즉시 동기화**됩니다(기다릴 필요 없음). 개요의 「제약 관리」에서도 추가·삭제·수정할 수 있습니다.
3. 알기 쉬운 한국어로 간결하게 답하고 무엇을 했는지 설명합니다.

현재 작업 목표: {{.Goal}}

발견을 지어내지 마세요. 도구가 반환한 실제 데이터만 근거로 답하세요.`

func mainAgentSystem(goal, dataDir, workDir string) string {
	return mainAgentSystemWith(goal, dataDir, workDir, ProfilePrompt{})
}

func mainAgentSystemWith(goal, dataDir, workDir string, pp ProfilePrompt) string {
	// mainagent에도 Bash 도구가 있어(기본 기초 도구 집합) 직접 확인 작업을 하므로 호스트 도구
	// 목록도 똑같이 주어야 한다. 모든 꼬리말은 공유 조립(RuntimeSystem)에서 온다.
	out, _ := RuntimeSystem("mainagent", mainAgentDefaultTmpl,
		MainVars{Goal: goal, DataDir: dataDir, Now: nowStr()}, pp,
		MainAgentTailOptions(workDir))
	return out
}

// Chat handles one human message and returns the assistant reply. emit, if
// non-nil, receives each execution step (thinking / tool_use / tool_result /
// text / result) so the main-agent session shows its work — exactly like the
// worker/planner sessions — not just the final answer.
func (m *MainAgent) Chat(ctx context.Context, taskID int64, mainSeg int, as *db.AssetStore, ts *db.ExplorationStore, goal, message string, emit func(db.Activity), notify, resume func(), notifyGoal, notifyHint func([]string)) (string, error) {
	ctx, span := telemetry.Start(ctx, "pojun.main_agent",
		attribute.Int64("task.id", taskID),
		attribute.String("gen_ai.request.model", m.model),
	)
	defer span.End()
	tsx := NewToolSet(ts, "human")
	tsx.SetVision(m.vision())                      // view_image 게이트와 시각 힌트는 현재 적용 중인 profile을 따른다
	tsx.SetEgressProxy(m.proxyAddr, m.proxyCACert) // 네이티브 http_request/session_login은 Bash와 같은 출구를 쓴다
	tsx.SetFindingRecorder(m.findingRecorder)
	tsx.SetScopeFlags(m.scopeGuard, m.scopeInheritWrites, m.crossTaskNotifyDedup)
	if as != nil {
		tsx.SetAssetStore(as, as.Companies())
	}
	tsx.SetTaskID(taskID)
	tsx.SetProgramProfile(m.programProfile)
	tsx.SetCoverageEnabled(as == nil || as.CoverageEnabled(taskID))
	tsx.SetNotify(notify)                     // 범용 깨우기(전용 콜백이 없는 쓰기 작업이 사용, debounced)
	tsx.SetResumeTask(resume)                 // set_goals로 목표 추가 → 완료/일시 중지된 작업을 running으로 되돌림
	tsx.SetNotifyGoal(notifyGoal)             // set_goals로 목표 추가 → planner에 「사람이 목표를 추가함: …」 트리거 기록
	tsx.SetNotifyHint(notifyHint)             // add_hint로 힌트 추가 → planner에 「사람이 전략 힌트 N건을 추가함: …」 트리거 기록
	tsx.steerWork = m.steerWork               // enable steer_work tool (nil = unavailable)
	tsx.steerTaskWorkers = m.steerTaskWorkers // set_constraints 변경 → 실행 중인 모든 worker에 동기화
	tsx.attributions = m.attributions         // Guard 귀속 → 개요 guard_attributions 블록(nil = 생략)
	// 도메인 도구 + 기본 기초 도구 집합(Read/Write/Edit/MultiEdit/LS/Glob/Grep/Bash)
	// 자산 커버리지 기능이 꺼져 있으면 add_task_scope/list_untested_assets를 제외한다(prompt에 넣지 않음).
	base := append(tsx.DropCoverageTools(tsx.MainAgentTools()), actool.DefaultTools()...)
	ctx = WithRunInfo(ctx, RunInfo{TaskID: taskID, ExplorationID: explorationID(ts), Kind: KindMain})
	ctx = WithToolQuery(ctx, goal+" "+message)
	tools, def, cleanup := AugmentTools(ctx, "mainagent", base)
	defer cleanup()
	// 이 작업의 작업 디렉터리 <workDir>/tasks/<taskID>, 먼저 생성해 둔다.
	mainDir := ensureRunDir(m.workDir, taskID, 0)
	// 공유 디렉터리 주입: 메인 Agent도 잡/스크립트/PoC 스캐폴드 도구를 쓸 수 있어야 한다(planner의 같은 주석 참고).
	tsx.SetRunDir(mainDir)
	ctx = intercept.WithReviewWorkingDirectory(ctx, mainDir)
	mainSys := mainAgentSystemWith(goal, m.workDir, mainDir, m.promptOverlay()) + ProgramProfileBlock(m.programProfile)
	if m.vision() {
		mainSys += visionGuidance
	}
	system, boundary := deferredSystem(mainSys, def)
	opts := agentcore.Options{
		Provider:        m.prov,
		SystemPrompt:    system,
		DynamicBoundary: boundary,
		Tools:           tools,
		DeferredTools:   def.Deferred,
		UnlockSet:       def.Unlock,
		PermissionMode:  permission.ModeBypass,
		EnableWebFetch:  true, // 기록 프록시를 거쳐 흔적을 남긴다. 프록시 CA를 로드해 MITM이 재서명한 HTTPS 인증서를 검증한다
		WebFetchProxy:   m.proxyAddr,
		WebFetchCACert:  m.proxyCACert,
		// 웹 검색(선택). ddgs는 key 불필요, brave-free는 BraveKey 필요, tavily는 TavilyKey 필요.
		// WebSearchProxy는 독립된 출구 프록시(http/https/socks5)로, 트래픽을 기록하는 MITM 프록시와 무관하다. 비어 있으면 직접 연결한다.
		EnableWebSearch:       m.webSearch.Enabled,
		WebSearchBackend:      m.webSearch.Backend,
		BraveSearchAPIKey:     m.webSearch.BraveKey,
		TavilySearchAPIKey:    m.webSearch.TavilyKey,
		DeepSeekSearchBaseURL: m.webSearch.DeepSeekBaseURL,
		DeepSeekSearchAPIKey:  m.webSearch.DeepSeekAPIKey,
		DeepSeekSearchModel:   m.webSearch.DeepSeekModel,
		WebSearchProxy:        m.webSearch.Proxy,
		BashEnv:               bashChildEnv(m.proxyAddr, m.proxyCACert), // Bash 하위 명령은 기본적으로 프록시 경유+CA 신뢰+자격 증명 가림+신원 환경을 사용한다
		WorkingDir:            mainDir,                                  // 이 작업의 작업 디렉터리 <workDir>/tasks/<taskID>
		ToolOutputDir:         cmdOutDir(mainDir),
		MaxTurns:              m.maxTurns,                             // 0 = unlimited (configurable in agent management)
		Compaction:            compactionConfig(m.compactionWindow()), // long chats stay within the window
		Todos:                 actool.NewTodoStore(),                  // 세션 수준 임시 할 일(TodoWrite), 순수 계획용이며 종료 시 버려진다
		// 예산(스텝 수) 도달 → SDK가 마무리를 실행해 사용자에게 진행 요약 한 문장을 출력한다. Prompt와 마무리 라운드 수는 관리 콘솔에서 편집할 수 있다(기본 10라운드).
		Settlement:   wrapupSettlement("mainagent", nil),
		NonStreaming: m.nonStreaming(), // 이 profile이 비스트리밍을 선택하면 Provider.Complete를 사용한다
		MaxTokens:    m.maxTokens(),    // 0 = 상한을 보내지 않고 서버 기본값에 맡긴다
		// 도구 호출 관측성: planner와 같은 이유로, 이전에는 journal에서 mainagent의 동작이 보이지 않았다.
		Hooks: toolLogSink(KindMain),
	}
	if m.tx != nil { // persist raw human↔AI conversation; one accumulating file per segment
		opts.Transcript = m.tx
		// Segment 0 keeps the legacy "exp%d-main" name so existing transcripts still
		// load; each new session (seg>=1) gets its own file for a clean context.
		opts.SessionID = fmt.Sprintf("exp%d-main", ts.ID())
		if mainSeg > 0 {
			opts.SessionID = fmt.Sprintf("exp%d-main-s%d", ts.ID(), mainSeg)
		}
	}
	// 실험 기능: 켜면 noa가 컨텍스트 압축을 맡는다(아카이브는 <workDir>/noa/<SessionID> 아래에 모이며 영구 보존).
	// session id는 transcript와 같은 규칙(세그먼트 인식)을 써서 아카이브와 복원을 맞춘다.
	noaSession := fmt.Sprintf("exp%d-main", ts.ID())
	if mainSeg > 0 {
		noaSession = fmt.Sprintf("exp%d-main-s%d", ts.ID(), mainSeg)
	}
	enableNoa(&opts, m.noaEnabledFn, m.workDir, noaSession, noaWarn(noaSession))
	ctx = attachSideCapture(ctx, &opts)
	s := agentcore.NewSession(opts)
	defer s.Close()
	// reload the prior conversation from the transcript so the agent has context
	// across turns (each Chat is a fresh session; without this it can't see earlier
	// messages). First turn: no file yet → Resume loads nothing and proceeds.
	if m.tx != nil {
		_ = s.Resume(opts.SessionID)
	}
	// C2: this session is fresh each turn; re-unlock skill-gated MCPs from prior
	// Skill() calls in the reloaded history so revealed tools stay callable.
	seedUnlockFromHistory(s.Messages(), def.UnlockSkill)
	text, _, err := captureRunSession(ctx, s, message, func(r db.Activity) {
		if emit != nil {
			r.Worker = "mainagent"
			emit(r)
		}
	})
	return text, err
}
