package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
)

type goalSpec struct {
	Text      string
	VulnClass string
}

// launchTask runs the shared post-creation sequence for a task created via ANY
// path (HTTP createTask 또는 orchestration spawn_task). 두 곳의 복사 붙여넣기를 피한다:
//  1. 루트 자산 seed, 이벤트 구동 loop에 공급
//  2. 선택적 시드 의도, worker가 첫 planner를 안 기다리고 바로 시작
//  3. 백그라운드 비동기 목표 분해(「0라운드 목표 분해」 round + LLM 분해 단계 + goal 하나씩, 페이지에 표시),
//     분해 후 engine.Run — goal 노드가 준비된 뒤에야 엔진이 시작해 planner가 goal보다 먼저 도는 경쟁을 피함.
//
// 비동기(goroutine)라 호출 측은 즉시 반환되며 두 경로의 동작이 일치: 작업을 즉시 만들고 백그라운드에서 목표 분해.
func (s *Server) launchTask(t *Task, seedText string, seedFirstIntent bool) {
	if !s.engine.beginTaskOperation(t.ID) {
		return
	}
	s.seed(t, seedText)
	if seedFirstIntent {
		s.seedFirstIntent(t)
	}
	s.engine.decInflight(t.ID)
	if _, err := s.admitTask(t, "bootstrap"); err != nil {
		log.Printf("[concurrency] task %s 시작 실패: %v", t.ID, err)
	}
}

// goalsDecomposeTimeout은 0라운드 목표 분해의 총 벽시계 상한(내부 재시도 포함).
// 실측 정상 분해는 30초~2분(사고형 모델은 느림). 업스트림이 느리거나 멈춘 최악 경로:
// attemptTimeout(2분)의 1회 시도가 먼저 죽음 → 체인에서 profile 바꿔 한 번 더 → 그래도 실패면
// 「원래 목표를 단일 목표」 대비 — 총 손실이 이 값으로 상한되어 작업이 created에 영구히 갇히지 않음.
// (내부판 v0.12.75 장점, 7차 A13: 작업 #114 실측에서 MiMo 저녁 피크 latency 299998ms가 창을 다 써
// 재시도/체인 전환이 한 번도 발동 못 함.)
const goalsDecomposeTimeout = 8 * time.Minute

// goalsDecomposeAttemptTimeout은 분해 LLM 1회 시도의 벽시계. 옛 구현은 한 번에 5분 대기:
// 저녁 피크에 업스트림 대기 4분이 창을 다 써 재시도/체인 전환이 발동 못 하고 창 전체가 버려졌다.
// 1회를 2분으로 조여 「업스트림 멈춤」을 일찍 죽이고 profile 교체 재시도나 대비로. 정상 분해(30s~2min)는 영향 없음.
const goalsDecomposeAttemptTimeout = 2 * time.Minute

func (s *Server) startTaskEngine(t *Task) {
	ctx := s.engine.execContextFor(s.ctx, t.ID)
	if ctx.Err() != nil || s.engine.IsDeleting(t.ID) {
		return
	}
	s.engine.emitActivity(t, db.Activity{Worker: "planner", Kind: "round",
		Summary: "0번째 라운드 목표 분해"})
	// 분해는 LLM 단일 호출이라 자체 벽시계가 필수: 작업에 timeout_seconds가 없으면 execContextFor에 deadline이
	// 없어, 업스트림 연결이 멈추면(연결됐으나 응답 없음) 분해가 안 끝난다 — 작업이 created에 영구히 갇히고
	// 로그도 없음(2026-10-30 실측: llmpool 장애 전환 뒤의 대형 모델 연결이 멈춰 15분 넘게 재시도도 오류도 없었다).
	// plannerRoundTimeout과 같은 방식: 타임아웃이면 이번 라운드를 포기하고 「분해 산출 없음 → 원래 목표를 단일 목표」
	// 기존 대체 경로를 타며 작업은 평소대로 시작.
	decomposeCtx, cancel := context.WithTimeout(ctx, goalsDecomposeTimeout)
	defer cancel()
	// 계층 재시도(내부판 v0.12.75 장점, 7차 A13): 총 창 안에서 최대 두 번 시도(각 attemptTimeout), 실패하고 남은
	// 창이 충분하면 한 번 더. 둘 다 비면 원래 목표 대비. 분해에는 부분 산출 문제가 없음(set_goals의 DB 쓰기는
	// 원자적이며 쓴 goal은 재시도에서 다시 읽힘).
	goals := s.decomposeWithRetry(decomposeCtx, t, func(r db.Activity) {
		s.engine.emitActivity(t, r)
	})
	if errors.Is(decomposeCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		log.Printf("[goals] task %s 목표 분해 타임아웃(%s), 원래 목표로 되돌림", t.ID, goalsDecomposeTimeout)
	}
	if ctx.Err() != nil || s.engine.IsDeleting(t.ID) {
		return
	}
	for _, g := range goals {
		summary := g.Text
		if g.VulnClass != "" {
			summary = fmt.Sprintf("[%s] %s", g.VulnClass, g.Text)
		}
		s.engine.emitActivity(t, db.Activity{Worker: "planner", Kind: "text", Summary: summary})
	}
	if ctx.Err() != nil || s.engine.IsDeleting(t.ID) {
		return
	}
	s.engine.Run(s.ctx, t)
}

