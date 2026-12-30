package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/intercept"
	"github.com/jackc/pgx/v5/pgconn"
)

// isFKViolation reports whether err is a Postgres foreign-key violation (SQLSTATE
// 23503) — e.g. an activity insert whose exploration_id has no parent row.
func isFKViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// dropReason classifies why an activity write was dropped, so the log can be
// grouped/analysed by cause rather than by raw error text.
func dropReason(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23503":
			return "fk_violation(23503, 부모 exploration 없음)"
		case "23505":
			return "unique_violation(23505)"
		default:
			return "pg_error(" + pgErr.Code + ")"
		}
	}
	return "write_error"
}

// bumpDrop increments and returns the running count of dropped (unpersistable)
// activity records for a task. Concurrent planner + worker emits race here, so the
// counter is an atomic behind sync.Map. The count in the log shows loss scale at a
// glance instead of forcing a grep-and-count.
func (e *Engine) bumpDrop(taskID string) int64 {
	v, _ := e.dropCnt.LoadOrStore(taskID, new(int64))
	return atomic.AddInt64(v.(*int64), 1)
}

// preview collapses newlines and trims s to a short rune-safe snippet for one-line
// log output (avoids dumping a multi-KB summary/detail into the log).
func preview(s string, n int) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

// model_error(provider/API 장애: LLM 계층의 순간 재시도 소진, 또는 스트림 시작 뒤 중간 끊김)로
// 끝난 work는 「해 봤지만 못 끝냄」도 진짜 실패도 아닌 외부 흔들림이다. 기본으로 영구 blocked로
// 처리하면 의도 하나를 그냥 버리므로, 이 종료 상태는 몇 번 더 돌리고 매번 백오프해 provider가
// 회복할 시간을 준다. 재시도 중 일시 중지/중단/취소되면 즉시 해당 분기에 양보.
const (
	modelErrorRetries      = 2               // model_error 종료 뒤 추가 재시도 횟수
	modelErrorRetryBackoff = 3 * time.Second // 재시도 전 백오프
	workControlWaitTimeout = 30 * time.Second
)

var errWorkControlConflict = errors.New("work control conflict")

// retryableWorkerModelError excludes errors already handled by the task router.
// In particular, a quota error after partial streaming advances the task cursor
// for the next LLM call but must not replay this whole intent on the backup.
func retryableWorkerModelError(reason harness.TerminalReason, err error) bool {
	return reason == harness.ReasonModelError && !isTaskLLMRuntimeError(err)
}

// isTransientContextCanceled: worker run이 err에 context canceled를 담고 끝났는데 작업 수준 ctx는 아직
// 살아 있음 — 취소가 run 내부(provider 스트림/내부 하위 ctx)에서 일어났고 사용자 중지도 planner kill도
// 아니다. 작업 5 실측에서 의도 6개가 blocked(error: context canceled)로 헛되게 끝난 것이 모두 이것.
// model_error와 같은 대우: runIntent의 재시도 루프에서 백오프 재실행하고 소진하면 blocked. 내부 취소
// 하나로 의도 전체를 버리지 않음.
func isTransientContextCanceled(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "context canceled")
}

// Engine drives the event-driven exploration loop with real LLM agents
// (docs §4.3/§4.4): on asset/exploration-graph change (debounced) it wakes the
// planner, which reads the route, queries assets, judges goals and emits intents;
// N concurrent work agents claim intents and execute them. There is no
// simulation mode — an LLM provider is required. The planner/worker can be
// (re)installed at runtime (LLM configured from the UI); the loops always run
// but idle until an LLM is set.
type Engine struct {
	m        *Manager
	debounce time.Duration

	bc *Broadcaster // live activity pub/sub (SSE)

	// 대상 연속 도달 불가 차단기(v0.12.18에서 v0.4.137로 내려옴): 창 관찰기 + 플랫폼 자동 일시 중지 콜백.
	egress    *egressBreaker
	autoPause func(*Task, error)

	started  sync.Map // taskID -> bool, so Run is idempotent per task
	lastAct  sync.Map // taskID -> int64 unix, last planner/worker activity (heartbeat)
	llmCalls sync.Map // taskID -> *int64, actual planner/worker/main-agent LLM calls
	paused   sync.Map // taskID -> bool, user-paused (planner + workers idle but loops alive)
	deleting sync.Map // taskID -> bool, delete barrier (no new task-owned writes)
	dropCnt  sync.Map // taskID -> *int64, running count of dropped (unpersistable) activity records
	// autoTrack: taskID -> *autopilotTrack, 자율 추진 감시견의 메모리 상태.
	autoTrack sync.Map

	// deleteMu makes installing the delete barrier atomic with registering a new
	// task operation. Once BeginDelete returns, every admitted writer is reflected
	// in inflight and every later writer is rejected.
	deleteMu sync.RWMutex

	// Every long-lived task goroutine (planner, workers and deadline coordinator)
	// runs under one task-scoped context. Successful deletion cancels that context,
	// waits for all goroutines, then releases every task-level Engine reference.
	runtimeMu sync.Mutex
	runtimes  map[string]*taskRuntime

	// stopped rejects new task loops once StopAll begins; StopAll then cancels and
	// joins every runtime so no engine goroutine survives a Server.Shutdown call.
	stopped atomic.Bool
	// bg tracks engine-owned goroutines that are not task-scoped (the autopilot
	// watchdog); StopAll waits for them after the caller cancels the engine ctx.
	bg sync.WaitGroup

	// per-task execution context: each planner.Plan / worker.Execute runs under it,
	// so pausing can CANCEL an in-flight run (not just skip the next one). Recreated
	// on resume since cancelling is one-shot. Every cancellation carries a named
	// cause so the activity trace can identify the initiating control path.
	execMu     sync.Mutex
	execCancel map[string]context.CancelCauseFunc
	execCtx    map[string]context.Context

	// Per-work control lets the planner kill a worker and lets the UI pause/cancel
	// one intent without pausing the whole task. The done channel closes only after
	// runWorkerStep has stopped writing and committed its final state.
	workMu sync.Mutex
	work   map[int64]*workExecution

	// steerBox queues planner course-corrections for a running work (keyed by intent
	// id). The worker's PreToolUse hook drains it before its next tool call and hands
	// the message to the model (blocking that call) so it re-plans — no kill needed.
	steerMu  sync.Mutex
	steerBox map[int64][]string

	plannerRound sync.Map // taskID -> int, planner round counter (for UI round separators)

	// roundsBudget: taskID -> *roundsBudgetTracker, auto_finish_max_rounds의
	// 「산출이 있으면 연장」 예산(7차 A14, v0.12.71 장점). 프로세스 내 상태이며 작업 제거
	// (unregister 정리 블록)와 종료 상태 부활(resetTerminalRevival) 때 정리.
	roundsBudget sync.Map

	// 작업 수준 타임아웃(docs/任务级超时与收尾设计.md 참조):
	settling     sync.Map // taskID -> bool, 작업이 마무리 순서에 들어감(새 의도 발행/수령 중지)
	deadline     sync.Map // taskID -> int64 unix, 절대 마감 시각(첫 실행 때 찍음. 0/없음=무제한)
	stamped      sync.Map // taskID -> bool, first_run_at을 찍었는지(이 프로세스에서 한 번만)
	inflight     sync.Map // taskID -> *int64, 실행 중인 planner.Plan + worker.Execute 수(drain용)
	coordStarted sync.Map // taskID -> bool, deadline 조정기가 시작됐는지(Run/reload 중복 제거)

	// resolve returns a task's dedicated planner/worker (wired by the server as the
	// authoritative task-router). nil,nil means this task is deliberately unavailable
	// (for example an exhausted failover chain) — there is no global-pair fallback.
	resolve              func(t *Task) (*agent.Planner, *agent.Worker)
	resolveAuthoritative bool
	// readiness reports whether a global LLM provider is configured — the signal behind
	// Ready()/the llm_configured indicator. Wired once at startup; nil → not ready.
	readiness func() bool
}

