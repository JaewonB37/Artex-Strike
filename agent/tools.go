package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/hosttools"
)

// compactIntents distills intents to {id, summary, state, asset_ids, parents,
// yields} so the planner sees both the direction and its LINEAGE — parents (the
// upstream nodes it derived from: facts/intents/findings) and yields (the facts/
// findings it produced) — without pulling full payloads. parentsOf/yieldsOf are
// built from the exploration edges in graph_overview. tokens (B7, optional) maps
// intent id → llm_usage 총 token. 인텐트마다 '이 방향이 얼마나 태웠는지' 표시한다. nil = 표시하지 않음.
func compactIntents(ns []*db.Node, parentsOf, yieldsOf map[int64][]int64, tokens map[int64]int64) []map[string]any {
	out := make([]map[string]any, 0, len(ns))
	for _, n := range ns {
		var p map[string]any
		_ = json.Unmarshal(n.Payload, &p)
		m := map[string]any{"id": n.ID, "summary": p["summary"], "state": n.State}
		if len(tokens) > 0 {
			if tok, ok := tokens[n.ID]; ok && tok > 0 {
				m["tokens"] = tok
			}
		}
		// stop_reason(B1): 종료 상태 인텐트가 '왜 멈췄는지'. planner 프롬프트는 이것으로
		// '이어 가기 vs 방향 바꾸기'를 구분하라고 요구한다(exhausted=수단 소진, 이어 가기 가능 / blocked=전송 장애, 재시도 가능 /
		// stopped=kill됨). 이전에는 이 필드가 DB 열에만 있고 상황 정보에는 전혀 실리지 않아, planner는 매 라운드
		// 추측하거나 인텐트마다 node_detail로 그래프를 1-3회 더 읽어야 했다.
		if n.BlockedReason != "" {
			m["stop_reason"] = n.BlockedReason
		}
		// wall_ms(v0.4.27): 인텐트의 실제 경과 시간(runIntent 정산 시 payload에 저장). planner가
		// '이 방향이 얼마나 오래 걸렸는지' 직접 보고 tokens와 함께 계속 배정할지 판단한다.
		if wm, ok := p["wall_ms"].(float64); ok && wm > 0 {
			m["wall_ms"] = int64(wm)
		}
		if n.Inherited {
			m["source_task_id"] = n.SourceTaskID
			m["inherited"] = true
		}
		// asset_ids is the structured "which assets this direction covers" signal for
		// dedup; fall back to legacy payload keys (target_ids plural, then target_id
		// single) so intents stored before the rename still surface their anchors.
		if tg, ok := p["asset_ids"]; ok && tg != nil {
			m["asset_ids"] = tg
		} else if tg, ok := p["target_ids"]; ok && tg != nil {
			m["asset_ids"] = tg
		} else if tg, ok := p["target_id"]; ok && tg != nil && tg != "" {
			m["asset_ids"] = []any{tg}
		}
		if ps := parentsOf[n.ID]; len(ps) > 0 {
			m["parents"] = ps // 상류: 이 인텐트가 어떤 노드에서 파생되었는지(여러 사실이 함께 하나의 인텐트를 낳을 수 있다)
		}
		if ys := yieldsOf[n.ID]; len(ys) > 0 {
			m["yields"] = ys // 하류: 이 인텐트가 어떤 사실/발견 항목을 만들었는지
		}
		out = append(out, m)
	}
	return out
}

// ToolSet exposes the PG-backed dual graph (asset + exploration) to an LLM agent.
// One ToolSet is created per planner/worker run; per-run signals live here.
type ToolSet struct {
	findingRecorder FindingRecorder
	// artifactRecorder는 host가 주입한다(v0.5.0 증거 첨부). nil=현재 환경은 보관을 지원하지 않음.
	artifactRecorder ArtifactRecorder
	// ── 권한 경계 가드(v0.4.63) ──
	// 스위치 세 개는 server가 조립할 때 설정에서 읽는다(scope_write_guard / scope_inherit_writes /
	// notify_cross_task_dedup). 변경은 다음 인텐트부터 적용된다. 모두 끄면 소프트 제약이던 옛 동작으로 돌아간다.
	ScopeWriteGuard      bool // 결과 기록 앵커 가드: fact/finding은 자체 범위의 자산에만 앵커할 수 있다(기본 켜짐)
	ScopeInheritWrites   bool // 상속/출처 작업 범위의 자산에도 쓸 수 있음(기본 꺼짐, 자산 뒤섞임의 근본 원인 스위치)
	CrossTaskNotifyDedup bool // 작업 간 같은 핑거프린트의 취약점은 다시 푸시하지 않음(기본 켜짐)
	// egressProxy / egressCA는 네이티브 HTTP 실행기(http_request/session_login)의 출구다:
	// Bash의 HTTP_PROXY와 출처가 같아(기록용 MITM 또는 전역 프록시) 트래픽 기록의 일관성을 보장한다.
	egressProxy string
	egressCA    string
	// programProfile은 작업 단위 SRC/크라우드 테스트 profile이다(v0.4.112): 네이티브 HTTP의
	// X-Bug-Bounty/RPS/dry-run과 프롬프트 렌더링에만 쓴다. nil=미설정이며 동작이 전혀 바뀌지 않는다.
	programProfile       *db.ProgramProfile
	programHandle        string
	dryRun               bool
	programAllowedHosts  []string
	programDeniedHosts   []string
	programWindowStart   string
	programWindowEnd     string
	programLoc           *time.Location
	programMaxConcurrent int
	// lastScopeWarnings는 최근 record_fact에서 나온 source/foreign 자산 안내다.
	// 돌려주기만 하고 쓰기를 막지 않는다.
	lastScopeWarnings []string
	// lastLowNovelty는 이번 라운드 record_fact 중 '신규성이 낮은' 건수다(최근 사실과 매우 비슷하거나
	// evidence가 전혀 없음). 이런 기록도 DB에 저장되지만 인텐트 리스의 무기록 타이머를 초기화하지는 않는다.
	lastLowNovelty int
	// runDir은 이번 실행 전용 작업 디렉터리이며(worker가 여기에 스크린샷/샘플을 만든다)
	// save_evidence 상대 경로의 기준이다. Worker.Execute가 주입한다.
	runDir string
	// vision은 이번 run의 모델이 이미지 입력을 지원하는지 나타낸다: view_image의 게이트이며,
	// system prompt에 비전 설명을 덧붙일지도 정한다. run마다 현재 적용된 profile로 해석한다.
	vision bool
	as     *db.AssetStore   // asset store (optional; nil = asset tools not available)
	cs     *db.CompanyStore // company store (optional)
	// scopeSource는 add_task_scope가 기록하는 출처를 정한다: 일반 Agent는 agent(S1에서 pending으로 저장),
	// goals 분해는 사용자의 작업 설명에서 바로 나오므로 manual(바로 approved)로 둔다.
	scopeSource string
	ts          *db.ExplorationStore
	redteamDB   *db.DB // optional direct DB handle for Red/Purple Team tools (task-less registry)
	// taskCredResolver resolves task-level named credentials (#24) without
	// exposing secrets to the model. nil = feature unavailable (tests/legacy).
	taskCredResolver TaskCredentialResolver
	// hostEnv는 'AI 환경 복구'의 호스트 조작 콜백이다(issue #104: hostfix agent 전용).
	// nil = 현재 프로세스에 조립되지 않음(도구가 조치 가능한 오류를 준다). 생성 시점에 역참조하지 않으므로 seed 껍데기에서도 안전하다.
	hostEnv *HostEnvCallbacks
	worker           string
	taskID           int64 // PG tasks.id; 0 when unknown (tests / orchestrator cross-task reads)
	// coverageDisabled mirrors tasks.coverage_enabled=false. Stored inverted so the
	// zero value (all existing ToolSet constructions) means ENABLED — matching the
	// DB default (true). When true: graphOverviewData drops the coverage block, the
	// auto-scope hook (insertAssets) is skipped, and add_task_scope/list_untested_assets
	// are filtered out of the agent's tool list. The scope field stays regardless.
	coverageDisabled bool
	// ownerNode is the exploration node that writes attach to: assets this run
	// touches get anchored to it as lineage/provenance (NOT visibility — the asset
	// graph is global and shared). Worker = its claimed intent; planner = begin root.
	ownerNode int64
	GoalMet   bool
	Reason    string
	writes    WriteCounts
	// lastMissingAssets holds the asset ids referenced by the most recent
	// record_fact call that do NOT exist in the asset table. The tool result
	// reports them back so the model stops reusing a fabricated id.
	lastMissingAssets []int64
	// ── 배정 스로틀(v0.4.68) ──
	// intentQueue는 (임계값, worker 수)를 반환한다. nil = 제한 없음(테스트/메인 agent 상황).
	intentQueue func() (int, int)
	// intentAdded는 이 ToolSet의 수명 동안 새로 추가된 인텐트 수다(계획 라운드마다 새 ToolSet 하나).
	intentAdded int
	// retiredThisRun은 이번 계획 라운드에 이미 폐기한 인텐트 수다(가드레일: 라운드당 6건).
	retiredThisRun int
	// intentRequiresGate는 requires_intents 직렬 게이트의 적용 여부를 제어한다(기본 꺼짐).
	intentRequiresGate bool
	// killWork, if set, terminates a running work by intent id (engine callback,
	// wired by the planner). nil = the kill_work tool reports unavailable.
	killWork func(intentID int64) error
	// steerWork, if set, queues a mid-run course-correction for the work running an
	// intent id (engine callback, wired by the planner): the worker injects it before
	// its next tool call and re-plans, without being killed. nil = tool unavailable.
	steerWork func(intentID int64, msg string) error
	// steerTaskWorkers, if set, pushes the updated operation-constraint block to every
	// running worker of THIS task (engine broadcast; set_constraints 변경 후 호출,
	// 내부 버전 v0.12.63의 장점 도입). nil = off.
	steerTaskWorkers func(msg string)
	// enrich, if set, receives async auto-completion triggers (DNS resolve for a
	// domain, HTTP probe for a site). nil = no engine enrichment.
	enrich EnrichTrigger
	// notify, if set, wakes the task's planner after a graph change that should be
	// re-planned promptly (currently: a new hint). nil = no wake (the hint is still
	// stored and read on the next round triggered by other events). debounced.
	notify func()
	// notifyFinding, if set, wakes the task's planner when this run reports a finding,
	// carrying (intentID, summary) so the round can spell out which intent found what.
	// Wired for workers; nil elsewhere → falls back to notify (bare wake).
	notifyFinding func(intentID int64, summary string)
	// resumeTask, if set, revives the task after a graph change that should make a
	// stopped task run again (currently: set_goals adds a goal). It flips a terminal/
	// paused task back to running and (re)starts the engine loops — a plain notify()
	// can't, because the planner's terminal gate swallows wakes. Wired ONLY for the
	// main agent (human steering); nil for the goals decomposer and workers.
	resumeTask func()
	// notifyGoal, if set, wakes the planner AND records ONE "사람이 목표 N개를 추가함: …" trigger
	// for a whole set_goals call (batch-aware — one call, one trigger, not one per goal)
	// so the next round spells out the added goals (instead of the planner having to
	// spot new open goals in the overview). Wired ONLY for the main agent; nil for the
	// goals decomposer (round-0 has no running planner to inform) and workers → those
	// fall back to the bare notify.
	notifyGoal func(texts []string)
	// notifyHint, if set, wakes the planner AND records ONE "사람이 전략 힌트 N건을 추가함: …"
	// trigger for a whole add_hint call (batch-aware — one call, one trigger) so the next
	// round is told the round was fired by a new hint and spells the hint out, instead of
	// the planner having to spot it folded into the graph overview. Wired for the main
	// agent + cross-task orchestration; nil elsewhere → falls back to the bare notify.
	notifyHint func(texts []string)
	// attributions, if set, returns Guard failure-attribution stats (ok/blocked/error
	// counts + B6 recent samples, guard/guard.go AttributionStats) for graph_overview
	// 의 guard_attributions 블록. planner는 이로써 '이 작업이 WAF/차단에 N번 반려되었고
	// 최근 막힌 것은 어떤 명령인지'를 보고 수법을 바꾼다(v0.3.88 점검 N5 + B6 표본 보완). nil = 블록 생략.
	attributions func() map[string]any
}

// SetAttributions wires the Guard failure-attribution reader (see ToolSet.attributions).
func (t *ToolSet) SetAttributions(fn func() map[string]any) { t.attributions = fn }

// SetNotifyGoal wires the goal-add trigger callback (see ToolSet.notifyGoal). Set only
// by the main-agent chat, so runtime-added goals are announced to the planner by name.
func (t *ToolSet) SetNotifyGoal(fn func([]string)) { t.notifyGoal = fn }

// SetNotifyHint wires the hint-add trigger callback (see ToolSet.notifyHint). Set by
// the main-agent chat and cross-task orchestration, so a runtime-added hint fires a
// planner round announced by name instead of a bare wake.
func (t *ToolSet) SetNotifyHint(fn func([]string)) { t.notifyHint = fn }

// SetResumeTask wires the task-revive callback (see ToolSet.resumeTask). Set only by
// the main-agent chat, so runtime-added goals can pull a finished task back to running.
func (t *ToolSet) SetResumeTask(fn func()) { t.resumeTask = fn }

// SetNotify wires the planner-wake callback (see ToolSet.notify). Set by callers
// that hold the task handle (main-agent chat, cross-task orchestration).
func (t *ToolSet) SetNotify(fn func()) { t.notify = fn }

// SetSteerTaskWorkers wires the engine broadcast that pushes updated operation
// constraints to every running worker of this task (nil = off; 내부 버전 v0.12.63의 장점 도입).
func (t *ToolSet) SetSteerTaskWorkers(fn func(msg string)) { t.steerTaskWorkers = fn }

// SetNotifyFinding wires the finding-wake callback (see ToolSet.notifyFinding).
func (t *ToolSet) SetNotifyFinding(fn func(int64, string)) { t.notifyFinding = fn }

// EnrichTrigger is the enrichment engine seen from the tool layer (see package
// enrich). Kept as an interface here to avoid coupling agent → enrich.
type EnrichTrigger interface {
	ResolveDomain(id int64, host string)
	ProbeSite(id int64, url string)
}

// WriteCounts breaks down what a worker persisted this run, by node kind, so the
// engine can log an accurate "wrote back" summary instead of lumping assets and
// findings under "facts" (record_fact → Facts, insert_assets → Assets,
// report_finding → Findings; each element of a batch counts once).
type WriteCounts struct {
	Facts    int
	Assets   int
	Findings int
}

// Total is every node persisted this run, regardless of kind — the
// "explored but persisted nothing" signal (Total == 0).
func (w WriteCounts) Total() int { return w.Facts + w.Assets + w.Findings }

// String renders the per-kind breakdown for logs, e.g. "사실1 자산25 취약점0".
func (w WriteCounts) String() string {
	return fmt.Sprintf("사실%d 자산%d 취약점%d", w.Facts, w.Assets, w.Findings)
}

// Writes reports what this run wrote back, split by node kind (so the engine can
// tell "explored but persisted nothing" apart from a completed intent, and log an
// honest breakdown instead of calling assets/findings "facts").
func (t *ToolSet) Writes() WriteCounts { return t.writes }

func NewToolSet(ts *db.ExplorationStore, worker string) *ToolSet {
	return &ToolSet{ts: ts, worker: worker}
}

// SetTaskID sets the PG task id on this ToolSet so that report_finding can
// dual-write to the standalone findings table (which survives task deletion).
func (t *ToolSet) SetTaskID(id int64) {
	t.taskID = id
	if t.programProfile != nil {
		ConfigureProgramRPS(id, t.programProfile.RPS)
	}
}

// SetProgramProfile은 작업 단위 SRC/크라우드 테스트 profile을 주입한다(v0.4.112). nil/빈 profile은
// 속도 제한과 신원 헤더를 지워 동작을 기준선으로 되돌린다. SetTaskID 뒤에 또는 함께 호출해야 한다.
// SetTaskID보다 먼저 호출하면 SetTaskID가 RPS 설정을 보충한다.
func (t *ToolSet) SetProgramProfile(p *db.ProgramProfile) {
	t.programProfile = p
	if p == nil || p.IsZero() {
		t.programHandle, t.dryRun = "", false
		t.programAllowedHosts, t.programDeniedHosts = nil, nil
		t.programWindowStart, t.programWindowEnd, t.programLoc = "", "", nil
		t.programMaxConcurrent = 0
		if t.taskID > 0 {
			ConfigureProgramRPS(t.taskID, 0)
		}
		return
	}
	t.programHandle, t.dryRun = strings.TrimSpace(p.Handle), p.DryRun
	t.programAllowedHosts, t.programDeniedHosts = p.AllowedHosts, p.DeniedHosts
	t.programWindowStart, t.programWindowEnd = p.WindowStart, p.WindowEnd
	t.programMaxConcurrent = p.MaxConcurrent
	t.programLoc = time.Local
	if strings.TrimSpace(p.Timezone) != "" {
		if loc, err := time.LoadLocation(strings.TrimSpace(p.Timezone)); err == nil {
			t.programLoc = loc
		}
	}
	if t.taskID > 0 {
		ConfigureProgramRPS(t.taskID, p.RPS)
	}
}

// SetArtifactRecorder는 증거 첨부 저장소(host 구현)를 주입한다.
func (t *ToolSet) SetArtifactRecorder(r ArtifactRecorder) { t.artifactRecorder = r }

// SetTaskCredentialResolver는 작업 단위 다중 역할 자격 증명 리졸버를 주입한다(#24).
func (t *ToolSet) SetTaskCredentialResolver(r TaskCredentialResolver) { t.taskCredResolver = r }

// SetRunDir은 이번 실행의 작업 디렉터리(save_evidence 상대 경로의 기준)를 주입한다.
func (t *ToolSet) SetRunDir(dir string) { t.runDir = dir }

// SetScopeFlags(v0.4.63): 권한 경계 가드와 작업 간 중복 제거의 스위치 세 개이며,
// server가 조립할 때 설정에서 읽는다. 변경은 다음 인텐트부터 적용된다. 모두 끄면 소프트 제약이던 옛 동작으로 돌아간다.
func (t *ToolSet) SetScopeFlags(scopeGuard, scopeInheritWrites, crossTaskNotifyDedup bool) {
	t.ScopeWriteGuard = scopeGuard
	t.ScopeInheritWrites = scopeInheritWrites
	t.CrossTaskNotifyDedup = crossTaskNotifyDedup
}

// SetCoverageEnabled records whether this task has the asset-coverage feature on
// (default enabled). Passing false makes graphOverviewData omit the coverage block
// and DropCoverageTools filter the two coverage-only tools out of the agent's tool
// list. It does NOT stop scope accumulation: insertAssets' auto-scope hook runs
// either way, because task_scope is the task's range boundary (the filter basis for
// asset queries), not merely a coverage denominator.
func (t *ToolSet) SetCoverageEnabled(enabled bool) { t.coverageDisabled = !enabled }

// CoverageDisabled reports whether the coverage feature is off for this task.
func (t *ToolSet) CoverageDisabled() bool { return t.coverageDisabled }

// coverageOnlyTools are the LLM tools that only make sense when asset coverage is
// on. When the feature is off they are filtered out of the agent's tool list so
// they neither pollute the prompt nor let the model build a disabled denominator.
// add_task_scope is deliberately NOT here: task_scope is the task's range boundary
// (the filter basis for asset queries), not merely a coverage denominator, so the
// agents that own 범위 정의 keep it either way — in lockstep with insertAssets'
// auto-scope hook, which also runs regardless of the switch.
var coverageOnlyTools = map[string]bool{"list_untested_assets": true}

// DropCoverageTools returns tools with the coverage-only ones removed when this
// task has the feature disabled; otherwise it returns tools unchanged.
func (t *ToolSet) DropCoverageTools(tools []actool.CoreTool) []actool.CoreTool {
	if !t.coverageDisabled {
		return tools
	}
	out := tools[:0:0]
	for _, tool := range tools {
		if coverageOnlyTools[tool.Name()] {
			continue
		}
		out = append(out, tool)
	}
	return out
}

// Cross-task reuse: exported accessors returning the per-task tool logic bound to
// THIS ToolSet's store. Host-side orchestration tools build a ToolSet for an
// arbitrary task, then Call these — so cross-task reads/hint reuse the exact
// same logic as the in-task tools. (readTool ignores ToolContext, so Call(…,nil)
// is safe; add_hint is a writeTool but also doesn't deref the context here.)
func (t *ToolSet) GraphOverviewTool() actool.CoreTool      { return t.graphOverview() }
func (t *ToolSet) ListFindingsTool() actool.CoreTool       { return t.listFindings() }
func (t *ToolSet) GetWorkerTraceTool() actool.CoreTool     { return t.getWorkerTrace() }
func (t *ToolSet) ListWorkerTracesTool() actool.CoreTool   { return t.listWorkerTraces() }
func (t *ToolSet) SearchWorkerTracesTool() actool.CoreTool { return t.searchAllWorkerTraces() }
func (t *ToolSet) NodeDetailTool() actool.CoreTool         { return t.nodeDetail() }
func (t *ToolSet) AddHintTool() actool.CoreTool            { return t.addHint() }

// SetEnrich wires the async enrichment engine (DNS/HTTP auto-completion).
func (t *ToolSet) SetEnrich(e EnrichTrigger) { t.enrich = e }

// SetOwnerNode sets the exploration node that writes anchor to (worker: its
// intent node; planner/main: the begin root). Assets created/referenced while
// ownerNode is set are anchored to it as lineage (not visibility).
func (t *ToolSet) SetOwnerNode(id int64) { t.ownerNode = id }

// anchorOwner records a lineage edge from this run's owner node to an asset
// (no-op if unset). Provenance only — the asset graph is global and shared, so
// this no longer affects which assets a task can read.
func (t *ToolSet) anchorOwner(assetID int64) {
	if t.ts != nil && t.ownerNode > 0 && assetID > 0 {
		_ = t.ts.Anchor(t.ownerNode, assetID)
	}
}

// pid parses an id that may arrive as a JSON number or string ("" / 0 → 0).
func pid(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		v, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		return v
	}
	return 0
}

// pidList parses a list of ids (number|string), dropping zeros/invalids.
func pidList(raw []json.RawMessage) []int64 {
	var out []int64
	for _, r := range raw {
		if v := pid(r); v > 0 {
			out = append(out, v)
		}
	}
	return out
}

// maxIntentSummaryRunes는 인텐트 summary의 길이 상한(rune 수)이다.
//
// 제한하는 이유: 운영 환경 실측에서 인텐트 205건의 summary는 평균 737자, 최장 2267자로
// '한 문장으로 방향 설명'이라는 설계 의도를 크게 넘었다. 지나치게 길면 구체적인 문제가 두 가지 생긴다:
//
//  1. **planner의 판단이 왜곡된다**. planner는 summary로 '이 방향이 곧
//     결실을 볼지'를 판단한다. summary가 길고 세부가 많을수록 planner는 '정보가 이렇게 풍부하니
//     분명 거의 다 왔다, 한 번 더 기회를 주자'고 여기기 쉽다. 그러나 실측에서는 exhausted(99)가 done(18)보다 훨씬 많았고,
//     이어 가기 사슬도 3세대까지 나왔다(#635→#578→#660). 긴 summary → 더 쉽게 계속 배정 → 인텐트가 더 길어짐
//     → summary도 더 길어짐, 이는 양의 되먹임이다.
//  2. **결과 기록이 밀려난다**. summary가 길수록 worker가 말을 다듬는 데 쓰는 token이 늘어난다.
//     세부 내용을 넣을 곳은 detail 필드다.
//
// 400자의 근거: 중국어로 완전한 기술 설명 한 문장은 대략 100-200자이므로 400자면
// '대상 + 할 일 + 할 가치가 있는 이유 + 지난번에 어디까지 갔는지'를 충분히 쓰고, 한 번 이어 간 맥락까지 담을 수 있다.
// 이 길이를 넘는 정보는 대체로 반복 서술이다.
//
// 상한을 넘으면 거부하지 않고 **자르되 앞부분을 유지**한다(대상+할 일이 앞에 있다). 거부하면
// planner가 인텐트를 하나도 얻지 못한 채 한 라운드를 헛돌아 대가가 더 크다. 자른 뒤 끝에 표시를 덧붙여 planner가
// 여기가 잘렸음을 알게 한다.
const maxIntentSummaryRunes = 400

// clampIntentSummary는 너무 긴 summary를 상한까지 자른다. 앞부분을 유지하고(대상+할 일이
// 앞에 있다) 끝에 잘림 표시를 덧붙인다.
func clampIntentSummary(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= maxIntentSummaryRunes {
		return s
	}
	head := string([]rune(s)[:maxIntentSummaryRunes])
	return head + "…(잘림. 세부는 fact의 detail에 쓰세요)"
}