func (s *Server) occupiesConcurrencySlot(t *Task) bool {
	if t == nil {
		return false
	}
	lifecycle := t.lifecycleSnapshot()
	if lifecycle.Queued || lifecycle.Paused || isTerminalStatus(lifecycle.Status) {
		return false
	}
	// Deletion temporarily pauses the Engine but has not committed yet. Preserve
	// the task's slot until PostgreSQL deletion succeeds; otherwise FIFO promotion
	// during the drain window could over-admit if deletion later aborts and the
	// persisted running task is restored.
	if s.engine.IsDeleting(t.ID) {
		return true
	}
	return !s.engine.IsPaused(t.ID) && (s.engine.ReadyFor(t) || s.engine.ActiveLLMCalls(t.ID) > 0)
}

func (s *Server) runningTaskCount(excludeID string) int {
	count := 0
	for _, task := range s.m.List() {
		if task.ID != excludeID && s.occupiesConcurrencySlot(task) {
			count++
		}
	}
	return count
}

// admitTask is the single admission path for new, resumed, rerun and follow-up
// work. It atomically either starts the task or appends it to the persistent FIFO
// queue. mode is bootstrap for a freshly-created task and resume otherwise.
func (s *Server) admitTask(t *Task, mode string) (queued bool, err error) {
	return s.admitTaskWhen(t, mode, false)
}

// admitPausedTask is the task-control resume path. The paused precondition is
// checked under the same scheduler lock as admission so a concurrent pause,
// dequeue or FIFO promotion cannot leave database and Engine state divergent.
func (s *Server) admitPausedTask(t *Task) (queued bool, err error) {
	return s.admitTaskWhen(t, "resume", true)
}