type taskRuntime struct {
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type workExecution struct {
	cancel context.CancelCauseFunc
	done   chan error
	action string // user action: pause | cancel
	taskID string // owning task (constraint steering: SteerTaskWorkers broadcast)
	// wrapUp은 작업 마무리 게이트(7차 A1, engine_settle.go 참조): runIntent가 훅을 만든 뒤 등록하고
	// 마무리 때 켜서, 이 work가 다음 도구 호출부터 기록/저장만 하게 한다. 등록(worker 고루틴)과
	// 켜기(마무리 고루틴)가 동시이고 등록이 켜기보다 늦을 수 있어 — 늦게 등록한 쪽은 runIntent가
	// settling 상태를 재확인해 켠다. 그래서 락 밖에서 필드를 읽고 쓰지 않고 원자 포인터를 쓴다.
	wrapUp atomic.Pointer[atomic.Bool]
}

// setWrapUpFlag는 이 work의 마무리 게이트 스위치를 등록(runIntent가 호출).
func (w *workExecution) setWrapUpFlag(flag *atomic.Bool) { w.wrapUp.Store(flag) }

// beginWrapUp은 마무리 게이트를 켬. 스위치가 아직 등록 전이면 no-op(runIntent가 재확인해 켬).
func (w *workExecution) beginWrapUp() {
	if flag := w.wrapUp.Load(); flag != nil {
		flag.Store(true)
	}
}

// EngineTaskSnapshot은 진단 패키지용 엔진 실행 상태 스냅샷(읽기 전용. DB 안 읽고 요청 안 보냄).
type EngineTaskSnapshot struct {
	TaskID         string  `json:"task_id"`
	WorkersTarget  int64   `json:"workers_target"`
	Inflight       int64   `json:"inflight"`
	PlannerRound   int     `json:"planner_round"`
	RunningIntents []int64 `json:"running_intents"`
	Settling       bool    `json:"settling"`
	Paused         bool    `json:"paused"`
	Deleting       bool    `json:"deleting"`
	DeadlineUnix   int64   `json:"deadline_unix"`
}

// Snapshot은 시작한 모든 작업의 엔진 메모리 상태를 반환. 잠금 순서: 먼저 runtimeMu로 작업 집합을 얻고
// sync.Map을 하나씩 읽어 kill/steer와 오래 상호 배제되지 않게.
func (e *Engine) Snapshot() []EngineTaskSnapshot {
	if e == nil {
		return nil
	}
	ids := make([]string, 0, 16)
	e.runtimeMu.Lock()
	for id := range e.runtimes {
		ids = append(ids, id)
	}
	e.runtimeMu.Unlock()
	sort.Strings(ids)
	out := make([]EngineTaskSnapshot, 0, len(ids))
	for _, id := range ids {
		s := EngineTaskSnapshot{TaskID: id}
		if v, ok := e.inflight.Load(id); ok {
			s.Inflight = atomic.LoadInt64(v.(*int64))
		}
		if v, ok := e.plannerRound.Load(id); ok {
			s.PlannerRound, _ = v.(int)
		}
		if v, ok := e.settling.Load(id); ok {
			s.Settling, _ = v.(bool)
		}
		if v, ok := e.paused.Load(id); ok {
			s.Paused, _ = v.(bool)
		}
		if v, ok := e.deleting.Load(id); ok {
			s.Deleting, _ = v.(bool)
		}
		if v, ok := e.deadline.Load(id); ok {
			s.DeadlineUnix, _ = v.(int64)
		}
		s.RunningIntents = e.runningIntentIDs(id)
		out = append(out, s)
	}
	return out
}

// runningIntentIDs는 작업에서 현재 실행 중인 work의 의도 id 목록을 반환(진단 스냅샷용,
// 내부판 v0.12.78 장점, 공학 검토 1차 A5). 잠금 순서: workMu → map 읽기, runtimeMu와 교차하지 않음.
func (e *Engine) runningIntentIDs(taskID string) []int64 {
	e.workMu.Lock()
	defer e.workMu.Unlock()
	out := make([]int64, 0, 4)
	for id, w := range e.work {
		if w != nil && w.taskID == taskID {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// nextPlannerRound returns the next planner round number for a task (1-based).
func (e *Engine) nextPlannerRound(taskID string) int {
	v, _ := e.plannerRound.LoadOrStore(taskID, 0)
	n := v.(int) + 1
	e.plannerRound.Store(taskID, n)
	return n
}

// Pause stops a task: marks it paused AND cancels any in-flight planner/worker run
// for it (a long worker.Execute would otherwise keep going until it finishes).
func (e *Engine) Pause(taskID string, cause error) {
	e.paused.Store(taskID, true)
	e.cancelExec(taskID, cause)
}

// BeginDelete installs an execution barrier before task data/files are removed.
// The temporary pause is not a user pause. The server serializes this transition
// with lifecycle admission and tells AbortDelete whether the persisted task is
// paused/queued if cleanup fails.
func (e *Engine) BeginDelete(taskID string) bool {
	e.deleteMu.Lock()
	if _, loaded := e.deleting.LoadOrStore(taskID, true); loaded {
		e.deleteMu.Unlock()
		return false
	}
	e.paused.Store(taskID, true)
	e.deleteMu.Unlock()
	e.cancelExec(taskID, agent.AbortTaskDeleted)
	return true
}

func (e *Engine) AbortDelete(taskID string, keepPaused bool) {
	e.deleteMu.Lock()
	if !e.IsDeleting(taskID) {
		e.deleteMu.Unlock()
		return
	}
	e.deleting.Delete(taskID)
	if !keepPaused {
		e.paused.Delete(taskID)
	}
	e.deleteMu.Unlock()
	if !keepPaused && e.m != nil {
		if t, ok := e.m.Task(taskID); ok {
			t.Notify()
		}
	}
}

func (e *Engine) IsDeleting(taskID string) bool {
	_, ok := e.deleting.Load(taskID)
	return ok
}

// registerTaskRoutines reserves count goroutines in the task runtime. Callers
// hold deleteMu for reading so StopTask cannot race WaitGroup.Add with Wait.
// It returns nil after StopAll: the caller must then abandon the start.
func (e *Engine) registerTaskRoutines(parent context.Context, taskID string, count int) *taskRuntime {
	e.runtimeMu.Lock()
	defer e.runtimeMu.Unlock()
	if e.stopped.Load() {
		return nil
	}
	rt := e.runtimes[taskID]
	if rt == nil {
		ctx, cancel := context.WithCancel(parent)
		rt = &taskRuntime{ctx: ctx, cancel: cancel}
		e.runtimes[taskID] = rt
	}
	rt.wg.Add(count)
	return rt
}

func runTaskRoutine(rt *taskRuntime, fn func(context.Context)) {
	go func() {
		defer rt.wg.Done()
		fn(rt.ctx)
	}()
}

// StopTask permanently stops every long-lived goroutine and removes all Engine
// state for a successfully deleted task. The delete barrier remains installed
// until cleanup finishes, so no new task operation can race the teardown.
func (e *Engine) StopTask(taskID string) {
	// 삭제/중지 후 작업이 대상을 계속 치면 안 됨(작업 프로세스는 run을 넘어 살아 있어 명시적으로 거둬야 함).
	if e.m != nil {
		if n := agent.KillJobsForTaskDir(filepath.Join(e.m.dir, "tasks", taskID)); n > 0 {
			log.Printf("[engine] task %s 중지 시 백그라운드 작업 %d개 정리", taskID, n)
		}
	}
	e.deleteMu.Lock()
	e.deleting.Store(taskID, true)
	e.deleteMu.Unlock()

	e.cancelExec(taskID, agent.AbortTaskDeleted)
	e.runtimeMu.Lock()
	rt := e.runtimes[taskID]
	if rt != nil {
		rt.cancel()
	}
	e.runtimeMu.Unlock()
	if rt != nil {
		rt.wg.Wait()
	}

	e.execMu.Lock()
	if cancel := e.execCancel[taskID]; cancel != nil {
		cancel(agent.AbortTaskDeleted)
	}
	delete(e.execCancel, taskID)
	delete(e.execCtx, taskID)
	e.execMu.Unlock()

	e.runtimeMu.Lock()
	if e.runtimes[taskID] == rt {
		delete(e.runtimes, taskID)
	}
	e.runtimeMu.Unlock()

	e.started.Delete(taskID)
	e.lastAct.Delete(taskID)
	e.llmCalls.Delete(taskID)
	e.paused.Delete(taskID)
	e.dropCnt.Delete(taskID)
	e.plannerRound.Delete(taskID)
	e.roundsBudget.Delete(taskID)
	e.settling.Delete(taskID)
	e.deadline.Delete(taskID)
	e.stamped.Delete(taskID)
	// inflight 항목은 남김(내부판 v0.12.69 장점, 6차 A6): runtime waitgroup을 벗어난 실행 중 작업
	// (bootstrap/수동 메시지 직접 투입/ManualFinishTask 마무리 고루틴)이 끝날 때 여전히 decInflight하므로 —
	// Delete하면 LoadOrStore로 카운트를 새로 만들고 -1까지 내려가 정적 기간을 오판.
	e.coordStarted.Delete(taskID)
	e.deleteMu.Lock()
	e.deleting.Delete(taskID)
	e.deleteMu.Unlock()
}

// cancelExec cancels a task's current per-task exec context (any in-flight
// planner.Plan / worker.Execute), if present. Shared by Pause and the settle
// sequence's hard-drain backstop.
func (e *Engine) cancelExec(taskID string, cause error) {
	e.execMu.Lock()
	if cancel := e.execCancel[taskID]; cancel != nil {
		cancel(cause)
	}
	e.execMu.Unlock()
}

// Resume un-pauses a task and nudges a fresh planning round. The next exec under
// it gets a fresh (uncancelled) context.
func (e *Engine) Resume(t *Task) {
	// BeginDelete owns the pause barrier once deletion starts. A concurrent
	// resume must never clear it and let a planner/worker re-enter while cleanup
	// is waiting for task operations to drain.
	if t == nil {
		return
	}
	e.deleteMu.RLock()
	defer e.deleteMu.RUnlock()
	if e.IsDeleting(t.ID) {
		return
	}
	e.paused.Delete(t.ID)
	// 일시 중지 중에는 감시견이 lastProgressAt을 갱신하지 않는다. 재개 때 옛 값을 두면 다음 tick이
	// 중지 시간을 「진전 없음」으로 계산해 바로 stall_nudge를 잘못 발동하고 deadline 연장 카운트를 올린다.
	// 재개 = 시간 다시 재기.
	e.autoTrack.Delete(t.ID)
	t.Notify()
}

// execContextFor returns a live per-task context derived from parent, recreating
// it if a prior pause cancelled it.
func (e *Engine) execContextFor(parent context.Context, taskID string) context.Context {
	e.execMu.Lock()
	defer e.execMu.Unlock()
	if e.IsPaused(taskID) {
		// never hand out a live context while paused (guards the claim→Execute race)
		c, cancel := context.WithCancelCause(parent)
		cancel(agent.AbortPausedRaceGuard)
		return c
	}
	if c := e.execCtx[taskID]; c != nil && c.Err() == nil {
		return c
	}
	c, cancel := context.WithCancelCause(parent)
	e.execCtx[taskID] = c
	e.execCancel[taskID] = cancel
	return c
}

// IsPaused reports whether a task is user-paused.
func (e *Engine) IsPaused(taskID string) bool {
	v, ok := e.paused.Load(taskID)
	return ok && v.(bool)
}

// Started reports whether the engine loops are running for a task.
func (e *Engine) Started(taskID string) bool {
	_, ok := e.started.Load(taskID)
	return ok
}

// LastActivity returns the unix time of the last planner/worker activity for a
// task (0 if none yet).
func (e *Engine) LastActivity(taskID string) int64 {
	if v, ok := e.lastAct.Load(taskID); ok {
		return v.(int64)
	}
	return 0
}

// BeginLLMCall/EndLLMCall track actual provider calls separately from the
// scheduler's task-operation counter. A task can have live loops while all of
// them are waiting for a trigger; that state must remain idle in the UI.
func (e *Engine) BeginLLMCall(taskID string) {
	v, _ := e.llmCalls.LoadOrStore(taskID, new(int64))
	atomic.AddInt64(v.(*int64), 1)
}

func (e *Engine) EndLLMCall(taskID string) {
	if v, ok := e.llmCalls.Load(taskID); ok {
		p := v.(*int64)
		if atomic.AddInt64(p, -1) <= 0 {
			atomic.StoreInt64(p, 0)
		}
	}
}

func (e *Engine) ActiveLLMCalls(taskID string) int64 {
	if v, ok := e.llmCalls.Load(taskID); ok {
		return atomic.LoadInt64(v.(*int64))
	}
	return 0
}

func (e *Engine) touch(taskID string) { e.lastAct.Store(taskID, time.Now().Unix()) }

// autoAttributeCompany 작업 첫 실행 때 회사 자동 귀속(v0.4.40).
// 데이터 배경: companies와 assets.company_id에는 귀속이 있는데 작업의 company scope는 전부 비어
// — 작업이 회사 차원에서 「주인 없음」이라 회사별 묶기/보고가 안 된다.
// 규칙(보수적): 범위 자산의 100%가 같은 회사이고 그 회사 자산 총량이 ≤ 3×범위 자산+20(회사≈이 고객)
// 일 때만 company scope를 자동 쓰고 자산 스냅샷. 아니면 활동 흐름에 제안만 씀.
func (e *Engine) autoAttributeCompany(t *Task) {
	if e.m == nil || e.m.pg == nil {
		return
	}
	tid, err := strconv.ParseInt(t.ID, 10, 64)
	if err != nil || tid <= 0 {
		return
	}
	has, err := e.m.pg.HasCompanyScope(tid)
	if err != nil || has {
		return
	}
	dist, total, err := e.m.pg.ScopeCompanyDistribution(tid)
	if err != nil || total == 0 {
		return
	}
	var cid int64
	others := 0
	for id, n := range dist {
		if id <= 0 || n == 0 {
			continue
		}
		if cid == 0 {
			cid = id
		} else if id != cid {
			others++
		}
	}
	if cid == 0 {
		return
	}
	if others == 0 {
		compTotal, err := e.m.pg.CompanyScopeAssetCount(cid)
		if err != nil {
			return
		}
		if compTotal <= 3*total+20 {
			reason := fmt.Sprintf("자동 귀속: 작업 범위 내 자산 %d개가 모두 이 회사에 속함(회사 기존 자산 %d, 스냅샷으로 범위에 포함; 작업 범위 설정에서 취소 가능)", total, compTotal)
			if err := e.m.pg.AddCompanyScopeAuto(tid, cid, reason); err == nil {
				log.Printf("[task %s] 회사 #%d 자동 귀속(scope 자산 %d, 회사 자산 %d)", t.ID, cid, total, compTotal)
				e.emitActivity(t, db.Activity{Worker: "system", Kind: "text",
					Summary: fmt.Sprintf("작업이 회사 #%d에 자동 귀속됨: 범위 내 자산 %d개가 모두 이 회사에 속하며, 회사의 기존 %d개 자산도 함께 테스트 범위에 포함됨; 조정하려면 작업 범위 설정에서 취소하세요.", cid, total, compTotal)})
				return
			}
		}
		e.emitActivity(t, db.Activity{Worker: "system", Kind: "text",
			Summary: fmt.Sprintf("귀속 제안: 범위 내 자산 %d개가 모두 회사 #%d에 속하지만 이 회사는 총 %d개 자산을 보유함(이 작업 범위를 많이 초과) — 함께 테스트하려면 작업 범위 설정에서 이 회사를 수동으로 연결하세요.", total, cid, compTotal)})
		return
	}
	e.emitActivity(t, db.Activity{Worker: "system", Kind: "text",
		Summary: fmt.Sprintf("귀속 알림: 작업 범위 내 자산이 여러 회사에 속함(주요 회사 #%d). 회사별로 작업을 조직하려면 작업 범위 설정에서 해당 기업을 연결하세요.", cid)})
}

func NewEngine(m *Manager) *Engine {
	return &Engine{m: m, debounce: 800 * time.Millisecond, bc: NewBroadcaster(), egress: newEgressBreaker(),
		execCancel: map[string]context.CancelCauseFunc{}, execCtx: map[string]context.Context{},
		work: map[int64]*workExecution{}, steerBox: map[int64][]string{},
		runtimes: map[string]*taskRuntime{}}
}

// registerWork records the cancel for the work currently running intentID.
func (e *Engine) registerWork(intentID int64, taskID string, cancel context.CancelCauseFunc) {
	e.workMu.Lock()
	e.work[intentID] = &workExecution{cancel: cancel, done: make(chan error, 1), taskID: taskID}
	e.workMu.Unlock()
}

// SteerTaskWorkers queues msg to every running work of taskID (constraint changes:
// the worker delivers it before its next non-writeback tool call — no restart).
// Returns the number of running works the message was queued to.
func (e *Engine) SteerTaskWorkers(taskID string, msg string) int {
	if strings.TrimSpace(msg) == "" {
		return 0
	}
	e.workMu.Lock()
	var ids []int64
	for iid, wex := range e.work {
		if wex != nil && wex.taskID == taskID {
			ids = append(ids, iid)
		}
	}
	if len(ids) > 0 {
		e.steerMu.Lock()
		for _, iid := range ids {
			e.steerBox[iid] = append(e.steerBox[iid], msg)
		}
		e.steerMu.Unlock()
	}
	e.workMu.Unlock()
	return len(ids)
}

// detachWork removes the live control handle once Execute has returned. complete
// must be called after the final intent state write so a waiting cancel handler can
// safely delete the worker's blackboard output without racing a late write.
func (e *Engine) detachWork(intentID int64) (action string, complete func(error)) {
	e.workMu.Lock()
	run := e.work[intentID]
	if run != nil {
		delete(e.work, intentID)
		action = run.action
		run.cancel(agent.AbortWorkFinished) // release resources (no-op if already cancelled)
	}
	e.workMu.Unlock()
	e.steerMu.Lock()
	delete(e.steerBox, intentID) // drop any undelivered steering for a finished work
	e.steerMu.Unlock()
	if run == nil {
		return action, func(error) {}
	}
	return action, func(err error) { run.done <- err }
}

// ControlWork requests a user-visible pause or cancellation and waits until the
// worker has fully stopped writing. Cancellation cleanup is performed by the API
// handler after this returns; pause state is committed by runWorkerStep itself.
func (e *Engine) ControlWork(ctx context.Context, intentID int64, action string) error {
	if action != "pause" && action != "cancel" {
		return fmt.Errorf("unsupported work action %q", action)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	e.workMu.Lock()
	run := e.work[intentID]
	if run == nil {
		e.workMu.Unlock()
		return fmt.Errorf("%w: 의도 %d에 현재 실행 중인 work가 없습니다(이미 끝났거나 수령되지 않았을 수 있음)", errWorkControlConflict, intentID)
	}
	if run.action != "" {
		e.workMu.Unlock()
		return fmt.Errorf("%w: 의도 %d이(가) %s 작업을 실행 중입니다", errWorkControlConflict, intentID, run.action)
	}
	run.action = action
	done := run.done
	cause := error(agent.AbortWorkPausedByUser)
	if action == "cancel" {
		cause = agent.AbortWorkCancelledByUser
	}
	run.cancel(cause)
	e.workMu.Unlock()

	timer := time.NewTimer(workControlWaitTimeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		e.releaseWorkControl(intentID, run, action)
		return fmt.Errorf("의도 %d %s 마무리 대기: %w", intentID, action, ctx.Err())
	case <-timer.C:
		e.releaseWorkControl(intentID, run, action)
		return fmt.Errorf("의도 %d %s 마무리 대기: %w", intentID, action, context.DeadlineExceeded)
	}
}

// releaseWorkControl drops only this caller's reservation after its wait is
// cancelled. The work context stays cancelled; runWorkerStep recognizes the
// named cancellation cause and settles the intent into the recoverable paused
// state even if the HTTP caller has gone away.
func (e *Engine) releaseWorkControl(intentID int64, run *workExecution, action string) {
	e.workMu.Lock()
	if current := e.work[intentID]; current == run && current.action == action {
		current.action = ""
	}
	e.workMu.Unlock()
}

// truncateStopReason keeps the stored reason short and single-line so the UI can
// show it in a tooltip without a wall of text.
func truncateStopReason(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	const max = 300
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

// transitionIntentState atomically moves an intent from expected to state.
// 순간적 PG 오류 하나가 종료 상태 저장을 고아로 만들면 안 됨: running 행이 작업 마무리를 영원히
// 막는다(HasActiveIntent 항상 참, UI 일시 중지/삭제 409, planner도 retire 불가). 3번 재시도해
// failover/연결 재설정/직렬화 충돌 같은 짧은 장애를 덮는다. 진짜 상태 충돌은 재시도 안 함.
func transitionIntentState(store *db.ExplorationStore, intentID int64, expected, state string) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		changed, err := store.CompareAndSetIntentState(intentID, expected, state)
		if err == nil {
			if changed {
				return nil
			}
			return fmt.Errorf("%w: 의도 %d이(가) 더 이상 %s 상태가 아닙니다", db.ErrIntentStateConflict, intentID, expected)
		}
		lastErr = err
		time.Sleep(time.Duration(attempt+1) * 100 * time.Millisecond)
	}
	return lastErr
}

// retryIntentTerminalAsync는 종료 상태 저장 실패의 대비: DB 짧은 장애가 회복되면 자동 보충 저장해
// 의도가 영원히 running에 머무는 것(HasActiveIntent 항상 참, 작업 마무리 불가, UI도 409)을 피한다.
// onDone은 보충 저장 성공 뒤 호출(nil 가능). 마무리 판정의 소비 지점이 이것으로 다시 깨어난다.
func (e *Engine) retryIntentTerminalAsync(store *db.ExplorationStore, intentID int64, state, stopReason string, onDone func()) {
	go func() {
		for attempt := 0; attempt < 12; attempt++ {
			time.Sleep(5 * time.Second)
			err := transitionIntentState(store, intentID, "running", state)
			if err == nil {
				if stopReason != "" {
					_ = store.SetIntentStopReason(intentID, stopReason)
				}
				log.Printf("[worker] 의도 #%d 종료 상태 %s 후 백그라운드 보충 기록 성공", intentID, state)
				if onDone != nil {
					onDone()
				}
				return
			}
			if errors.Is(err, db.ErrIntentStateConflict) {
				return // 다른 경로가 이미 상태를 바꿨으므로 더 덮지 않음
			}
		}
		log.Printf("[worker] 의도 #%d 종료 상태 %s 후 백그라운드 보충 기록 실패(12회 재시도함)", intentID, state)
	}()
}

// canceledByGoalMet는 취소가 planner의 goal_met 마무리에서 왔는지 판단.
func canceledByGoalMet(ctx context.Context) bool {
	if ctx == nil || ctx.Err() == nil {
		return false
	}
	var abort *agent.AbortCause
	return errors.As(context.Cause(ctx), &abort) && abort.Code == "goal_met"
}

func addWriteCounts(dst, src agent.WriteCounts) agent.WriteCounts {
	dst.Facts += src.Facts
	dst.Assets += src.Assets
	dst.Findings += src.Findings
	return dst
}

// SteerWork queues a mid-run course-correction for the work running intentID (the
// planner's steer_work tool). The worker delivers it before its next tool call and
// re-plans — no kill. Errors if no work is currently running that intent.
func (e *Engine) SteerWork(intentID int64, msg string) error {
	if strings.TrimSpace(msg) == "" {
		return fmt.Errorf("교정 메시지는 비어 있을 수 없습니다")
	}
	e.workMu.Lock()
	running := e.work[intentID] != nil
	e.workMu.Unlock()
	if !running {
		return fmt.Errorf("의도 %d에 현재 실행 중인 work가 없습니다(이미 끝났거나 수령되지 않았을 수 있음)", intentID)
	}
	e.steerMu.Lock()
	e.steerBox[intentID] = append(e.steerBox[intentID], msg)
	e.steerMu.Unlock()
	return nil
}

// drainSteer pops the oldest queued steering message for intentID (FIFO), if any.
func (e *Engine) drainSteer(intentID int64) (string, bool) {
	e.steerMu.Lock()
	defer e.steerMu.Unlock()
	q := e.steerBox[intentID]
	if len(q) == 0 {
		return "", false
	}
	msg := q[0]
	if len(q) == 1 {
		delete(e.steerBox, intentID)
	} else {
		e.steerBox[intentID] = q[1:]
	}
	return msg, true
}

// steerHooks wraps the guard's hook runner so the planner can steer a running work:
// before each tool call it drains a queued course-correction (if any) and blocks the
// call, handing the message back to the model — which re-plans its next step instead
// of running the tool. No queued message → the guard behaves exactly as before.
// 它同时负责「空转回合」的续跑（Stop）与「重复调用」拦截（PreToolUse，v0.4.28）。
type steerHooks struct {
	inner harness.HookRunner
	drain func() (string, bool)
	// nudges는 이 의도에 이미 주입한 헛돌기 이어가기 횟수이며 상한 limit. 포인터: harness가 가진 것은
	// steerHooks의 값 복사라 카운트를 같은 것으로 공유해야 함.
	nudges *atomic.Int64
	// limit는 헛돌기 이어가기 횟수 상한이며 Engine.emptyTurnNudgeLimit()이 「빈 응답 재시도 횟수」에서
	// 해석. <=0 = 개입하지 않음(사용자가 이 계층을 명시적으로 끔).
	limit int
	// label은 "worker-1 · #42" 형태이며 로그에만 씀.
	label string
	// repeats는 반복 호출 감지기(v0.4.28, PentAGI 방식 자체 구현): 같은 도구+완전히 같은 입력이
	// 연속 3회 이상이면 가로채 교정 안내를 돌려줌. 같은 연속은 최대 2번 막은 뒤 통과(대비). nil = 개입 안 함.
	repeats *repeatTracker
	// budgetHard는 의도 예산 hard 모드(v0.4.92)의 켜짐 플래그: 예산 초과 후 마무리가 아닌 도구는 모두
	// 가로채고 wrapup/기록류 동작만 남김. nil = soft 모드 또는 예산 끔.
	budgetHard    *atomic.Bool
	budgetLimit   int64
	budgetMinutes int
	// 작업 마무리 게이트(7차 A1, engine_settle.go 참조): settleHard를 켜면 기록/저장/읽기 전용 도구만 통과.
	// settleBlocked/settleTools는 마무리 기간의 차단 수와 전체 도구 호출을 세고, 범위를 넘으면
	// (모델이 지시를 무시) abortSettle로 이 work를 취소. nil = 게이트 미연결.
	settleHard    *atomic.Bool
	settleBlocked *atomic.Int64
	settleTools   *atomic.Int64
	settleAborted *atomic.Bool
	abortSettle   func(error)
}

// 헛돌기 라운드(사고만 있고 본문도 도구 호출도 없음) 이어가기 횟수의 기본값이며 SDK 빈 응답 재시도의
// 내장 기본(norma/llm/openai.go의 emptyResponseRetries)과 일치 — 두 계층이 같은 손잡이를 쓰며
// 설정이 없을 때 동작도 맞아야 한다. 해석은 Engine.emptyTurnNudgeLimit.
//
// 이 수는 「의도 하나의 총량」이며 「연속 몇 번」이 아니다: harness의 stopHookActive가 이미 연속
// 헛돌기를 한 번만 밀도록 묶어 둔다 — 민 뒤의 라운드가 또 헛돌면 Stop 훅은 더 안 불리고 run이 바로
// 끝난다. 실제로 도구 라운드가 한 번 일어나야 할당이 새로 생긴다(norma/harness/query.go:534).
// 그래서 이 게이트가 막는 것은 「도구 → 헛돌기 → 밀기 → 도구 → 헛돌기」의 병적 루프이며, 의도
// 예산을 다 태우지 않게 한다.
const defaultEmptyTurnNudges = 2

// emptyTurnNudge는 헛돌기 라운드에 주입하는 이어가기 지시.
//
// 이런 라운드는 harness 눈에 자연 종료(stop_reason=end_turn, tool_use 없음)라 5층 LLM 재시도가
// 하나도 해당 안 된다 — 오류가 아니라 모델이 「생각만 끝내고 손을 안 댄」 것. SDK의 빈 응답 재시도도
// 못 미친다: 「이벤트를 yield한 적 있는가」로 비었는지 보는데 사고 증분 자체가 이벤트
// (norma/llm/openai.go의 SEThinkingDelta)라 thinking-only는 빈 것이 아니다. 게다가 그 계층은 전체
// prompt를 그대로 재전송해, 문맥 모양이 만드는 이런 헛돌기에는 모델이 또 생각만 한다.
// 여기서는 지시를 하나 덧붙여 이미 낸 사고를 갖고 계속하게 한다. 입력이 바뀌어야 다른 행동을 낼 이유가 있다.
const emptyTurnNudge = "【헛돎 알림】지난 라운드에 당신은 사고 과정만 출력했고, 본문 응답도 주지 않았으며 어떤 도구도 호출하지 않았습니다." +
	"이번 라운드는 산출이 없는 것과 같습니다. 방금 생각한 다음 단계를 바로 실행하세요: 도구를 호출하거나 결론 텍스트를 주세요. 사고를 반복하지 마세요."

// isThinkingOnlyTurn reports whether the latest assistant turn produced neither
// text nor a tool call — i.e. the model spent the whole round thinking.
func isThinkingOnlyTurn(messages []llm.Message) bool {
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role != llm.RoleAssistant {
			continue
		}
		return strings.TrimSpace(m.Text()) == "" && len(m.ToolUses()) == 0
	}
	return false
}

func (h steerHooks) PreToolUse(ctx context.Context, name string, input []byte) (bool, string, []byte) {
	// 반복 호출 감지(v0.4.28): 가로채기 우선순위는 steer 교정보다 낮음 — 먼저 대기 중인 사람/계획자
	// 지시가 말하게 하고 그다음 중복 검사.
	// 예산 hard 모드(v0.4.92): 켜지면 마무리가 아닌 도구를 모두 가로채 모델이 즉시 기록하고 마무리하게 함.
	if h.budgetHard != nil && h.budgetHard.Load() && !agent.IsSettlementAllowedTool(name) {
		log.Printf("[work %s] 예산 hard 차단: %s(마무리 도구 아님)", h.label, name)
		return true, budgetHardBlockText(h.budgetLimit, h.budgetMinutes), nil
	}
	if h.repeats != nil {
		if streak, block := h.repeats.observe(name, input); block {
			log.Printf("[work %s] 중복 호출 차단: %s 연속 %d번째 완전히 동일한 입력", h.label, name, streak)
			return true, repeatBlockText(streak), nil
		}
	}
	if msg, ok := h.drain(); ok {
		return true, "【플래너 실시간 교정】" + msg +
			"\n(이것은 플래너가 이 의도에 보내는 즉시 지시입니다; 이번 도구 호출은 실행되지 않았으니 이에 따라 다음 단계를 조정하세요. 당신의 현재 계획과 충돌하면 이것을 기준으로 하세요.)", nil
	}
	// 작업 마무리 게이트(7차 A1, engine_settle.go 참조): 교정 전달 뒤에 둠 — 마무리 시작 때 큐에 든
	// 마무리 지시가 먼저 다음 비기록 도구 호출과 함께 전달되고, 그 뒤 명령/탐지류는 모두 가로채며
	// 기록/저장/읽기 전용은 통과. 모델이 지시를 무시(반복 시도하거나 읽기만 하고 안 씀)하면 유계 취소.
	if h.settleHard != nil && h.settleHard.Load() {
		return h.settleGate(name, name)
	}
	if h.inner != nil {
		return h.inner.PreToolUse(ctx, name, input)
	}
	return false, "", nil
}

func (h steerHooks) PostToolUse(ctx context.Context, name string, input, result []byte, isErr bool) {
	if h.inner != nil {
		h.inner.PostToolUse(ctx, name, input, result, isErr)
	}
}

// Stop은 guard의 원래 의미 위에 「헛돌기 라운드」 이어가기를 더한다: 모델이 사고만 내고 본문도 도구
// 호출도 없으면 harness는 자연 종료로 보고 빈 summary로 끝내(query.go의 ReasonCompleted + asst.Text()),
// 아직 안 끝난 의도가 중간에 끊긴다. 이때 이어가기 지시를 주입해 모델이 기존 사고를 갖고 계속 가게 함.
func (h steerHooks) Stop(ctx context.Context, messages []llm.Message) (bool, []string, string) {
	var (
		prevent  bool
		blocking []string
		msg      string
	)
	if h.inner != nil {
		prevent, blocking, msg = h.inner.Stop(ctx, messages)
	}
	// inner가 이미 강제 중단을 결정했거나 자체 이어가기 메시지를 주입하려 하면 → 존중하고 더 안 얹음.
	// limit<=0 = 사용자가 「빈 응답 재시도 횟수」를 -1로 설정, 즉 이 계층을 명시적으로 끔.
	if prevent || len(blocking) > 0 || h.nudges == nil || h.limit <= 0 || !isThinkingOnlyTurn(messages) {
		return prevent, blocking, msg
	}
	// 작업 마무리 중(7차 A1): 모델이 멈추려면 멈추게 둔다 — 이어가면 「다 쓰고 끝내려던」 worker를 다시
	// 도구 호출로 밀어 마무리 창을 헛되이 태운다.
	if h.settleHard != nil && h.settleHard.Load() {
		return prevent, blocking, msg
	}
	n := h.nudges.Add(1)
	if n > int64(h.limit) {
		log.Printf("[work %s] 헛돎 회차(사고만, 본문·도구 없음)가 이어 실행 상한 %d에 도달, 마무리 허용", h.label, h.limit)
		return prevent, blocking, msg
	}
	log.Printf("[work %s] 헛돎 회차(사고만, 본문·도구 없음), 이어 실행 지시 주입 (%d/%d)", h.label, n, h.limit)
	return false, []string{emptyTurnNudge}, ""
}

// KillWork cancels the in-flight work running intentID (planner's kill_work tool).
// The work's agent-core session honors ctx cancellation and aborts promptly.
func (e *Engine) KillWork(intentID int64) error {
	e.workMu.Lock()
	run := e.work[intentID]
	e.workMu.Unlock()
	if run == nil {
		return fmt.Errorf("의도 %d에 현재 실행 중인 work가 없습니다(이미 끝났거나 수령되지 않았을 수 있음)", intentID)
	}
	run.cancel(agent.AbortKilledByPlanner)
	return nil
}

// Broadcaster exposes the engine's live activity pub/sub (used by the SSE handler).
func (e *Engine) Broadcaster() *Broadcaster { return e.bc }

// emitActivity persists one captured step AND fans it out to live subscribers,
// from a single point so storage and the SSE stream never diverge.
func (e *Engine) emitActivity(t *Task, r db.Activity) db.Activity {
	id, err := e.appendActivity(t, r)
	if err != nil {
		// NO LONGER SILENT: dropping a record breaks command↔result pairing in the
		// trace — a tool_use whose tool_result was lost shows as "执行中" forever, and
		// a lost 'result'/'round' record leaves the session with no summary ("无总结").
		// Everything needed to分析根因 goes into ONE error-level line: reason class,
		// summary preview, running drop count for this task, and — on the FK case — a
		// live probe of WHY the parent exploration is unreachable.
		n := e.bumpDrop(t.ID)
		diag := ""
		// On the FK-parent failure (23503) probe the live DB so the log records WHY the
		// exploration is unreachable (row gone / wrong expID) instead of just that it is.
		if isFKViolation(err) {
			storeID := t.Store.ID()
			if exists, refs, maxID, dErr := e.m.pg.ExplorationDiag(storeID); dErr != nil {
				diag = fmt.Sprintf(" | FK 진단 쿼리 실패(store.expID=%d task.ExpID=%d): %v", storeID, t.ExpID, dErr)
			} else {
				diag = fmt.Sprintf(" | FK 진단: store.expID=%d task.ExpID=%d exploration존재=%v 이를참조하는task수=%d MAX(exploration.id)=%d",
					storeID, t.ExpID, exists, refs, maxID)
			}
		}
		log.Printf("[activity] task %s 활동 기록 폐기(이 작업 누적 %d번째) worker=%s kind=%s tool=%s tuid=%s reason=%s summary=%q: %v%s",
			t.ID, n, r.Worker, r.Kind, r.Tool, r.ToolUseID, dropReason(err), preview(r.Summary, 80), err, diag)
		e.touch(t.ID)
		return r
	}
	r.ID = id
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	e.bc.Publish(t.ID, r)
	e.touch(t.ID)
	// 대상 연속 도달 불가 차단기(v0.12.18에서 v0.4.137로 내려옴): 활동 저장 뒤 창을 관찰.
	e.observeEgress(t, r)
	return r
}

// observeEgress는 활동 저장 뒤 「대상 연속 도달 불가」 차단기를 실행(v0.12.18):
// 연결 실패가 이어지고 창에 성공 요청이 없으면 먼저 빨간 경고를 쓰고 작업을 자동 일시 중지(산출 보존).
// tool_use/tool_result만 소비해 자신이 쓴 system/error 활동이 다시 발동하지 않음.
func (e *Engine) observeEgress(t *Task, r db.Activity) {
	if e == nil || e.egress == nil || t == nil {
		return
	}
	warn, pause := e.egress.observe(t.ID, r)
	if warn != nil {
		e.emitActivity(t, *warn)
	}
	if !pause || e.IsPaused(t.ID) {
		return
	}
	e.emitActivity(t, db.Activity{Worker: "system", Kind: "error", IsError: true,
		Summary: "최근 15분간 모든 대상 요청 연결이 실패하고 성공한 요청이 전혀 없음: token을 계속 소모하지 않도록 작업을 일시 중지함; 5/15/30/60/120분 백오프로 자동 복구·재시도. 이미 기록된 사실, 자산, 취약점, 증거는 모두 보존되며, 작업 페이지에서 수동으로 「계속」할 수도 있음."})
	if e.autoPause != nil {
		go e.autoPause(t, agent.AbortPausedEgressUnreachable)
		return
	}
	e.Pause(t.ID, agent.AbortPausedEgressUnreachable)
}

// SetAutoPause는 「플랫폼 자동 일시 중지」의 착지 콜백을 연결: DB 저장, 실행 중 세션 취소, 보상은
// server 쪽이 책임. engine은 판정이 적중할 때만 호출.
func (e *Engine) SetAutoPause(fn func(*Task, error)) { e.autoPause = fn }

// ForgetEgress는 지정 작업의 「연속 도달 불가」 창을 0으로(자동 재개 재시도 전에 호출).
func (e *Engine) ForgetEgress(taskID string) {
	if e != nil && e.egress != nil {
		e.egress.forget(taskID)
	}
}

// EmitSystemActivity는 server 쪽이 시스템 활동 하나를 쓰게 함(자동 재개 설명 등).
func (e *Engine) EmitSystemActivity(t *Task, summary string) {
	if e == nil || t == nil || strings.TrimSpace(summary) == "" {
		return
	}
	e.emitActivity(t, db.Activity{Worker: "system", Kind: "text", Summary: summary})
}

// appendActivity persists one activity row, retrying briefly on write failure.
// Concurrent planner + worker inserts into the same exploration's activity log
// occasionally fail; a couple of quick retries recover most. Crucially, every
// failure is now LOGGED (it used to be swallowed by an `if err == nil`), so the
// underlying DB error is finally visible for diagnosis.
func (e *Engine) appendActivity(t *Task, r db.Activity) (int64, error) {
	// 저장소를 연결 안 한 Engine(단위 테스트의 계획 마무리 단언 등)에는 쓸 exploration이 없다.
	// 여기서 대비하지 않으면 nil 포인터 panic: emitActivity 호출 측은 작업이 항상 DB에서 왔다고 가정.
	if t == nil || t.Store == nil {
		return 0, errors.New("activity store가 준비되지 않았습니다")
	}
	var id int64
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		if id, err = t.Store.AppendActivity(r); err == nil {
			if attempt > 1 {
				log.Printf("[activity] task %s 기록 %d번째 재시도 성공 (worker=%s kind=%s tool=%s)",
					t.ID, attempt, r.Worker, r.Kind, r.Tool)
			}
			return id, nil
		}
		log.Printf("[activity] task %s 기록 실패 (%d/3번째, worker=%s kind=%s tool=%s expID=%d): %v",
			t.ID, attempt, r.Worker, r.Kind, r.Tool, t.Store.ID(), err)
		time.Sleep(time.Duration(attempt) * 25 * time.Millisecond)
	}
	return 0, err
}

// SetReadiness wires the global "an LLM provider is configured" predicate (read by
// Ready() / the llm_configured indicator). Called once at startup.
func (e *Engine) SetReadiness(fn func() bool) { e.readiness = fn }

// SetAgentResolver installs a per-task planner/worker resolver (wired by the server).
// Called once at startup before any task loop runs, so no lock is needed on reads.
func (e *Engine) SetAgentResolver(fn func(t *Task) (*agent.Planner, *agent.Worker)) {
	e.resolve = fn
	e.resolveAuthoritative = false
}

// SetAuthoritativeAgentResolver installs a resolver whose nil result must not
// fall through to the global provider. Task-level failover chains use this so a
// fully exhausted chain cannot silently bypass its configured boundary.
func (e *Engine) SetAuthoritativeAgentResolver(fn func(t *Task) (*agent.Planner, *agent.Worker)) {
	e.resolve = fn
	e.resolveAuthoritative = true
}

// snapshotFor returns the planner/worker a task should run on, from the task-router
// resolver. nil,nil means the task is deliberately unavailable (e.g. an exhausted
// failover chain); there is no global-pair fallback.
func (e *Engine) snapshotFor(t *Task) (*agent.Planner, *agent.Worker) {
	if e.resolve != nil {
		p, w := e.resolve(t)
		if (p != nil && w != nil) || e.resolveAuthoritative {
			return p, w
		}
	}
	return nil, nil
}

// Ready reports whether a global LLM provider is configured (via the readiness
// predicate wired at startup).
func (e *Engine) Ready() bool {
	return e.readiness != nil && e.readiness()
}

// ReadyFor reports whether a specific task can resolve a planner/worker pair.
// An explicit task profile chain can be runnable even when no global default
// provider is configured, so task status must not rely on Ready alone.
func (e *Engine) ReadyFor(t *Task) bool {
	p, w := e.snapshotFor(t)
	return p != nil && w != nil
}

// Run starts the planner loop + N worker loops for a task. The loops always run
// but no-op until an LLM is configured (so a task created while idle picks up
// automatically once LLM is set from the UI).
func (e *Engine) Run(ctx context.Context, t *Task) {
	if e.stopped.Load() {
		return
	}
	workers := e.m.Workers()
	e.deleteMu.RLock()
	if e.IsDeleting(t.ID) {
		e.deleteMu.RUnlock()
		return
	}
	if _, loaded := e.started.LoadOrStore(t.ID, true); loaded {
		e.deleteMu.RUnlock()
		t.Notify() // already running — just nudge a planning round
		return
	}
	rt := e.registerTaskRoutines(ctx, t.ID, 1+workers)
	e.deleteMu.RUnlock()
	if rt == nil {
		e.started.Delete(t.ID)
		return
	}
	// created→running: 작업이 실제 실행을 시작하면 상태 열이 사실과 일치해야 함(예전에 bootstrap 진입이
	// running을 안 써 운영 작업이 몇 시간 돌아도 DB에는 created). created일 때만 써서 paused/done 등을
	// 덮지 않음.
	if t.Status == "created" {
		if err := e.m.SetTaskStatus(t.ID, "running"); err == nil {
			t.Status = "running"
		}
		// 작업의 회사 귀속(v0.4.40): 범위 자산의 100%가 같은 회사이고 회사 자산 규모가 같은 수준이면 company
		// scope를 자동 쓰고 자산 스냅샷. 아니면 활동 흐름에 제안만.
		e.autoAttributeCompany(t)
		// 시작 좁은 면 안내(v0.4.57 복기): 범위 자산 <10이면 운영자에게 기대치를 알림.
		e.warnNarrowScope(t)
	}
	// 자율 추진 감시견: 프로세스에 하나, 엔진 ctx를 따라 종료(60s마다 훑음).
	startAutopilotLoopOnce.Do(func() {
		e.bg.Add(1)
		go func() {
			defer e.bg.Done()
			e.startAutopilotLoop(ctx)
		}()
	})
	e.touch(t.ID)
	runTaskRoutine(rt, func(loopCtx context.Context) { e.plannerLoop(loopCtx, t) })
	for i := 0; i < workers; i++ {
		name := fmt.Sprintf("work#%d", i+1)
		runTaskRoutine(rt, func(loopCtx context.Context) { e.workerLoop(loopCtx, t, name) })
	}
	e.startDeadlineCoordinator(ctx, t) // 작업 수준 타임아웃 타이머(timeout>0만. 중복 제거)
	// 「활성 의도(open+running)가 전혀 없을」 때만 첫 계획 라운드를 kick한다. 시드 의도가 있는 작업: 시드가
	// 이미 open이거나 방금 띄운 worker가 먼저 claim해 running — 둘 다 「할 일 있음」이라 첫 planner를 건너뛰고
	// worker가 시드 의도를 받아 바로 달리며, 끝나면 NotifyDone/심박이 planner를 깨운다.
	// ⚠️ Frontier(open만 셈)를 쓰면 안 됨: worker의 수령(open→running)과 이 검사에 경쟁이 있어 잘못 kick.
	// 재시작 자동 복구 때도 running 의도만 남을 수 있어 마찬가지로 건너뛰어야 함.
	if has, _ := t.Store.HasActiveIntent(); !has {
		t.Notify() // kick the first planning round (acted on once LLM is ready)
	}
}

// startAutopilotLoopOnce는 프로세스에 감시견 고루틴이 하나만 있게 함(첫 작업 Run 때 시작).
var startAutopilotLoopOnce sync.Once

// StopAll stops every task-scoped loop and waits for it to return, and rejects
// any later Run. The parent context handed to Run must be canceled first —
// Server.Shutdown does — because the autopilot watchdog selects on it.
//
// Callers use this before removing the data directory: planner/worker loops
// write activity and evidence under it, so joining them is what makes shutdown
// race-free.
func (e *Engine) StopAll() {
	if e == nil {
		return
	}
	e.stopped.Store(true)
	e.runtimeMu.Lock()
	rts := make([]*taskRuntime, 0, len(e.runtimes))
	for _, rt := range e.runtimes {
		rt.cancel()
		rts = append(rts, rt)
	}
	e.runtimeMu.Unlock()
	for _, rt := range rts {
		rt.wg.Wait()
	}
	e.bg.Wait()
}

// plannerRoundTimeout은 **계획 라운드 하나** 자체의 벽시계 상한(작업 deadline과 무관).
//
// 반드시 있어야 하는 이유(2026-10-20 운영 실측 사고):
//
//	planner의 MaxDuration = clampMaxDuration(deadline, 0)이라 작업에 deadline이 없으면 0 = 무제한.
//	SDK의 MaxDuration은 라운드 경계에서만 검사하고 **도구 실행**만 제약한다(LLM 호출은 deadline
//	없는 l.ctx 사용). 그래서 업스트림 반열림 연결 하나(연결됐지만 영영 응답 없음)면 Plan()이 안 끝난다.
//
//	runRound는 **직렬**이라 안 끝나면 이후 모든 깨움(엣지 + 10분 심박)이 안에서 막혀 → planner 영구 침묵.
//
//	실측 증상: 14:30 시작 뒤 planner가 14:42(작업3) / 15:45(작업4)까지만 계획 라운드를 냄.
//	worker는 남은 의도를 스스로 다 돌고(마지막 exhausted 16:53), 이후 6시간 계획 라운드 0, 새 의도 0 —
//	「실행 중 Worker」가 계속 0인데 작업 상태는 running이고 아무것도 안 함. 서비스 재시작하면 즉시 회복.
//
//	20분의 유래(v0.12.17 공개판 동기화): 실측 계획 라운드(1M 문맥 + 수십 번 도구 호출)는 3–5분이라
//	20분이면 4배 여유. 「업스트림 멈춤」은 최대 20분 낭비 후 자가 회복하고 무기한 침묵하지 않음.
//	15분은 큰 문맥 + 느린 게이트웨이의 긴 꼬리 라운드를 잘못 죽임이 실측됨.
const plannerRoundTimeout = 20 * time.Minute

// plannerRoundTimeoutOverride는 테스트가 초 단위 상한으로 「계획 라운드가 멈춰도 planner 루프를 끌고
// 가지 않음」을 검증하게 함. 운영 경로는 설정하지 않음(plannerRoundTimeout 유지).
var plannerRoundTimeoutOverride time.Duration

// plannerRoundLimit은 이번 계획에 적용할 벽시계 상한을 반환.
func plannerRoundLimit() time.Duration {
	if plannerRoundTimeoutOverride > 0 {
		return plannerRoundTimeoutOverride
	}
	return plannerRoundTimeout
}

// plannerRoundOutcome은 계획 라운드 하나의 결과.
type plannerRoundOutcome struct {
	met    bool
	reason string
	err    error
}

// runPlannerRound는 독립 고루틴에서 계획 라운드를 돌리고 ctx가 끝나면 기다리지 않고 **이 라운드를 포기**한다.
//
// Plan을 바로 부르면 안 되는 이유: Plan은 ctx에 응답하지 않는 **어디서든** 멈출 수 있다 — 가장 은밀한
// 것은 데드락(데드락 고루틴은 영영 안 끝나고 ctx 취소가 무효). planner의 runRound는 직렬이라 안 끝나면
// 이후 모든 깨움(엣지 + 심박)이 막혀 planner가 영구 침묵한다 — 서비스는 살아 있고 작업 상태는 running인데
// 로그도 아무것도 없다.
//
// 실측(2026-10-21): planner가 1시간 5분 침묵했고 goroutine dump에서 agent/compaction.go의 자기 데드락에
// 걸려 있었다. 당시 계획 라운드에 넣은 15분 벽시계 상한은 **전혀 무효**였다(ctx 취소는 데드락에 안 통함).
//
// 라운드 포기의 대가는 그 고루틴의 누수(Go는 고루틴을 죽일 수 없음). 「planner 영구 실성」에 비하면
// 고루틴 하나 누수는 훨씬 작은 대가다.
func runPlannerRound(ctx context.Context, plan func(context.Context) (bool, string, error)) plannerRoundOutcome {
	type result struct {
		met    bool
		reason string
		err    error
	}
	done := make(chan result, 1)
	go func() {
		met, reason, err := plan(ctx)
		done <- result{met: met, reason: reason, err: err}
	}()
	select {
	case r := <-done:
		return plannerRoundOutcome{met: r.met, reason: r.reason, err: r.err}
	case <-ctx.Done():
		return plannerRoundOutcome{err: ctx.Err()}
	}
}

// plannerHeartbeatInterval은 작업의 planner 심박 간격을 해석. db.CreateTask가 이미 정규화
// (600 미만은 모두 600으로). 여기서 한 번 더 대비해 메모리 상태의 이상값을 방지.
func plannerHeartbeatInterval(t *Task) time.Duration {
	sec := t.PlanHeartbeatSeconds
	if sec < db.MinPlanHeartbeatSeconds { // 하한=기본=600(10분)
		sec = db.MinPlanHeartbeatSeconds
	}
	return time.Duration(sec) * time.Second
}

// resetPlannerTimer는 이미 발동했을 수 있는 Timer를 안전하게 다시 건다(표준 Stop→drain→Reset).
func resetPlannerTimer(timer *time.Timer, d time.Duration) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(d)
}

// warnNarrowScope 작업 시작 때 자산 면의 넓고 좁음을 안내(v0.4.57 복기: 작업 16/17류 얇은 면 사이트는
// 흐름을 다 돌아도 산출이 적음 — 운영자가 미리 기대치를 알고 목표/예산/타임아웃을 조정).
// created→running의 첫 시작 때 autoAttributeCompany와 함께 한 번만 보냄.
func (e *Engine) warnNarrowScope(t *Task) {
	if e.m == nil || e.m.pg == nil || e.m.assets == nil {
		return
	}
	tid, err := strconv.ParseInt(t.ID, 10, 64)
	if err != nil || tid <= 0 {
		return
	}
	cov, err := e.m.assets.TaskCoverageWithSources(tid)
	if err != nil || cov == nil || !cov.Enabled {
		return
	}
	if cov.Denominator == 0 || cov.Denominator >= 10 {
		return
	}
	e.emitActivity(t, db.Activity{Worker: "system", Kind: "text",
		Summary: fmt.Sprintf("초기 알림: 현재 범위 내 자산이 %d개뿐 — 자산 면이 좁아 예상 산출이 제한적; 범위를 넓히거나 이 작업의 예산/타임아웃을 낮추는 것을 고려하세요", cov.Denominator)})
}

// warnFindingsWithoutReport는 작업을 종료 상태로 두기 전에 「보고됐는데 상세 보고서가 빈」 취약점을 검사.
// 종료 후에는 worker를 안 보내므로 이 빈틈은 사람이 취약점 페이지에서 채우라고 안내할 수밖에 없다 —
// 보고서 내보내기 때 빈 보고서 취약점 하나가 전달 품질을 바로 낮춘다(v0.4.56 복기: 작업 12개에서 보고서 없는 취약점 7건).
func (e *Engine) warnFindingsWithoutReport(t *Task) {
	if e.m == nil || e.m.pg == nil {
		return
	}
	// 주의: 목록 쿼리(findingSelectCols)는 성능 때문에 report를 SELECT하지 않아, 목록 결과의 f.Report는
	// 항상 ""이다. 여기서 계속 ListFindingsPage로 빈 것을 판단하면 보고서를 다 쓴 취약점도 없다고 판정돼
	// 작업 마무리마다 「상세 보고서 누락」이 잘못 뜬다(v0.4.123 실측: 8건 모두 있는데 5건 누락 보고). 전용 쿼리로 판정.
	missing, err := e.m.pg.FindingsMissingReport(t.ID, 5)
	if err != nil {
		return
	}
	if len(missing) == 0 {
		return
	}
	e.emitActivity(t, db.Activity{Worker: "system", Kind: "text",
		Summary: fmt.Sprintf("마무리 점검: 취약점 %d건에 상세 보고서가 없음(%s…), 취약점 페이지에서 보충한 뒤 내보낼 수 있음", len(missing), strings.Join(missing, "、"))})
}

func (e *Engine) plannerLoop(ctx context.Context, t *Task) {
	interval := plannerHeartbeatInterval(t)
	// 심박 타이머를 loop 진입에 걸면 = 작업 start부터 잰다: 첫 planner를 건너뛴 seed 작업(Run에서
	// frontier가 비어 있지 않아 첫 라운드를 kick 안 함)이 여기서 계속 블록돼도 심박이 「작업 start + interval」에
	// 첫 라운드를 발동한다. 이후 깨움(엣지/심박)마다 다시 걸어 = 직전 계획 발동 이후의 시간.
	heartbeat := time.NewTimer(interval)
	defer heartbeat.Stop()

	// runRound는 계획 라운드 하나를 돌림(debounce 병합 + 각 guard 포함). src는 로그에서 발동 출처 구분용.
	runRound := func(src string) {
		// 대기 중 마무리가 있음: 먼저 마무리를 시도하고, 조건 미충족(goal_met인데 아직 실행 중 의도)이면 다음 깨움을 기다리며
		// 계획을 더 돌리지 않는다 — 아니면 goal_met 뒤에 새 의도를 또 보내 작업이 영원히 안 멈춘다.
		// 예외: 사용자가 방금 목표/힌트를 추가 → 강한 상한이 아닌 마무리를 취소하고 계획 계속(max_rounds는 강한 상한).
		if reason, _ := t.peekSettle(); reason != "" {
			if suppressAutopilotSettle(t, reason) {
				// 자율 추진: 대기 원인을 지운 뒤 **이번 라운드의 계획을 계속**한다. 여기서 절대 return하면 안 된다 —
				// 아니면 원인이 계속 남아 매 깨움이 이 분기를 타고 planner가 영구히 멈춘다.
				t.clearSettle()
				log.Printf("[autopilot] task %s 마무리 판정 기준 %s 무시, 계획 계속", t.ID, reason)
				_ = e.m.pg.InsertAutopilotEvent(t.ID, "settle_suppressed", "자율 추진: 무시 "+reason+" 마무리 판정 기준")
			} else if reason != "auto_rounds" && reason != "manual_finish" && t.hasPendingFreshDirection() {
				// manual_finish는 사람의 명시적 마감(4차 P1): 새 방향이 초기화하게 두지 않는다. 아니면
				// 수동 종료 후 fresh direction이 작업을 다시 계획으로 끌어와 autopilot 무한 루프가 재현된다.
				t.clearSettle()
				if err := e.m.pg.ResetTaskProgress(t.ID); err != nil {
					log.Printf("[auto-finish] task %s 새 목표 진행 상황 재설정 실패: %v", t.ID, err)
				}
			} else {
				e.maybePendingSettle(ctx, t)
				return
			}
		}
		// debounce: coalesce a burst of changes into one planning round
		timer := time.NewTimer(e.debounce)
	drain:
		for {
			select {
			case <-t.notify:
			case <-timer.C:
				break drain
			}
		}
		planner, _ := e.snapshotFor(t)
		if planner == nil {
			return // idle until LLM configured
		}
		if e.IsPaused(t.ID) {
			return // user-paused: don't plan
		}
		if e.IsDeleting(t.ID) {
			return
		}
		// terminal task (goals all met → done, or failed): the run is over. A
		// resume/nudge — e.g. auto-resume of the active task on restart — must NOT
		// re-plan (it would burn an LLM round and re-confirm a settled result).
		if isTerminalStatus(t.lifecycleSnapshot().Status) {
			return
		}
		// 작업 수준 타임아웃 마무리 중: 일반 깨움은 버림 — worker의 마무리 기록과 Resume의 Notify는 더 이상
		// 일반 계획 라운드를 발동하지 않는다. 종국 라운드는 조정기(settleTask)가 직접 몰며 여기를 안 거친다.
		if e.isSettling(t.ID) {
			return
		}
		// 작업 수준 예산(v0.4.101): 80%에 수렴 알림 주입, 100%면 바로 마무리(종국 planner를 더 안 돌림).
		if e.enforceTaskBudget(t) {
			return
		}
		// goalless(사람이 직접 투입) 분기: 작업에 open 목표가 없으면 planner를 안 돌린다 — 돌리면 met로 다시 판정해
		// cancelExec가 사용자가 주 agent로 직접 투입한 의도를 죽인다. 끝낼지는 frontier가 정한다:
		// open/running 의도가 있으면 → running 유지하고 조용히 대기, 의도를 다 돌면 → done.
		// 전 과정이 순수 Go이며 LLM 호출도 계획 라운드 marker도 없다.
		if open, err := t.Store.HasOpenGoal(); err == nil && !open {
			// 자율 추진: 목표를 다 달성해도 할 일(미테스트 자산/고위험 미종결/지난 파도의 새 사실)이 있으면
			// 먼저 다음 층 목표를 리필하고 planner로 돌아간다 — 아니면 goalless 분기를 타고 바로 done이 된다.
			if t.AutopilotEnabled() && e.maybeExtendAutopilot(t) {
				log.Printf("[autopilot] task %s 목표가 모두 달성되었으나 아직 할 일이 있어 마무리 대신 자동 리필", t.ID)
				return
			}
			t.drainTriggers() // 누적된 done/finding 트리거를 버려 goalless 긴 세션에서 무한히 커지지 않게 함
			if active, err := t.Store.HasActiveIntent(); err == nil && !active {
				// done 저장 전에 보고서 없는 취약점을 지목(warnFindingsWithoutReport 참조).
				e.warnFindingsWithoutReport(t)
				// 이 경로는 settleTaskWithReason을 안 거쳐 예전에는 activity만 있고 프로세스 로그가 없었다:
				// 사후에 「작업이 왜 끝났는지」를 구분할 수 없었다. 한 줄 보충해 [settle] 로그와 맞춤.
				log.Printf("[goalless] task %s 목표가 모두 달성되고 frontier가 비워져 done으로 마무리", t.ID)
				// frontier를 비우고 실행 중 의도도 없음 → 마무리. Guarded판으로 CAS해 동시 pause/delete/타임아웃 마무리의
				// 상태 전이를 밟지 않게 함. 원인 코드 goal_met(7차 A10).
				if won, err := e.m.SetTaskStatusGuardedReason(t.ID, "done", "goal_met"); err != nil {
					log.Printf("[goalless] task %s done 마무리 실패: %v", t.ID, err)
				} else if won {
					// done 저장도 종료 상태: 백그라운드 작업(job_start의 긴 스캔)이 승인 창 밖에서 대상을 계속 치면 안 됨.
					// goalless 분기는 settleTaskWithReason을 안 거쳐 따로 정리해야 함.
					if n := agent.KillJobsForTaskDir(filepath.Join(e.m.dir, "tasks", t.ID)); n > 0 {
						log.Printf("[goalless] task %s done 마무리 시 백그라운드 작업 %d개 정리", t.ID, n)
					}
					e.emitActivity(t, db.Activity{Worker: "system", Kind: "text",
						Summary: "목표가 모두 달성되고 직접 투입 의도가 실행 완료되어 작업 종료"})
				}
			}
			return // goalless 분기는 planner.Plan에 절대 들어가지 않음
		}
		if !e.beginTaskOperation(t.ID) {
			return
		}
		defer e.decInflight(t.ID)
		e.stampFirstRun(t) // 첫 실제 계획 → first_run_at 찍기 + deadline 계산(timeout 있는 작업만)
		e.touch(t.ID)
		emit := func(r db.Activity) { e.emitActivity(t, r) }
		ectx := e.clockCtx(e.execContextFor(ctx, t.ID), t, false, "") // cancellable by Pause; 작업 deadline 포함
		if ectx.Err() != nil || e.IsDeleting(t.ID) {
			return
		}
		// 계획 라운드 자체의 벽시계 상한(작업 deadline과 무관).
		//
		// 반드시 있어야 하는 이유: planner의 MaxDuration은 clampMaxDuration(deadline, 0)에서 오며 작업에
		// deadline이 없으면 0 = **무제한**. SDK의 MaxDuration은 **라운드 경계**에서만 검사하고 **도구 실행**만
		// 제약한다 — LLM 호출은 deadline 없는 l.ctx를 쓴다. 업스트림 반열림 연결 하나(연결은 됐지만 영영
		// 응답 없음)면 Plan()이 안 끝나고 runRound도 안 끝나며, runRound는 **직렬**이라 이후 모든 깨움
		// (엣지 + 심박)이 같은 runRound 안에서 막힌다.
		//
		// 실측 결과(운영 2026-10-20): 14:30 시작 뒤 planner가 14:42/15:45까지 돌고 계획 라운드를 더 안 냄.
		// worker는 남은 의도를 스스로 다 돌고(마지막 exhausted 16:53), 이후 6시간 계획 라운드 0, 새 의도 0 —
		// 「실행 중 Worker」가 계속 0인데 작업은 running으로 보이며 아무것도 안 함. 서비스 재시작하면 회복.
		//
		// 15분의 유래: 실측 계획 라운드(1M 문맥 + 수십 번 도구 호출)는 3–5분.
		// 15분은 3배 여유이면서 「업스트림 멈춤」은 최대 15분 낭비 후 자가 회복하고,
		// 예전처럼 무기한 침묵하지 않음.
		roundCtx, roundCancel := context.WithTimeout(ectx, plannerRoundLimit())
		defer roundCancel()
		log.Printf("[planner] task %s 계획 중…(%s 트리거)", t.ID, src)
		// round marker: each Plan() is one planner round; emit a boundary so the
		// UI can separate rounds in the transcript (kind='round').
		round := e.nextPlannerRound(t.ID)
		e.emitActivity(t, db.Activity{Worker: "planner", Kind: "round",
			Summary: fmt.Sprintf("%d번째 라운드 계획", round)})
		// what fired this round (worker done / finding; may be several — debounce
		// coalesces a burst; empty for time/heartbeat wakes).
		triggers := t.drainTriggers()
		taskIDInt, _ := strconv.ParseInt(t.ID, 10, 64)
		e.BeginLLMCall(t.ID)
		// Plan runs on its own goroutine so that NOTHING it can get stuck on can
		// stop the planner loop.
		//
		// Why this matters (2026-10-21 real incident): the planner went silent
		// for over an hour while the service kept running. The goroutine dump
		// showed it blocked on a self-deadlock inside the compactor
		// (agent/compaction.go: tryStart held c.mu and called a lock-taking
		// cooldownFor). A deadlocked goroutine never returns, so **ctx
		// cancellation cannot break it** — the wall-clock deadline below was
		// powerless against it, and the planner's serial runRound kept every
		// later wake-up (edge + heartbeat) stuck behind it.
		//
		// Selecting on the result channel means the loop gives up on a stuck
		// round after plannerRoundTimeout and keeps serving wake-ups. The stuck
		// goroutine leaks (Go cannot kill one), which is the lesser evil: one
		// leaked goroutine per stuck round versus a permanently mute planner.
		res := runPlannerRound(roundCtx, func(ctx context.Context) (bool, string, error) {
			return planner.Plan(ctx, taskIDInt, e.m.assets, t.Store, t.Goal, triggers, emit)
		})
		e.EndLLMCall(t.ID)
		e.handlePlannerRoundOutcome(t, int64(round), triggers, res, roundCtx, ectx)
		// 커버리지 매트릭스 / 깊이 빈틈 알림(v0.4.63): 프롬프트가 약한 모델을 제어 못 할 때 엔진 쪽에서
		// 결정론 층을 하나 보충. 이번 res.err==nil을 요구하지 않음 — 타임아웃/모델 장애에도 알려야 함.
		if ectx.Err() == nil && !e.isSettling(t.ID) {
			e.nudgeCoverageGaps(t)
			e.nudgeDepthGaps(t)
		}
		e.touch(t.ID)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.notify:
			runRound("edge") // worker 종료 / finding / kill / resume / seed 첫 라운드
			e.maybePendingSettle(ctx, t)
		case <-heartbeat.C:
			// 주기 대비: 데드락 대비 + 깨워 비행 중 worker 감독(steer/kill) + 주기 재검토.
			// 적체가 가득하면 순수 심박 계획 라운드는 건너뜀: 더 계획해도 add_intent가 거부해 token만 태움.
			// 엣지 트리거(worker 종료/finding)는 영향 없음.
			if !e.intentBacklogFull(t) {
				runRound("heartbeat")
			}
			e.maybePendingSettle(ctx, t)
		}
		// 깨움(엣지 또는 심박)마다 심박을 다시 걺: 어떤 계획 발동이든 이 정적 시간을 다시 잰다.
		resetPlannerTimer(heartbeat, interval)
	}
}