// maxContinuationDepth는 같은 방향에서 허용하는 최대 이어 가기 세대 수다.
//
// 3의 근거: 이어 가기가 나쁜 것은 아니다. 한 방향이 예산 때문에 끊겼지만 분명한 다음 단계가 있다면
// 한 번 이어 가는 것이 맞다(실측에서 인텐트 205건 중 26건이 이어 가기). 문제는 **게이트가 없다**는 점이다:
// 운영 환경에서 3세대 이어 가기가 나왔고(#635 → #578 → #660), 세대마다 컨텍스트를 처음부터 다시 만들고
// 같은 파일들을 거듭 읽고 같은 자산들을 거듭 스캔했다.
//
// 3의 의미: 한 방향은 최대 3번까지 이어 갈 수 있다(첫 탐색 + 이어 가기 3번 = 4세대). 여기까지 와도
// 결과가 없다면 문제는 '시간 부족'이 아니라 '이 길 자체가 막힘'이나 '수법이 틀림'이므로,
// 계속 이어 갈 것이 아니라 방향을 바꿔야 한다.
//
// 일부러 2로 하지 않았다: 두 번 이어 가는 것은 흔하고 합당하며(재시작으로 중단 + 예산으로 끊김), 너무 빡빡하면
// 정당한 심층 탐색까지 막는다.
const maxContinuationDepth = 3

// continuationDepthOf는 인텐트 노드에 기록된 이어 가기 세대 수를 읽는다.
//
// 옛 인텐트(기능 출시 전에 생성)는 payload에 이 필드가 없으므로 1을 반환한다(첫 탐색으로 간주).
// 원래 구조화된 이어 가기 관계가 없던 것들이라 세대 제한에 잘못 걸려서는 안 된다.
func continuationDepthOf(n *db.Node) int {
	if n == nil {
		return 1
	}
	var p map[string]any
	if err := json.Unmarshal(n.Payload, &p); err != nil {
		return 1
	}
	switch v := p["continuation_depth"].(type) {
	case float64:
		if v >= 1 {
			return int(v)
		}
	case int:
		if v >= 1 {
			return v
		}
	}
	return 1
}

func obj(props map[string]any, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}
func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func intp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}
func idp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func readTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return actool.Build(actool.Spec{
		Name: name, Description: desc, Schema: schema,
		ReadOnly:    func(json.RawMessage) bool { return true },
		Concurrent:  func(json.RawMessage) bool { return true },
		Permissions: func(context.Context, json.RawMessage, acperm.Context) acperm.Decision { return acperm.Allowed() },
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			return run(ctx, in)
		},
	})
}

// rawWriteTool is writeTool plus the SDK RawInput opt-out: the handler repairs
// malformed-but-recoverable JSON itself (normalizeToolInput), so the harness must
// hand it the raw bytes instead of rejecting them at the schema gate first.
func rawWriteTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return actool.Build(actool.Spec{
		Name: name, Description: desc, Schema: schema, RawInput: true,
		Permissions: func(context.Context, json.RawMessage, acperm.Context) acperm.Decision { return acperm.Allowed() },
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			return run(ctx, in)
		},
	})
}

func writeTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return actool.Build(actool.Spec{
		Name: name, Description: desc, Schema: schema,
		Permissions: func(context.Context, json.RawMessage, acperm.Context) acperm.Decision { return acperm.Allowed() },
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			return run(ctx, in)
		},
	})
}

// readExpTool / writeExpTool build a domain tool whose handler dereferences the
// task-bound ExplorationStore. Two ToolSets carry a nil store: the catalog's
// seed-only shell (never called) and the server-level one behind buildDomainReg,
// which the tools table can bind to ANY agent — including ones that never run
// inside a task (auto/pentest/reporter/사용자 정의 agent/곁가지 질문). Refusing there
// keeps a mis-bound tool a bad tool call; without the guard it was a nil deref,
// and tool handlers run on the harness's own goroutine, so the panic is out of
// reach of every recover() in the server and kills the whole process.
func (t *ToolSet) readExpTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return readTool(name, desc, schema, t.needExploration(name, run))
}

func (t *ToolSet) writeExpTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return writeTool(name, desc, schema, t.needExploration(name, run))
}
func (t *ToolSet) rawWriteExpTool(name, desc string, schema map[string]any, run func(context.Context, json.RawMessage) (actool.Result, error)) actool.CoreTool {
	return rawWriteTool(name, desc, schema, t.needExploration(name, run))
}

// needExploration wraps a handler so it only runs with an exploration store.
// Tools that degrade more usefully than "unavailable" (report_finding points at
// add_task_hint, set_goals/set_constraints at the task itself) keep their own
// bespoke guard instead.
func (t *ToolSet) needExploration(name string, run func(context.Context, json.RawMessage) (actool.Result, error)) func(context.Context, json.RawMessage) (actool.Result, error) {
	return func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
		if t.ts == nil {
			return actool.Errorf(name + " 작업 컨텍스트(탐색 그래프)가 필요합니다: 현재 agent가 어떤 작업 안에서 실행되지 않아 작업의 탐색 그래프를 가져올 수 없으므로 이 도구를 쓸 수 없습니다. 작업 안에서 쓰거나, task_id를 받는 작업 간 읽기 도구(get_task_node_detail / list_task_findings / get_task_graph 등)를 쓰세요."), nil
		}
		return run(ctx, in)
	}
}

func jsonResult(v any) (actool.Result, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return actool.Errorf(err.Error()), nil
	}
	return actool.Text(string(b)), nil
}

// --- read tools (planner + worker) ---