func (s *Server) admitTaskWhen(t *Task, mode string, requirePaused bool) (queued bool, err error) {
	if t == nil {
		return false, fmt.Errorf("task not found")
	}
	if mode != "bootstrap" {
		mode = "resume"
	}
	s.concMu.Lock()
	defer s.concMu.Unlock()
	// Delete installs its barrier under concMu as well. Re-resolve after acquiring
	// the lock so a request that captured a task pointer before successful deletion
	// cannot revive that stale handle after StopTask clears its Engine maps.
	current, exists := s.m.Task(t.ID)
	if !exists || current != t || s.engine.IsDeleting(t.ID) {
		return false, fmt.Errorf("task is being deleted")
	}
	if !s.engine.beginTaskOperation(t.ID) {
		return false, fmt.Errorf("task is being deleted")
	}
	defer s.engine.decInflight(t.ID)
	lifecycle := t.lifecycleSnapshot()
	if requirePaused {
		if isTerminalStatus(lifecycle.Status) {
			return false, fmt.Errorf("종료 상태 작업은 계속할 수 없습니다")
		}
		if !lifecycle.Paused {
			return false, fmt.Errorf("일시 중지된 작업만 계속할 수 있습니다")
		}
		mode = s.resumeAdmissionMode(t)
	}
	wasTerminal := isTerminalStatus(lifecycle.Status)
	wasPaused := lifecycle.Paused || s.engine.IsPaused(t.ID)
	wasQueued := lifecycle.Queued
	engineWasPaused := s.engine.IsPaused(t.ID)
	enabled, limit := s.m.ConcurrencyLimit()
	ready := s.engine.ReadyFor(t)

	// Work added to a task that is already admitted only needs a wake-up. This
	// matters when the configured limit was lowered below the current running
	// count: an existing task must not suddenly mark itself queued while its
	// planner/workers are still live. Still compare-and-commit the persisted
	// status: a concurrent terminal transition must win instead of being silently
	// reported as a successful follow-up admission.
	if !wasTerminal && !wasPaused && !wasQueued && s.engine.Started(t.ID) && (!enabled || ready) {
		if err := s.m.ApplyTaskAdmission(t.ID, lifecycle.Status, lifecycle.Status, false, "resume", false); err != nil {
			return false, err
		}
		s.startAdmittedTask(t, "resume")
		return false, nil
	}

	// Preserve the original first-run mode across repeated admissions. Legacy
	// queued rows have an empty queue_mode, so infer bootstrap from their graph.
	if wasQueued {
		switch lifecycle.QueueMode {
		case "bootstrap":
			mode = "bootstrap"
		case "":
			mode = s.resumeAdmissionMode(t)
		}
	}

	readyBacklog := enabled && s.hasReadyQueuedTask(t.ID)
	atCapacity := enabled && s.runningTaskCount(t.ID) >= limit
	shouldQueue := enabled && (!ready || readyBacklog || atCapacity)

	// Install the execution barrier before reviving a terminal/paused task. Without
	// this ordering, its already-running worker loops can claim the newly-opened
	// intent in the gap between status=running and queued=true.
	if shouldQueue || wasTerminal || wasPaused || wasQueued {
		s.engine.Pause(t.ID, agent.Causef("queued_for_admission", "작업이 실행 준입을 대기 중입니다",
			"작업이 동시성 대기열 또는 준입 상태 제출을 기다리고 있어 이번 실행이 중지되었습니다; 실행 슬롯을 얻어야 의도를 다시 수령합니다"))
	}

	status := lifecycle.Status
	// 첫 진입(bootstrap) 전까지 tasks.status가 created에 머물러, 작업이 실제로 몇 시간 돌아도 화면에는 created.
	// 실제 실행 시작(큐에 안 넣음) 때 running 저장.
	if !shouldQueue && status == "created" {
		status = "running"
	}
	if wasTerminal {
		status = "running"
		// 종료 상태 부활은 새 탐색: 옛 마무리 카운트를 지워 첫 라운드에 idle 판정으로 거둬지지 않게.
		if err := s.m.pg.ResetTaskProgress(t.ID); err != nil {
			log.Printf("[auto-finish] task %s 복구 시 진행 상태 초기화 실패: %v", t.ID, err)
		}
	}
	if err := s.m.ApplyTaskAdmission(t.ID, lifecycle.Status, status, shouldQueue, mode, wasQueued); err != nil {
		if !engineWasPaused && !wasPaused && !wasQueued {
			s.engine.Resume(t)
		}
		return false, err
	}
	if wasTerminal && status == "running" {
		// 종료 상태 부활(timeout/done/failed)은 Engine의 per-run 게이트를 일괄 정리:
		// ApplyTaskAdmission이 이미 first_run_at/deadline_at을 0으로(옛 라운드 예산 소진, 부활 후속 작업은
		// 새 예산), 여기서는 settling/deadline/stamped/coordStarted를 동기 정리.
		// 안 지우면: timeout 부활은 잔류 settling에 모든 worker가 막히고, done 부활은 새로 띄운 deadline
		// 조정기가 지난 deadline을 받아 즉시 한 번 더 마무리해 사람의 후속 의도(「취약점 심화」 등)가
		// 조용히 삼켜진다(작업 13, 2026-11-05 실증).
		s.engine.resetTerminalRevival(t.ID)
		// 지난 생명 주기의 대기 마무리 요청도 무효 — 아니면 부활한 첫 계획 라운드가 먼저 소비해 막 부활한 작업을 또 거둔다.
		t.clearSettle()
		// 자가 치유: 「서비스 중지 취소」(배포 재시작의 잔여물)로 멈춘 blocked 의도를 다시 연다 —
		// 계속 = 안 끝난 것을 끝내기. 사용자가 수동 block한 것은 영향 없음.
		if t.Store != nil {
			if n, err := t.Store.ReopenCanceledIntents(); err != nil {
				log.Printf("[admission] task %s canceled 의도 재개 실패: %v", t.ID, err)
			} else if n > 0 {
				log.Printf("[admission] task %s 복구 시 canceled blocked 의도 %d개 재개", t.ID, n)
				s.engine.emitActivity(t, db.Activity{Worker: "system", Kind: "text",
					Summary: fmt.Sprintf("복구 시 서비스 중단으로 끊긴 의도 %d개 자동 재개", n)})
			}
		}
		log.Printf("[admission] task %s이(가) 종료 상태 %q에서 복구됨, 타임아웃 예산 초기화됨", t.ID, lifecycle.Status)
	}
	if shouldQueue {
		if !wasQueued {
			summary := fmt.Sprintf("대기열 등록됨: 동시 실행 상한 %d 도달, 빈 자리가 나면 자동 시작", limit)
			switch {
			case !ready:
				summary = "대기열 등록됨: 현재 실행 가능한 LLM 설정이 없음, 설정 복구 후 자동 시작"
			case readyBacklog:
				summary = "대기열 등록됨: 더 먼저 대기 중인 작업이 있음, FIFO 순서로 자동 시작"
			}
			s.engine.emitActivity(t, db.Activity{Worker: "system", Kind: "text", Summary: summary})
		}
		return true, nil
	}
	s.startAdmittedTask(t, mode)
	return false, nil
}