// handlePlannerRoundOutcome은 계획 라운드 하나의 결과를 처리: 판정 기록 → 마무리 판정 등록 →
// 실행 중 worker 취소.
//
// 여기의 **순서**는 동작의 일부: cancelExec이 취소하는 것이 바로 이번 라운드의 ectx(execContextFor가
// 캐시한 per-task ctx)라, 먼저 취소하고 ectx.Err()를 검사하면 goal_met 분기의 마무리 판정이 이번 라운드에
// 영영 도달 불가 — 등록이 성립하지 않아 작업이 심박/타임아웃까지 기다려야 끝난다. 메서드로 뽑은 것은
// 이 순서를 단위 테스트가 고정할 수 있게 하기 위해서다(engine_settle_test.go).
func (e *Engine) handlePlannerRoundOutcome(t *Task, round int64, triggers []agent.TriggerEvent, res plannerRoundOutcome, roundCtx, ectx context.Context) {
	switch {
	case res.err != nil && roundCtx.Err() != nil && ectx.Err() == nil:
		// 계획 라운드 타임아웃(이번 라운드의 벽시계 상한에 도달. 작업 deadline 아님).
		//
		// 이 분기는 반드시 탈 수 있어야 한다: 타임아웃이면 이번 라운드를 폐기하고 runRound가 정상 종료해
		// planner가 응답을 회복 — 다음 깨움에 다시 계획. 아래의 「계획 오류」 분기로 들어가 조용히 삼켜지게
		// 해서는 **안 된다**. 그러면 옛 「영구 침묵」 증상으로 돌아간다.
		log.Printf("[planner] task %s 계획 라운드 타임아웃(%s), 이번 라운드 무효, 다음 깨어남에 재시도", t.ID, plannerRoundLimit())
		// 서버 로그에만 쓰면 사용자는 「작업이 안 움직임」만 본다. 실패를 작업 활동 흐름에 남겨
		// 작업 페이지에서 원인을 바로 보게 함(v0.12.14 감사: 계획 실패가 안 보임).
		e.emitActivity(t, db.Activity{Worker: "planner", Kind: "error", IsError: true,
			Summary: fmt.Sprintf("계획 라운드 타임아웃(%s), 이번 라운드 무효, 다음 깨어남 대기 후 재시도", plannerRoundLimit())})
	case res.err != nil && ectx.Err() == nil:
		log.Printf("[planner] task %s 계획 오류: %v", t.ID, res.err)
		e.emitActivity(t, db.Activity{Worker: "planner", Kind: "error", IsError: true,
			Summary: fmt.Sprintf("계획 오류: %s", truncateRunes(res.err.Error(), 300))})
	case res.met:
		// 자율 추진 리필: 목표를 모두 달성하면 먼저 「할 일이 더 있나」를 묻는다. 미테스트 자산/고위험
		// 취약점이 있고 파도 수를 다 안 썼으면 → 다음 층 목표를 자동 추가하고 이번 라운드는 worker를 취소하지
		// 않고 settle하지 않으며 「미완료」로 계획을 계속.
		if e.maybeExtendAutopilot(t) {
			res.met = false
			break
		}
		log.Printf("[planner] task %s 목표 달성 판정: %s", t.ID, res.reason)
	default:
		log.Printf("[planner] task %s 계획 완료", t.ID)
	}
	// 자동 마무리 판정(v0.5.0): 원인만 등록하고 실제 settle은 plannerLoop가 이번 inflight를 놓은 뒤
	// 실행(drain이 자신을 기다리는 것 방지).
	if res.err == nil && ectx.Err() == nil && !e.isSettling(t.ID) {
		if res.met {
			t.requestSettle("goal_met", "planner가 목표 달성 판정")
		} else {
			e.recordAndEvaluateAutoFinish(t, round, triggers)
		}
	}
	// 작업이 완료로 판정 → 실행 중 worker를 즉시 취소: 손에 든 의도는 돌려도 의미 없음.
	// 다음 worker 루프는 종료 상태 문에 걸려 새 의도를 안 받고, 취소된 것들은 아래 「작업 완료」 분기에서
	// stopped(blocked 아님)로 귀속.
	//
	// 반드시 requestSettle 뒤에 둬야 함(함수 주석 참조). res.err==nil은 원래 switch의 도달 조건 유지:
	// 반쯤 성공한 라운드(prove_goal이 GoalMet을 켰는데 이후 LLM/전송 오류)를 worker 살해에 쓰면 안 됨.
	if res.met && res.err == nil {
		e.cancelExec(t.ID, agent.AbortGoalMet)
	}
}