func (t *ToolSet) graphOverview() actool.CoreTool {
	return t.readExpTool("graph_overview",
		"(탐색 체인 그래프) 탐색 현황: 기본적으로 창 단위 요약(index + 최신 사실/취약점/의도/커버리지 공백)을 반환합니다."+
			"view=index는 ≤3KB 결정 색인만, view=full은 전체 스냅샷입니다. 원본 증거는 node_detail(id)로 봅니다."+
			"hints는 사람/메인 agent의 전략 힌트이며 의도 생성 시 반영해야 합니다. 계획할 때 먼저 보세요.",
		obj(map[string]any{
			"view": str("계층: summary(기본, 창 단위 요약) / index(≤3KB 색인) / full(전체 스냅샷)"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				View string `json:"view"`
			}
			_ = json.Unmarshal(in, &a)
			data := t.graphOverviewData()
			switch parseBlackboardView(a.View) {
			case BlackboardIndex:
				return actool.Text(renderBlackboardIndex(data)), nil
			case BlackboardFull:
				return jsonResult(data)
			default:
				return jsonResult(trimSummaryToBudget(blackboardSummaryData(data)))
			}
		})
}

// graphOverviewData computes the distilled situational snapshot shared by the
// graph_overview tool and the planner's wake-up prompt (which pre-injects it so
// the model needn't spend a turn calling the tool — every plan round starts with
// an empty context and always needs this first).
func (t *ToolSet) graphOverviewData() map[string]any {
	out := map[string]any{}
	// goals summary folded in so the planner needn't call list_goals each round.
	goals, _ := t.ts.ListByKind(db.KindGoal, 100)
	gsum := make([]map[string]any, 0, len(goals))
	for _, g := range goals {
		var p map[string]any
		_ = json.Unmarshal(g.Payload, &p)
		gm := map[string]any{"id": g.ID, "state": g.State, "text": p["text"]}
		if c, ok := p["criteria"].(string); ok && strings.TrimSpace(c) != "" {
			gm["criteria"] = c
		}
		gsum = append(gsum, gm)
	}
	out["goals"] = gsum
	// 게이트 4(S2): 최근 24시간 동안 범위 게이트에 막힌 시도 횟수. 나타나면 방향이 벗어났다는 뜻이므로
	// planner에게 범위 안의 방향으로 재배정하라고 알린다. 0회면 필드를 만들지 않아 기존 작업의 프롬프트는 바뀌지 않는다.
	if t.taskID > 0 && t.as != nil {
		if n, err := t.as.CountScopeViolationsSince(t.taskID, time.Now().Add(-24*time.Hour)); err == nil && n > 0 {
			out["scope_violations"] = map[string]any{
				"count_24h": n,
				"message":   fmt.Sprintf("이 작업에서 최근 24시간 동안 범위 이탈 시도 %d건이 차단되었습니다: 범위 밖 대상을 더 이상 배정하지 말고, 먼저 scope를 확인하거나 범위 안 자산을 공격하세요.", n),
			}
		}
	}
	// hints: 사람/메인 agent가 add_hint로 그래프에 건 전략 힌트; folded in so the
	// planner reads them every round when generating intents (그러지 않으면 쓰기만 하고 읽지 않는다).
	hints, _ := t.ts.ListByKind(db.KindHint, 50)
	hsum := make([]map[string]any, 0, len(hints))
	for _, h := range hints {
		var p map[string]any
		_ = json.Unmarshal(h.Payload, &p)
		hint := map[string]any{"id": h.ID, "state": h.State, "text": p["text"]}
		if findingTrafficBindingEnabled() && p["traffic_refs"] != nil {
			hint["traffic_refs"] = p["traffic_refs"]
		}
		hsum = append(hsum, hint)
	}
	out["hints"] = hsum
	// v0.4.100 종료 상태 경험: 종료 상태 인텐트마다 엔진이 결정적으로 lesson을 하나 쓴다(모델의 자기 서술이 아님).
	// planner는 매 라운드 최근 창을 바로 보므로, 지난번에 왜 실패했는지 알려고 다시 get_worker_trace할 필요가 없다.
	if t.ts != nil {
		if rs, err := t.ts.RecentReflections(8); err == nil && len(rs) > 0 {
			out["recent_lessons"] = compactReflections(rs)
		}
	}
	// lineage from the exploration edges: an intent's parents (what it
	// derived_from — possibly several facts combined) and its yields (the
	// facts/findings it produced). factFrom maps a fact → the intent that
	// produced it. This is the relationship layer the flat lists lacked.
	edges, _ := t.ts.Edges(5000)
	parentsOf := map[int64][]int64{}
	yieldsOf := map[int64][]int64{}
	factFrom := map[int64]int64{}
	for _, e := range edges {
		switch e.Rel {
		case db.RelDerivedFrom, db.RelSpawns: // upstream: derived_from (fact/finding/intent→intent) or spawns (origin fact→goal, legacy begin→intent)
			parentsOf[e.To] = append(parentsOf[e.To], e.From)
		case db.RelYields: // intent --yields--> fact/finding
			yieldsOf[e.From] = append(yieldsOf[e.From], e.To)
			factFrom[e.To] = e.From
		}
	}
	// cold-digest §6: members folded into an active digest are shown via cold_digests
	// (below), not the flat recent_* lists. `covered` maps member id → its digest id.
	// §6 render-time revival check: a covered member that has become hot again (a new
	// intent derived from it) must reappear this round — so `hidden` folds a member out
	// only when it is covered AND still cold.
	covered, _ := t.ts.CoveredMembers()
	// Render-time hot set (ancestor of a live intent / fact under a live intent).
	// §6 revival check: a covered member that revived (now hot) must NOT stay folded
	// — hidden() only folds a member out when it is covered AND still cold. Computed
	// every round (cheap for real graph sizes); nil map degrades safely.
	var hotAtRender map[int64]bool
	if cg, _, err := loadColdGraph(t.ts); err == nil {
		hotAtRender = cg.hotSet()
	}
	hidden := func(id int64) bool { _, c := covered[id]; return c && !hotAtRender[id] }
	// B7: 인텐트 단위 token(llm_usage는 session 접미사 i<n>으로 집계). 전체 그래프를 한 번에 가져와
	// open/running/recent_done의 인텐트마다 tokens를 표시한다. planner/개입하는 사람이
	// '어느 방향이 얼마나 태웠는지' 바로 볼 수 있으며, 계속 배정할지 판단하는 가장 직접적인 장부다.
	tokByIntent, _ := t.ts.TokenByIntent()
	tokens := make(map[int64]int64, len(tokByIntent))
	for _, it := range tokByIntent {
		tokens[it.IntentID] = it.InputTokens + it.OutputTokens
	}
	const openIntentsCap = 30
	fr, _ := t.ts.Frontier(openIntentsCap) // priority DESC, id ASC: 우선순위가 가장 높은 앞쪽 N건. 실제 총수는 frontier_open 참고
	out["open_intents"] = compactIntents(fr, parentsOf, yieldsOf, tokens)
	all, _ := t.ts.ListByKind(db.KindIntent, 300)
	var running, recentDone []*db.Node
	for _, n := range all {
		switch n.State {
		case "running":
			running = append(running, n)
		case "done", "blocked", "exhausted":
			if hidden(n.ID) {
				continue // in a cold_digest and still cold — shown via cold_digests (§6.2)
			}
			recentDone = append(recentDone, n) // 최신이 앞(all은 id 내림차순). 접힌 것은 이미 제외했고 출력할 때 최신 N건으로 자른다
		}
	}
	out["running_intents"] = compactIntents(running, parentsOf, yieldsOf, tokens)
	// done_intents_total: 종료된 인텐트(done/blocked/exhausted)의 총수이며 recent_done_intents와
	// 나란히 이름 붙였다. 후자는 그중 최신 창으로 자른 뷰일 뿐이다. 두 키가 함께 있으면 스스로 설명된다: "보이는 것은 N/총수".
	// planner가 중복을 제거할 때 "표시되지 않음"을 "배정한 적 없음"으로 여기지 않게 하며, 프롬프트에서 따로 설명할 필요가 없다.
	if dt, err := t.ts.CountFinishedIntents(); err == nil {
		out["done_intents_total"] = dt
	}
	// frontier_open: open 인텐트의 실제 총수(open_intents는 그중 우선순위가 가장 높은 앞쪽 N건으로 자른 뷰일 뿐이다).
	if fo, err := t.ts.CountOpenIntents(); err == nil {
		out["frontier_open"] = fo
	} else {
		out["frontier_open"] = len(fr)
	}
	// findings (confirmed vulns) and facts (worker exploration results) are
	// now distinct node kinds. recent_facts surfaces fact summaries (esp.
	// negative results) so the planner sees them in one call; full content
	// via node_detail(id).
	vulnNodes, _ := t.ts.ListByKind(db.KindFinding, 1000)
	factNodes, _ := t.ts.ListByKind(db.KindFact, 1000) // newest first
	out["findings_total"] = len(vulnNodes)             // 확인된 취약점 총수(목표 판정은 이것을 본다). 명세는 finding_list(최신 창 하나) 참고
	out["facts"] = len(factNodes)                      // 탐색 사실/결론 수(부정적 결론 포함)
	// findings는 작업에서 가치가 가장 높은 산출물 → 개요에 최신 창 하나를 싣는다(≤10건, vulnNodes는 이미 id 내림차순이라 최신이 앞).
	// planner가 매 라운드 목표를 판정할 때 최근 확인된 취약점을 한눈에 보게 한다. 전체/더 이전 것은 list_findings로 가져온다.
	// 항목마다 {id, summary, from_intent?}만 남긴다: from_intent는 이 취약점을 만든 인텐트다.
	// evidence/assets/vulnclass/severity/state 등은 여전히 list_findings / node_detail(id)로 가져올 수 있다.
	const findingListCap = 10
	findingList := make([]map[string]any, 0, findingListCap)
	for _, n := range vulnNodes {
		if len(findingList) >= findingListCap {
			break
		}
		var fp map[string]any
		_ = json.Unmarshal(n.Payload, &fp)
		m := map[string]any{"id": n.ID, "summary": fp["summary"]}
		if from := factFrom[n.ID]; from > 0 {
			m["from_intent"] = from // 이 취약점을 만든 인텐트
		}
		findingList = append(findingList, m)
	}
	out["finding_list"] = findingList
	// recent_facts: 접히지 않은 사실 중 최신 창 하나(≤N, factNodes는 id 내림차순이라 최신이 앞). 이미
	// digest에 접혔고 여전히 콜드인 것(hidden)은 cold_digests로 나가므로 여기서 반복하지 않는다. 항목마다 {id, summary, from_intent?,
	// confidence?}. evidence 등 상세는 node_detail(id)로, 더 이전 것은 list_facts로 넘겨 본다.
	const recentFactsCap = 20
	recentFacts := make([]map[string]any, 0, recentFactsCap)
	for _, n := range factNodes {
		if len(recentFacts) >= recentFactsCap {
			break
		}
		if hidden(n.ID) {
			continue // 이미 digest에 접혔고 여전히 콜드 — cold_digests 참고
		}
		m := compactNode(n)
		if from := factFrom[n.ID]; from > 0 {
			m["from_intent"] = from // 이 사실을 만든 인텐트
		}
		// confidence를 개요에 싣는다: 계획자가 어떤 결론이 inferred일 뿐인지 한눈에 보게 한다(특히 부정적 결론을
		// 확정된 것으로 여기지 않도록). evidence는 길어서 node_detail(id)에 맡긴다.
		var fp map[string]any
		if json.Unmarshal(n.Payload, &fp) == nil {
			if c, ok := fp["confidence"].(string); ok && c != "" {
				m["confidence"] = c
			}
		}
		recentFacts = append(recentFacts, m)
	}
	out["recent_facts"] = recentFacts
	// recent_done_intents: 접히지 않은 종료된 인텐트 중 최신 창 하나(≤N, recentDone은 이미 id 내림차순).
	// 더 이전 것은 done_intents_total 개수 + node_detail(id)로 본다.
	const recentDoneCap = 12
	if len(recentDone) > recentDoneCap {
		recentDone = recentDone[:recentDoneCap]
	}
	out["recent_done_intents"] = compactIntents(recentDone, parentsOf, yieldsOf, tokens)
	// 종료 상황(한계 수익): 최근 N번의 계획 라운드 이후 작업 전체에 새 fact/finding 산출이 있었는지.
	// 연속 ≥3라운드 새 산출이 0이고 frontier가 비면 → goal_met으로 종료하라고 알린다(예산 보호:
	// 이때 계속 배정하면 산출 없이 token만 태울 가능성이 크다). 프로그램이 계산해 여기에 두므로 planner가 직접 셀 필요가 없다.
	if t.ts != nil && t.taskID > 0 {
		out["stall"] = t.stallOverview()
	}
	// Guard 귀속(ok/blocked/error 개수): blocked가 높음=대상이 방어 중(WAF/차단 규칙)이며 같은
	// 수법을 계속 쓰면 token만 태운다. error가 높음=도구/환경에 문제가 있다. nil(연결되지 않음, 예: 테스트 구성)=블록 생략.
	if t.attributions != nil {
		if att := t.attributions(); len(att) > 0 {
			out["guard_attributions"] = att
		}
	}
	// 호스트 도구 점검: 이 머신의 PATH에서 Bash로 바로 호출할 수 있는 도구(사용 가능/없음+설치 안내).
	// 인텐트를 배정하며 수단을 고를 때 가진 것을 기준으로 한다. 바이너리 배포 형태에서는 시스템에 있는 것을 그대로 쓸 수 있다.
	out["tools"] = hosttools.Summary()
	// cold-digest §6.1: 접힌 콜드 영역의 digest body이며 최신 구성원 시각 내림차순으로 앞쪽 N건을 가져온다. 잘린 더 오래된 digest는
	// id만 준다(여전히 expand_digest로 펼칠 수 있다). 콜드 영역의 유일한 출구가 끝없이 길어지는 일을 막는다.
	const coldDigestsCap = 15
	if cds, more := coldDigestsRecent(t.ts, coldDigestsCap); len(cds) > 0 {
		out["cold_digests"] = cds // [{id, body, member_count}] — body를 바로 읽는다 (§6.1)
		if len(more) > 0 {
			out["cold_digests_more"] = more // 잘린 더 오래된 digest의 id. expand_digest(id)로 펼친다
		}
	}
	// the original task (root) so the planner always has it, not just the
	// decomposed goals.
	if description, goal, err := t.ts.Root(); err == nil {
		out["task"] = map[string]any{"description": description, "goal": goal}
	}
	// Direct source tasks are a live, read-only blackboard view. Keep their
	// summaries in a separate field so their intents never enter this task's
	// frontier or get mistaken for locally claimable work.
	out["related_tasks"] = t.relatedTaskOverviews()
	// coverage: 대략적인 자산 테스트 커버리지 참고치. 범위(task_scope) 안의 자산 중 fact가 건드린
	// 비율 + by_type(유형별 총수/테스트 완료). 테스트하지 않은 구체적 자산은 agent가 필요할 때 list_untested_assets를 호출해 스스로 판단한다. 작업 컨텍스트에만 있다.
	// 자산 커버리지 기능이 꺼져 있으면(coverageDisabled): host_count(대상 호스트 수에 대한 인지 정보)만 남기고
	// denominator/tested/pct/by_type/note 등 커버리지 지표는 버려, 컨텍스트를 오염시키지 않고
	// 이미 숨긴 add_task_scope/list_untested_assets를 유도하지도 않게 한다.
	if t.as != nil && t.ts != nil && t.taskID > 0 {
		{
			m := map[string]any{}
			if !t.coverageDisabled {
				if cov, err := t.as.TaskCoverageWithSources(t.taskID); err == nil {
					m["denominator"] = cov.Denominator
					m["tested"] = cov.Tested
					m["by_type"] = cov.ByType
					m["note"] = "coverage 자산 테스트 커버리지(API 등 관련 자산 포함)이며 대략적 추정으로 참고용입니다: 현재 작업과 직접 연관된 작업의 scope, 사실 앵커를 포함하며 연관 scope는 읽기 전용입니다. 컨테이너형 자산/대량 열거는 값을 낮추므로 이를 근거로 테스트가 끝났다고 보지 마세요. add_task_scope로 이 작업 범위를 보충하고, list_untested_assets로 미테스트 자산을 볼 수 있습니다【보통 list_untested_assets는 호출하지 않고 작업대로 진행하면 됩니다】;"
					if cov.Denominator == 0 {
						m["pct"] = nil
						m["status"] = "범위가 고정되지 않음"
					} else {
						m["pct"] = cov.Pct
					}
				}
			}
			if hosts, err := t.as.HostsByTaskWithSources(t.taskID); err == nil {
				// 호스트 총수만 주고 host 목록을 graph_overview에 더는 늘어놓지 않는다(범위가 큰 작업에서는
				// 매 라운드 반복해서 실리는 대량의 문자열이라 계획 의사결정에 가치가 적다). 구체적 호스트는 필요할 때 list_assets로 조회한다.
				m["host_count"] = len(hosts)
			}
			// v0.4.100 커버리지 매트릭스: asset × dimension의 유일한 진실 공급원. planner의 배정,
			// 엔진 nudge, autopilot 연장, 보고서가 모두 여기서 수치를 가져와 서로 다른 세 기준이 생기는 일을 막는다.
			if !t.coverageDisabled {
				if cm := t.coverageMatrix(); cm != nil && cm.Assets > 0 {
					cmv := map[string]any{
						"assets":          cm.Assets,
						"tested":          cm.Tested,
						"in_progress":     cm.InProgress,
						"untested_assets": cm.UntestedAssets,
						"findings":        cm.Findings,
						"by_dimension":    cm.ByDimension,
					}
					if len(cm.TopGaps) > 0 {
						cmv["top_gaps"] = cm.TopGaps
					}
					m["matrix"] = cmv
				}
			}
			if len(m) > 0 {
				out["coverage"] = m
			}
		}
	}
	return out
}

// workerOverviewData is the worker-start lean situational snapshot. 작업 5 실측에서
// worker가 전체 token의 76.8%를 차지했고 인텐트당 평균 ≈300만 input이었다. worker가 시작할 때마다
// planner급 상황 정보를 통째로 다시 만들고(콜드 그래프×2, 전체 계보 edges, 인텐트 token 대장, 계산 후 바로 버리는 커버리지 CTE,
// cold_digests의 전체 body) 이를 그대로 시작 메시지에 주입한 것이 가장 큰 고정 낭비였다. worker는
// 중복 제거와 연상을 위해 '다른 쪽이 무엇을 발견했는지'만 필요하다: goals/hints/개수/최신 findings/facts/루트 작업/
// host 도구 현황. 계획 전용 필드(frontier, running/recent_done intents, cold 접힘,
// stall, guard 귀속, related_tasks, lineage, TokenByIntent, coverage)는 모두
// worker 뷰에 넣지 않는다. 시작할 때마다의 재구성 계산을 아끼고 주입 접두부도 가장 짧게 줄인다.
func (t *ToolSet) workerOverviewData() map[string]any {
	out := map[string]any{}
	goals, _ := t.ts.ListByKind(db.KindGoal, 100)
	gsum := make([]map[string]any, 0, len(goals))
	for _, g := range goals {
		var p map[string]any
		_ = json.Unmarshal(g.Payload, &p)
		gm := map[string]any{"id": g.ID, "state": g.State, "text": p["text"]}
		if c, ok := p["criteria"].(string); ok && strings.TrimSpace(c) != "" {
			gm["criteria"] = c
		}
		gsum = append(gsum, gm)
	}
	out["goals"] = gsum
	hints, _ := t.ts.ListByKind(db.KindHint, 20)
	hsum := make([]map[string]any, 0, len(hints))
	for _, h := range hints {
		var p map[string]any
		_ = json.Unmarshal(h.Payload, &p)
		hsum = append(hsum, map[string]any{"id": h.ID, "state": h.State, "text": p["text"]})
	}
	out["hints"] = hsum
	vulnNodes, _ := t.ts.ListByKind(db.KindFinding, 1000)
	factNodes, _ := t.ts.ListByKind(db.KindFact, 1000)
	out["findings_total"] = len(vulnNodes)
	out["facts"] = len(factNodes)
	const findingListCap = 10
	findingList := make([]map[string]any, 0, findingListCap)
	for _, n := range vulnNodes {
		if len(findingList) >= findingListCap {
			break
		}
		var fp map[string]any
		_ = json.Unmarshal(n.Payload, &fp)
		findingList = append(findingList, map[string]any{"id": n.ID, "summary": fp["summary"]})
	}
	out["finding_list"] = findingList
	const recentFactsCap = 20
	recentFacts := make([]map[string]any, 0, recentFactsCap)
	for _, n := range factNodes {
		if len(recentFacts) >= recentFactsCap {
			break
		}
		m := compactNode(n)
		var fp map[string]any
		if json.Unmarshal(n.Payload, &fp) == nil {
			if c, ok := fp["confidence"].(string); ok && c != "" {
				m["confidence"] = c
			}
		}
		recentFacts = append(recentFacts, m)
	}
	out["recent_facts"] = recentFacts
	out["tools"] = hosttools.Summary()
	if t.as != nil && t.taskID > 0 {
		if hosts, err := t.as.HostsByTaskWithSources(t.taskID); err == nil {
			out["host_count"] = len(hosts)
		}
	}
	if description, goal, err := t.ts.Root(); err == nil {
		out["task"] = map[string]any{"description": description, "goal": goal}
	}
	return out
}

func inheritedMap(m map[string]any, sourceTaskID int64) map[string]any {
	m["source_task_id"] = sourceTaskID
	m["inherited"] = true
	return m
}

const (
	relatedOverviewTotalTextRunes      = 48_000
	relatedOverviewMaxTextPerSource    = 8_000
	relatedOverviewMaxGoalsPerSource   = 8
	relatedOverviewMaxHintsPerSource   = 6
	relatedOverviewMaxFactsPerSource   = 12
	relatedOverviewMaxFindingsPerTask  = 6
	relatedOverviewMaxIntentsPerTask   = 8
	relatedOverviewMaxScopePerSource   = 12
	relatedOverviewMaxDigestsPerSource = 6
)

// overviewTextBudget bounds inherited prompt text while preserving a fair slice
// for every direct source. Full evidence remains available through the on-demand
// read tools, so truncation here does not discard persisted blackboard data.
type overviewTextBudget struct {
	remaining int
	truncated bool
}

func relatedOverviewBudgetForSources(sourceCount int) int {
	if sourceCount <= 0 {
		return 0
	}
	if sourceCount > db.MaxTaskSourceCount {
		sourceCount = db.MaxTaskSourceCount
	}
	perSource := relatedOverviewTotalTextRunes / sourceCount
	if perSource > relatedOverviewMaxTextPerSource {
		perSource = relatedOverviewMaxTextPerSource
	}
	return perSource
}

func (b *overviewTextBudget) take(value any, fieldLimit int) string {
	var text string
	switch value := value.(type) {
	case string:
		text = strings.TrimSpace(value)
	case nil:
		return ""
	default:
		text = strings.TrimSpace(fmt.Sprint(value))
	}
	if text == "" {
		return ""
	}
	if b.remaining <= 0 || fieldLimit <= 0 {
		b.truncated = true
		return ""
	}
	runes := []rune(text)
	limit := fieldLimit
	if limit > b.remaining {
		limit = b.remaining
	}
	if len(runes) > limit {
		b.truncated = true
		if limit == 1 {
			text = "…"
		} else {
			text = string(runes[:limit-1]) + "…"
		}
		runes = []rune(text)
	}
	b.remaining -= len(runes)
	return text
}

func recentTerminalIntents(store *db.ExplorationStore, limit int) []*db.Node {
	if limit <= 0 {
		return []*db.Node{}
	}
	const batch = 300
	cursor := int64(0)
	out := make([]*db.Node, 0, limit)
	for len(out) < limit {
		page, more, err := store.ListByKindPage(db.KindIntent, cursor, batch)
		if err != nil || len(page) == 0 {
			break
		}
		for _, intent := range page {
			switch intent.State {
			case "done", "blocked", "exhausted", "stopped":
				out = append(out, intent)
			}
			if len(out) >= limit {
				break
			}
		}
		if !more {
			break
		}
		cursor = page[len(page)-1].ID
	}
	return out
}

// relatedTaskOverviews distills persistent blackboard state from direct source
// tasks. It intentionally reads each source's local store methods, never its own
// related sources, so inheritance is one level only.
func (t *ToolSet) relatedTaskOverviews() []map[string]any {
	sources, err := t.ts.DirectSourceStores()
	if err != nil {
		return []map[string]any{}
	}
	if len(sources) > db.MaxTaskSourceCount {
		sources = sources[:db.MaxTaskSourceCount]
	}
	perSourceTextBudget := relatedOverviewBudgetForSources(len(sources))
	out := make([]map[string]any, 0, len(sources))
	for _, source := range sources {
		ts := source.Store
		// §2 cross-task: render the source task's OWN folded view — fold out the
		// members it has already folded, and surface its cold_digests read-only.
		hidden := hiddenMembersFor(ts)
		budget := overviewTextBudget{remaining: perSourceTextBudget}
		item := map[string]any{
			"source_task_id": source.Task.TaskID,
			"inherited":      true,
			"task": map[string]any{
				"description": budget.take(source.Task.Description, 800),
				"goal":        budget.take(source.Task.Goal, 800),
				"status":      source.Task.Status,
			},
		}
		stats, statsErr := ts.Stats()

		edges, _ := ts.Edges(5000)
		parentsOf := map[int64][]int64{}
		yieldsOf := map[int64][]int64{}
		factFrom := map[int64]int64{}
		for _, edge := range edges {
			switch edge.Rel {
			case db.RelDerivedFrom, db.RelSpawns:
				parentsOf[edge.To] = append(parentsOf[edge.To], edge.From)
			case db.RelYields:
				yieldsOf[edge.From] = append(yieldsOf[edge.From], edge.To)
				factFrom[edge.To] = edge.From
			}
		}

		goals, _ := ts.ListByKind(db.KindGoal, relatedOverviewMaxGoalsPerSource)
		goalSummary := make([]map[string]any, 0, len(goals))
		for _, goal := range goals {
			var payload map[string]any
			_ = json.Unmarshal(goal.Payload, &payload)
			goalSummary = append(goalSummary, inheritedMap(map[string]any{
				"id": goal.ID, "state": goal.State, "text": budget.take(payload["text"], 400),
			}, source.Task.TaskID))
		}
		item["goals"] = goalSummary

		hints, _ := ts.ListByKind(db.KindHint, relatedOverviewMaxHintsPerSource)
		hintSummary := make([]map[string]any, 0, len(hints))
		for _, hint := range hints {
			var payload map[string]any
			_ = json.Unmarshal(hint.Payload, &payload)
			hintSummary = append(hintSummary, inheritedMap(map[string]any{
				"id": hint.ID, "state": hint.State, "text": budget.take(payload["text"], 400),
			}, source.Task.TaskID))
		}
		item["hints"] = hintSummary

		facts, _ := ts.ListByKind(db.KindFact, relatedOverviewMaxFactsPerSource)
		findings, _ := ts.ListByKind(db.KindFinding, relatedOverviewMaxFindingsPerTask)
		intentNodes, _ := ts.ListByKind(db.KindIntent, 300)
		terminalIntent := make(map[int64]bool, len(intentNodes))
		for _, intent := range intentNodes {
			terminalIntent[intent.ID] = inheritedIntentSummaryState(intent.State)
		}
		item["facts"] = len(facts)
		item["findings"] = len(findings)
		if statsErr == nil {
			item["facts"] = stats[db.KindFact]
			item["findings"] = stats[db.KindFinding]
			if stats[db.KindGoal] > len(goals) || stats[db.KindHint] > len(hints) ||
				stats[db.KindFact] > len(facts) || stats[db.KindFinding] > len(findings) {
				budget.truncated = true
			}
		}
		recentFindings := make([]map[string]any, 0, len(findings))
		for _, finding := range findings {
			entry := inheritedMap(compactFinding(finding), source.Task.TaskID)
			entry["summary"] = budget.take(entry["summary"], 400)
			recentFindings = append(recentFindings, entry)
		}
		item["recent_findings"] = recentFindings
		recentFacts := make([]map[string]any, 0, len(facts))
		for _, fact := range facts {
			if hidden(fact.ID) {
				continue // folded into this source's cold_digests — shown there (§2/§6.2)
			}
			m := inheritedMap(compactNode(fact), source.Task.TaskID)
			m["summary"] = budget.take(m["summary"], 400)
			if from := factFrom[fact.ID]; from > 0 && terminalIntent[from] {
				m["from_intent"] = from
			}
			var payload map[string]any
			if json.Unmarshal(fact.Payload, &payload) == nil {
				if confidence, ok := payload["confidence"].(string); ok && confidence != "" {
					m["confidence"] = confidence
				}
			}
			recentFacts = append(recentFacts, m)
		}
		item["recent_facts"] = recentFacts

		recentDoneRaw := recentTerminalIntents(ts, relatedOverviewMaxIntentsPerTask)
		recentDone := recentDoneRaw[:0] // in-place filter: drop this source's folded intents (§2)
		for _, intent := range recentDoneRaw {
			if hidden(intent.ID) {
				continue
			}
			recentDone = append(recentDone, intent)
		}
		for _, intent := range recentDone {
			intent.Inherited = true
			intent.SourceTaskID = source.Task.TaskID
		}
		intentResults := compactIntents(recentDone, parentsOf, yieldsOf, nil)
		for i, intent := range recentDone {
			intentResults[i]["summary"] = budget.take(intentResults[i]["summary"], 400)
			acts, _, err := ts.ActivityPageForTerminalIntent(intent.ID, 0, 20)
			if err != nil {
				continue
			}
			var resultSummary, textFallback string
			for _, activity := range acts {
				switch activity.Kind {
				case "result":
					resultSummary = activity.Summary
				case "text":
					textFallback = activity.Summary
				}
			}
			if resultSummary == "" {
				resultSummary = textFallback
			}
			if resultSummary != "" {
				intentResults[i]["result_summary"] = budget.take(resultSummary, 800)
			}
		}
		item["recent_intent_results"] = intentResults
		// §2 cross-task: the source task's folded cold region, read-only, newest-member
		// first & capped like the current task's. Members (and overflow digests) are
		// resolvable via expand_digest(id)/node_detail(id), which search source tasks.
		if cds, more := coldDigestsRecent(ts, relatedOverviewMaxDigestsPerSource); len(cds) > 0 {
			for _, cd := range cds {
				cd["inherited"] = true
				cd["source_task_id"] = source.Task.TaskID
			}
			item["cold_digests"] = cds
			if len(more) > 0 {
				item["cold_digests_more"] = more // 잘린 더 오래된 digest의 id. expand_digest(id)로 펼친다
			}
		}
		if statsErr == nil {
			item["node_stats"] = stats
		}

		if t.as != nil {
			if scopeRows, err := t.as.ListTaskScope(source.Task.TaskID); err == nil && len(scopeRows) > 0 {
				scopeCount := len(scopeRows)
				if len(scopeRows) > relatedOverviewMaxScopePerSource {
					scopeRows = scopeRows[:relatedOverviewMaxScopePerSource]
					budget.truncated = true
				}
				scope := make([]map[string]any, 0, len(scopeRows))
				for _, row := range scopeRows {
					entry := map[string]any{"kind": row.Kind, "source": budget.take(row.Source, 300)}
					switch {
					case row.Domain != "":
						entry["value"] = budget.take(row.Domain, 400)
					case row.Net != "":
						entry["value"] = budget.take(row.Net, 400)
					case row.Value != "":
						entry["value"] = budget.take(row.Value, 400)
					case row.CompanyID != nil:
						entry["company_id"] = *row.CompanyID
					}
					scope = append(scope, entry)
				}
				item["asset_scope"] = scope
				item["asset_scope_count"] = scopeCount
			}
			if coverage, err := t.as.TaskCoverage(source.Task.TaskID, source.Task.ExplorationID); err == nil {
				item["asset_coverage"] = map[string]any{
					"denominator": coverage.Denominator,
					"tested":      coverage.Tested,
					"pct":         coverage.Pct,
					"by_type":     coverage.ByType,
				}
			}
		}
		if budget.truncated {
			item["summary_truncated"] = true
		}
		out = append(out, item)
	}
	return out
}

func inheritedIntentSummaryState(state string) bool {
	switch state {
	case "done", "blocked", "exhausted", "stopped":
		return true
	default:
		return false
	}
}

// compactNode distills any exploration node to id + summary + state, dropping the
// big detail/evidence (fetch that on demand via node_detail).
func compactNode(n *db.Node) map[string]any {
	var p map[string]any
	_ = json.Unmarshal(n.Payload, &p)
	m := map[string]any{"id": n.ID, "state": n.State, "summary": p["summary"]}
	if n.Inherited {
		inheritedMap(m, n.SourceTaskID)
	}
	return m
}

// compactFinding is compactNode plus the vuln-specific vulnclass/severity.
func compactFinding(n *db.Node) map[string]any {
	var p map[string]any
	_ = json.Unmarshal(n.Payload, &p)
	m := map[string]any{"id": n.ID, "state": n.State, "summary": p["summary"]}
	if n.Inherited {
		inheritedMap(m, n.SourceTaskID)
	}
	if vc, ok := p["vulnclass"]; ok && vc != nil && vc != "" {
		m["vulnclass"] = vc
	}
	if sv, ok := p["severity"]; ok && sv != nil && sv != "" {
		m["severity"] = sv
	}
	return m
}

func (t *ToolSet) listFindings() actool.CoreTool {
	return t.readExpTool("list_findings", "이 작업과 직접 연관된 작업의 【확인된 취약점】을 나열합니다(간결: id+task_id+intent_id+vulnclass+severity+요약+상태). 기본 최신 20건, limit 조정 가능(≤200), has_more=true이면 before(id)로 페이지를 넘깁니다. 연관 작업 항목에는 source_task_id/inherited=true가 붙고 읽기 전용입니다. 여기에는 취약점만 있으며, 일반 탐색 사실은 list_facts, 세부는 node_detail(id)로 봅니다.",
		obj(map[string]any{
			"limit":  intp("페이지당 개수, 기본 20, 상한 200"),
			"before": idp("페이지 커서: 이전 페이지 마지막 항목의 id. 0/생략 = 최신부터"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Limit  int             `json:"limit"`
				Before json.RawMessage `json:"before"`
			}
			_ = json.Unmarshal(in, &a)
			limit := a.Limit
			if limit <= 0 {
				limit = 20
			}
			if limit > 200 {
				limit = 200
			}
			// limit+1로 has_more를 탐지하여, 총수를 얻으려고 전체 스캔하는 일을 피한다
			f, _, _, err := t.ts.ListByKindPageWithSources(db.KindFinding, pid(a.Before), limit+1, "")
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			hasMore := false
			if len(f) > limit {
				hasMore = true
				f = f[:limit]
			}
			if err := t.ts.PopulateFindingTrafficIDs(f); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			intentOf, _ := t.ts.FindingIntentsWithSources() // finding id -> 이를 만든 intent id
			taskID := t.taskID
			if taskID <= 0 {
				taskID, _ = t.ts.TaskID()
			}
			out := make([]map[string]any, 0, len(f))
			for _, n := range f {
				m := compactFinding(n)
				if n.FindingID > 0 {
					m["finding_id"], m["finding_node_id"], m["traffic_count"] = n.FindingID, n.ID, n.TrafficCount
				}
				if n.Inherited {
					m["task_id"] = n.SourceTaskID
				} else {
					m["task_id"] = taskID
				}
				if iid, ok := intentOf[n.ID]; ok {
					m["intent_id"] = iid
				}
				out = append(out, m)
			}
			resp := map[string]any{"findings": out, "has_more": hasMore, "limit": limit}
			if len(out) > 0 {
				resp["next_before"] = out[len(out)-1]["id"]
			}
			return jsonResult(resp)
		})
}

// factsPageSize is the default page size for list_facts. Facts pile up on long
// tasks; returning all of them at once (the old behaviour) could blow up the
// context, so default to the newest page and let the agent page/filter for more.
const factsPageSize = 20

func (t *ToolSet) listFacts() actool.CoreTool {
	return t.readExpTool("list_facts", "이 작업과 직접 연관된 작업의 【탐색 사실/결론】을 최신순으로 페이지 단위로 나열합니다(간결: id+요약+상태, 긴 요약은 잘리며 전문은 node_detail(id)). 파라미터는 모두 선택: limit(기본 20, 상한 100), before(커서, 이전 페이지가 반환한 next_before를 넘기면 더 오래된 페이지; 생략/0=최신 페이지), q(요약 키워드 필터). {facts, total, has_more, next_before}를 반환합니다: total은 필터 후 총수이며, has_more=true이면 next_before로 계속 넘깁니다. 연관 작업 항목에는 source_task_id/inherited=true가 붙고 읽기 전용입니다. 취약점은 list_findings를 보세요.",
		obj(map[string]any{
			"limit":  intp("반환 개수, 기본 20, 상한 100"),
			"before": intp("페이지 커서: id가 이 값보다 작은 더 오래된 사실만 반환. 생략 또는 0 = 최신 페이지"),
			"q":      str("사실 요약 키워드로 필터(대소문자 무시). 생략 = 필터 없음"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Limit  int    `json:"limit"`
				Before int64  `json:"before"`
				Q      string `json:"q"`
			}
			_ = json.Unmarshal(in, &a)
			limit := a.Limit
			if limit <= 0 {
				limit = factsPageSize
			}
			if limit > 100 {
				limit = 100
			}
			f, hasMore, total, err := t.ts.ListByKindPageWithSources(db.KindFact, a.Before, limit, strings.TrimSpace(a.Q))
			if err != nil {
				return actool.Result{}, err
			}
			out := make([]map[string]any, 0, len(f))
			for _, n := range f {
				out = append(out, compactFact(n))
			}
			res := map[string]any{"facts": out, "total": total, "has_more": hasMore}
			if hasMore && len(f) > 0 {
				res["next_before"] = f[len(f)-1].ID // 이 값을 되돌려 주면 다음 페이지(더 오래된 것)를 가져온다
			}
			return jsonResult(res)
		})
}

// factSummaryMax caps a fact summary in list_facts output. Facts carry one-line
// conclusions, but nothing enforces brevity; a runaway summary must not bloat a
// whole page. Full text stays available via node_detail(id).
const factSummaryMax = 160

// compactFact is compactNode with the summary rune-capped for list_facts, so a
// page of facts stays bounded regardless of how long any single summary grew.
func compactFact(n *db.Node) map[string]any {
	m := compactNode(n)
	if s, ok := m["summary"].(string); ok && len([]rune(s)) > factSummaryMax {
		m["summary"] = string([]rune(s)[:factSummaryMax]) + "…"
		m["summary_truncated"] = true
	}
	return m
}

func (t *ToolSet) nodeDetail() actool.CoreTool {
	return t.readExpTool("node_detail", "id로 이 작업 또는 직접 연관된 작업의 【탐색 그래프 노드】 전체 내용을 가져옵니다. 상속 노드에는 source_task_id/inherited=true가 붙고 읽기 전용입니다. list_facts/list_findings/graph_overview가 반환한 탐색 노드 id에만 쓰며, 자산은 list_assets를 쓰세요.",
		obj(map[string]any{"id": idp("탐색 그래프 노드 id(자산 id 아님)")}, "id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				ID json.RawMessage `json:"id"`
			}
			_ = json.Unmarshal(in, &a)
			id := pid(a.ID)
			if id <= 0 {
				return actool.Errorf("id는 필수입니다"), nil
			}
			n, err := t.ts.GetNodeWithSources(id)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if n == nil {
				return actool.Errorf(fmt.Sprintf("탐색 노드 %d을(를) 찾지 못했습니다. 자산을 찾으려는 것이라면 list_assets를 쓰세요(자산과 탐색 노드는 서로 다른 id 공간이며, 자산 id를 node_detail에 넘길 수 없습니다).", id)), nil
			}
			if err := t.ts.PopulateFindingTrafficIDs([]*db.Node{n}); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			// 큰 필드 잘라 내기(R7): payload에서 문자열 하나가 상한을 넘으면(페이지 응답 원문 전체를 증거에 넣은 극단적인
			// 경우) 자르고 표시하며, 전체 원문은 필요할 때 트래픽 인덱스/페이지 조회로 가져온다. 상한 이하는 원래 바이트를 유지한다.
			if raw, ok := clipPayloadStrings(n.Payload, payloadClipMaxBytes); ok {
				n.Payload = raw
			}
			return jsonResult(n) // full payload incl. detail / evidence, plus explicit finding IDs
		})
}

// --- planner write tools ---

// intentItem은 add_intent 일괄/단건의 탐색 방향 하나다.
type intentItem struct {
	Summary   string            `json:"summary"`
	Dimension string            `json:"dimension,omitempty"` // 공격 체인 연속 전개: 임의 인텐트의 차원을 이어받음(injection/authz/…)
	AssetIDs  []json.RawMessage `json:"asset_ids"`
	ParentIDs []json.RawMessage `json:"parent_ids"`
	Priority  int               `json:"priority"`
	// Continues는 이 인텐트가 【이어 가는】 상류 인텐트 id다(0/1/여러 개).
	//
	// 필요한 이유: 이어 가기 사슬은 이전에 summary의 **자연어** 속에만 있었다('예산 때문에
	// 끊긴 인텐트 #432 이어 가기', '백엔드 재시작으로 두 번 중단된 #635/#578 이어 가기'). 실측에서 인텐트
	// 205건 중 26건이 이어 가기였고(12.7%), #660의 summary에는 '두 번 이어 감'이라고 그대로 적혀 있었다.
	//
	// 글로만 된 이어 가기에는 단점이 두 가지 있다:
	//  1. **세대를 셀 수 없다**. #660은 #635를, #635는 #578을 이어 가지만 그래프에서 #660의 parent는
	//     #14(fact)다. 이어 가기 관계가 데이터 계층에 전혀 표현되지 않아 '이 사슬이 벌써 몇
	//     세대째인지' 답할 수 없다. 그런데 세대 수야말로 무한 계속 배정을 막는 핵심 게이트다.
	//  2. **조회할 수 없다**. '#578을 이어 간 모든 인텐트'를 찾으려면 summary 텍스트를 전체 스캔할 수밖에 없다.
	//
	// 구조화한 뒤: 이어 가기 세대를 계산하고 조회하고 제한할 수 있다. parent_ids의 의미는 바뀌지 않는다(
	// fact/finding에만 걸 수 있으며 인텐트는 확인된 지식에 앵커되어야 한다). continues는 **추가적인** 이어 가기
	// 표시이며 parent_ids를 대신하지 않는다.
	Continues []json.RawMessage `json:"continues"`
	// Hypothesis 이 방향의 가설(선택): 어느 fact의 무엇을 근거로 한 추측인지, fact id를 인용한다.
	// worker는 이를 받아 'definition of done'의 검증 목표로 삼는다(v0.3.95 B3).
	Hypothesis string `json:"hypothesis"`
	// SuccessCriteria 어떻게 되면 성공/실패인지(선택): 얻기를 기대하는 fact/finding의 형태.
	SuccessCriteria string `json:"success_criteria"`
	// RequiresIntents는 엄격한 직렬 사슬의 선행 인텐트 id다(플랫폼 스위치가 꺼져 있으면 기록용일 뿐이다).
	RequiresIntents []json.RawMessage `json:"requires_intents"`
}

// addOneIntent는 인텐트 노드를 하나 만들고 상류 계보를 연결한 뒤 id를 반환한다.
// 제약: 인텐트는 확인된 지식에만 앵커할 수 있다. parent_id는 모두 이미 존재하는 fact/finding
// 노드여야 한다(다른 인텐트/목표/힌트에 걸 수 없다). 최상위의 완전히 새로운 방향은 parent_ids를 비우며 폴백으로 origin fact에 연결한다.
// 이로써 "모든 인텐트가 fact 노드에 연결되고, 근거 없는 계획이 아니라 발견이 이끈다"는 점이 생성 경로에서 강제된다.
func (t *ToolSet) addOneIntent(it intentItem) (int64, error) {
	summary := clampIntentSummary(it.Summary)
	if strings.TrimSpace(summary) == "" {
		return 0, fmt.Errorf("summary는 비어 있을 수 없습니다")
	}
	// 인텐트 입도 게이트(v0.4.44): 인텐트 summary는 작업 description/goal의 복창이어서는 안 된다.
	// 첫 라운드의 가장 흔한 실수가 planner가 전체 목표를 그대로 인텐트 하나로 포장해 배정하는 것이고, worker가
	// 받으면 작업 전체를 받은 셈이 된다. 여기서는 '접두사 일치 + 길이'로 결정적으로 감지한다.
	if rootDesc, rootGoal, rootErr := t.ts.Root(); rootErr == nil {
		for _, src := range []string{rootDesc, rootGoal} {
			src = strings.TrimSpace(src)
			if len(src) < 40 {
				continue
			}
			// 목표 텍스트의 앞 60바이트로 접두사 일치를 본다('복창'과 '정상 인용'을 구분하기에 충분하다)
			probe := src
			if len(probe) > 60 {
				probe = probe[:60]
			}
			if strings.Contains(summary, probe) {
				return 0, fmt.Errorf(
					"의도 summary가 작업 목표/설명을 되풀이한 것이며 실행 가능한 하위 단계가 아닙니다." +
						"구체적인 의도 3–5개로 나누세요(예: 「DNS 해석 + 서브도메인 열거」「포트 스캔과 서비스 식별」「미인증 면 탐지」 등)," +
						"각 summary에는 【어떤 자산에 + 어떤 구체적 동작을 + 기대 산출】을 분명히 씁니다. 전체 목표의 배경은 작업 설명에 두면 되며 되풀이할 필요가 없습니다.")
			}
		}
	}
	// 먼저 앵커를 검증한다(노드 생성 전에 하여, 잘못된 앵커가 고아 인텐트를 남기지 않게 한다).
	parents := pidList(it.ParentIDs)
	for _, pidv := range parents {
		n, err := t.ts.GetNodeWithSources(pidv)
		if err != nil || n == nil {
			return 0, fmt.Errorf("parent_id %d은(는) 이 작업이나 직접 연관된 작업에 존재하지 않습니다: parent_ids는 이미 존재하는 【사실(fact)/발견(finding)】 노드 id여야 합니다. 최상위의 완전히 새로운 방향이면 parent_ids를 비워 두세요", pidv)
		}
		if n.Kind != db.KindFact && n.Kind != db.KindFinding {
			return 0, fmt.Errorf("parent_id %d은(는) %q 노드이므로 의도 앵커가 될 수 없습니다: 의도는 확인된 【사실(fact)/발견(finding)】에만 고정할 수 있으며 의도/목표/힌트에 걸 수 없습니다. 최상위의 완전히 새로운 방향이면 parent_ids를 비워 두세요", pidv, n.Kind)
		}
	}
	priority := it.Priority
	if priority == 0 {
		priority = 5
	}
	// 이어 가기 검증 + 세대 계산.
	//
	// 제약: continues는 **이미 존재하는 인텐트** 노드만 가리킬 수 있다(이어 가는 것은 사실이 아니라
	// 탐색 방향이다). 세대 = 1 + 상류 이어 가기 사슬의 최대 세대.
	//
	// 세대 상한이 있는 이유: 이어 가기 사슬은 게이트가 없으면 끝없이 길어진다. 운영 환경에서 3세대 이어 가기
	// (#635 → #578 → #660)를 실측했고, 요약에는 '백엔드 재시작으로 두 번 중단된 #635/#578을 이어, 계속해서
	// ZStack 관리 API 자격 증명이라는 핵심 사슬을 공략(#635는 지난 라운드에 이미 56라운드/28분까지 진행)'이라고 적혀 있었다.
	// 세대마다 컨텍스트를 처음부터 다시 만들고 같은 파일들을 거듭 읽고 같은 자산들을 거듭 스캔했는데, 이어 가던
	// 그 사슬은 애초에 계속할 가치가 없었을 수도 있다.
	continues := pidList(it.Continues)
	depth := 1
	for _, cid := range continues {
		cn, err := t.ts.GetNodeWithSources(cid)
		if err != nil || cn == nil {
			return 0, fmt.Errorf("continues %d이(가) 존재하지 않습니다: continues에는 이미 존재하는 【의도】 노드 id만 넣을 수 있습니다", cid)
		}
		if cn.Kind != db.KindIntent {
			return 0, fmt.Errorf("continues %d은(는) %q 노드이므로 이어 가기 출처가 될 수 없습니다: continues에는 【의도】 id만 넣을 수 있습니다(이어 가는 대상은 탐색 방향 하나)", cid, cn.Kind)
		}
		// 【실행 중인】 인텐트에서는 이어 갈 수 없다. 병렬 경쟁이 되기 때문이다.
		// open은 허용한다: 일시 중지로 되돌아온 인텐트일 수 있고, planner가 각도를 바꿔 이어 가야 한다고 보는 것은 합당하다.
		if cn.State == "running" {
			return 0, fmt.Errorf("continues %d은(는) 실행 중이라 이어 갈 수 없습니다: 끝난 뒤에 이어 가기 의도를 배정하세요", cid)
		}
		if d := continuationDepthOf(cn); d+1 > depth {
			depth = d + 1
		}
	}
	if depth > maxContinuationDepth {
		return 0, fmt.Errorf("이어 가기 세대가 상한(%d세대)에 도달했습니다: 이 방향은 이미 %d번 이어졌으며, 더 이어 가면 반복 작업일 가능성이 큽니다."+
			"다음 중 하나로 바꾸세요: ① 본질적으로 다른 공략(입구/방법/대상 면 변경) ② 또는 이 방향을 포기하고 아직 다루지 않은 방향으로 전환",
			maxContinuationDepth, depth)
	}
	requires := pidList(it.RequiresIntents)
	for _, rid := range requires {
		rn, err := t.ts.GetNode(rid)
		if err != nil || rn == nil {
			return 0, fmt.Errorf("requires_intents %d이(가) 이 작업에 존재하지 않습니다: 이 작업에 이미 있는 의도 id만 넣을 수 있습니다", rid)
		}
		if rn.Kind != db.KindIntent {
			return 0, fmt.Errorf("requires_intents %d은(는) %q 노드입니다: 의도 id만 넣을 수 있습니다(선행 조건은 탐색 방향 하나)", rid, rn.Kind)
		}
		if rn.State == "deleted" {
			return 0, fmt.Errorf("requires_intents %d은(는) 삭제되어 선행 조건이 될 수 없습니다", rid)
		}
	}
	anchors := pidList(it.AssetIDs)
	// S0: 인텐트가 참조하는 자산은 반드시 차단 게이트를 통과해야 한다(금지되었거나 허용 범위에 없는 자산은 배정하지 않는다).
	if t.as != nil && t.taskID > 0 && len(anchors) > 0 {
		hits, err := t.as.CheckAssetsIntercept(t.taskID, anchors)
		if err != nil {
			return 0, fmt.Errorf("자산 차단 검사 실패: %w", err)
		}
		if len(hits) > 0 {
			var b strings.Builder
			fmt.Fprintf(&b, "의도 「%s」에 연결된 자산이 테스트 범위 검사를 통과하지 못했습니다. 관련 자산 테스트를 중지하세요: ", it.Summary)
			for _, h := range hits {
				fmt.Fprintf(&b, "\n - %s", h.Describe())
			}
			return 0, fmt.Errorf("%s", b.String())
		}
		// S1b: 앵커는 승인된 범위 안에도 있어야 한다. 범위를 벗어난 앵커는 바로 배정을 거부한다.
		if msg := t.requireAssetInApprovedScope(anchors); msg != "" {
			return 0, fmt.Errorf("%s", msg)
		}
	}
	payload := map[string]any{"summary": summary}
	if h := strings.TrimSpace(it.Hypothesis); h != "" {
		payload["hypothesis"] = h
	}
	if sc := strings.TrimSpace(it.SuccessCriteria); sc != "" {
		payload["success_criteria"] = sc
	}
	if len(anchors) > 0 {
		payload["asset_ids"] = anchors
	}
	if len(continues) > 0 {
		// 구조화된 필드로 저장하여 이어 가기 세대를 계산하고 조회할 수 있게 한다(intentItem.Continues 주석 참고).
		payload["continues"] = continues
		payload["continuation_depth"] = depth
	}
	if len(requires) > 0 {
		payload["requires_intents"] = requires
	}
	// 배정 중복 제거: 같은 작업에 매우 비슷한 open/running 인텐트가 이미 있으면 다시 내려보내지 않는다. 병렬
	// worker 둘이 같은 일을 하는 것은 순전한 낭비다. planner는 안내를 보고 차이가 나게 고쳐 쓸 수 있다.
	if existID, existSum, similar, err := t.ts.FindSimilarOpenIntent(summary); err == nil && similar {
		return 0, fmt.Errorf("매우 비슷한 미완료 의도 #%d 「%s」이(가) 이미 있어 중복 배정하지 않았습니다. 정말 다른 일을 하려면 summary에 차이를 분명히 쓰세요",
			existID, firstLine(existSum, 60))
	}
	id, err := t.ts.AddIntent(payload, priority, anchors, "planner")
	if err != nil {
		return 0, err
	}
	// upstream lineage: link each (validated) fact/finding parent → this intent, so
	// "multiple facts combine into one new intent" is expressible.
	for _, parent := range parents {
		_ = t.ts.Link(parent, db.RelDerivedFrom, id)
	}
	// a top-level intent (no explicit parent) connects to the origin fact, so every
	// intent still traces back to a fact node — at task start the only fact is the
	// origin, and the first intents derive from it.
	if len(parents) == 0 {
		if origin, _ := t.ts.OriginFactID(); origin > 0 {
			_ = t.ts.Link(origin, db.RelDerivedFrom, id)
		}
	}
	return id, nil
}

// SetIntentQueueLimit은 배정 임계값 resolver를 설치한다(nil = 제한 없음).
func (t *ToolSet) SetIntentQueueLimit(fn func() (int, int)) { t.intentQueue = fn }

// SetIntentRequiresGate는 requires_intents 직렬 게이트를 제어한다(기본 꺼짐, 기록만 함).
func (t *ToolSet) SetIntentRequiresGate(on bool) { t.intentRequiresGate = on }

// queueBudget은 배정 임계값과 worker 수를 반환한다. nil resolver = 0,0(제한 없음).
func (t *ToolSet) queueBudget() (limit, workers int) {
	if t == nil || t.intentQueue == nil {
		return 0, 0
	}
	return t.intentQueue()
}

// intentRoundAddCap은 이번 라운드에 더 추가할 수 있는 인텐트 수 상한(-1=제한 없음)과 현재 적체, 임계값을 반환한다.
//
// 임계값 T = max(limit, 2*workers):
//   - active >= T      → 이번 라운드 0건(먼저 산출을 기다린다. 계획 라운드 자체는 그대로 돌며 결과 읽기/목표 증명/사실 기록이 가능)
//   - active >= T-2    → 이번 라운드 1건(가장 핵심적인 다음 단계만 보충)
//   - 그 외             → 이번 라운드 3건
func (t *ToolSet) intentRoundAddCap() (capN, active, threshold int) {
	capN = -1
	if t.worker != "planner" {
		return
	}
	limit, workers := t.queueBudget()
	if limit <= 0 || t.ts == nil {
		return
	}
	n, err := t.ts.CountActiveIntents()
	if err != nil {
		return
	}
	active = n
	threshold = limit
	if 2*workers > threshold {
		threshold = 2 * workers
	}
	// 내부 버전 v0.12.2: 더 이상 라운드당 3건으로 고정하지 않는다. 코어가 많은 머신(workers=58)에서는 라운드당 3건으로는 영원히
	// worker를 채울 수 없어 계획 배정이 실행면을 굶긴다. 상한은 유휴 worker 수에서 도출하며
	// 라운드당 하드 상한 16 안으로 묶는다(intentRoundAddCapFor는 회귀 테스트하기 쉬운 순수 함수).
	capN = intentRoundAddCapFor(limit, workers, active)
	return
}

// maxIntentAddPerRound는 한 라운드에 새로 추가하는 인텐트의 하드 상한이다. 이것이 없으면 약한 모델이 한 번에
// 방향을 수십 건 제출할 때 대기열과 비용이 함께 터진다. 그렇다고 옛 구현처럼 3건으로
// 고정할 수도 없다. 코어가 많은 머신에서 workers=58이면 라운드당 3건으로는 영원히 worker를 채울 수 없다.
const maxIntentAddPerRound = 16

// intentRoundAddCapFor는 이번 라운드 신규 상한을 계산한다(순수 함수, 회귀 테스트에 용이).
// 의미는 내부 버전 v0.12.2와 같다: 유휴 worker 수가 동시 보충량을 정하고, 대기열 빈자리와
// 라운드당 하드 상한으로 제한한다. 대기열이 차면 0을 반환하고, worker 수를 모르면 보수적으로 3을 준다.
func intentRoundAddCapFor(limit, workers, active int) int {
	if limit <= 0 {
		return -1
	}
	if active >= limit {
		return 0
	}
	if workers <= 0 {
		return 3
	}
	headroom := workers - active
	if headroom < 1 {
		return 1
	}
	if queueRoom := limit - active; queueRoom < headroom {
		headroom = queueRoom
	}
	if headroom < 1 {
		return 1
	}
	if headroom > maxIntentAddPerRound {
		headroom = maxIntentAddPerRound
	}
	return headroom
}

func (t *ToolSet) addIntent() actool.CoreTool {
	return t.writeExpTool("add_intent", "【탐색 방향】을 생성해 frontier에 쓰고 탐색 체인에 연결합니다. 의도는 고정된 유형이 아닌 열린 탐색 방향입니다 — summary 한 문장으로 무엇을 탐색/검증/익스플로잇할지 자유롭게 기술하세요.\n"+
		"★일괄 우선: 한 라운드에 고른 여러 새 방향은 intents 배열에 넣어 한 번에 제출하세요(하나씩 호출하는 것보다 왕복이 적음). ids 배열을 반환하며 intents와 길이·순서가 같습니다(실패 항목 id=0, 세부는 errors 참조). 하나뿐이면 intents를 생략하고 최상위 summary를 바로 주세요.",
		obj(map[string]any{
			"intents":          map[string]any{"type": "array", "description": "【이것을 우선 사용】추가할 탐색 방향 배열이며 순서대로 처리합니다. 각 요소의 필드는 아래 최상위 필드(summary/asset_ids/parent_ids/priority)와 같습니다. 반환 ids는 이 배열과 길이·순서가 같습니다.", "items": map[string]any{"type": "object"}},
			"summary":          str("[단일] 이 탐색 방향을 한 문장으로: 무엇을 + 왜. 방향만 분명하면 되며 자산 id에 의존하지 않습니다."),
			"asset_ids":        map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "이 방향이 테스트/공격할 【대상 자산 id】(**가능하면 넘기세요**, 0/1/여러 개; list_assets가 반환한 자산 id이며 탐색 노드 id가 아님): 이 탐색 방향이 어떤 자산(사이트/API/파라미터/호스트 등)을 겨냥하는지. 방향이 구체적 자산을 중심으로 한다면 반드시 넘기세요 — 「이 탐색이 어떤 대상을 공격하는가」의 구조화 표시로, 커버리지 중복 제거와 의도를 자산 체인에 연결하는 데 쓰입니다. 순수 전역 정찰이라 정말 구체적 대상 자산이 없을 때만 비워 둡니다."},
			"parent_ids":       map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "상위 앵커 id(선택, 0/1/여러 개): 이 방향이 어떤 【확인된 사실(fact)/발견(finding)】을 종합해 나왔는지. **이미 존재하는 fact/finding 노드 id만 넣을 수 있고 의도/목표/힌트는 안 됩니다** — 의도는 확인된 지식에 고정되어야 하며, 발견 주도이지 허공에서 계획하는 것이 아닙니다. 여러 사실이 함께 새 의도를 낳았다면 여러 개를 넘기세요. 최상위의 완전히 새 정찰 방향은 비워 둡니다(작업 시작점 origin fact에 자동 연결)."},
			"continues":        map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "【이 방향이 옛 방향을 이어 가는 경우에만 입력】상위 【의도】 노드 id(0/1/여러 개) — 즉 끊기거나 마무리된 어느 의도를 이어서 할지. **summary에 「#NNN 이어서/계속」이라고 명시했을 때만 넣으며**, summary에 언급한 의도 id와 같아야 합니다. 이어 가기 세대에는 상한(최대 3회)이 있어 넘으면 거부됩니다 — 그때는 본질적으로 다른 공략으로 바꾸거나 다른 방향으로 돌리고 더 잇지 마세요. 최상위의 완전히 새 방향은 비워 둡니다."},
			"priority":         intp("우선순위 0-10, 기본 5. 목표에 직접 다가가는 익스플로잇 체인 단계=8-10; 새 입구 면 첫 확인=6-7; 커버리지 보충/재검토=3-4; 순수 정보=1-2. 같은 라운드의 여러 의도는 가치로 구분하고 전부 기본값 5로 두지 마세요."),
			"requires_intents": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "【엄격한 순차 체인에만 사용】이 방향이 의존하는 선행 의도 id: 이 의도들이 결과를 내기 전에는 이 의도가 worker에게 할당되지 않습니다(플랫폼 스위치가 꺼져 있으면 기록만 함). 앞 단계의 **실제 산출**이 다음 단계의 입력일 때만 넣으세요. 평행한 커버리지 방향에 넣으면 괜히 기다리게 됩니다."},
			"hypothesis":       str("【입력 권장】이 방향의 가설: 어느 fact의 무엇을 근거로 추측하는지(fact id 인용). worker는 이를 검증 목표로 삼고, 다음 라운드에 「산출이 있었는지」 판단할 때도 대조 기준이 됩니다."),
			"success_criteria": str("【입력 권장】성공/실패 판단 기준: 기대하는 fact/finding 형태(예: 「admin cookie를 얻은 요청·응답」/「파라미터 X가 인젝션 불가임을 입증하는 출력」)."),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Intents    []intentItem `json:"intents"`
				intentItem              // 단건 모드: 최상위 summary/asset_ids/parent_ids/priority
			}
			_ = json.Unmarshal(in, &a)
			batch := len(a.Intents) > 0
			items := a.Intents
			if !batch {
				items = []intentItem{a.intentItem}
			}

			origLen := len(items)
			ids := make([]int64, origLen)
			errs := map[string]string{}
			createdAny := false
			capN, active, threshold := t.intentRoundAddCap()
			for i, it := range items {
				if capN >= 0 && t.intentAdded >= capN {
					// 문구 기준(내부 버전 v0.10.25): '이번 라운드 상한'은 이번 라운드의 신규 생성 할당량이고
					// '임계값'은 작업의 미완료 인텐트 총수다. 이전에는 두 숫자가 서로 모순되어 모델을 혼란스럽게 했다.
					limit, workers := t.queueBudget()
					errs[strconv.Itoa(i)] = fmt.Sprintf(
						"배정 속도 조절: 이번 라운드에 이미 %d개를 새로 만들었습니다(라운드 상한 %d개). 작업의 미완료 의도 %d개, 임계값 %d(= max(대기열 상한 %d, 2×worker %d))이므로 이번 라운드에는 더 추가하지 않습니다."+
							"worker 산출을 기다린 뒤 배정하거나 여러 방향을 하나로 합치세요. 계획 라운드 자체에는 영향이 없으며,"+
							"결과 읽기, prove_goal, fact 쓰기는 여전히 가능합니다. intent_queue_limit=0으로 설정하면 속도 조절을 끌 수 있습니다.",
						t.intentAdded, capN, active, threshold, limit, workers)
					continue
				}
				id, err := t.addOneIntent(it)
				if err != nil {
					errs[strconv.Itoa(i)] = err.Error()
					continue
				}
				ids[i] = id
				t.intentAdded++
				createdAny = true
			}
			if len(items) < origLen {
				ids = ids[:len(items)]
			}

			// 사람이 메인 agent를 통해 인텐트를 직접 투입 → 작업이 이미 done이면(open 목표가 없는 goalless 분기)
			// running으로 되돌려야 worker가 이 인텐트를 받아 실행할 수 있다. resumeTask는 메인 agent의 Chat만 연결한다
			// (SetResumeTask). planner의 ToolSet에서는 nil이므로 planner가 직접 add_intent를 호출할 때 이 부분은
			// no-op이며 정상적인 인텐트 생성에 영향을 주지 않는다. 인텐트 노드는 위에서 이미 만들어져(open) 되살릴 때 소진된 것으로 오판되지 않는다.
			if createdAny && t.resumeTask != nil {
				t.resumeTask()
			}

			if !batch { // 단건: 기존 반환 형식 유지
				if e, bad := errs["0"]; bad {
					return actool.Errorf(e), nil
				}
				return actool.Text(fmt.Sprintf("intent created: %d", ids[0])), nil
			}
			out := map[string]any{"ids": ids}
			if len(errs) > 0 {
				out["errors"] = errs
			}
			return jsonResult(out)
		})
}