func (s *Server) hasReadyQueuedTask(excludeID string) bool {
	for _, task := range s.m.List() {
		lifecycle := task.lifecycleSnapshot()
		if task.ID != excludeID && lifecycle.Queued && !lifecycle.Paused && !isTerminalStatus(lifecycle.Status) && s.engine.ReadyFor(task) {
			return true
		}
	}
	return false
}

func (s *Server) startAdmittedTask(t *Task, mode string) {
	if mode == "bootstrap" {
		if !s.engine.beginTaskOperation(t.ID) {
			return
		}
		// A first-run task may have kept the Engine pause barrier while waiting
		// in the concurrency queue. Clear it only after operation admission, or
		// startTaskEngine's first execContextFor call would return a cancelled
		// context and silently strand the dequeued task.
		if s.engine.IsPaused(t.ID) {
			s.engine.Resume(t)
		}
		go func() {
			defer s.engine.decInflight(t.ID)
			s.startTaskEngine(t)
		}()
		return
	}
	s.engine.Run(s.ctx, t)
	s.engine.Resume(t)
	// Run returns early for an already-started task. Explicitly ensure a timeout
	// coordinator exists after resume; resetTerminalRevival cleared the completed
	// coordinator's marker and the next real call will stamp a fresh deadline.
	s.engine.startDeadlineCoordinator(s.ctx, t)
}