func (e *Engine) workerLoop(ctx context.Context, t *Task, name string) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		_, worker := e.snapshotFor(t)
		if worker == nil {
			if sleepCtx(ctx, 1500*time.Millisecond) {
				return
			}
			continue
		}
		if e.IsPaused(t.ID) {
			if sleepCtx(ctx, 1000*time.Millisecond) {
				return
			}
			continue // user-paused: don't claim/execute intents
		}
		if e.IsDeleting(t.ID) {
			return
		}
		if e.isSettling(t.ID) {
			if sleepCtx(ctx, 1000*time.Millisecond) {
				return
			}
			continue // 작업 타임아웃 마무리 중: 새 의도를 안 받음(실행 중인 것은 스스로 마무리, 조정기가 drain 대기)
		}
		if isTerminalStatus(e.m.TaskStatus(t.ID)) {
			if sleepCtx(ctx, 1000*time.Millisecond) {
				return
			}
			continue // 작업이 이미 종료 상태(done/failed/timeout): 남은 의도 수령을 멈추고 완료 뒤 frontier를 헛돌지 않게
		}
		if !e.beginTaskOperation(t.ID) {
			return
		}
		claimed := e.runWorkerStep(ctx, t, name, worker)
		e.decInflight(t.ID)
		if !claimed && sleepCtx(ctx, 800*time.Millisecond) {
			return
		}
	}
}