func (t *ToolSet) retireIntent() actool.CoreTool {
	return t.writeExpTool("retire_intent",
		"대기 의도(open)와 예산 소진/실행 오류/중단된 종료 상태 의도(exhausted/blocked/stopped)를 퇴역시킵니다."+
			" 새 사실이 어떤 의도의 전제를 부정했을 때 호출합니다. 예: 대상이 죽은 대상으로 확인됨,"+
			"실제 비즈니스 입구를 다른 곳에서 찾음, 또는 결론으로 그 방향이 배제됨. 종료 상태 의도가 frontier에 남아 있으면 잡음이므로 퇴역해 뷰를 정리합니다."+
			" 퇴역은 증거/계보를 지우지 않고 deleted로 설정하며 이유를 기록합니다."+
			"이후 worker에게 할당되지 않습니다. 실행 중인 의도는 퇴역시킬 수 없습니다 — 먼저 kill_work로 종료하세요. done(완료)은 제외 — 완료 상태는 계보가 있으므로 대체 시 superseded_by를 사용합니다.\n"+
			"가드레일: 라운드당 최대 6개; 『중복』 때문에 퇴역하면 superseded_by로 살아 있는 대체 의도를 지정해야 합니다(퇴역한 것을 가리키면 안 됨);"+
			"인가/규정 준수/범위 관련 이유는 플랫폼이 거부합니다(런타임 검사). 예외: 이유가 플랫폼 범위 게이트의 실제 거부(예: [scope_blocked], 자산이 차단 규칙에 거부됨)를 인용하면 전제 무효로 받아들입니다."+
			"『전제 무효』를 주장할 때는 reason에 그것을 부정한 사실/finding 노드 번호를 반드시 인용합니다.",
		obj(map[string]any{
			"ids":    map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "퇴역할 의도 노드 id(open 또는 exhausted/blocked/stopped 상태, 여러 개 가능; 이번 라운드 누적 최대 6개)"},
			"reason": str("퇴역 이유(필수): 어느 사실이 전제를 부정했는지, 또는 왜 이 방향이 더 이상 필요 없는지 분명히 쓰세요"),
			"superseded_by": map[string]any{"type": "array", "items": map[string]any{"type": "integer"},
				"description": "【중복으로 퇴역할 때 필수】이를 대체하는 살아 있는 의도 id(open/running/done). deleted된 의도를 가리키는 것은 금지입니다 — 커버리지 연결이 끊깁니다. 전제 무효 유형 퇴역에는 필요 없습니다."},
		}, "ids", "reason"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				IDs          []json.RawMessage `json:"ids"`
				Reason       string            `json:"reason"`
				SupersededBy []json.RawMessage `json:"superseded_by"`
			}
			_ = json.Unmarshal(in, &a)
			ids := pidList(a.IDs)
			reason := strings.TrimSpace(a.Reason)
			sup := pidList(a.SupersededBy)
			if len(ids) == 0 {
				return actool.Errorf("ids는 비어 있을 수 없습니다"), nil
			}
			if reason == "" {
				return actool.Errorf("reason은 필수입니다: 어느 사실/결론이 전제를 부정했는지 분명히 쓰세요"), nil
			}
			if remaining := maxIntentRetirePerRun - t.retiredThisRun; remaining <= 0 {
				return actool.Errorf(fmt.Sprintf("이번 라운드 퇴역이 상한 %d개에 도달했습니다: 먼저 worker가 적체를 소화하게 하고 다음 라운드에 정리하세요(한 라운드에 비우면 연쇄 오판 피해가 생김)", maxIntentRetirePerRun)), nil
			} else if len(ids) > remaining {
				return actool.Errorf(fmt.Sprintf("이번 라운드에 최대 %d개만 더 퇴역할 수 있는데 이번 제출은 %d개입니다: 여러 라운드로 나누고, 증거가 더 완전한 대체 방향을 우선 유지하세요", remaining, len(ids))), nil
			}
			if len(sup) > 0 {
				for _, sid := range sup {
					if sid <= 0 {
						continue
					}
					for _, id := range ids {
						if sid == id {
							return actool.Errorf(fmt.Sprintf("superseded_by는 이번에 퇴역할 의도 #%d을(를) 가리킬 수 없습니다(자기 자신으로 대체 = 커버리지 없음)", sid)), nil
						}
					}
					sn, err := t.ts.GetNode(sid)
					if err != nil || sn == nil {
						return actool.Errorf(fmt.Sprintf("superseded_by #%d이(가) 존재하지 않습니다: 대체는 이 작업에 이미 있는 의도여야 합니다", sid)), nil
					}
					if sn.Kind != db.KindIntent {
						return actool.Errorf(fmt.Sprintf("superseded_by #%d은(는) %q 노드입니다: 의도 id만 가능합니다", sid, sn.Kind)), nil
					}
					switch sn.State {
					case "open", "running", "done":
						// 살아 있는 대체가 있어 허용 가능
					default:
						return actool.Errorf(fmt.Sprintf("superseded_by #%d의 현재 상태는 %s입니다: 대체가 이미 퇴역/종료되었으므로 연쇄 퇴역을 금지합니다(이 커버리지 유형에 살아 있는 의도나 사실이 받쳐 주는지 먼저 확인하세요)", sid, sn.State)), nil
					}
				}
				reason += "; 대체 의도: " + joinNodeRefs(sup)
			}
			if reasonClaimsPremiseInvalid(reason) && !t.reasonCitesKnowledge(reason) {
				return actool.Errorf("reason이 『전제 무효/부정됨』을 주장하지만 현존하는 fact/finding 노드 번호를 인용하지 않았습니다: 부정한 사실 id를 쓰거나, 중복이라면 superseded_by로 표현하세요"), nil
			}
			retired := []int64{}
			errs := map[string]string{}
			for _, id := range ids {
				key := strconv.FormatInt(id, 10)
				n, err := t.ts.GetNode(id)
				if err != nil || n == nil {
					errs[key] = "의도가 존재하지 않습니다"
					continue
				}
				if n.Kind != db.KindIntent {
					errs[key] = "의도 노드가 아닙니다: " + n.Kind
					continue
				}
				switch n.State {
				case "open":
					// 폐기 가능
				case "exhausted", "blocked":
					// 예산 소진/실행 오류 종료 상태도 소프트 삭제(퇴역) 허용(산출과 계보 보존).
					// done은 완료 계보(yields)가 있으므로 계속 제외한다.
				case "running", "paused":
					errs[key] = "실행 중: 먼저 kill_work로 종료한 뒤 퇴역하세요"
					continue
				default:
					errs[key] = "이미 종료 상태입니다(" + n.State + "), 퇴역할 필요 없음"
					continue
				}
				if _, err := t.ts.SoftDeleteIntent(id, "planner 퇴역: "+reason); err != nil {
					errs[key] = err.Error()
					continue
				}
				t.retiredThisRun++
				retired = append(retired, id)
			}
			out := map[string]any{"retired": retired, "retired_this_round": t.retiredThisRun, "round_limit": maxIntentRetirePerRun}
			if len(errs) > 0 {
				out["errors"] = errs
			}
			return jsonResult(out)
		})
}