func (s *Server) reconcileConcurrency() {
	s.concMu.Lock()
	defer s.concMu.Unlock()
	enabled, limit := s.m.ConcurrencyLimit()

	// A task whose provider chain becomes unavailable cannot do useful work and
	// must not reserve a limited running slot forever. Park it persistently so a
	// later profile edit/recovery can re-enter through the same FIFO path.
	if enabled {
		for _, task := range s.m.List() {
			lifecycle := task.lifecycleSnapshot()
			if lifecycle.Queued || lifecycle.Paused || s.engine.IsPaused(task.ID) || s.engine.IsDeleting(task.ID) ||
				isTerminalStatus(lifecycle.Status) || s.engine.ReadyFor(task) || s.engine.ActiveLLMCalls(task.ID) > 0 {
				continue
			}
			mode := s.resumeAdmissionMode(task)
			s.engine.Pause(task.ID, agent.Causef("llm_unavailable_queued", "LLM을 사용할 수 없어 작업이 대기열에 들어감",
				"작업이 현재 실행 가능한 Planner/Worker LLM을 해석할 수 없어 동시 실행 슬롯을 반환함; 설정 복구 후 대기열 순서대로 계속"))
			if err := s.m.EnqueueTask(task.ID, mode); err != nil {
				s.engine.Resume(task)
				log.Printf("[concurrency] task %s이(가) LLM 사용 불가로 대기열 등록 실패: %v", task.ID, err)
				continue
			}
			s.engine.emitActivity(task, db.Activity{Worker: "system", Kind: "text",
				Summary: "대기열 등록됨: 현재 실행 가능한 LLM 설정이 없음, 설정 복구 후 자동 시작"})
		}
	}

	type queuedTask struct {
		task      *Task
		lifecycle taskLifecycleState
	}
	queued := []queuedTask{}
	for _, task := range s.m.List() {
		lifecycle := task.lifecycleSnapshot()
		if lifecycle.Queued && !isTerminalStatus(lifecycle.Status) {
			queued = append(queued, queuedTask{task: task, lifecycle: lifecycle})
		}
	}
	sort.SliceStable(queued, func(i, j int) bool {
		left, right := queued[i].lifecycle.QueuedAt, queued[j].lifecycle.QueuedAt
		if left == 0 {
			left = queued[i].task.CreatedAt * int64(1e9)
		}
		if right == 0 {
			right = queued[j].task.CreatedAt * int64(1e9)
		}
		if left != right {
			return left < right
		}
		// Old rows may not have queued_at and task creation timestamps are only
		// kept to second precision in memory. Task ids are monotonic, providing a
		// deterministic oldest-first fallback for those ties.
		leftID, leftErr := strconv.ParseInt(queued[i].task.ID, 10, 64)
		rightID, rightErr := strconv.ParseInt(queued[j].task.ID, 10, 64)
		if leftErr == nil && rightErr == nil {
			return leftID < rightID
		}
		return queued[i].task.ID < queued[j].task.ID
	})
	slots := len(queued)
	if enabled {
		slots = limit - s.runningTaskCount("")
	}
	for _, entry := range queued {
		if slots <= 0 {
			break
		}
		task := entry.task
		lifecycle := task.lifecycleSnapshot()
		// Keep FIFO order, but do not consume a concurrency slot for a task
		// whose explicit chain/global provider is unavailable. It will be retried
		// after the user configures or resets its LLM chain.
		if lifecycle.Paused || (enabled && !s.engine.ReadyFor(task)) {
			continue
		}
		mode := lifecycle.QueueMode
		if mode != "bootstrap" && mode != "resume" {
			mode = s.resumeAdmissionMode(task)
		}
		if mode != "bootstrap" {
			mode = "resume"
		}
		if !s.engine.beginTaskOperation(task.ID) {
			continue
		}
		if err := s.m.ApplyTaskAdmission(task.ID, lifecycle.Status, lifecycle.Status, false, mode, false); err != nil {
			s.engine.decInflight(task.ID)
			continue
		}
		s.startAdmittedTask(task, mode)
		s.engine.decInflight(task.ID)
		slots--
	}
}

// reviveTask는 멈춘 작업을 다시 돌린다: 종료 상태(done/failed/timeout)를 running으로 되돌리고 일시 중지를 풀며
// 엔진 루프를 (재)시작 + 깨움. 이미 running이고 안 멈춘 작업: Run의 Notify 한 번만 남아 부작용 거의 없음.
// 「주 agent의 set_goals 목표 추가」와 「blocked 의도 재실행」 두 곳에서 사용.
//
// 명시적 부활이 필요한 이유: planner/worker 루프의 종료 상태 문(engine.go)이 일반 notify를 삼킨다 —
// 그래프만 고치고 Notify해도 완료 판정 작업은 안 깨어난다. 재시작 후 종료 상태 작업의 goroutine이
// 없을 수도 있어 Run도 필요.
func (s *Server) reviveTask(t *Task) {
	if t == nil {
		return
	}
	if _, err := s.admitTask(t, "resume"); err != nil {
		log.Printf("[revive] task %s 복구 실패: %v", t.ID, err)
	}
}