// runWorkerStep claims one intent from the frontier and fully settles it via
// runIntent. Returns false when nothing was claimable. The pool worker loop is its
// only caller.
func (e *Engine) runWorkerStep(ctx context.Context, t *Task, name string, worker *agent.Worker) bool {
	intent := e.claimNext(t, name)
	if intent == nil {
		return false
	}
	log.Printf("[worker %s] task %s 의도 #%d 수령", name, t.ID, intent.ID)
	return e.runIntent(ctx, t, name, worker, intent, "", "")
}

// runIntent executes and fully settles one already-claimed (state=running) intent.
// Both the pool worker loop (via runWorkerStep) and the human-message handler (via
// runDetachedIntent, a dedicated goroutine outside the worker pool) call it, so the
// execute/retry/state-write logic lives in exactly one place. A non-empty message
// is injected as this turn's input through ExecuteWithMessage; requestID keys the
// transcript marker that dedups re-injection across model_error retries. The caller
// must already hold one task-operation admission for the whole sequence so a delete
// cannot observe quiescence between the LLM return and the final DB writes.
func (e *Engine) runIntent(ctx context.Context, t *Task, name string, worker *agent.Worker, intent *db.Node, requestID, message string) bool {
	hasChatMessage := message != ""
	e.stampFirstRun(t) // 첫 실제 실행 → first_run_at 찍기 + deadline 계산(timeout 있는 작업만)
	e.touch(t.ID)
	emit := func(r db.Activity) { e.emitActivity(t, r) }
	ectx := e.clockCtx(e.execContextFor(ctx, t.ID), t, false, "") // cancellable by Pause; 작업 deadline 포함
	if ectx.Err() != nil || e.IsDeleting(t.ID) {
		if err := transitionIntentState(t.Store, intent.ID, "running", "open"); err != nil {
			log.Printf("[worker %s] task %s 의도 #%d 수령 후 롤백 실패: %v", name, t.ID, intent.ID, err)
			e.retryIntentTerminalAsync(t.Store, intent.ID, "open", "", t.Notify)
		}
		return true
	}
	// per-work child context so the planner's kill_work can stop just this work.
	workCtx, workCancel := context.WithCancelCause(ectx)
	e.registerWork(intent.ID, t.ID, workCancel)
	// wrap the guard hooks so steer_work can inject a mid-run course-correction
	// for THIS intent (drained before the worker's next tool call).
	iid := intent.ID
	taskEmit := func(a db.Activity) {
		nid := iid
		a.NodeID, a.Worker = &nid, name
		emit(a)
	}
	label := fmt.Sprintf("%s · #%d", name, iid)
	workCtx = intercept.WithTaskContext(workCtx, t.ID, label, taskEmit)
	workCtx = intercept.WithAutopilot(workCtx, t.AutopilotEnabled) // 자율 추진 프롬프트 꼬리(worker)
	// 의도 수준 소프트 예산(v0.4.28): usage 활동의 누적 token이 상한 → steer로 마무리 알림 주입(부드럽게,
	// 프로세스 안 죽이고 1회). 반복 호출 감지기는 steerHooks에 연결. 둘 다 settings로 끄기/조정 가능.
	runStart := time.Now()                  // 의도 벽시계 시작점(model_error 재시도를 넘어 누적, 정산 때 payload에 저장)
	budgetCfg := intentBudgetFromPG(e.m.pg) // 의도마다 한 번 읽음(v0.4.28 기준, settings 즉시 적용)
	budgetHard := &atomic.Bool{}            // hard 모드 켜짐(v0.4.92): watcher와 steerHooks가 공유
	if bw := intentBudgetWatcher(budgetCfg, func(msg string) error {
		return e.SteerWork(iid, msg)
	}, label, runStart, func() { budgetHard.Store(true) }); bw != nil {
		inner := emit
		emit = func(a db.Activity) {
			bw(a)
			inner(a)
		}
	}
	// 라운드 알림(내부판 v0.12.71 장점, 7차 A2): relentless가 token/분 소프트 예산을 꺼도
	// maxTurns는 여전히 SDK의 강한 마무리 경계 — 중간에 계속 기록 0이면 「먼저 기록하고 계속」 알림,
	// 상한 근처(약 92%)에서야 마무리 알림. 자세한 것은 turnBudgetWatcher.
	if worker != nil {
		if tw := turnBudgetWatcher(worker.MaxTurns(), func(msg string) error {
			return e.SteerWork(iid, msg)
		}, label); tw != nil {
			inner := emit
			emit = func(a db.Activity) {
				tw(a)
				inner(a)
			}
		}
	}
	// 증거 재확인 원장 + 주입 경고(v0.4.29, P0b #2/#4): tool_result의 Detail이 모델이 실제 본 에코
	// 텍스트(SDK의 저장 절단을 이미 거침) — 원장이 모아 report_finding의 글자 단위 대조에 제공.
	// 고정밀 주입 특징에 걸리면 steer 통로로 다음 도구 호출 전에 「데이터로 보고 지시로 여기지 말라」 알림.
	ledger := agent.NewToolOutputLedger()
	workCtx = agent.WithToolOutputs(workCtx, ledger, evidenceVerifyModeFromPG(e.m.pg))
	if injectionGuardFromPG(e.m.pg) {
		var injAlerts atomic.Int64
		inner := emit
		emit = func(a db.Activity) {
			if a.Kind == "tool_result" && a.Detail != "" {
				ledger.Add(a.Detail)
				if pat := scanInjection(a.Detail); pat != "" && injAlerts.Add(1) <= 3 {
					if err := e.SteerWork(iid, injectionAlertText(pat)); err != nil {
						log.Printf("[injection %s] 경고 큐 등록 실패: %v", label, err)
					} else {
						log.Printf("[injection %s] 도구 출력이 인젝션 특징 %q과(와) 일치, 모델에게 데이터로 처리하도록 알림", label, pat)
					}
				}
			}
			inner(a)
		}
	} else {
		inner := emit
		emit = func(a db.Activity) {
			if a.Kind == "tool_result" && a.Detail != "" {
				ledger.Add(a.Detail)
			}
			inner(a)
		}
	}
	// nudges는 일부러 model_error 재실행 루프 바깥에 둠: 헛돌기 이어가기 상한은 「이 의도」의 총량이며
	// 재실행 때 할당을 0으로 되돌리면 안 됨.
	hooks := steerHooks{
		inner:   t.Guard.Hooks(),
		drain:   func() (string, bool) { return e.drainSteer(iid) },
		nudges:  &atomic.Int64{},
		limit:   e.emptyTurnNudgeLimit(),
		label:   label,
		repeats: newRepeatTracker(),
	}
	if budgetCfg.HardMode {
		hooks.budgetHard, hooks.budgetLimit, hooks.budgetMinutes = budgetHard, budgetCfg.Tokens, budgetCfg.Minutes
	}
	// 작업 마무리 게이트(7차 A1, engine_settle.go 참조): 이 work에 등록. 이 work가 마무리 시작보다 늦으면
	// (마무리의 beginWorkerWrapUp이 아직 등록을 못 함) 즉시 켠다. 아니면 완전한 능력으로 drain 유예
	// 전체를 달린다.
	settleHard := &atomic.Bool{}
	hooks.settleHard, hooks.settleBlocked, hooks.settleTools = settleHard, &atomic.Int64{}, &atomic.Int64{}
	hooks.settleAborted, hooks.abortSettle = &atomic.Bool{}, workCancel
	e.armWorkWrapUp(iid, settleHard, e.isSettling(t.ID) && wrapsRunningWorkers(e.settleReason(t.ID)))
	wTaskID, _ := strconv.ParseInt(t.ID, 10, 64)
	e.BeginLLMCall(t.ID)
	var reason harness.TerminalReason
	var wrote agent.WriteCounts
	var err error
	// Execute마다 새 ToolSet이라 반환값은 그때만 반영. 재시도를 넘어 누적해야 한다.
	// 아니면 첫 라운드에 fact 4건 쓰고 재시도 라운드가 0건이면 최종이 「기록 0」이 되어 로그/복기가 모두 틀림.
	accWrote := func(w agent.WriteCounts) { wrote = addWriteCounts(wrote, w) }
	var w agent.WriteCounts
	if hasChatMessage {
		reason, w, err = worker.ExecuteWithMessage(workCtx, name, wTaskID, e.m.assets, t.Store, intent, hooks, emit, e.m.enrich, t.NotifyFinding, requestID, message, workCancel)
	} else {
		reason, w, err = worker.Execute(workCtx, name, wTaskID, e.m.assets, t.Store, intent, hooks, emit, e.m.enrich, t.NotifyFinding, workCancel)
	}
	accWrote(w)
	e.EndLLMCall(t.ID)
	// model_error 종료 → 몇 번 더 실행(백오프 뒤). 의도가 아직 이 work 것이고 작업이
	// 중지/중단/취소되지 않았으며 【마무리에 들어가지 않았을 때만】 재시도. 아니면 해당 분기에 양보(마무리 기간에는
	// 재시도 안 해 백오프가 다른 worker의 우아한 마무리 창을 밀지 않게).
	maxRetries, retryBackoff := e.modelErrorRetryPolicy()
	for attempt := 1; attempt <= maxRetries &&
		(retryableWorkerModelError(reason, err) || isTransientContextCanceled(err)) &&
		workCtx.Err() == nil && ectx.Err() == nil && !e.IsPaused(t.ID) && !e.isSettling(t.ID); attempt++ {
		log.Printf("[worker %s] task %s 의도 #%d 일시적 장애로 마무리(%v), %v 후 재시도 (%d/%d)",
			name, t.ID, intent.ID, preview(fmt.Sprint(err), 80), retryBackoff, attempt, maxRetries)
		if sleepCtx(workCtx, retryBackoff) {
			break // 백오프 중 취소(중단/일시 중지) → 아래 분기에 처리
		}
		e.BeginLLMCall(t.ID)
		var rw agent.WriteCounts
		if hasChatMessage {
			reason, rw, err = worker.ExecuteWithMessage(workCtx, name, wTaskID, e.m.assets, t.Store, intent, hooks, emit, e.m.enrich, t.NotifyFinding, requestID, message, workCancel)
		} else {
			reason, rw, err = worker.Execute(workCtx, name, wTaskID, e.m.assets, t.Store, intent, hooks, emit, e.m.enrich, t.NotifyFinding, workCancel)
		}
		accWrote(rw)
		e.EndLLMCall(t.ID)
	}
	// Capture kill state before detachWork cancels workCtx. kill = this work's
	// ctx was cancelled (planner kill_work) while the TASK ctx kept running; a
	// pause cancels the task ctx (ectx) instead. Checking workCtx.Err() AFTER
	// unregister would always be true (unregister cancels it) → every completed
	// work would be wrongly marked stopped.
	workCause := context.Cause(workCtx)
	// idle-stop은 스스로 끝난 것이며 planner 중단이 아님 — 제외 후 아래 exhausted 분류로.
	killed := workCtx.Err() != nil && ectx.Err() == nil && !errors.Is(workCause, agent.AbortIdleStop)
	action, completeWork := e.detachWork(intent.ID)
	// A caller may stop waiting and release its in-memory reservation before the
	// agent honors cancellation. The named context cause remains authoritative and
	// still settles the stopped run into a recoverable state.
	if action == "" {
		switch {
		case errors.Is(workCause, agent.AbortWorkPausedByUser):
			action = "pause"
		case errors.Is(workCause, agent.AbortWorkCancelledByUser):
			action = "cancel"
		}
	}
	var controlErr error
	defer func() { completeWork(controlErr) }()
	if action == "pause" {
		controlErr = transitionIntentState(t.Store, intent.ID, "running", "paused")
		if controlErr != nil {
			log.Printf("[worker %s] task %s 의도 #%d 일시 중지 상태 DB 기록 실패: %v", name, t.ID, intent.ID, controlErr)
			return true
		}
		log.Printf("[worker %s] task %s 의도 #%d 일시 중지됨", name, t.ID, intent.ID)
		e.touch(t.ID)
		return true
	}
	if action == "cancel" {
		// Park the stopped run in paused before handing cleanup to the API. If the
		// request disconnects after cancellation, the intent remains recoverable and
		// a later cancel can finish cleanup instead of leaving a phantom running row.
		controlErr = transitionIntentState(t.Store, intent.ID, "running", "paused")
		if controlErr != nil {
			log.Printf("[worker %s] task %s 의도 #%d 취소 배리어 DB 기록 실패: %v", name, t.ID, intent.ID, controlErr)
			return true
		}
		log.Printf("[worker %s] task %s 의도 #%d 중지됨, 취소 정리 대기", name, t.ID, intent.ID)
		e.touch(t.ID)
		return true
	}
	// if a pause cancelled this run mid-flight, return the intent to the frontier
	// so it is re-claimed on resume — the worker will resume the prior LLM
	// conversation from its transcript instead of restarting from scratch.
	if ectx.Err() != nil && taskExecutionPaused(context.Cause(ectx)) {
		if err := transitionIntentState(t.Store, intent.ID, "running", "open"); err != nil {
			log.Printf("[worker %s] task %s 의도 #%d 작업 일시 중지 롤백 실패: %v", name, t.ID, intent.ID, err)
			e.retryIntentTerminalAsync(t.Store, intent.ID, "open", "", t.Notify)
		}
		return true
	}
	// 작업 마무리 게이트가 이 run을 취소함(7차 A1: 마무리 창 안에 안 끝나고 반복 시도하거나 읽기만 하고
	// 안 씀) → exhausted(task_settled). killed(계획자의 능동 중단)도 blocked도 아님:
	// 방향이 작업 마무리로 잘렸고 기록한 내용은 보존.
	var settledAbort *agent.AbortCause
	if ectx.Err() != nil && errors.As(context.Cause(ectx), &settledAbort) && settledAbort.Code == agent.AbortTaskSettled.Code {
		if err := transitionIntentState(t.Store, intent.ID, "running", "exhausted"); err != nil {
			log.Printf("[worker %s] task %s 의도 #%d 마무리 취소 상태 DB 기록 실패(백그라운드 재시도 예약): %v", name, t.ID, intent.ID, err)
			e.retryIntentTerminalAsync(t.Store, intent.ID, "exhausted", db.IntentStopTaskSettled, t.Notify)
		} else {
			_ = t.Store.SetIntentStopReason(intent.ID, db.IntentStopTaskSettled)
		}
		log.Printf("[worker %s] task %s 의도 #%d 마무리 창 안에 스스로 끝나지 않아 취소됨(exhausted/task_settled), %s 기록", name, t.ID, intent.ID, wrote)
		e.touch(t.ID)
		t.Notify()
		return true
	}
	// 작업 마무리의 강한 대비 cancel(pause도 kill도 아님)이 이 run을 취소 → exhausted(이미 마무리)로
	// 분류하고 blocked로 잘못 표시하지 않음. 이때 worker는 보통 settlement 단계에서 결과를 이미 기록.
	// 원인 코드는 마무리 원인별: 타임아웃 마무리는 task_timeout, 라운드/예산/수동 마무리는 task_settled(7차 A1).
	if ectx.Err() != nil && e.isSettling(t.ID) {
		stopReason := settleStopReason(e.settleReason(t.ID))
		if err := transitionIntentState(t.Store, intent.ID, "running", "exhausted"); err != nil {
			log.Printf("[worker %s] task %s 의도 #%d 마무리 상태 DB 기록 실패: %v", name, t.ID, intent.ID, err)
		} else {
			_ = t.Store.SetIntentStopReason(intent.ID, stopReason)
		}
		log.Printf("[worker %s] task %s 의도 #%d 작업 마무리로 종료(exhausted/%s), %s 기록", name, t.ID, intent.ID, stopReason, wrote)
		e.touch(t.ID)
		return true
	}
	// goal_met: planner가 목표 달성을 판정해 실행 중 worker를 취소. 작업 status가 아직 종료로 안 바뀌었을 수
	// 있어(settling도 안 켜짐) 따로 식별하지 않으면 아래 「서비스 중지」 분기로 떨어져 open으로 되돌아가고,
	// worker가 바로 다시 받아 전체를 다시 돌며 대기 중인 goal_met 마무리는 HasActiveIntent=false를 영영 못 만남.
	if canceledByGoalMet(ectx) {
		if err := transitionIntentState(t.Store, intent.ID, "running", "stopped"); err != nil {
			log.Printf("[worker %s] task %s 의도 #%d goal_met 중지 DB 기록 실패(백그라운드 재시도 예약): %v", name, t.ID, intent.ID, err)
			// 기록에 실패한 의도는 running에 머묾 → HasActiveIntent 항상 참 → 대기 중 goal_met 마무리가
			// 「frontier 비우기」를 영영 못 만남. 종료 상태 보충 저장을 재사용하고 성공 뒤 planner를 깨움
			// (마무리 판정의 소비 지점).
			e.retryIntentTerminalAsync(t.Store, intent.ID, "stopped", db.IntentStopTaskDone, t.Notify)
		} else {
			_ = t.Store.SetIntentStopReason(intent.ID, db.IntentStopTaskDone)
		}
		log.Printf("[worker %s] task %s 의도 #%d 목표 달성으로 취소(stopped)", name, t.ID, intent.ID)
		e.touch(t.ID)
		// 엣지 깨움: planner가 goal_met을 판정할 때 worker가 아직 돌면 대기 마무리가 HasActiveIntent에 막힌다.
		// 마지막 worker가 기록한 뒤 누군가 planner를 깨워 판정을 소비해야 하며, 아니면 심박 한 주기(기본 600s)를
		// 기다려야 한다.
		t.Notify()
		return true
	}
	// 작업이 완료로 판정(done, 일반 경로) → 위의 cancelExec이 이 run을 취소. 의도 결과는 이제 무의미하므로
	// stopped(blocked 아님) 표시, 완료 작업의 의도 상태를 오염시키지 않음.
	if ectx.Err() != nil && isTerminalStatus(e.m.TaskStatus(t.ID)) {
		if err := transitionIntentState(t.Store, intent.ID, "running", "stopped"); err != nil {
			log.Printf("[worker %s] task %s 의도 #%d 종료 상태 중지 DB 기록 실패: %v", name, t.ID, intent.ID, err)
		} else {
			_ = t.Store.SetIntentStopReason(intent.ID, db.IntentStopTaskDone)
		}
		log.Printf("[worker %s] task %s 의도 #%d 작업 완료로 취소(stopped)", name, t.ID, intent.ID)
		e.touch(t.ID)
		return true
	}
	// 서비스 중지 / 작업 범위 취소(pause도 마무리도 종료도 kill도 아님): 이 run은 프로세스 수준 ctx에
	// 취소된 것이며 worker 잘못이 아님. 의도를 open으로 되돌려 서비스 복구 후 다시 받게 한다 —
	// 아니면 배포 재시작마다 의도 몇 개가 타버린다(실측 작업 5개에서 누적 29건 blocked=context canceled).
	if ectx.Err() != nil && !e.isSettling(t.ID) && !isTerminalStatus(e.m.TaskStatus(t.ID)) && !killed {
		if err := transitionIntentState(t.Store, intent.ID, "running", "open"); err != nil {
			log.Printf("[worker %s] task %s 의도 #%d 서비스 중지 롤백 실패: %v", name, t.ID, intent.ID, err)
			e.retryIntentTerminalAsync(t.Store, intent.ID, "open", "", t.Notify)
		} else {
			_ = t.Store.SetIntentStopReason(intent.ID, db.IntentStopShutdown)
		}
		log.Printf("[worker %s] task %s 의도 #%d 서비스 중지로 open으로 복귀(복구 후 재수령)", name, t.ID, intent.ID)
		e.touch(t.ID)
		return true
	}
	// killed by the planner: mark stopped (don't write back results, don't auto-reclaim).
	if killed {
		if err := transitionIntentState(t.Store, intent.ID, "running", "stopped"); err != nil {
			log.Printf("[worker %s] task %s 의도 #%d planner 중지 DB 기록 실패: %v", name, t.ID, intent.ID, err)
		} else {
			_ = t.Store.SetIntentStopReason(intent.ID, db.IntentStopKilled)
		}
		log.Printf("[worker %s] task %s 의도 #%d 종료됨(stopped)", name, t.ID, intent.ID)
		e.touch(t.ID)
		t.Notify()
		return true
	}
	if err != nil {
		log.Printf("[worker %s] intent %d: %v", name, intent.ID, err)
	}
	// terminal 분류: 단계 수 상한 ≠ 완료. max_turns→exhausted(계획자가 이 방향은 시도했지만 진짜 끝내지
	// 못했으며 각도를 바꿔야 하고, 커버한 것으로 영구 건너뛰면 안 됨을 앎). 오류→blocked. 정상→done.
	//
	// 모든 경로가 blocked_reason에 원인 코드를 남김: 예전에는 exhausted/blocked/stopped의
	// 원인이 **전혀 저장되지 않아** 화면에 빈 상태만 보였다 — 사용자는 「하위 작업이 줄줄이 비정상 중단」만 보고
	// 왜 중단인지 몰랐다. 계획자도 이로써 재시도 여부를 판단.
	state := "done"
	stopReason := ""
	switch {
	case errors.Is(workCause, agent.AbortIdleStop) || errors.Is(err, agent.AbortIdleStop):
		// 증가 없음 자동 종료(issue #2): 방향이 경계에 닿았을 뿐 실패도 완료도 아님.
		state = "exhausted"
		stopReason = db.IntentStopIdleStop
		log.Printf("[worker %s] intent %d 증분 없음 자동 마무리(exhausted/idle_stop), 이번 %s 기록", name, intent.ID, wrote)
	case reason == harness.ReasonStopHookPrevented:
		// Stop hook 경로의 종료(모델이 더는 도구를 안 불러 발동) — 마찬가지로 idle_stop 기록.
		state = "exhausted"
		stopReason = db.IntentStopIdleStop
		log.Printf("[worker %s] intent %d 증분 없음 자동 마무리(exhausted/idle_stop, Stop hook), 이번 %s 기록", name, intent.ID, wrote)
	case err != nil:
		state = "blocked"
		stopReason = db.IntentStopError
		// 7차 A5: 「진짜 할당량/인증 소진」일 때만 llm_quota_exhausted를 씀 — 체인 소진은
		// 이번 라운드의 전송/스트림 타임아웃이 우연히 체인을 끝냈을 수도 있어, 진짜 원인 코드를 써 조사 방향을
		// 오도하지 않음.
		if isTaskLLMQuotaExhausted(err) {
			stopReason = db.IntentBlockedLLMQuota
		}
		stopReason = stopReason + ": " + truncateStopReason(err.Error())
	case reason == harness.ReasonMaxTurns:
		state = "exhausted"
		stopReason = db.IntentStopMaxTurns
		log.Printf("[worker %s] intent %d 단계 상한 도달(exhausted), 이번 %s 기록", name, intent.ID, wrote)
	case reason == harness.ReasonTimeout:
		state = "exhausted"
		stopReason = db.IntentStopTimeout
		log.Printf("[worker %s] intent %d 실행 타임아웃(exhausted), 마무리 후 %s 기록", name, intent.ID, wrote)
	}
	if state == "blocked" && isTaskLLMQuotaExhausted(err) {
		_ = t.Store.SetIntentBlockedReason(intent.ID, db.IntentBlockedLLMQuota)
	} else {
		if stateErr := transitionIntentState(t.Store, intent.ID, "running", state); stateErr != nil {
			log.Printf("[worker %s] task %s 의도 #%d 종료 상태 %s DB 기록 실패(백그라운드 재시도 예약): %v", name, t.ID, intent.ID, state, stateErr)
			e.retryIntentTerminalAsync(t.Store, intent.ID, state, stopReason, t.Notify)
		} else if stopReason != "" {
			if err := t.Store.SetIntentStopReason(intent.ID, stopReason); err != nil {
				log.Printf("[worker %s] task %s 의도 #%d 종료 상태 원인 DB 기록 실패: %v", name, t.ID, intent.ID, err)
			}
		}
	}
	log.Printf("[worker %s] task %s 의도 #%d 종료: %s (%s 기록)", name, t.ID, intent.ID, state, wrote)
	// v0.4.100: 종료 상태 경험을 결정론적으로 저장(LLM 호출 없음). planner/worker가 다음 라운드에 바로 보고
	// 같은 실패 방법을 반복하지 않게. 저장 실패는 로그만, 종료 상태에 영향 없음.
	e.recordIntentReflection(t, intent, state, stopReason, wrote)
	// 의도 벽시계 원격 측정(v0.4.27): wall_ms를 intent payload에 저장하며 planner의 compactIntents가
	// 함께 가져감 — 「이 방향이 얼마나 탔는지」가 그래프에서 감사 가능하고 activity에만 있지 않음.
	if err := t.Store.MergeIntentPayload(intent.ID, map[string]any{
		"wall_ms":  time.Since(runStart).Milliseconds(),
		"terminal": state,
	}); err != nil {
		log.Printf("[worker %s] task %s 의도 #%d 벽시계 텔레메트리 DB 기록 실패: %v", name, t.ID, intent.ID, err)
	}
	// B2: exhausted이며 기록 0 = 「라운드 전체를 태우고 사실/자산/미보고를 하나도 안 남김」. 평범한 종료가
	// 아니다 — 이 방향의 마지막 몇 단계 요약을 review 트리거와 함께 planner에 보내 복기해 fact를 저장하게 하고
	// (혈통 derived_from이 이 의도를 가리킴) 이 시도가 증발하지 않게 함. 종료 상태 저장 뒤에 둠:
	// ActivityTraceTailTerminalIntent는 종료 상태 의도에만 보임.
	if state == "exhausted" && wrote.Total() == 0 {
		var tail string
		if acts, aErr := t.Store.ActivityTraceTailTerminalIntent(intent.ID, 3); aErr == nil && len(acts) > 0 {
			parts := make([]string, 0, len(acts))
			for _, a := range acts {
				s := strings.TrimSpace(a.Summary)
				if s == "" {
					s = strings.TrimSpace(a.Tool)
				}
				if s == "" {
					s = strings.TrimSpace(a.Kind)
				}
				// 단계 하나의 요약을 약 200바이트로 잘라 3단계여도 트리거 블록이 터지지 않게.
				if len(s) > 200 {
					s = s[:200]
				}
				parts = append(parts, s)
			}
			tail = strings.Join(parts, "；")
		}
		t.NotifyReview(intent.ID, tail)
		log.Printf("[worker %s] task %s 의도 #%d exhausted 기록 0건, 복기 review 요청함", name, t.ID, intent.ID)
	}
	e.touch(t.ID)
	t.NotifyDone(intent.ID) // results changed the graph -> wake the planner (with the just-finished intent id)
	return true
}