const maxIntentRetirePerRun = 6

func reasonClaimsPremiseInvalid(reason string) bool {
	for _, w := range []string{"前提", "否定", "失效", "证伪", "已被回答", "死目标",
		"전제", "부정", "무효", "반증", "이미 답변", "죽은 대상"} {
		if strings.Contains(reason, w) {
			return true
		}
	}
	return false
}

func (t *ToolSet) reasonCitesKnowledge(reason string) bool {
	for _, id := range nodeRefIDs(reason) {
		n, err := t.ts.GetNode(id)
		if err != nil || n == nil {
			continue
		}
		if n.Kind == db.KindFact || n.Kind == db.KindFinding {
			return true
		}
	}
	return false
}

func nodeRefIDs(s string) []int64 {
	var out []int64
	for i := 0; i < len(s); i++ {
		if s[i] != '#' {
			continue
		}
		j := i + 1
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j > i+1 {
			if n, err := strconv.ParseInt(s[i+1:j], 10, 64); err == nil && n > 0 && n < 1<<40 {
				out = append(out, n)
			}
		}
		i = j
	}
	return out
}

func joinNodeRefs(ids []int64) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, "#"+strconv.FormatInt(id, 10))
	}
	return strings.Join(parts, "/")
}

func (t *ToolSet) listGoals() actool.CoreTool {
	return t.readExpTool("list_goals", "이 작업의 목표 노드와 상태(open/met)를 나열해 달성 여부를 판단하는 데 씁니다.",
		obj(map[string]any{}),
		func(context.Context, json.RawMessage) (actool.Result, error) {
			g, _ := t.ts.ListByKind(db.KindGoal, 100)
			return jsonResult(g)
		})
}

func (t *ToolSet) proveGoal() actool.CoreTool {
	return t.writeExpTool("prove_goal", "어떤 발견/사실이 목표 달성을 증명한다고 판단할 때 호출합니다: 증거 노드를 목표 노드에 연결하고 목표를 met으로 표시합니다. 목표에 criteria가 있으면 proofs를 항목별로 제시해야 하며(항목마다 증거 노드 하나) 모두 충족해야 met이 허용됩니다.",
		obj(map[string]any{
			"goal_id":     idp("목표 노드 id"),
			"evidence_id": idp("이를 증명하는 발견/사실 노드 id(criteria가 없는 목표용)"),
			"reason":      str("이 증거가 왜 목표를 충족하는지"),
			"proofs": map[string]any{"type": "array", "description": "목표에 criteria가 있으면 필수: 항목별 검수 증거 [{criterion:해당 항목 원문, evidence_id:노드id}]. 모든 항목이 갖춰지고 증거가 high/critical이어야 met이 허용됩니다.",
				"items": map[string]any{"type": "object"}},
		}, "goal_id", "evidence_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				GoalID     json.RawMessage `json:"goal_id"`
				EvidenceID json.RawMessage `json:"evidence_id"`
				Reason     string          `json:"reason"`
				Proofs     []struct {
					Criterion  string          `json:"criterion"`
					EvidenceID json.RawMessage `json:"evidence_id"`
				} `json:"proofs"`
			}
			_ = json.Unmarshal(in, &a)
			goal, ev := pid(a.GoalID), pid(a.EvidenceID)
			if goal == 0 || ev == 0 {
				return actool.Errorf("goal_id와 evidence_id는 필수입니다"), nil
			}
			goalNode, err := t.ts.GetNode(goal)
			if err != nil || goalNode == nil || goalNode.Kind != db.KindGoal {
				return actool.Errorf("goal_id는 이 작업의 목표 노드여야 합니다(연관 작업 목표는 읽기 전용)"), nil
			}
			evidenceNode, err := t.ts.GetNodeWithSources(ev)
			if err != nil || evidenceNode == nil || (evidenceNode.Kind != db.KindFact && evidenceNode.Kind != db.KindFinding) {
				return actool.Errorf("evidence_id는 이 작업이나 직접 연관된 작업의 사실/취약점 노드여야 합니다"), nil
			}
			if msg := capabilityEvidenceError(goalNode, evidenceNode); msg != "" {
				return actool.Errorf(msg), nil
			}
			// v0.4.96(내부 버전 v0.9.49): 목표에 criteria가 있으면 항목별로 검수한다. 항목마다
			// 독립된 증거(high/critical finding)가 있어야 하고 모두 충족해야 met이다. criteria가 없는
			// 옛 목표는 capabilityGoalTerms 로직을 그대로 쓴다(하위 호환).
			var criteriaRaw string
			if goalNode.Payload != nil {
				var gp struct {
					Criteria string `json:"criteria"`
				}
				if json.Unmarshal(goalNode.Payload, &gp) == nil {
					criteriaRaw = strings.TrimSpace(gp.Criteria)
				}
			}
			var proofsJSON []byte
			if criteriaRaw != "" {
				criteria := strings.Split(criteriaRaw, "；")
				for i := range criteria {
					criteria[i] = strings.TrimSpace(criteria[i])
				}
				if len(a.Proofs) < len(criteria) {
					var unproven []string
					for i, c := range criteria {
						if i >= len(a.Proofs) {
							unproven = append(unproven, fmt.Sprintf("%d번째 항목 「%s」 증거 없음", i+1, c))
						}
					}
					return actool.Errorf(fmt.Sprintf("목표에 검수 기준 %d개가 있는데 증거는 %d개만 제공되었습니다. 다음 항목에 proof가 없습니다: %s. 항목마다 독립된 high/critical finding 노드를 증거로 쓰세요.",
						len(criteria), len(a.Proofs), strings.Join(unproven, "；"))), nil
				}
				type goalProof struct {
					Criterion   string `json:"criterion"`
					EvidenceID  int64  `json:"evidence_id"`
					EvidenceSum string `json:"evidence_summary,omitempty"`
				}
				var proofList []goalProof
				for i, pf := range a.Proofs {
					evID := pid(pf.EvidenceID)
					if evID == 0 {
						return actool.Errorf(fmt.Sprintf("%d번째 proof의 evidence_id가 없습니다", i+1)), nil
					}
					evNode, err := t.ts.GetNode(evID)
					if err != nil || evNode == nil || evNode.Kind != db.KindFinding {
						return actool.Errorf(fmt.Sprintf("%d번째 proof의 evidence_id=%d은(는) 취약점 노드(high/critical finding)여야 합니다", i+1, evID)), nil
					}
					sev := ""
					if evNode.Payload != nil {
						var fp struct {
							Severity string `json:"severity"`
						}
						if json.Unmarshal(evNode.Payload, &fp) == nil {
							sev = fp.Severity
						}
					}
					if sev != "high" && sev != "critical" {
						return actool.Errorf(fmt.Sprintf("%d번째 proof(「%s」)의 증거 severity=%q이며 high/critical이어야 합니다", i+1, criteria[i], sev)), nil
					}
					proofList = append(proofList, goalProof{
						Criterion:   criteria[i],
						EvidenceID:  evID,
						EvidenceSum: clipStr(evNodeSummary(evNode), 120),
					})
					_ = t.ts.Link(evID, db.RelProves, goal)
				}
				proofsJSON, _ = json.Marshal(proofList)
			}
			_ = t.ts.Link(ev, db.RelProves, goal)
			_ = t.ts.SetNodeState(goal, "met")
			if len(proofsJSON) > 0 {
				// proof 구조를 목표 payload에 원자적으로 병합한다(v0.4.96 내부 버전 v0.9.49 항목별 검수).
				var proofs []map[string]any
				if json.Unmarshal(proofsJSON, &proofs) == nil {
					_ = t.ts.MergeGoalPayload(goal, map[string]any{"proofs": proofs})
				}
			}
			// 목표 하나를 met으로 표시할 때마다 이 작업의 【모든 목표】가 met인지 확인한다. 그렇다면 자동으로
			// 작업 완료로 판정하며(GoalMet 설정), 모델이 goal_met을 명시적으로 호출하는 데 더는 의존하지 않는다.
			if goals, err := t.ts.ListByKind(db.KindGoal, 1000); err == nil && len(goals) > 0 {
				allMet := true
				for _, g := range goals {
					if g.State != "met" {
						allMet = false
						break
					}
				}
				if allMet {
					t.GoalMet = true
					t.Reason = fmt.Sprintf("목표 %d개가 모두 met입니다(마지막은 goal %d가 트리거)", len(goals), goal)
					return actool.Text(fmt.Sprintf("goal %d marked met. 이 작업의 모든 목표가 달성되어 작업이 자동으로 완료 판정되었습니다", goal)), nil
				}
			}
			return actool.Text(fmt.Sprintf("goal %d marked met", goal)), nil
		})
}