// createGoals materializes the goal node(s) under the task root (rel objective).
// Decomposition is done ENTIRELY by the LLM (the project requires an LLM). There is
// no rule-based fallback splitter — it only ever produced garbage (shredded URLs,
// meaningless 2-way splits). If the LLM yields nothing (an error), the raw task goal
// is used verbatim as a single goal so the task still has something to judge against.
// Returns the seeded specs so callers can emit activity records for them.
// emit, when non-nil, is forwarded to DecomposeGoals so LLM steps are visible in the UI.
// decomposeWithRetry는 총 벽시계 안에서 분해를 최대 두 번 시도(각 attemptTimeout).
// 첫 산출이 비고(LLM 오류/타임아웃/set_goals 쓰기 없음) 남은 창 ≥ attemptTimeout이면 한 번 더.
// 둘 다 비면 nil 반환(호출 측은 원래 목표 대비). 분해에는 부분 산출 문제가 없어(set_goals 쓰기는 원자적이며
// 쓴 goal은 둘째 시도에서 createGoals가 다시 읽음) 재시도가 안전. (내부판 v0.12.75 장점, 7차 A13.)
func (s *Server) decomposeWithRetry(ctx context.Context, t *Task, emit func(db.Activity)) []goalSpec {
	specs := s.createGoals(ctx, t, emit)
	if len(specs) > 0 {
		return specs
	}
	if ctx.Err() != nil {
		return nil // 바깥 취소/총 벽시계 도달: 더 재시도 안 함
	}
	// 첫 실패: 남은 창이 온전한 시도 하나에 못 미치면 재시도 안 함(반쪽 창 재시도는 타임아웃만 한 번 더 먹음).
	deadline, hasDeadline := ctx.Deadline()
	if hasDeadline && time.Until(deadline) < goalsDecomposeAttemptTimeout {
		return nil
	}
	log.Printf("[goals] task %s 목표 분해에 산출이 없음, %.0f분 창 안에 한 번 재시도", t.ID, goalsDecomposeAttemptTimeout.Minutes())
	s.engine.emitActivity(t, db.Activity{Worker: "planner", Kind: "text",
		Summary: "목표 분해 첫 시도에 산출 없음(상류가 느리거나 장애), 한 번 재시도…"})
	return s.createGoals(ctx, t, emit)
}

func (s *Server) createGoals(ctx context.Context, t *Task, emit func(db.Activity)) []goalSpec {
	if t == nil {
		return nil
	}
	// Use the SAME LLM the task runs on (its pinned profile, else the active profile),
	// NOT agent.FromEnv() — the LLM is configured via the UI (DB profile), not env vars,
	// so FromEnv returned empty and every task silently fell back to the crude rule
	// splitter (which shredded URLs / made meaningless 2-way splits).
	var specs []goalSpec
	var as *db.AssetStore
	if s.m != nil {
		as = s.m.Assets()
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	s.engine.BeginLLMCall(t.ID)
	goalRuntime := s.agentsForTask(t).runtime
	ctx = agent.WithProfilePrompt(ctx, s.profilePromptForTaskRole(t, "goals"))
	decomposed := agent.DecomposeGoalsWithProvider(ctx, goalRuntime, s.m.dir, t.Goal, t.Description, as, t.Store, taskID, goalRuntime.nonStreaming(), goalRuntime.maxTokens(), emit)
	s.engine.EndLLMCall(t.ID)
	for _, g := range decomposed {
		if strings.TrimSpace(g.Text) != "" {
			specs = append(specs, goalSpec{Text: g.Text, VulnClass: g.VulnClass})
		}
	}
	if len(specs) == 0 {
		// No decomposed goals (LLM error / no provider): use the raw task goal verbatim
		// as a single goal so the task still has something to judge against. This is the
		// only path that writes here — decomposed goals are already persisted by the tool.
		if g := strings.TrimSpace(t.Goal); g != "" {
			log.Printf("[goals] task %s: LLM 목표 분해에 산출이 없어 「원본 목표를 단일 목표로」로 폴백", t.ID)
			origin, _ := t.Store.OriginFactID()
			id, _ := t.Store.AddNode(db.KindGoal, map[string]any{"text": g}, 0, "open", "system", nil)
			if origin > 0 && id > 0 {
				_ = t.Store.Link(origin, db.RelSpawns, id) // goal descends from the task root (origin fact)
			}
			specs = []goalSpec{{Text: g}}
		}
	}
	return specs
}