// runDetachedIntent runs one paused intent OUTSIDE the worker pool in its own
// goroutine — the human-message path. It transitions the intent paused->running
// itself (never through 'open'), so the pool, which only claims 'open', can never
// race it; the "at most one run per intent" invariant still holds because winning
// the CAS is the sole entry and work[intentID] was cleared when the pause settled.
// Because it does not compete for a frontier slot, a user message continues the
// worker immediately even when all pool slots are busy (mirroring how the
// main-agent chat handler starts its run directly). The spawned goroutine owns one
// task-operation admission for the whole run and roots its context at ctx (pass the
// server root, never the HTTP request, so a disconnect cannot strand the run while
// task pause/delete/shutdown still stops it). Returns an error if the run could not
// be started; the intent is left untouched in that case.
func (e *Engine) runDetachedIntent(ctx context.Context, t *Task, intentID int64, requestID, message, agentMessage string) error {
	if !e.beginTaskOperation(t.ID) {
		return fmt.Errorf("task is being deleted")
	}
	release := true
	defer func() {
		if release {
			e.decInflight(t.ID)
		}
	}()
	_, worker := e.snapshotFor(t)
	if worker == nil {
		return fmt.Errorf("worker가 아직 준비되지 않았습니다")
	}
	node, err := t.Store.GetNode(intentID)
	if err != nil {
		return err
	}
	if node == nil || node.Kind != db.KindIntent {
		return fmt.Errorf("intent not found")
	}
	changed, err := t.Store.CompareAndSetIntentState(intentID, "paused", "running")
	if err != nil {
		return err
	}
	if !changed {
		return fmt.Errorf("%w: 의도가 더 이상 paused 상태가 아닙니다", db.ErrIntentStateConflict)
	}
	node.State, node.Owner = "running", "chat"
	// Record the human turn as a visible activity BEFORE the run starts, so it is
	// ordered ahead of any worker step and never appears without the run happening.
	// Keep the UI copy concise; ExecuteWithMessage writes the server-resolved
	// reference snapshot into the intent transcript as the LLM input.
	uid := intentID
	e.emitActivity(t, db.Activity{NodeID: &uid, Worker: "user", Kind: "user", Summary: message, Detail: message})
	release = false // ownership of the admission passes to the goroutine
	go func() {
		defer e.decInflight(t.ID)
		e.runIntent(ctx, t, "chat", worker, node, requestID, agentMessage)
	}()
	return nil
}