// evNodeSummary는 finding/fact 노드의 payload에서 summary 또는 text를 증거 요약으로 추출한다.
func clipStr(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func evNodeSummary(n *db.Node) string {
	if n == nil || n.Payload == nil {
		return ""
	}
	var p struct {
		Summary string `json:"summary"`
		Text    string `json:"text"`
	}
	if json.Unmarshal(n.Payload, &p) == nil {
		return strings.TrimSpace(p.Summary)
	}
	return ""
}

func (t *ToolSet) goalMet() actool.CoreTool {
	return writeTool("goal_met", "【작업 전체를 즉시 종료】— 작업의 【모든 목표가 정말로 달성되어 전체가 마무리됨】을 확인했을 때만 호출합니다(작업 【전체】 완료라는 점에 주의; 목표 하나/flag 하나/취약점 하나만 달성한 것은 【해당하지 않으며】 그 경우에는 prove_goal로 그 목표를 표시하면 됩니다). ⚠️이것은 「이번 계획 라운드를 끝내는」 용도가 아닙니다: 이번 라운드에 배정할 새 의도가 없거나 worker 산출을 기다리는 중이라면 【그냥 이번 라운드를 끝내고 이 도구를 호출하지 마세요】(의도 0개는 완전히 정상입니다). 정상 판정은 prove_goal로 목표를 하나씩 증명하는 것을 우선하며, goal_met은 개별 증명을 건너뛰고 전역에서 바로 마무리하는 수단일 뿐입니다.",
		obj(map[string]any{"reason": str("달성 이유(목표가 정말 달성되었다는 증거여야 하며 「이번 라운드에 새 방향 없음」 같은 라운드 종료 이유는 안 됨)")}, "reason"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct{ Reason string }
			_ = json.Unmarshal(in, &a)
			// v0.6.31 내부 버전과 같은 게이트: 미달성/미증명 목표가 있으면 전체 종료를 금지한다.
			// 옛 구현은 planner가 '한계 수익 소진'을 이유로 goal_met하여 작업을 끝낼 수 있게 했는데(목표는 unverified로 표시),
			// 화면/보고서에는 '완료됨'으로 표시되었다. 이것이 바로 '일부만 끝내고 스스로 완료로 판정'하는 일의 출처였다.
			if t.ts != nil {
				unmet := 0
				var ids []string
				if goals, err := t.ts.ListByKind(db.KindGoal, 1000); err == nil {
					for _, g := range goals {
						if g.State != "met" {
							unmet++
							if len(ids) < 5 {
								ids = append(ids, fmt.Sprintf("#%d", g.ID))
							}
						}
					}
				}
				if unmet > 0 {
					return actool.Errorf(fmt.Sprintf("아직 미달성 목표가 %d개(%s) 있어 전체 마무리를 금지합니다: goal_met은 모든 목표를 prove_goal로 증명한 뒤에만 호출할 수 있습니다. 계속 심층/익스플로잇 체인 의도를 배정하세요. 객관적으로 진행할 수 없음을 확인했다면 차단 증거를 fact로 쓰세요(시도한 수단과 실패 출력 포함). 작업은 시간 초과/라운드 상한에 따라 「미완료」로 마무리되며 달성으로 표시되지 않습니다.", unmet, strings.Join(ids, "、"))), nil
				}
			}
			t.GoalMet = true
			t.Reason = a.Reason
			// 감사 가능: goal_met은 '전체 달성을 주장'하는 것이며 prove_goal의 항목별 증거 사슬을 거치지 않았다.
			// 아직 met이 아닌 목표에 미검증 표시를 붙여야 보고서와 화면이 '증명됨'과 '주장됨'을 구분할 수 있고,
			// 게으른 종료 한 번이 검증된 달성과 똑같아 보이지 않는다.
			// t.ts가 nil이면(작업 컨텍스트가 없는 ToolSet, 예: 도구 카탈로그 구성 시점) 건너뛴다: 그 경로는
			// 원래 여기까지 오지 않지만, nil 역참조는 프로세스를 바로 죽이므로 도박할 가치가 없다.
			unproven := 0
			if t.ts != nil {
				if goals, err := t.ts.ListByKind(db.KindGoal, 1000); err == nil {
					for _, g := range goals {
						if g.State != "met" {
							unproven++
							_ = t.ts.MarkGoalUnverified(g.ID, a.Reason)
						}
					}
				}
			}
			return actool.Text(fmt.Sprintf("acknowledged: task marked complete(목표 %d개가 항목별 증거로 증명되지 않았으며 기록을 남김)", unproven)), nil
		})
}

// --- worker write tools ---

func (t *ToolSet) addFinding() actool.CoreTool {
	return rawWriteTool("report_finding", "확인된 취약점을 기록하며, evidence로 명령 출력·로그 등 검증 가능한 증거를 제공합니다. 작업 컨텍스트에서는 현재 intent_id를 넘깁니다. 반환되는 finding_id는 독립된 취약점 레코드 ID이고, finding_node_id는 탐색 노드 ID입니다(첫 줄은 이 노드 번호를 유지).", obj(map[string]any{
		"vulnclass": str("취약점 유형은 【반드시】 표준 유형에서 고르세요: " + db.VulnClassPromptText() + ". 구체적 CVE/취약점 번호는 name에 쓰고 유형은 「Known Vulnerability」을 고르세요. 정말 어느 유형에도 속하지 않을 때만 「Other」를 씁니다"), "name": str("취약점 이름"), "severity": str("critical|high|medium|low"), "summary": str("발견 요약"),
		"intent_id": idp("현재 작업의 의도 id"), "asset_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "영향받는 자산 id"},
		"evidence": str("증거/PoC 텍스트"),
		"verification_strategy": map[string]any{
			"type": "string",
			"enum": []string{"http_diff", "dual_identity", "effect_proof", "poc_replay", "oracle", "manual"},
			"description": "선택: 검증 전략. http_diff=baseline+proof 두 트래픽 대조; dual_identity=A/B 이중 신원;" +
				"effect_proof=영향 증거(데이터 획득/명령/권한); poc_replay=재실행 가능한 명령; oracle=음성 대조/validator; manual=수동 필요." +
				"생략하면 증거로 자동 추론합니다. critical/high는 명시하는 것을 권장합니다.",
		},
		"root_cause_key":   str("선택: 엔드포인트를 가로질러 같은 근본 원인을 식별하는 안정적 짧은 식별자(예: jwt-alg-none, idor-order-owner). 다른 엔드포인트에서 같은 근본 원인으로 보고하면 이것으로 병합됩니다. 확실하지 않으면 생략하세요 — 생략하면 병합이 덜 될 뿐 잘못 병합되지는 않습니다."),
		"evidence_hint_id": idp("선택: 이 작업에서 이 취약점에 해당하는 hint 노드 ID로, 그 구조화 traffic_refs를 자동으로 가져옵니다. 상속된 hint나 다른 취약점의 hint는 참조할 수 없습니다"),
		"traffic_refs": map[string]any{"type": "array", "description": "선택. HTTP/HTTPS 취약점은 먼저 검색해 요청/응답이 취약점 결론을 실제로 뒷받침하는지 하나씩 확인한 뒤 재현 순서대로 실제 ID를 넣습니다. TCP 등 비 HTTP 취약점, 미수집, 정확한 기록을 찾지 못한 경우는 생략하거나 []를 넘기며 보고를 막지 않습니다. evidence에 이유를 설명하고 다른 검증 가능한 증거를 제공할 수 있습니다. ID를 추측하거나 도메인/시간으로 연관을 추정하거나 패킷을 보충하려고만 탐지를 반복하지 마세요. 용도: baseline 정상 대조 / proof 취약점 증명 / verification 추가 검증 / supporting 보조 증거. 어떤 ID가 존재하지 않아도 취약점은 정상 등록되며, 그 ID는 반환값의 skipped_traffic_refs에 나열되므로 traffic_get으로 확인한 뒤 bind_finding_traffic으로 추가 연결할 수 있습니다.",
			"items": obj(map[string]any{"traffic_id": str("traffic_search가 반환한 실제 트래픽 ID"), "role": map[string]any{"type": "string", "enum": []string{"baseline", "proof", "verification", "supporting"}}, "note": str("이 트래픽이 취약점 결론을 어떻게 뒷받침하는지")}, "traffic_id")},
	}, "vulnclass", "severity", "summary"), func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
		var a struct {
			VulnClass, Name, Severity, Summary, Evidence string
			VerificationStrategy                         string            `json:"verification_strategy"`
			RootCauseKey                                 string            `json:"root_cause_key"`
			IntentID                                     json.RawMessage   `json:"intent_id"`
			AssetIDs                                     []json.RawMessage `json:"asset_ids"`
			TrafficRefs                                  []db.TrafficRef   `json:"traffic_refs"`
			EvidenceHintID                               json.RawMessage   `json:"evidence_hint_id"`
		}
		// v0.4.101: 쓰기 도구의 인자 허용 처리. 모델은 입력 인자를 {"finding":{...}}로 감싸거나
		// vulnerability/desc/proof 같은 별칭을 쓰거나 asset_ids를 숫자 하나로 적는 일이 잦다.
		// 먼저 정규화하여, 복구 가능한 형식 문제로 확인된 취약점을 잃는 일을 막는다.
		normalizedNote := ""
		normIn := in
		if norm, nerr := normalizeToolInput(in, "finding", "vulnerability", "result", "data"); nerr == nil {
			normIn = norm
			var orig bytes.Buffer
			if json.Compact(&orig, in) == nil && string(norm) != orig.String() {
				normalizedNote = "파라미터 형식을 자동으로 정규화해 기록했습니다"
			}
		}
		if err := json.Unmarshal(normIn, &a); err != nil {
			return actool.Errorf("report_finding 입력 인자를 파싱할 수 없습니다: " + err.Error()), nil
		}
		a.VulnClass = db.NormalizeVulnClass(a.VulnClass)
		if a.VulnClass == "" {
			a.VulnClass = deriveVulnClass(a.Name + " " + a.Summary + " " + a.Evidence)
		}
		if strings.TrimSpace(a.Summary) == "" {
			a.Summary = firstLine(strings.TrimSpace(a.Name+" "+a.Evidence), 160)
		}
		if strings.TrimSpace(a.Name) == "" {
			a.Name = a.VulnClass
		}
		if strings.TrimSpace(a.VulnClass) == "" && strings.TrimSpace(a.Summary) == "" && strings.TrimSpace(a.Evidence) == "" {
			return actool.Errorf("report_finding에 핵심 필드가 없습니다: vulnclass/severity/summary 중 최소한 취약점 유형과 요약이 있어야 합니다. 표준 유형에서 고르세요: " + db.VulnClassPromptText()), nil
		}
		if strings.TrimSpace(a.Severity) == "" {
			a.Severity = "medium"
			normalizedNote += "; severity가 없어 medium으로 처리합니다"
		}
		a.VerificationStrategy = strings.ToLower(strings.TrimSpace(a.VerificationStrategy))
		if a.VerificationStrategy == "" {
			a.VerificationStrategy = deriveVerificationStrategy(a.Evidence, len(a.TrafficRefs))
		}
		if !verificationStrategies[a.VerificationStrategy] {
			a.VerificationStrategy = "manual"
		}
		if t.ts == nil {
			return actool.Errorf("report_finding에는 작업 컨텍스트가 필요합니다. 플랫폼 대화에서는 add_task_hint로 해당 작업에 취약점을 인계하고 hint에 기존 traffic_refs를 담아 작업 Agent가 등록하게 하세요. 등록된 취약점은 bind_finding_traffic으로 추가 연결할 수 있습니다."), nil
		}
		// 증거 문턱(v0.4.5): critical/high에는 충분한 양의 검증 가능한 증거가 필요하다. 부족하면 반려하며,
		// 모델은 증거를 보충하거나 심각도를 낮춰 재시도할 수 있다. "한 문장짜리 고위험"이 보고서에 들어가지 않게 한다.
		if msg := validateFindingEvidence(a.Severity, a.Evidence); msg != "" {
			return actool.Errorf(msg), nil
		}
		// 기계적 검증 근거 확인(v0.4.52): critical/high는 HTTP 상태 코드/curl 출력/
		// 도구 적중 결과처럼 기계적으로 재현할 수 있는 검증 근거를 첨부해야 한다. 단순 버전 일치는 통과하지 못한다.
		if msg := validateMechanicalEvidence(a.Severity, a.Evidence); msg != "" {
			return actool.Errorf(msg), nil
		}
		// 증거의 글자 단위 재검증(v0.4.29, P0b #2, PentestGPT 메커니즘 자체 구현): 먼저 경고, 그다음 차단.
		// 증거 중 적어도 한 줄은 이번 run의 실제 도구 반향에서 글자 그대로 출처를 찾을 수 있어야 한다.
		// 'none'이고 단계=block일 때는 critical/high만 반려한다(오탐의 대가가 가장 큰 두 등급).
		verifyNote := ""
		if ledger, mode := ToolOutputsFromContext(ctx); ledger != nil && mode != EvidenceVerifyOff && strings.TrimSpace(a.Evidence) != "" {
			matched, total := ledger.VerifyEvidence(a.Evidence)
			switch evidenceVerdict(matched, total) {
			case "none":
				if mode == EvidenceVerifyBlock && (a.Severity == "critical" || a.Severity == "high") {
					return actool.Errorf(fmt.Sprintf(
						"증거 원문 대조 실패: evidence의 어떤 줄도 이번 도구 출력에서 출처를 찾을 수 없습니다(유효 내용 %d줄 대조)."+
							"critical/high에는 이번 세션의 실제 명령 출력이 있어야 합니다: 도구 반향의 핵심 줄을 그대로 evidence에 붙이세요(명령 + 출력 특징)."+
							"또는 medium으로 낮춘 뒤 보고하거나, record_fact로 검증 대기 단서로 기록하세요.", total)), nil
				}
				verifyNote = fmt.Sprintf("⚠️ 증거 출처 점검: 0/%d줄만 이번 도구 출력에서 원문 그대로 찾을 수 있습니다 — 보고서 독자가 재검토할 수 없으므로 명령과 출력 원문을 붙이는 것을 권장합니다.", total)
			case "partial":
				verifyNote = fmt.Sprintf("⚠️ 증거 출처 점검: %d/%d줄만 이번 도구 출력에서 원문 그대로 찾을 수 있고 나머지는 바꿔 쓴 것입니다. 핵심 결론은 원문을 인용하세요.", matched, total)
			}
		}
		// 전체 검증 / SRC 증거 완전성 심사(읽기 전용, 막지 않음): 점검 13개 + src_ready + missing을
		// 회신에 적어 모델이 자체 점검하게 한다. 고위험/치명 취약점의 공백은 자동 연속 전개 인텐트에 실어 보충한다.
		review := ReviewEvidence(a.Severity, a.VulnClass, a.Evidence)
		// Auto-binding off: ignore the evidence params instead of rejecting the call.
		// stripTrafficParameters already removes them from the advertised schema, but
		// models routinely emit fields anyway — failing here would discard a confirmed
		// finding over a stray parameter. The success path below reports evidence_status
		// "not_bound" with the "꺼져 있음, 페이지에서 사람이 연결 가능" note, which is what the caller needs.
		if !findingTrafficBindingEnabled() {
			a.TrafficRefs, a.EvidenceHintID = nil, nil
		}
		if len(a.EvidenceHintID) > 0 && pid(a.EvidenceHintID) <= 0 {
			return actool.Errorf("evidence_hint_id는 유효한 hint 노드 ID여야 합니다. 인계 hint가 없으면 생략하세요"), nil
		}
		// 취약점 자산 자동 앵커(v0.4.40, record_fact와 같은 전략): 모델이 asset_ids를 주지 않으면
		// summary/evidence 텍스트에서 작업 자산을 역조회해 보충한다. 귀속 경로가 finding과
		// 자산/인텐트의 연결을 보장해야 보고서와 자산별 집계에 빠지는 항목이 없다.
		if len(a.AssetIDs) == 0 {
			if auto := t.autoAnchorFact(map[string]any{
				"summary":  a.Summary,
				"detail":   a.Evidence,
				"evidence": a.Evidence,
			}); len(auto) > 0 {
				for _, id := range auto {
					if raw, err := json.Marshal(id); err == nil {
						a.AssetIDs = append(a.AssetIDs, raw)
					}
				}
			}
		}
		refs, err := t.findingRefsFromHint(pid(a.EvidenceHintID), a.TrafficRefs)
		if err != nil {
			return actool.Errorf(err.Error()), nil
		}
		// 권한 경계 가드(v0.4.63): finding의 asset_ids는 자체 범위의 자산에만 걸 수 있다.
		if msg := t.scopeGuardError(pidList(a.AssetIDs)); msg != "" {
			return actool.Errorf(msg), nil
		}
		// S0: 쓰기가 이미 허용되었더라도 작업 간 귀속 안내는 한다(출처/상속 자산은 기본 읽기 전용).
		scopeWarn := t.scopeWarning(pidList(a.AssetIDs))
		input := db.RecordFindingInput{TaskID: t.taskID, ExplorationID: t.ts.ID(), IntentID: pid(a.IntentID), VulnClass: a.VulnClass, Name: a.Name, Severity: a.Severity, Summary: a.Summary, Evidence: a.Evidence, VerificationStrategy: a.VerificationStrategy, RootCauseKey: a.RootCauseKey, Worker: t.worker, AssetIDs: pidList(a.AssetIDs), CrossTaskNotifyDedup: t.CrossTaskNotifyDedup}
		var recorded *db.RecordedFinding
		if t.findingRecorder != nil {
			recorded, err = t.findingRecorder.Record(ctx, input, refs)
		} else if len(refs) > 0 {
			return actool.Errorf("트래픽 증거 저장소를 쓸 수 없어 취약점을 등록하지 않았습니다"), nil
		} else {
			recorded, err = t.ts.RecordFinding(ctx, input)
		}
		if err != nil {
			return actool.Errorf(err.Error()), nil
		}
		if t.notifyFinding != nil {
			iid := input.IntentID
			if iid <= 0 {
				iid = t.ownerNode
			}
			t.notifyFinding(iid, a.Summary)
		} else if t.notify != nil {
			t.notify()
		}
		t.writes.Findings++
		// Keep the first line's node-ID contract for existing reporter triggers.
		for i := range recorded.Traffic.Bindings {
			recorded.Traffic.Bindings[i].Snapshot.ReqHead = ""
			recorded.Traffic.Bindings[i].Snapshot.RespHead = ""
		}
		result := struct {
			*db.RecordedFinding
			EvidenceStatus     string             `json:"evidence_status"`
			EvidenceNote       string             `json:"evidence_note,omitempty"`
			EvidenceVerifyNote string             `json:"evidence_verify_note,omitempty"`
			ChainIntentID      int64              `json:"chain_intent_id,omitempty"`
			SRCReview          any                `json:"src_review,omitempty"`
			ChainNote          string             `json:"chain_note,omitempty"`
			VerificationAudit  *VerificationAudit `json:"verification_audit,omitempty"`
			ScopeWarning       string             `json:"scope_warning,omitempty"`
		}{RecordedFinding: recorded, EvidenceStatus: "bound", EvidenceVerifyNote: verifyNote, SRCReview: review, ScopeWarning: scopeWarn}
		if normalizedNote != "" {
			result.EvidenceNote = normalizedNote
		}
		trafficN := 0
		if recorded.Traffic != nil {
			trafficN = len(recorded.Traffic.Bindings)
		}
		audit := auditFindingPayload(&db.DBFinding{
			ID: recorded.FindingID, VulnClass: a.VulnClass, Name: a.Name, Severity: a.Severity,
			Summary: a.Summary, Evidence: a.Evidence,
		}, map[string]any{"verification_strategy": a.VerificationStrategy}, trafficN)
		result.VerificationAudit = &audit
		if audit.Status == "fail" && (a.Severity == "critical" || a.Severity == "high") {
			result.EvidenceNote = strings.TrimSpace(result.EvidenceNote + " 독립 재검토 실패: " + strings.Join(audit.Missing, "、"))
		}
		if len(recorded.CrossTaskDupTasks) > 0 {
			ids := make([]string, 0, len(recorded.CrossTaskDupTasks))
			for _, tid := range recorded.CrossTaskDupTasks {
				ids = append(ids, strconv.FormatInt(tid, 10))
			}
			result.EvidenceNote = (func(prev string) string {
				if prev != "" {
					return prev + " "
				}
				return ""
			})(result.EvidenceNote) + fmt.Sprintf(
				"◎ 작업 간 알림: 같은 핑거프린트의 취약점이 작업 %s에 이미 있어 이번 알림은 작업 간 중복 제거로 억제되었습니다(취약점 레코드는 이 작업에 보존되며 페이지에서 볼 수 있음)."+
					"이는 보통 해당 자산이 다른 작업의 범위라는 뜻입니다 — 이 작업의 인가 경계를 확인하고, 다른 작업의 자산을 계속 깊이 파지 마세요.", strings.Join(ids, "/"))
		}
		if len(recorded.Traffic.Bindings) == 0 {
			result.EvidenceStatus = "not_bound"
			result.EvidenceNote = "취약점을 저장했지만 트래픽은 연결하지 않았습니다. TCP/패킷 없음의 경우 정상적으로 계속하면 됩니다. 확인된 HTTP 트래픽이 있다면 bind_finding_traffic이나 취약점 페이지에서 추가 연결한 뒤 증거 인계를 마치세요. 취약점을 중복 생성하지 마세요."
			if !findingTrafficBindingEnabled() {
				result.EvidenceNote = "취약점을 저장했습니다. Agent 자동 트래픽 연결이 꺼져 있어 페이지에서 수동으로 트래픽을 연결할 수 있습니다."
			}
		}
		if recorded.Duplicate {
			// 핑거프린트 적중: 증거는 이미 기존 레코드에 병합되었다. 하드 게이트의 의미를 분명히 말해야 한다. 그러지 않으면 모델이
			// "중복"을 실패로 이해하고 표현만 바꿔 다시 보고한다.
			result.EvidenceNote = "★ 이 취약점은 이미 보고되었습니다(finding_id=" + strconv.FormatInt(recorded.FindingID, 10) +
				"). 이번 증거는 원래 레코드에 【병합】되었습니다 — 실패가 아니므로 report_finding을 다시 할 필요가 없고, 제목/유형을 바꿔 재보고하지도 마세요." +
				"다른 방향 탐색을 계속하면 됩니다. 원래 레코드의 severity가 바뀌었다면 이번 병합에서 갱신되었습니다."
			if len(recorded.Traffic.Bindings) == 0 {
				result.EvidenceStatus = "merged"
			}
		}
		// 약한 키 병합 후보(대조 실험 실측: 같은 작업 안에서 LFI×2/CSRF×2/RCE×2 중복 보고.
		// 제목/분류 표현만 바꾸면 강한 핑거프린트를 비껴간다. 이전에는 후보를 페이지의 사람 검토에만 주어 모델은
		// 자신이 중복 보고했음을 전혀 몰랐다. 여기서는 후보를 모델에 분명히 돌려주어 스스로 대조하고 수렴하게 한다.
		if len(recorded.MergeCandidates) > 0 {
			ids := make([]string, 0, len(recorded.MergeCandidates))
			for _, c := range recorded.MergeCandidates {
				ids = append(ids, strconv.FormatInt(c, 10))
			}
			merge := "⚠ 중복 가능 알림: 이 취약점이 기존 레코드와 같은 엔드포인트/같은 파라미터/같은 유형의 약한 키에 일치했습니다(finding_id=" +
				strings.Join(ids, ",") + "). 먼저 list_findings 또는 node_detail(" +
				ids[0] + ")로 확인하세요: 같은 취약점을 겉만 바꾼 중복이라면 즉시 재보고를 멈추고 update_finding으로 원래 레코드에 증거를 보충하세요." +
				"다른 익스플로잇 면/다른 근본 원인임을 확인했을 때만 새 레코드를 유지하세요."
			if result.EvidenceNote != "" {
				result.EvidenceNote += " " + merge
			} else {
				result.EvidenceNote = merge
			}
		}
		// 일부 인용이 연결되지 않음(트래픽 ID가 없음/본문을 읽을 수 없음): 취약점은 이미 저장되었지만, 어느 증거가
		// 적용되지 않았는지 모델에 알려야 한다. 그러지 않으면 증거가 다 갖춰진 줄 알고 보고서에서 그 부분이 빠진다.
		// 중복 분기 뒤에 둔다: 두 안내를 모두 남겨야 한다(먼저 병합을 알리고, 이어서 적용되지 않은 인용을 보충).
		if len(recorded.SkippedRefs) > 0 {
			ids := make([]string, 0, len(recorded.SkippedRefs))
			for _, r := range recorded.SkippedRefs {
				ids = append(ids, r.TrafficID)
			}
			result.EvidenceStatus = "partially_bound"
			result.EvidenceNote += " ⚠ 다음 트래픽 참조는 적용되지 않았습니다(ID가 없거나 본문을 읽을 수 없음): " + strings.Join(ids, ", ") +
				". 적용된 참조는 정상 연결되었습니다. 이 ID들이 실제로 존재한다면 traffic_get으로 실제 ID를 확인한 뒤 bind_finding_traffic으로 추가 연결하세요."
		}
		// 공격 체인 자동 연속 전개(v0.4.63 레드팀 배치 이관): 새로 만든 finding만 연속 전개하고, 중복 보고(이미 병합)는 배정하지 않는다.
		if !recorded.Duplicate {
			if cid, note := t.dispatchChainIntent(a.VulnClass, a.Name, a.Summary, a.Severity,
				pidList(a.AssetIDs), recorded.NodeID, pid(a.IntentID), review.Missing); cid > 0 || note != "" {
				result.ChainIntentID = cid
				result.ChainNote = note
			}
		}
		// 경험 계층(v0.4.94): validator PASS인 critical/high 보고 → playbook 저장 +
		// 같은 클러스터 엔드포인트의 변형 인텐트군(결정적 배정, planner의 variant hunting 규율에 하한을 더함).
		if !recorded.Duplicate && (a.Severity == "critical" || a.Severity == "high") {
			marker := ValidateMarkerFromEvidence(a.Evidence)
			if marker != "" {
				if CapturePlaybookFn != nil && t.taskID > 0 && recorded.FindingID > 0 {
					if pbID, err := CapturePlaybookFn(t.taskID, recorded.FindingID, marker); err == nil && pbID > 0 {
						result.EvidenceNote += fmt.Sprintf(" ✅ 성공한 경로가 playbook #%d로 축적되었습니다(같은 유형 대상에서 자동 참고).", pbID)
					}
				}
				if n, vnote := DispatchVariantIntents(t, a.VulnClass, a.Severity, a.Evidence,
					recorded.NodeID, pid(a.IntentID), pidList(a.AssetIDs)); n > 0 && vnote != "" {
					result.EvidenceNote += " " + vnote
				}
			}
		}
		// 소급 귀속(v0.4.47): 같은 인텐트 디렉터리 아래 finding_id가 비어 있는 증거를 한꺼번에 귀속시킨다.
		if bindIntent := pid(a.IntentID); bindIntent > 0 && t.taskID > 0 {
			if n, err := t.ts.RetroBindIntentEvidence(t.taskID, bindIntent, recorded.FindingID); err == nil && n > 0 {
				result.EvidenceNote += fmt.Sprintf(" ✨ 이 의도의 과거 증거 %d건을 자동으로 귀속했습니다.", n)
			}
		}
		raw, _ := json.Marshal(result)
		return actool.Text(fmt.Sprintf("finding recorded: %d\n%s", recorded.NodeID, raw)), nil
	})
}

// recordFact writes a general exploration RESULT/conclusion (not a vuln, not a
// new asset) into the EXPLORATION graph, chained to the intent that produced it.
// This is the home for observations and — importantly — negative results
// ("port closed", "param not injectable", "no login found"). Such conclusions
// must NOT be stuffed into the asset graph via upsert_asset.
// factItem은 record_fact 일괄/단건의 사실 하나다.
type factItem struct {
	Summary    string            `json:"summary"`
	Detail     string            `json:"detail"`
	Evidence   string            `json:"evidence"`   // 핵심 증거 한 줄(명령+핵심 출력 줄). 결론을 뒷받침하고 나중에 대조하기 쉽게 한다
	Confidence string            `json:"confidence"` // observed(직접 봄) | inferred(현상에서 추론)
	IntentID   json.RawMessage   `json:"intent_id"`
	AssetIDs   []json.RawMessage `json:"asset_ids"`
}

// recordOneFact는 fact 노드를 하나 쓰고 인텐트에 연결한다(intent→yields→fact). defaultIntent는
// 일괄 처리의 기본 인텐트다(해당 항목에 intent_id가 없을 때 사용).
func (t *ToolSet) recordOneFact(it factItem, defaultIntent int64) (int64, error) {
	if strings.TrimSpace(it.Summary) == "" {
		return 0, fmt.Errorf("summary는 비어 있을 수 없습니다")
	}
	payload := map[string]any{"summary": it.Summary}
	if it.Detail != "" {
		payload["detail"] = it.Detail
	}
	if e := strings.TrimSpace(it.Evidence); e != "" {
		payload["evidence"] = e
	}
	if c := strings.TrimSpace(it.Confidence); c != "" {
		payload["confidence"] = c
	}
	intent := pid(it.IntentID)
	if intent <= 0 {
		intent = defaultIntent
	}
	if intent > 0 {
		node, err := t.ts.GetNode(intent)
		if err != nil || node == nil || node.Kind != db.KindIntent {
			return 0, fmt.Errorf("intent_id는 이 작업의 의도여야 합니다(연관 작업 의도는 읽기 전용)")
		}
	}
	// a fact is its OWN node kind (distinct from a vuln finding).
	assetIDs := pidList(it.AssetIDs)
	missing := t.missingAssetIDs(assetIDs)
	// 커버리지 귀속(v0.4.27): 모델이 asset_ids를 주지 않으면 사실 텍스트에서 작업 자산을 역조회해 자동으로 앵커한다.
	// 작업 5 실측에서 endpoint 493개 중 30%만 테스트된 것으로 나온 주원인은 테스트하지 않아서가 아니다. worker가 Bash curl로
	// 대량 탐지한 뒤 record_fact에 asset_ids를 넣지 않아 커버리지가 맞춰지지 않았고, 계획자가 오도되어 표면을 계속 훑었다.
	// 앵커는 provenance 엣지다: 자동 앵커는 커버리지 통계와 계보 표시에만 영향을 주고 사실의 내용은 바꾸지 않는다.
	if len(assetIDs) == 0 {
		if auto := t.autoAnchorFact(payload); len(auto) > 0 {
			assetIDs = auto
		}
	}
	// 권한 경계 가드(v0.4.63): fact 앵커는 자체 범위의 자산에만 걸 수 있다.
	if msg := t.scopeGuardError(assetIDs); msg != "" {
		return 0, fmt.Errorf("%s", msg)
	}
	// S0: 쓰기가 이미 허용되었더라도 작업 간 귀속 안내는 한다(출처/상속 자산은 기본 읽기 전용).
	if w := t.scopeWarning(assetIDs); w != "" {
		t.lastScopeWarnings = append(t.lastScopeWarnings, w)
	}
	id, err := t.ts.AddNode(db.KindFact, payload, 5, "confirmed", t.worker, assetIDs)
	if err != nil {
		return 0, err
	}
	if intent > 0 {
		_ = t.ts.Link(intent, db.RelYields, id) // chain: intent -> fact
	}
	t.writes.Facts++
	// 사실은 이미 기록되었지만 앵커 중 존재하지 않는 자산을 가리키는 엣지는 버려졌다. 이를 모델에 알려야
	// 다음에는 그 asset id가 아예 없다는 것을 안다. 그러지 않으면 같은 가짜 id를 계속 쓰고,
	// planner가 보는 자산 경로에는 연결되어야 할 자산이 빠진다.
	if len(missing) > 0 {
		t.lastMissingAssets = append(t.lastMissingAssets, missing...)
	}
	return id, nil
}

// missingAssetIDs returns the subset of ids that do NOT exist in the asset
// table. Used to tell the model "this asset id is not real" instead of silently
// dropping the anchor.
func (t *ToolSet) missingAssetIDs(ids []int64) []int64 {
	if len(ids) == 0 || t.as == nil {
		return nil
	}
	found, err := t.as.GetByIDs(ids)
	if err != nil {
		return nil
	}
	have := make(map[int64]bool, len(found))
	for _, a := range found {
		if a != nil {
			have[a.ID] = true
		}
	}
	var missing []int64
	for _, id := range ids {
		if !have[id] {
			missing = append(missing, id)
		}
	}
	return missing
}

// scopeGuardError는 결과 기록 앵커의 권한 경계 게이트다(v0.4.63, 작업 간 자산 뒤섞임
// 방어선 ④계층의 하드화): fact/finding의 asset_ids는 '자체 범위'의 자산만 허용한다.
//
//	own    : 이 작업 자체의 scope와 일치하거나 이 작업이 발견/등록함(task_ids에 이 작업 포함) → 허용;
//	source : 출처/상속 작업의 scope에만 일치 → 기본 거부(상속 범위는 읽기 전용. 실제로 인가된 경우
//	         add_task_scope로 명시적으로 포함하거나 scope_inherit_writes를 켠다);
//	foreign: 완전히 범위 밖 → 일률적으로 거부.
//
// 빈 문자열 반환은 허용을 뜻하고, 비어 있지 않으면 모델에게 주는 교정 안내문이다(스스로 고치기 쉽게 자산 라벨 포함).
// 조회 실패는 거부로 처리한다(fail-closed): 같은 DB의 조회조차 실패하면 쓰기도 어차피 성공하지 못하며,
// 장애를 '범위 이탈 허용'으로 해석해서는 안 된다.
func (t *ToolSet) scopeGuardError(ids []int64) string {
	if t.as == nil || t.taskID <= 0 || len(ids) == 0 {
		return ""
	}
	_, source, foreign, err := t.as.ClassifyAssetsForTask(t.taskID, ids)
	if err != nil {
		return "【인가 경계】자산 귀속 검사에 실패해 이번 쓰기를 거부했습니다: " + err.Error() + ". 잠시 후 다시 시도하고, 다른 도구로 우회하지 마세요."
	}
	var bad []int64
	if len(source) > 0 && !t.ScopeInheritWrites {
		bad = append(bad, source...)
	}
	bad = append(bad, foreign...)
	if len(bad) == 0 {
		return ""
	}
	return fmt.Sprintf("【인가 경계】자산 %v은(는) 이 작업 자체의 인가 범위에 속하지 않거나(상속 범위에서만 왔다면 기본 읽기 전용) 사실/취약점의 앵커가 될 수 없습니다. 이 작업 자체 자산으로 바꾸세요. 정말 대상이 맞다면 먼저 운영자가 범위를 이 작업에 추가하게 하고, 작업 간에 자산을 섞지 마세요.", bad)
}

// scopeWarning은 v0.10에서 되살린 '작업 간 결과 기록 귀속'이다: 쓰기를 막지 않고
// source/foreign 자산을 모델에 알리기만 한다(ScopeWriteGuard 스위치로 안내를 끌 수 있다).
// 이렇게 하면 정당한 심층 탐색을 막지 않으면서도, 작업 간 자산 뒤섞임이 조용히 묻히는 일을 피한다.
func (t *ToolSet) scopeWarning(ids []int64) string {
	if !t.ScopeWriteGuard || t.as == nil || t.taskID <= 0 || len(ids) == 0 {
		return ""
	}
	own, source, foreign, err := t.as.ClassifyAssetsForTask(t.taskID, ids)
	if err != nil {
		return "" // fail-open: 분류 조회 장애는 정상 작업을 막지 않으며 호출자의 로그가 폴백이다
	}
	_ = own
	if t.ScopeInheritWrites {
		source = nil
	}
	if len(source) == 0 && len(foreign) == 0 {
		return ""
	}
	label := func(ids []int64) string {
		assets, err := t.as.GetByIDs(ids)
		if err != nil {
			return ""
		}
		parts := make([]string, 0, len(assets))
		for i, a := range assets {
			if a == nil {
				continue
			}
			name := a.Domain
			if name == "" {
				name = a.URL
			}
			if name == "" {
				name = a.IP
			}
			if name == "" {
				name = a.AppName
			}
			if name == "" {
				name = a.RootDomain
			}
			if i >= 6 {
				parts = append(parts, fmt.Sprintf("…외 %d개", len(assets)))
				break
			}
			parts = append(parts, fmt.Sprintf("#%d %s", a.ID, name))
		}
		return strings.Join(parts, "、")
	}
	var b strings.Builder
	b.WriteString("범위 가드: 다음 자산은 이 작업 자체 범위가 아니므로 기록/보고를 금지합니다: ")
	if len(source) > 0 {
		b.WriteString(fmt.Sprintf("\n· 출처/상속 작업 범위(읽기 전용, 기본 쓰기 불가): %s", label(source)))
	}
	if len(foreign) > 0 {
		b.WriteString(fmt.Sprintf("\n· 완전한 범위 이탈: %s", label(foreign)))
	}
	b.WriteString("\n처리 방법(둘 중 하나): ① 이 결론의 asset_ids를 자체 범위 자산으로 바꾸거나, asset_ids를 지워 시스템이 결론만 기록하게 함;" +
		"② 그 자산이 정말 이 작업의 인가 범위라면 먼저 add_task_scope로 이 작업 범위에 명시적으로 포함한 뒤 재시도." +
		"도메인 간 귀속 결론은 반드시 두 도메인에서 각각 증거를 확보해 재검토해야 합니다(자기 도메인 재검증 200/내용 일치). 재검토하지 않았다면 모두 inferred로 쓰고 observed로 표시하면 안 됩니다.")
	return b.String()
}