func taskExecutionPaused(cause error) bool {
	var abort *agent.AbortCause
	if !errors.As(cause, &abort) {
		return false
	}
	switch abort.Code {
	case "paused_by_user", "paused_by_orchestrator", "paused_on_reload", "paused_race_guard",
		"queued_for_admission", "llm_unavailable_queued", "task_deleted", "paused_egress_unreachable":
		// paused_egress_unreachable은 작업 일시 중지류 취소에 포함(내부판 v0.12.69 장점, 6차 A10):
		// 차단기 자동 일시 중지 때 실행 중 의도는 open으로 되돌리며 서비스 중지로 기록하지 않음.
		return true
	default:
		return false
	}
}

func sleepCtx(ctx context.Context, d time.Duration) (done bool) {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(d):
		return false
	}
}

func (e *Engine) claimNext(t *Task, name string) *db.Node {
	fr, _ := t.Store.Frontier(20)
	// 직렬 선행 게이트(기본 끔): requires_intents가 있는 의도는 모든 선행이 종료 상태가 된 뒤에야 가능.
	gate := intentRequiresGateFromPG(e.m.pg)
	for _, in := range fr {
		if gate && e.intentRequiresPending(t, in) {
			continue
		}
		if ok, _ := t.Store.ClaimIntent(in.ID, name); ok {
			return in
		}
	}
	return nil
}

// intentRequiresPending은 의도의 requires_intents에 종료 상태가 아닌 선행이 있는지 판단.
func (e *Engine) intentRequiresPending(t *Task, in *db.Node) bool {
	var p struct {
		Requires []int64 `json:"requires_intents"`
	}
	if len(in.Payload) == 0 {
		return false
	}
	if err := json.Unmarshal(in.Payload, &p); err != nil || len(p.Requires) == 0 {
		return false
	}
	states, err := t.Store.NodeStates(p.Requires)
	if err != nil {
		return false // 조회 실패는 수령을 막지 않음(게이트는 선택적 최적화)
	}
	for _, id := range p.Requires {
		st, ok := states[id]
		if !ok {
			return true // 선행이 없음(삭제됨) → 미종결로 보고 끊긴 체인에서 돌지 않게 함
		}
		if st != "done" && st != "failed" && st != "deleted" && st != "met" {
			return true
		}
	}
	return false
}