var (
	factURLRe  = regexp.MustCompile(`https?://[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=%-]+`)
	factHostRe = regexp.MustCompile(`(?i)\b([a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}\b`)
)

// autoAnchorFact infers anchors for a fact that came in without asset_ids:
// pull URLs/hosts out of the fact text, match them against task-owned assets,
// cap the result (a fact name-dropping 20 hosts must not mark 20 assets tested).
// Best effort — any failure just yields no anchors, the fact is written anyway.
func (t *ToolSet) autoAnchorFact(payload map[string]any) []int64 {
	if t.as == nil || t.taskID <= 0 {
		return nil
	}
	parts := make([]string, 0, 3)
	for _, k := range []string{"summary", "detail", "evidence"} {
		if s, ok := payload[k].(string); ok && s != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	text := strings.Join(parts, "\n")
	hostSet := map[string]bool{}
	var hosts []string
	for _, m := range factHostRe.FindAllString(text, 16) {
		h := strings.ToLower(m)
		if !hostSet[h] && net.ParseIP(h) == nil && strings.Contains(h, ".") {
			hostSet[h] = true
			hosts = append(hosts, h)
		}
		if len(hosts) >= 12 {
			break
		}
	}
	urlSet := map[string]bool{}
	var urls []string
	for _, m := range factURLRe.FindAllString(text, 16) {
		m = strings.TrimRight(m, ".,;，。；）)】")
		if u, err := url.Parse(m); err == nil && u.Host != "" {
			m = fmt.Sprintf("%s://%s%s", u.Scheme, strings.ToLower(u.Host), u.EscapedPath())
		}
		if !urlSet[m] {
			urlSet[m] = true
			urls = append(urls, m)
		}
		if len(urls) >= 12 {
			break
		}
	}
	if len(hosts) == 0 && len(urls) == 0 {
		return nil
	}
	ids, err := t.as.ResolveHostAssets(t.taskID, hosts, urls, 6)
	if err != nil {
		return nil
	}
	return ids
}

func (t *ToolSet) recordFact() actool.CoreTool {
	return t.rawWriteExpTool("record_fact", "탐색 【사실/결론】을 탐색 그래프에 쓰고 그것을 낳은 의도(intent_id)에 연결합니다. 탐색 결과 기록용이며 핑거프린트/열거 같은 【긍정 결론】과 '포트 닫힘'/'파라미터 인젝션 불가'/'로그인 입구 미발견' 같은 【부정 결론】을 모두 포함합니다.\n"+
		"⚠️한 번의 탐색에서 얻은 여러 관찰은 【하나의 사실로 요약】하고 여러 개로 쪼개지 마세요. 하나로 합칠 수 있으면 가능한 한 하나의 사실로 표현합니다: summary=이번 결론을 요약하는 한 문장, detail=관련 세부(여러 구체 항목 포함 가능). 예: 핑거프린트 의도 → 사실 하나 {summary:'X 사이트의 기술 스택과 응답 특징을 식별함', detail:'nginx 1.25 / Vue3 / 200 / title=.. / body_len=..'}, 상태 코드·핑거프린트·제목을 각각 기록하지 않습니다. 의도 하나는 보통 사실 하나만 내며, 너무 잘게 쪼개면 그래프가 끝없이 부풉니다.\n"+
		"★facts 배열은 【서로 다른】 결론 여러 개를 한 번에 쓸 때 씁니다(각 항목은 intent_id를 생략할 수 있으며 기본은 최상위 intent_id). ids 배열을 반환하며 facts와 길이·순서가 같습니다.\n"+
		"⚠️도구 출력에서 【실제로 본】 결론만 쓰고 상상으로 보태지 마세요. evidence와 confidence는 부정확한 결론이 그래프를 오염시키는 것을 막는 데 씁니다:\n"+
		"  · evidence=이 결론을 뒷받침하는 【한 줄】 핵심 증거(명령+가장 잘 증명하는 출력 한두 줄). **반드시 간결하게** — 세부는 이미 detail에 있으니 여기에 긴 출력을 다시 붙이지 마세요.\n"+
		"  · confidence=observed(출력에서 직접 봄) | inferred(현상으로 추론).\n"+
		"  · **부정 결론**(인젝션 불가/포트 닫힘/입구 미발견 등)은 \"관찰 + 잠정적 해석\"만 씁니다 — 실제로 본 것을 진술하고, 방향을 포기할지는 플래너가 전체를 종합해 정합니다. evidence는 반드시 주고, 수단을 다 쓰지 않았거나 증거가 약하면(한 번만 탐지, 그렇게 보임 등) inferred로, 정말 다 써 보고 직접 봤을 때만 observed로 표시합니다.",
		obj(map[string]any{
			"facts":      map[string]any{"type": "array", "description": "【서로 다른 결론이 여러 개일 때 사용】사실 배열이며 요소 필드는 아래 최상위 필드(summary/detail/evidence/confidence/intent_id/asset_ids)와 같습니다. intent_id를 생략하면 최상위 intent_id를 씁니다. 반환 ids는 이 배열과 길이·순서가 같습니다.", "items": map[string]any{"type": "object"}},
			"summary":    str("이번 탐색 결론의 【요약 한 문장】(detail의 개괄)"),
			"intent_id":  idp("이 사실을 낳은 의도 id(당신이 받은 의도; 일괄일 때는 각 항목의 기본값)"),
			"detail":     str("이 사실의 관련 세부: 이번 탐색의 여러 관찰 사실을 모두 여기에 씁니다"),
			"evidence":   str("【한 줄】 핵심 증거: 명령 + 결론을 가장 잘 증명하는 출력 한두 줄. 반드시 간결하게, 긴 출력을 붙이지 마세요(세부는 detail에)."),
			"confidence": str("observed(출력에서 직접 봄) | inferred(현상으로 추론). 부정 결론은 반드시 사실대로 표시하세요."),
			"asset_ids":  map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "관련 자산 id(선택, 0/1/여러 개): 이 사실이 어떤 자산과 관련되는지"},
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Facts    []factItem `json:"facts"`
				factItem            // 단건 모드 + 일괄 기본 intent_id
			}
			// v0.4.101: 허용 처리(바깥쪽 fact/data 래핑, desc/detail_text 별칭, asset_ids 스칼라).
			normIn := in
			if norm, nerr := normalizeToolInput(in, "fact", "result", "data"); nerr == nil {
				normIn = norm
			}
			if err := json.Unmarshal(normIn, &a); err != nil {
				return actool.Errorf("record_fact 입력 인자를 파싱할 수 없습니다: " + err.Error()), nil
			}
			batch := len(a.Facts) > 0
			items := a.Facts
			// 단건 모드: summary가 없으면 detail/evidence의 첫 줄로 폴백한다(일괄 의미는 바꾸지 않음).
			if !batch && strings.TrimSpace(a.factItem.Summary) == "" {
				if d := strings.TrimSpace(a.factItem.Detail); d != "" {
					a.factItem.Summary = firstLine(d, 160)
				} else if e := strings.TrimSpace(a.factItem.Evidence); e != "" {
					a.factItem.Summary = firstLine(e, 160)
				}
			}
			// 한 번에 최대 10건(v0.4.44): worker가 한 번의 호출로 잘게 쪼갠 사실 수십 건을 써서
			// 그래프가 넘쳐나는 일을 막는다. 초과분은 자르고 반환값으로 모델에 알린다.
			if len(items) > 10 {
				items = items[:10]
			}
			if !batch {
				items = []factItem{a.factItem}
			}
			defaultIntent := pid(a.factItem.IntentID) // 최상위 intent_id = 일괄 기본값

			ids := make([]int64, len(items))
			errs := map[string]string{}
			t.lastMissingAssets = nil
			for i, it := range items {
				id, err := t.recordOneFact(it, defaultIntent)
				if err != nil {
					errs[strconv.Itoa(i)] = err.Error()
					continue
				}
				ids[i] = id
			}
			missing := t.lastMissingAssets

			if !batch { // 단건: 기존 반환 형식 유지
				if e, bad := errs["0"]; bad {
					return actool.Errorf(e), nil
				}
				return actool.Text(factRecordText(ids[0], missing)), nil
			}
			out := map[string]any{"ids": ids}
			if len(errs) > 0 {
				out["errors"] = errs
			}
			if len(missing) > 0 {
				out["skipped_asset_ids"] = missing
				out["note"] = fmt.Sprintf("다음 asset id가 존재하지 않아 앵커를 건너뛰었습니다(사실 자체는 기록됨): %v", missing)
			}
			return jsonResult(out)
		})
}

// factRecordText renders the record_fact single-item result. Missing asset ids
// are reported explicitly: silently dropping the anchor would leave the model
// convinced it linked the fact to an asset, and it would keep reusing the same
// fabricated id on every later write-back.
func factRecordText(id int64, missing []int64) string {
	if len(missing) == 0 {
		return fmt.Sprintf("fact recorded: %d", id)
	}
	return fmt.Sprintf("fact recorded: %d(주의: asset id %v이(가) 존재하지 않아 앵커를 건너뛰었습니다. 사실 자체는 저장되었습니다. list_assets로 실제 id를 확인하세요)", id, missing)
}

type hintItem struct {
	Text        string            `json:"text"`
	AssetIDs    []json.RawMessage `json:"asset_ids"`
	TrafficRefs []db.TrafficRef   `json:"traffic_refs"`
}

// addOneHint는 hint 노드(active/human) 하나를 탐색 그래프에 걸고(자산에 앵커 가능) id를 반환한다.
func (t *ToolSet) addOneHint(it hintItem) (int64, error) {
	if len(it.TrafficRefs) > 0 && !findingTrafficBindingEnabled() {
		// 자동 트래픽 연결이 꺼져 있을 때는 traffic_refs만 제거하고 순수 텍스트 hint로 저하 저장한다.
		it.TrafficRefs = nil
	}
	if strings.TrimSpace(it.Text) == "" {
		return 0, fmt.Errorf("text는 비어 있을 수 없습니다")
	}
	var anchors []int64
	for _, raw := range it.AssetIDs {
		if tid := pid(raw); tid > 0 {
			anchors = append(anchors, tid)
		}
	}
	refs, err := db.NormalizeTrafficRefs(it.TrafficRefs)
	if err != nil {
		return 0, err
	}
	payload := map[string]any{"text": it.Text}
	if len(refs) > 0 {
		payload["traffic_refs"] = refs
	}
	// planner 깨우기는 여기서 건별로 하지 않는다. addHint가 일괄 쓰기를 모두 마친 뒤 한 번만 트리거하여(힌트 텍스트 포함),
	// add_hint 한 번의 여러 힌트가 planner의 트리거 줄을 건건이 도배하지 않게 한다.
	return t.ts.AddNode(db.KindHint, payload, 0, "active", "human", anchors)
}

type goalItem struct {
	Text      string `json:"text"`
	VulnClass string `json:"vulnclass"`
	// Criteria는 목표의 검수 기준이다(여러 개는 「；」로 구분, v0.4.96 내부 버전 v0.9.49 동기화).
	// 비어 있지 않으면 prove_goal이 항목별로 proof를 제시해야 met이 허용된다. 빈 값 = 옛 목표는 capabilityGoalTerms를 쓴다.
	Criteria string `json:"criteria,omitempty"`
}

// addOneGoal은 goal 노드(open) 하나를 탐색 그래프에 건다: 작업 루트에 연결(origin fact, rel spawns).
// origin은 t.worker에서 가져온다(기본 system): goals 분해기가 쓴 것은 "goals", 메인 agent가 런타임에 쓴 것은
// "human"으로 기록한다. planner 깨우기는 setGoals가 일괄 쓰기를 마친 뒤 한꺼번에 하며(아래 참고) 여기서는 DB 저장만 맡는다.
func (t *ToolSet) addOneGoal(it goalItem) (int64, error) {
	text := strings.TrimSpace(it.Text)
	if text == "" {
		return 0, fmt.Errorf("text는 비어 있을 수 없습니다")
	}
	payload := map[string]any{"text": text}
	if vc := db.NormalizeVulnClass(it.VulnClass); vc != "" {
		payload["vulnclass"] = vc
	}
	if strings.TrimSpace(it.Criteria) != "" {
		payload["criteria"] = strings.TrimSpace(it.Criteria)
	}
	origin := t.worker
	if origin == "" {
		origin = "system"
	}
	id, err := t.ts.AddNode(db.KindGoal, payload, 0, "open", origin, nil)
	if err != nil {
		return 0, err
	}
	if of, _ := t.ts.OriginFactID(); of > 0 && id > 0 {
		_ = t.ts.Link(of, db.RelSpawns, id) // goals descend from the task root (origin fact)
	}
	return id, nil
}

// setGoals는 【이 작업】에 탐색 목표(goal 노드)를 추가한다. 목표 분해기의 제출 도구이자 메인
// agent가 런타임에 목표를 보충하는 도구로, 같은 관리 대상 도구이며 web에서 설명/schema를 바꾸고 agent별로 바인딩할 수 있다.
func (t *ToolSet) setGoals() actool.CoreTool {
	return writeTool("set_goals",
		"【이 작업】에 탐색 목표(goal)를 추가합니다. 목표 = 최종적으로 납품/검증 가능한 결과이며, 공격 단계나 정찰 동작이 아닙니다.\n"+
			"★일괄 우선: 여러 목표를 goals 배열에 넣어 한 번에 제출하면 ids가 같은 길이·순서로 반환됩니다(실패 항목 id=0, 세부는 errors 참조). 하나뿐이면 goals를 생략하고 최상위 text를 바로 주세요.\n"+
			"vulnclass 선택: 해당 취약점 유형. 표준 유형: "+db.VulnClassPromptText()+". 비즈니스 로직 유형 목표는 비워 둡니다. 목표 달성 여부는 시스템이 판정해 met으로 표시하며, 이 도구는 추가만 담당합니다.",
		obj(map[string]any{
			"goals":     map[string]any{"type": "array", "description": "【이것을 우선 사용】추가할 목표 배열이며 순서대로 처리합니다. 각 요소: text(필수, 독립적으로 검증 가능한 최종 목표 하나) + vulnclass(선택). 반환 ids는 이 배열과 길이·순서가 같습니다.", "items": map[string]any{"type": "object"}},
			"text":      str("[단일] 독립적으로 검증 가능한 최종 목표 하나"),
			"vulnclass": str("[단일] 해당 취약점 유형(명확하다면). 표준 유형: " + db.VulnClassPromptText() + ". 비즈니스 로직 목표는 비워 둘 수 있습니다"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.ts == nil {
				return actool.Errorf("set_goals 비활성: ExplorationStore가 초기화되지 않았습니다"), nil
			}
			var a struct {
				Goals    []goalItem `json:"goals"`
				goalItem            // 단건 모드: 최상위 text/vulnclass
			}
			_ = json.Unmarshal(in, &a)
			batch := len(a.Goals) > 0
			items := a.Goals
			if !batch {
				items = []goalItem{a.goalItem}
			}

			ids := make([]int64, len(items))
			errs := map[string]string{}
			var addedTexts []string
			for i, it := range items {
				id, err := t.addOneGoal(it)
				if err != nil {
					errs[strconv.Itoa(i)] = err.Error()
					continue
				}
				ids[i] = id
				addedTexts = append(addedTexts, strings.TrimSpace(it.Text))
			}
			if len(addedTexts) > 0 {
				// planner를 깨운다(일괄 전체에 한 번). notifyGoal 우선: set_goals 한 번에 '사람이 목표 N개를
				// 추가함: …' 트리거를 하나만 기록하고 건별로 도배하지 않는다. 분해기/worker에는 이 콜백이 없음 → 순수 notify로 되돌아간다(분해기
				// round-0은 notify도 연결하지 않아 no-op이다. 이때 planner가 아직 시작되지 않았기 때문이다).
				switch {
				case t.notifyGoal != nil:
					t.notifyGoal(addedTexts)
				case t.notify != nil:
					t.notify()
				}
				// 메인 agent가 런타임에 목표 추가 → 완료/일시 중지된 작업을 running으로 되돌려 계속 돌린다(종료 상태 게이트가
				// 일반 notify를 삼키므로 명시적으로 되살려야 한다). mainagent만 이 콜백을 연결하며 분해기/worker는 nil이다.
				if t.resumeTask != nil {
					t.resumeTask()
				}
			}

			if !batch { // 단건: 기존 반환 형식 유지
				if e, bad := errs["0"]; bad {
					return actool.Errorf(e), nil
				}
				return actool.Text(fmt.Sprintf("goal added: %d", ids[0])), nil
			}
			out := map[string]any{"ids": ids}
			if len(errs) > 0 {
				out["errors"] = errs
			}
			return jsonResult(out)
		})
}

type constraintItem struct {
	Text string `json:"text"`
	Type string `json:"type"` // allow | deny
}

// addOneConstraint는 작업 제약 하나를 task_constraints에 저장한다. origin은 t.worker에서 가져온다(기본 system):
// 분해기는 "goals", 메인 agent는 "human"으로 쓴다.
func (t *ToolSet) addOneConstraint(it constraintItem) (int64, error) {
	text := strings.TrimSpace(it.Text)
	if text == "" {
		return 0, fmt.Errorf("text는 비어 있을 수 없습니다")
	}
	kind := strings.TrimSpace(strings.ToLower(it.Type))
	if kind == "" {
		kind = "deny" // 기본은 금지로 처리: 유형 표시가 없으면 더 보수적으로
	}
	if kind != "allow" && kind != "deny" {
		return 0, fmt.Errorf("type은 allow 또는 deny여야 합니다")
	}
	return t.ts.AddConstraint(kind, text, t.worker)
}

// setConstraints는 【이 작업】에 조작 제약을 추가한다(allow=해도 되는 것 / deny=하면 안 되는 것). 목표
// 분해기가 round-0에서 제약을 뽑아 제출하는 도구이자 메인 agent가 런타임에 제약을 보충하는 도구로, 같은 관리 대상 도구이며 web에서
// 설명/schema를 바꾸고 agent별로 바인딩할 수 있다. 제약은 planner/worker의 시스템 프롬프트에 주입되어 탐색 경계를 제한한다.
func (t *ToolSet) setConstraints() actool.CoreTool {
	return writeTool("set_constraints",
		"【이 작업】에 조작 제약을 추가해 탐색 경계를 정합니다: type=allow(허용 조작) 또는 deny(금지 조작).\n"+
			"제약 = 『어떤 조작을 해도 되는지/안 되는지』에 대한 규정(예: 『현재 포트만 테스트, 다른 포트 스캔 금지』『운영 DB 쓰기 금지』『수동적 정찰만 허용』)이며, 목표도 공격 단계도 아닙니다.\n"+
			"★일괄 우선: 여러 개를 constraints 배열에 넣어 한 번에 제출하면 ids가 같은 길이·순서로 반환됩니다(실패 항목 id=0, 세부는 errors 참조). 하나뿐이면 constraints를 생략하고 최상위 text/type을 바로 주세요.\n"+
			"작업 목표/설명에 【명시적으로 쓰인】 제약만 등록하고 지어내지 마세요. 유형이 확실하지 않으면 deny를 씁니다(더 보수적).",
		obj(map[string]any{
			"constraints": map[string]any{"type": "array", "description": "【이것을 우선 사용】추가할 제약 배열이며 순서대로 처리합니다. 각 요소: text(필수, 제약 하나) + type(allow|deny). 반환 ids는 이 배열과 길이·순서가 같습니다.", "items": map[string]any{"type": "object"}},
			"text":        str("[단일] 조작 제약 하나의 내용"),
			"type":        str("[단일] allow(허용) 또는 deny(금지). 생략 시 deny로 처리"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.ts == nil {
				return actool.Errorf("set_constraints 비활성: ExplorationStore가 초기화되지 않았습니다"), nil
			}
			var a struct {
				Constraints    []constraintItem `json:"constraints"`
				constraintItem                  // 단건 모드: 최상위 text/type
			}
			_ = json.Unmarshal(in, &a)
			batch := len(a.Constraints) > 0
			items := a.Constraints
			if !batch {
				items = []constraintItem{a.constraintItem}
			}
			ids := make([]int64, len(items))
			errs := map[string]string{}
			for i, it := range items {
				id, err := t.addOneConstraint(it)
				if err != nil {
					errs[strconv.Itoa(i)] = err.Error()
					continue
				}
				ids[i] = id
			}
			if !batch { // 단건: 간단한 반환 유지
				if e, bad := errs["0"]; bad {
					return actool.Errorf(e), nil
				}
				return actool.Text(fmt.Sprintf("constraint added: %d", ids[0])), nil
			}
			out := map[string]any{"ids": ids}
			if len(errs) > 0 {
				out["errors"] = errs
			}
			// 제약 변경의 순환 완결(내부 버전 v0.12.63의 장점 도입): planner를 깨우고(다음 라운드에 다시 읽음) +
			// 최신 제약 블록을 실행 중인 worker에 동기화한다(다음 비기록 도구 호출 전에 적용).
			if t.notify != nil {
				t.notify()
			}
			if t.steerTaskWorkers != nil {
				t.steerTaskWorkers(ConstraintUpdateMessage(t.ts))
			}
			return jsonResult(out)
		})
}

func (t *ToolSet) addHint() actool.CoreTool {
	return t.writeExpTool("add_hint", "사람/메인 agent의 전략 힌트를 탐색 그래프에 연결합니다. 플래너가 다음에 의도를 생성할 때 읽습니다.\n"+
		"★일괄 우선: 여러 힌트를 hints 배열에 넣어 한 번에 제출하세요(하나씩 호출하는 것보다 왕복이 적음). ids 배열을 반환하며 hints와 길이·순서가 같습니다(실패 항목 id=0, 세부는 errors 참조). 하나뿐이면 hints를 생략하고 최상위 text를 바로 주세요.",
		obj(map[string]any{
			"hints":        map[string]any{"type": "array", "description": "【이것을 우선 사용】추가할 힌트 배열이며 순서대로 처리합니다. 각 요소의 필드는 아래 최상위 필드(text/asset_ids/traffic_refs)와 같습니다. 반환 ids는 이 배열과 길이·순서가 같습니다.", "items": obj(map[string]any{"text": str("힌트 내용"), "asset_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}, "traffic_refs": HintTrafficSchema()})},
			"text":         str("[단일] 힌트 내용. 예: '인증 후 API를 집중 공략'"),
			"traffic_refs": HintTrafficSchema(),
			"asset_ids":    map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "고정할 자산 id(선택, 0/1/여러 개)"},
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Hints    []hintItem `json:"hints"`
				hintItem            // 단건 모드: 최상위 text/asset_ids
			}
			_ = json.Unmarshal(in, &a)
			batch := len(a.Hints) > 0
			items := a.Hints
			if !batch {
				items = []hintItem{a.hintItem}
			}

			ids := make([]int64, len(items))
			errs := map[string]string{}
			var addedTexts []string
			refsDropped := false
			for i, it := range items {
				if len(it.TrafficRefs) > 0 && !findingTrafficBindingEnabled() {
					refsDropped = true
				}
				id, err := t.addOneHint(it)
				if err != nil {
					errs[strconv.Itoa(i)] = err.Error()
					continue
				}
				ids[i] = id
				addedTexts = append(addedTexts, strings.TrimSpace(it.Text))
			}
			if len(addedTexts) > 0 {
				// planner를 깨운다(일괄 전체에 한 번). notifyHint 우선: add_hint 한 번에 '사람이 전략 힌트
				// N건을 추가함: …' 트리거를 하나 기록하여 planner가 "이번 라운드는 새 hint로 트리거됨"을 분명히 알고 힌트 내용을 보게 한다.
				// 이 콜백이 연결되지 않았으면 순수 notify로 되돌아간다(bare wake, hint는 여전히 그래프에 접혀 있어 스스로 읽을 수 있다).
				switch {
				case t.notifyHint != nil:
					t.notifyHint(addedTexts)
				case t.notify != nil:
					t.notify()
				}
			}

			if !batch { // 단건: 기존 반환 형식 유지
				if e, bad := errs["0"]; bad {
					return actool.Errorf(e), nil
				}
				msg := fmt.Sprintf("hint added: %d", ids[0])
				if refsDropped {
					msg += "(참고: Agent 자동 트래픽 연결이 꺼져 있어 traffic_refs는 제외하고 텍스트 힌트만 저장했습니다. 시스템 설정에서 자동 연결을 켤 수 있습니다)"
				}
				return actool.Text(msg), nil
			}
			out := map[string]any{"ids": ids}
			if len(errs) > 0 {
				out["errors"] = errs
			}
			if refsDropped {
				out["warnings"] = "Agent 자동 트래픽 연결이 꺼져 있음: traffic_refs는 제외하고 텍스트 힌트만 저장했습니다. 시스템 설정에서 자동 연결을 켤 수 있습니다"
			}
			return jsonResult(out)
		})
}

// killWorkTool lets the planner terminate a single running work (by intent id).
func (t *ToolSet) killWorkTool() actool.CoreTool {
	return t.writeExpTool("kill_work", "실행 중인 의도(work) 하나를 종료합니다. 빗나간/무의미한 탐색을 멈출 때 씁니다. 종료된 의도는 stopped로 표시되며 자동으로 다시 할당되지 않습니다. 먼저 get_worker_output으로 무엇을 하는지 본 뒤 결정하세요.",
		obj(map[string]any{"intent_id": idp("종료할 의도 id(= work 핸들)")}, "intent_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.killWork == nil {
				return actool.Errorf("kill_work를 현재 사용할 수 없습니다"), nil
			}
			var a struct {
				IntentID json.RawMessage `json:"intent_id"`
			}
			_ = json.Unmarshal(in, &a)
			id := pid(a.IntentID)
			if id <= 0 {
				return actool.Errorf("intent_id는 필수입니다"), nil
			}
			node, err := t.ts.GetNode(id)
			if err != nil || node == nil || node.Kind != db.KindIntent {
				return actool.Errorf("intent_id는 이 작업의 의도여야 합니다(연관 작업 의도는 읽기 전용)"), nil
			}
			if err := t.killWork(id); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text(fmt.Sprintf("의도 %d의 work에 종료 신호를 보냈습니다", id)), nil
		})
}

// steerWorkTool lets the planner inject a mid-run course-correction into a running
// work WITHOUT killing it: the message reaches the worker before its next tool call,
// which re-plans its next step (already-gathered context is kept). For in-intent
// nudges ("X는 멈추고 Y에 집중"); if the whole direction is wrong use kill_work + a new intent.
func (t *ToolSet) steerWorkTool() actool.CoreTool {
	return t.writeExpTool("steer_work", "실행 중인 의도(work)에 실시간으로 수정 지시를 주입합니다. 중단하지 않고 기존 진행도 잃지 않습니다: worker는 다음 동작 전에 지시를 받아 조정합니다. 'X는 그만, Y에 집중' 같은 【의도 내】 수정에 쓰며, 방향이 완전히 틀렸다면 kill_work 후 새 의도를 내리세요. 먼저 get_worker_output으로 무엇을 하는지 보는 것을 권장합니다.",
		obj(map[string]any{
			"intent_id": idp("수정할 의도 id(= work 핸들)"),
			"message":   str("worker에게 줄 수정 지시. 무엇을 멈추고 무엇으로 전환할지 명확히 하세요"),
		}, "intent_id", "message"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			if t.steerWork == nil {
				return actool.Errorf("steer_work를 현재 사용할 수 없습니다"), nil
			}
			var a struct {
				IntentID json.RawMessage `json:"intent_id"`
				Message  string          `json:"message"`
			}
			_ = json.Unmarshal(in, &a)
			id := pid(a.IntentID)
			if id <= 0 {
				return actool.Errorf("intent_id는 필수입니다"), nil
			}
			node, err := t.ts.GetNode(id)
			if err != nil || node == nil || node.Kind != db.KindIntent {
				return actool.Errorf("intent_id는 이 작업의 의도여야 합니다(연관 작업 의도는 읽기 전용)"), nil
			}
			if strings.TrimSpace(a.Message) == "" {
				return actool.Errorf("message는 필수입니다"), nil
			}
			if err := t.steerWork(id, a.Message); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			return actool.Text(fmt.Sprintf("의도 %d의 work에 수정 지시를 주입했습니다(다음 단계부터 적용)", id)), nil
		})
}

// getWorkerOutput returns a work's final (or 중지 시점까지의) conclusion text by intent id.
func (t *ToolSet) getWorkerOutput() actool.CoreTool {
	return t.readExpTool("get_worker_output", "이 작업이나 직접 연관된 작업의 어느 의도(work)의 최종 출력 결론을 가져옵니다. 연관 작업 결과에는 source_task_id/inherited=true가 붙고 읽기 전용입니다. 정상 종료면 요약을, 종료(stopped)/비정상 work면 중단 시점까지의 마지막 출력을 반환합니다.",
		obj(map[string]any{"intent_id": idp("의도 id(= work 핸들)")}, "intent_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				IntentID json.RawMessage `json:"intent_id"`
			}
			_ = json.Unmarshal(in, &a)
			id := pid(a.IntentID)
			if id <= 0 {
				return actool.Errorf("intent_id는 필수입니다"), nil
			}
			intentNode, err := t.ts.GetNodeWithSources(id)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			if intentNode == nil || intentNode.Kind != db.KindIntent {
				return actool.Errorf("intent_id가 이 작업이나 직접 연관된 작업에 속하지 않습니다"), nil
			}
			acts, _, err := t.ts.ActivityListWithSources(id, 0, 1000)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			var chosen, fallback *db.Activity
			for i := range acts {
				switch acts[i].Kind {
				case "result":
					chosen = &acts[i]
					fallback = &acts[i]
				case "text":
					fallback = &acts[i]
				}
			}
			pick := chosen
			if pick == nil {
				pick = fallback
			}
			if pick == nil {
				if intentNode.Inherited {
					return jsonResult(inheritedMap(map[string]any{
						"intent_id": id, "final_text": "(이 work에는 아직 출력이 없음)",
					}, intentNode.SourceTaskID))
				}
				return actool.Text("(이 work에는 아직 출력이 없음)"), nil
			}
			detail, _ := t.ts.ActivityDetailWithSources(pick.ID)
			if detail == "" {
				detail = pick.Summary
			}
			result := map[string]any{
				"intent_id": id, "final_text": detail,
				"summary": pick.Summary, "is_error": pick.IsError,
			}
			if intentNode.Inherited {
				inheritedMap(result, intentNode.SourceTaskID)
			}
			return jsonResult(result)
		})
}

// traceSteps renders summary-only trace rows, re-truncating each summary to 100
// chars — the stored summary is capped at 200 for the UI transcript; the trace
// tools want it tighter since a whole work's step list is many rows.
func traceSteps(acts []db.Activity) []map[string]any {
	steps := make([]map[string]any, 0, len(acts))
	for i := range acts {
		step := map[string]any{
			"step_id": acts[i].ID, "kind": acts[i].Kind, "tool": acts[i].Tool,
			"is_error": acts[i].IsError, "summary": firstLine(acts[i].Summary, 100),
		}
		if acts[i].Inherited {
			inheritedMap(step, acts[i].SourceTaskID)
		}
		steps = append(steps, step)
	}
	return steps
}

// getWorkerTrace exposes a work's execution PROCESS (not just its final output):
// list step summaries, keyword-search within one work, or pull full detail of a
// few specific steps. Thinking steps are excluded everywhere.
func (t *ToolSet) getWorkerTrace() actool.CoreTool {
	return t.readExpTool("get_worker_trace",
		"어느 의도(work)의 【실행 과정】을 봅니다(최종 결론만 주는 get_worker_output과 다름). 세 가지 사용법:\n"+
			"① intent_id만 넘김 → 이 work의 단계별 요약 흐름 반환(summary≤100자, step_id 포함; 동작 윤곽일 뿐 전체 출력은 없음);\n"+
			"② intent_id + q → 키워드에 일치하는 단계 요약만 반환(요약과 전체 출력 모두 검색; 여전히 summary만 주며 내용을 보려면 ③);\n"+
			"③ intent_id + step_ids → 해당 단계의 전체 내용(detail) 반환. 한 번에 최대 5개이며, 넘으면 앞 5개만 반환하고 notice/omitted_step_ids로 가져오지 않은 것을 알립니다.\n"+
			"일반 흐름: 먼저 ①/②로 의심 단계의 step_id를 찾고, ③으로 전체 출력을 가져옵니다. 사고(thinking) 단계는 포함하지 않습니다. 직접 연관된 작업의 과거 trace도 지원하며, 그 결과에는 source_task_id/inherited=true가 붙고 읽기 전용입니다.",
		obj(map[string]any{
			"intent_id": idp("의도 id(= work 핸들)"),
			"q":         str("키워드: 요약/전체 출력이 이에 일치하는 단계만 반환(선택; step_ids와 상호 배타)"),
			"step_ids":  map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "전체 내용을 가져올 step_id(①/②가 반환; 한 번에 최대 5개, 더 넘기면 앞 5개만 반환하고 나머지는 omitted_step_ids에 나열)"},
			"limit":     intp("요약 흐름/검색 반환 상한(선택)"),
		}, "intent_id"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				IntentID json.RawMessage   `json:"intent_id"`
				Q        string            `json:"q"`
				StepIDs  []json.RawMessage `json:"step_ids"`
				Limit    int               `json:"limit"`
			}
			_ = json.Unmarshal(in, &a)
			id := pid(a.IntentID)
			if id <= 0 {
				return actool.Errorf("intent_id는 필수입니다"), nil
			}
			intentNode, nodeErr := t.ts.GetNodeWithSources(id)
			if nodeErr != nil {
				return actool.Errorf(nodeErr.Error()), nil
			}
			if intentNode == nil || intentNode.Kind != db.KindIntent {
				return actool.Errorf("intent_id가 이 작업이나 직접 연관된 작업에 속하지 않습니다"), nil
			}
			// ③ detail drill-down by step ids, thinking excluded by the store.
			if len(a.StepIDs) > 0 {
				// Dedup + drop invalid ids first so garbage/duplicates don't eat into
				// the per-call cap. detail is returned in full (untruncated), so the
				// cap bounds one tool result; over the cap we serve the first N and
				// tell the model exactly which ids were deferred, instead of erroring
				// and forcing it to re-plan the call.
				const maxStepIDs = 5
				var ids []int64
				seen := make(map[int64]bool)
				for _, raw := range a.StepIDs {
					if v := pid(raw); v > 0 && !seen[v] {
						seen[v] = true
						ids = append(ids, v)
					}
				}
				var omitted []int64
				if len(ids) > maxStepIDs {
					omitted = append(omitted, ids[maxStepIDs:]...)
					ids = ids[:maxStepIDs]
				}
				acts, err := t.ts.ActivityByIDsWithSources(ids)
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				steps := make([]map[string]any, 0, len(acts))
				for i := range acts {
					if acts[i].NodeID == nil || *acts[i].NodeID != id || acts[i].Inherited != intentNode.Inherited ||
						(acts[i].Inherited && acts[i].SourceTaskID != intentNode.SourceTaskID) {
						continue
					}
					step := map[string]any{
						"step_id": acts[i].ID, "kind": acts[i].Kind, "tool": acts[i].Tool,
						"is_error": acts[i].IsError, "detail": acts[i].Detail,
					}
					if acts[i].Inherited {
						inheritedMap(step, acts[i].SourceTaskID)
					}
					steps = append(steps, step)
				}
				result := map[string]any{"intent_id": id, "steps": steps, "returned_step_ids": ids}
				if len(omitted) > 0 {
					// returned_step_ids/omitted_step_ids let the model decide programmatically
					// whether another call is worth it; the notice states the same in prose.
					result["omitted_step_ids"] = omitted
					result["notice"] = fmt.Sprintf(
						"한 번에 최대 %d개 단계의 전체 내용을 가져올 수 있으며, 이번에는 앞 %d개(%v)를 반환했고 가져오지 않은 %d개는 %v입니다."+
							"이 내용으로 충분히 찾았다면 나머지 단계를 더 가져올 필요가 없습니다. 꼭 계속해야 하면 이 step_id로 한 번 더 호출하세요.",
						maxStepIDs, len(ids), ids, len(omitted), omitted)
				}
				if intentNode.Inherited {
					inheritedMap(result, intentNode.SourceTaskID)
				}
				return jsonResult(result)
			}
			// ①/② summary stream, optionally keyword-filtered; 100-char summaries.
			var acts []db.Activity
			var err error
			if strings.TrimSpace(a.Q) != "" {
				acts, err = t.ts.ActivityTraceSearchWithSources(id, a.Q, a.Limit)
			} else {
				acts, err = t.ts.ActivityTraceWithSources(id, a.Limit)
			}
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			result := map[string]any{"intent_id": id, "steps": traceSteps(acts)}
			if intentNode.Inherited {
				inheritedMap(result, intentNode.SourceTaskID)
			}
			return jsonResult(result)
		})
}

// searchAllWorkerTraces keyword-searches EVERY work's process in this task — for
// finding what a worker saw but never wrote back as a fact. Returns only matching
// summaries (≤100 chars), each tagged with its intent_id for follow-up drill-down.
func (t *ToolSet) searchAllWorkerTraces() actool.CoreTool {
	return t.readExpTool("search_all_worker_traces",
		"【시스템이 대부분의 정보를 이미 주므로 보통 권장하지 않음】【이 작업의 다른 work 실행 과정】에서 키워드(q)로 검색합니다 — 어떤 worker가 봤지만 fact에 쓰지 않은 것(경로/token/오류 등)을 되찾는 데 씁니다."+
			"당신 자신의 의도 단계는 자동으로 제외됩니다(그것은 이미 당신 컨텍스트에 있음)."+
			"일치한 단계의 요약(summary≤100자)만 반환하며 각 항목에 intent_id가 붙습니다. 이를 근거로 get_worker_trace(intent_id, step_ids=[...])로 전체 내용을 가져옵니다.",
		obj(map[string]any{
			"q":     str("키워드(모든 work 단계의 요약+전체 출력에서 검색)"),
			"limit": intp("반환 상한, 기본 100(선택)"),
		}, "q"),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Q     string `json:"q"`
				Limit int    `json:"limit"`
			}
			_ = json.Unmarshal(in, &a)
			if strings.TrimSpace(a.Q) == "" {
				return actool.Errorf("q는 필수입니다"), nil
			}
			// 호출자 자신의 인텐트에 속한 단계는 제외한다(worker 자신의 trace는 이미 컨텍스트에 있다).
			acts, err := t.ts.ActivityTraceSearchAllWithSources(t.ownerNode, a.Q, a.Limit)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			hits := make([]map[string]any, 0, len(acts))
			for i := range acts {
				var intent int64
				if acts[i].NodeID != nil {
					intent = *acts[i].NodeID
				}
				hit := map[string]any{
					"intent_id": intent, "step_id": acts[i].ID, "worker": acts[i].Worker,
					"kind": acts[i].Kind, "tool": acts[i].Tool, "is_error": acts[i].IsError,
					"summary": firstLine(acts[i].Summary, 100),
				}
				if acts[i].Inherited {
					inheritedMap(hit, acts[i].SourceTaskID)
				}
				hits = append(hits, hit)
			}
			return jsonResult(map[string]any{"query": a.Q, "hits": hits})
		})
}

// listWorkerTraces gives planner/mainagent a lightweight index of the works in
// this task — intent_id + one-line summary + state — so they can DISCOVER which
// works to inspect via get_worker_trace during cross-work review. Registered in
// MainAgentTools only: workers get their per-intent context from the engine and
// must not wander the graph (tools_insert.go WorkerTools 주석). Excludes
// still-open intents (not yet run → no process to inspect).
func (t *ToolSet) listWorkerTraces() actool.CoreTool {
	return t.readExpTool("list_worker_traces",
		"【시스템이 대부분의 정보를 이미 주므로 보통 권장하지 않음】이 작업에서 【이미 실행된 work(의도)】 색인을 나열합니다: intent_id + 방향 한 문장(summary) + 상태."+
			"당신(mainagent/planner 관점)은 보통 graph_overview로 전체를 이미 볼 수 있습니다. work별로 실행 과정을 복기해야 할 때, 이것으로 먼저 볼 가치가 있는 work를 찾은 뒤 get_worker_trace(intent_id)로 단계를, get_worker_trace(intent_id, step_ids=[...])로 세부를 가져옵니다."+
			"이미 실행된 것(running/done/exhausted/blocked/stopped)만 나열하며 아직 실행되지 않은 open은 포함하지 않습니다.",
		obj(map[string]any{
			"q":     str("summary 키워드로 필터(선택)"),
			"limit": intp("반환 상한, 기본 50(선택)"),
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Q     string `json:"q"`
				Limit int    `json:"limit"`
			}
			_ = json.Unmarshal(in, &a)
			limit := a.Limit
			if limit <= 0 {
				limit = 50
			}
			all, err := t.ts.ListByKindWithSources(db.KindIntent, 500)
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			q := strings.ToLower(strings.TrimSpace(a.Q))
			out := make([]map[string]any, 0, limit)
			for _, n := range all {
				if n.Inherited && n.State == "running" {
					continue
				}
				switch n.State {
				case "running", "done", "exhausted", "blocked", "stopped": // has run → has a process
				default:
					continue
				}
				var p map[string]any
				_ = json.Unmarshal(n.Payload, &p)
				summary, _ := p["summary"].(string)
				if q != "" && !strings.Contains(strings.ToLower(summary), q) {
					continue
				}
				item := map[string]any{"intent_id": n.ID, "summary": summary, "state": n.State}
				if n.Inherited {
					inheritedMap(item, n.SourceTaskID)
				}
				out = append(out, item)
				if len(out) >= limit {
					break
				}
			}
			return jsonResult(map[string]any{"works": out})
		})
}

// PlannerTools is the read + intent-generation + goal-judgement tool set.
func (t *ToolSet) PlannerTools() []actool.CoreTool {
	return []actool.CoreTool{
		t.graphOverview(), t.listFindings(), t.listFacts(), t.nodeDetail(),
		// cold-digest §6.1: restore folded cold nodes (digest body → members → detail).
		t.expandDigest(),
		t.getWorkerOutput(), t.getWorkerTrace(), t.searchAllWorkerTraces(), t.listGoals(), t.addIntent(), t.retireIntent(), t.proveGoal(), t.goalMet(),
		t.killWorkTool(), t.steerWorkTool(),
		// report_finding: 계획 단계의 상황 판단 중 스스로 취약점을 확증했다면 바로 등록할 수 있다(worker와 같은 도구).
		t.addFinding(),
		// list_companies: 기업 목록 + scope + 자산 수를 본다(company_id 확보 / 귀속 범위 이해).
		t.listCompanies(),
		// list_assets: 계획할 때 DSL로 전체 자산 DB를 검색한다(list_untested_assets의 "범위 내 미테스트" 관점과 함께
		// "도메인/핑거프린트/포트/상태 코드 등의 조건으로 전체 DB를 조회"하는 역량을 보탠다).
		t.listAssets(),
		// add_company_scope: 계획할 때 도메인/IP/CIDR/ICP/키워드를 어떤 회사의 자산 범위에 넣을 수 있다(적중 자산을 자동 귀속).
		t.addCompanyScope(),
		// add_task_scope: 루트 도메인 전체/회사 전체/특정 서브도메인/IP를 능동적으로 이 작업의 테스트 범위에 넣는다(커버리지 분모).
		t.addTaskScope(),
		// list_untested_assets: 이 작업 범위에서 테스트하지 않은 자산을 필요할 때 조회하고(유형+페이지) 보완 테스트를 스스로 정한다.
		t.listUntestedAssets(),
		// 화이트박스 진입점(v0.9.86): 계획자는 먼저 저장소 지도를 보고 방향을 정하며 직접 스캔을 돌리지 않는다.
		t.repoMap(),
		// 출하 전 점검(v0.9.86): planner/main은 사용 가능, worker에는 주지 않는다.
		t.triageFindingTool(),
		// search_vulns / get_vuln: 대상 컴포넌트를 식별한 뒤 공개된 알려진 취약점을 조회하고(NVD+KEV),
		// 계획 단계에서 '기존 익스플로잇이 있는 방향'을 todolist에 올린다.
		t.searchVulns(), t.getVuln(), t.getPoc(), t.scanWithNuclei(), t.netContext(),
		// search_experience(v0.4.103): 종료 상태 경험과 작업 간 playbook을 필요할 때 검색한다.
		t.searchExperience(),
		// kb_search / kb_get / kb_mark_used: 작업 간 실전 지식 베이스(내장/사람이 채택한 항목).
		t.kbSearch(), t.kbGet(), t.kbMarkUsed(),
		// listener_*: 콜백 수신기(레드팀 C2 전단계). start/stop은 ask 승인을 거치고 sessions는 읽기 전용이다.
		t.listenerStart(), t.listenerStop(), t.listenerSessions(),
		// oast_token / oast_poll: 대역 외 콜백 탐지(블라인드 SSRF/XXE/반향 없는 인젝션의 결정적 증거).
		// 리스너는 서버가 시작할 때 켜지며(loopback에만 바인딩) token 발급/폴링에는 승인이 필요 없다.
		t.oastToken(), t.oastPoll(),
		// auth_request: 자산에 등록된 자격 증명으로 인증이 포함된 요청을 만든다(측면 이동/권한 우회 검증의 전제).
		t.authRequest(),
		// diff_responses: 두 응답의 구조적 차이를 비교한다(권한 우회/열거 가능/상태 머신 세 유형의 공통 기반).
		t.diffResponses(),
		// api_contract: 대상이 노출한 API 계약 파일을 읽어 크롤러보다 정확한 인터페이스 목록을 얻는다.
		t.apiContractTool(),
		// search_recent_critical: 【시간】 기준으로 최근 공개된 고위험 취약점을 조회한다(컴포넌트 이름/CVE 번호를 미리 알 필요 없음).
		t.searchRecentCritical(),
		// evidence_check(v0.4.71): 계획 단계에서 고위험/치명 취약점의 증거가 피해 결론을 뒷받침하기에 충분한지 검토한다.
		t.evidenceCheck(),
		t.auditFindingTool(),
		// merge_findings(배치 7 A9, 내부 버전 v0.12.71의 장점 도입): planner가 같은 작업의 중복 취약점을 병합한다
		// (report_finding의 merge_into는 새 보고에만 적용된다. 이미 저장된 중복에는 agent 측 병합 경로가 없다).
		t.mergeFindings(),
		t.validateFinding(),
		t.readOutput(),
		// Red/Purple Team 운영 도구: MITRE ATT&CK 태깅, 공격 경로, 자격 증명 매트릭스, RoE 정책
		t.tagFindingAttack(), t.getAttackPath(), t.credentialVaultList(), t.credentialVaultRecord(), t.getRoEPolicy(),
	}
}

// stallOverview는 이 작업의 "한계 수익" 상황을 계산한다: 최근 산출이 있던 라운드가 몇 번째이고,
// 새 fact/finding이 없는 상태가 몇 라운드째인지(산출이 0이면 멈춤). activity의 round/result
// 흐름을 읽어 SQL에서 한 번에 계산하며, per-turn 비용은 탐색 그래프 EXPLAIN상 통제 가능한 범위다.
// nil 반환에도 의미가 있다: 작업이 아직 초기라 종료를 논할 규모에 이르지 않았다.
func (t *ToolSet) stallOverview() map[string]any {
	rounds, recentNew, openCnt, err := t.ts.StallOverview()
	if err != nil {
		return nil
	}
	out := map[string]any{"planner_rounds": rounds}
	if rounds < 5 {
		// 처음 몇 라운드는 아직 기반을 다지는 중이라 한계 수익을 논하기에 이르다
		return out
	}
	out["new_facts_findings_6h"] = recentNew
	out["open_intents_now"] = openCnt
	// 안내 자리: 새 산출 0 + open 없음 → 종료 권고
	if recentNew == 0 && openCnt == 0 {
		out["hint"] = "최근 6시간 동안 새 fact/finding이 없고 open 의도도 없습니다 — 한계 수익이 소진되었을 수 있습니다. 목표에 정말 최선을 다했다면" +
			"goal_met으로 마무리하세요(reason에 한계 수익 소진에 대한 정직한 요약을 씀). 아직 테스트하지 않은 방향이 있으면 계속 의도를 배정하세요."
	}
	return out
}
