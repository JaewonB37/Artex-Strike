package server

import (
	"context"
	"path/filepath"
	"strings"

	"fmt"
	"github.com/chu0119/pojun/intercept"
	"log"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
)

// 작업 수준 타임아웃 조정기(docs/任务级超时与收尾设计.md §4/§8.5 참조).
// 절대 벽시계: timeout 있는 작업마다 타이머 goroutine 하나, 시간이 되면 질서 있는 마무리 순서를 몬다:
//   ① settling → ② worker 새 의도 수령 중지 / ③ planner 일반 notify 버림
//   ④ 실행 중 worker drain 대기(grace 제한) → ⑤ 종국 planner 라운드 판정 → ⑥ 종료 상태 확정(가드 포함)

const (
	// settleDrainGrace는 실행 중 worker의 우아한 마무리를 기다리는 상한. 넘으면 강제 cancel.
	//
	// 90s에서 300s로 올린 이유(2026-10-21 실측 수정): 작업이 시한이 될 때 worker **12개**가 동시에
	// 돌 수 있고(worker 수가 곧 동시 상한), 각각 SDK settlement(마무리 문구 주입 + Bash 금지 + 성과 기록 +
	// 마무리 요약)를 거친다 — 그것만 LLM 호출 최소 1번인데 사고형 모델(minimax-m3.1)은 한 번에 30~60초.
	//
	// 운영 작업 3 실측: 13:42:23에 시한, 13:43:53에 drain 타임아웃으로 강제 절단 — 90초 동안 worker 12개가
	// 각자 사실 1~3건만 기록했고 쓰던 성과는 버려졌다. 마무리 창은 「동시 worker 수 × LLM 한 번 시간」으로
	// 줘야 하며 worker 하나 기준이면 안 된다.
	settleDrainGrace     = 300 * time.Second // 실행 중 worker의 우아한 마무리를 기다리는 상한. 넘으면 강제 cancel
	deadlinePollInterval = 2 * time.Second   // deadline 미기록/LLM 미준비 시 폴링 간격
	deadlineMaxSleep     = 30 * time.Second  // 1회 최장 수면(종료 상태를 주기적으로 재확인하기 쉽게)
)

// ---------- settling 상태 ----------

func (e *Engine) isSettling(taskID string) bool {
	_, ok := e.settling.Load(taskID)
	return ok
}

// markSettling records the settle reason; returns true only for the first caller.
func (e *Engine) markSettling(taskID, reason string) bool {
	if reason == "" {
		reason = "timeout"
	}
	_, loaded := e.settling.LoadOrStore(taskID, reason)
	return !loaded
}

func (e *Engine) settleReason(taskID string) string {
	v, _ := e.settling.Load(taskID)
	s, _ := v.(string)
	return s
}

// ---------- 실행 중 카운트(worker.Execute + planner.Plan), drain용 ----------

func (e *Engine) inflightCounter(taskID string) *int64 {
	v, _ := e.inflight.LoadOrStore(taskID, new(int64))
	return v.(*int64)
}

// beginTaskOperation atomically registers a task-owned operation unless deletion
// has already installed its barrier. The delete handler can therefore wait for
// inflight==0 without a check-then-start race recreating files after cleanup.
func (e *Engine) beginTaskOperation(taskID string) bool {
	e.deleteMu.RLock()
	defer e.deleteMu.RUnlock()
	if e.IsDeleting(taskID) {
		return false
	}
	atomic.AddInt64(e.inflightCounter(taskID), 1)
	return true
}

// decInflight는 있는 카운트만 줄인다(내부판 v0.12.69 장점, 6차 A6): runtime waitgroup을 벗어난 작업
// (bootstrap 목표 분해 고루틴, 수동 메시지 직접 투입, ManualFinishTask 마무리 고루틴 등)이 끝날 때
// 줄이는 것도 같은 카운트. StopTask 정리 때 항목을 Delete하면 안 된다 — 이후 실행 중 작업이 끝날 때
// LoadOrStore가 카운트를 새로 만들고 -1까지 내려가, waitTaskQuiescent/inflightCount가 영영 0을 못 본다
// (실행 중이 있다고 오판까지).
func (e *Engine) decInflight(taskID string) {
	if p, ok := e.inflight.Load(taskID); ok {
		atomic.AddInt64(p.(*int64), -1)
	}
}
func (e *Engine) inflightCount(taskID string) int64 {
	return atomic.LoadInt64(e.inflightCounter(taskID))
}

// ---------- deadline ----------

// taskDeadline returns the task's absolute deadline (unix). Prefers the in-process
// map (stamped this session); falls back to the DB-loaded value (restart), seeding
// the map. 0 = no timeout / not yet stamped.
func (e *Engine) taskDeadline(t *Task) int64 {
	if v, ok := e.deadline.Load(t.ID); ok {
		return v.(int64)
	}
	deadlineAt := t.lifecycleSnapshot().DeadlineAt
	if deadlineAt > 0 {
		e.deadline.Store(t.ID, deadlineAt)
		return deadlineAt
	}
	return 0
}

// resetTerminalRevival clears per-run state after PostgreSQL has atomically
// committed <terminal status> -> running and reset first_run_at/deadline_at.
// The configured TimeoutSeconds remains on Task, so the next real Planner/Worker
// run stamps a fresh full budget. coordStarted is reset because the coordinator
// that settled the previous run has already completed (or is in its final return
// path) — a revived task must get a live coordinator again, otherwise its new
// deadline would never be enforced.
//
// Covers every terminal status (timeout / done / failed), not just timeout:
// reviving a "done" task hours after its original deadline used to leave an
// expired deadline_at behind, and the restarted coordinator settled the revived
// task within seconds — silently swallowing the human follow-up intent (task 13,
// 2026-11-05: follow-up #7470 created 16:36:16, final wrap-up round 16:36:17).
func (e *Engine) resetTerminalRevival(taskID string) {
	e.settling.Delete(taskID)
	e.deadline.Delete(taskID)
	e.stamped.Delete(taskID)
	e.coordStarted.Delete(taskID)
	// plannerRound는 프로세스 내 누적 카운터. 부활한 작업에서 0으로 안 돌리면 auto_finish_max_rounds가
	// 부활 첫 라운드에 바로 다시 발동해 사람의 후속을 즉시 거둔다.
	e.plannerRound.Delete(taskID)
	// 라운드 예산도 마찬가지(7차 A14): 지난 생애의 「산출이 있으면 연장」으로 모은 한도를 부활한 새 생애가
	// 물려받으면 안 된다. 아니면 부활 작업이 사용자가 승인 안 한 예산을 더 돈다.
	e.roundsBudget.Delete(taskID)
	// task_progress.round_no는 지난 생애의 계획 라운드 번호: 부활 뒤 메모리 카운트는 1부터라, 함께 0으로
	// 안 돌리면 RecordTaskProgress의 round_no<=옛값 가드가 idle_rounds를 0에 묶어 auto_idle/auto_coverage가
	// 부활 작업에서 옛 예산 한 주기 내내 조용히 무효가 된다.
	if err := e.m.pg.ResetPlannerRoundForRevival(taskID); err != nil {
		log.Printf("[revival] task %s planner round 재설정 실패: %v", taskID, err)
	}
}

// stampFirstRun records first_run_at + deadline_at on the FIRST real run (LLM ready)
// of a timeout task, once per process. No-op when the task has no timeout.
func (e *Engine) stampFirstRun(t *Task) {
	if t.TimeoutSeconds <= 0 {
		return
	}
	if _, loaded := e.stamped.LoadOrStore(t.ID, true); loaded {
		return
	}
	dl, err := e.m.StampTaskFirstRun(t.ID)
	if err != nil {
		log.Printf("[deadline] task %s first_run 도장 실패: %v", t.ID, err)
		e.stamped.Delete(t.ID) // 다음 재시도 허용
		return
	}
	if dl > 0 {
		e.deadline.Store(t.ID, dl)
		log.Printf("[deadline] task %s 첫 실행, 마감 %s", t.ID, time.Unix(dl, 0).Format("2006-01-02 15:04:05"))
	}
}

// clockCtx layers the task's TaskClock (absolute deadline) onto a run's context so
// worker/planner can clamp their wall-clock budget and pick per-run vs task-timeout
// wrap-up words. final marks the coordinator-driven terminal planner round.
func (e *Engine) clockCtx(base context.Context, t *Task, final bool, reason string) context.Context {
	dl := e.taskDeadline(t)
	if dl <= 0 && !final {
		return base // no timeout → unchanged behavior
	}
	return agent.WithTaskClock(base, agent.TaskClock{DeadlineUnix: dl, Final: final, FinalReason: reason, TotalSeconds: t.TimeoutSeconds})
}

// ---------- 조정기 ----------

// startDeadlineCoordinator launches the per-task deadline timer once (idempotent).
// Called from Run() and from the restart reload path, so non-active timeout tasks
// still get settled after their deadline even without live planner/worker loops.
func (e *Engine) startDeadlineCoordinator(ctx context.Context, t *Task) {
	if t == nil || t.TimeoutSeconds <= 0 {
		return
	}
	e.deleteMu.RLock()
	if e.IsDeleting(t.ID) {
		e.deleteMu.RUnlock()
		return
	}
	if _, loaded := e.coordStarted.LoadOrStore(t.ID, true); loaded {
		e.deleteMu.RUnlock()
		return
	}
	rt := e.registerTaskRoutines(ctx, t.ID, 1)
	e.deleteMu.RUnlock()
	if rt == nil {
		e.coordStarted.Delete(t.ID)
		return
	}
	runTaskRoutine(rt, func(loopCtx context.Context) { e.deadlineCoordinator(loopCtx, t) })
}

// deadlineCoordinator waits until the task's absolute deadline, then runs the settle
// sequence. Absolute wall-clock: it keeps counting through pauses.
func (e *Engine) deadlineCoordinator(ctx context.Context, t *Task) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		if isTerminalStatus(e.m.TaskStatus(t.ID)) {
			return // already finished (goals met / failed) — nothing to time out
		}
		dl := e.taskDeadline(t)
		if dl <= 0 {
			if sleepCtx(ctx, deadlinePollInterval) { // not yet stamped (task hasn't really run)
				return
			}
			continue
		}
		if remaining := time.Until(time.Unix(dl, 0)); remaining > 0 {
			nap := remaining
			if nap > deadlineMaxSleep {
				nap = deadlineMaxSleep
			}
			if sleepCtx(ctx, nap) {
				return
			}
			continue
		}
		e.settleTask(ctx, t)
		return
	}
}

// taskGoalProgress는 이 작업 목표의 달성 수와 총수를 반환(목표 없으면 0/0, 증명 불필요로 봄).
func taskGoalProgress(t *Task) (met, total int) {
	if t == nil || t.Store == nil {
		return 0, 0
	}
	goals, err := t.Store.ListByKind(db.KindGoal, 1000)
	if err != nil {
		return 0, 0
	}
	for _, g := range goals {
		total++
		if g.State == "met" {
			met++
		}
	}
	return met, total
}

// settleTerminalStatus는 마무리 종료 상태를 계산.
//
// 의미: 목표가 있는 작업은 **DB의 달성 현황**이 기준 — 목표가 모두 met여야 done.
// met 아닌 목표가 있으면(state=abandoned는 미달성으로 계산) 마무리 원인이 무엇이든(타임아웃 / 자동
// 헛돌기 / 커버리지 / 라운드 상한) 종료 상태는 timeout — UI가 이에 따라 「미완료」를 표시하며 반만 한
// 작업을 완료로 표시하지 않는다. 목표 없는 작업(totalGoals==0)은 옛 의미 유지: 종국 planner 라운드가 판정.
//
// finalRoundMet(종국 planner 라운드의 반환값)을 안 믿는 이유: goal의 met는 prove_goal만 쓰며 항목별 증거로
// 남은 기정사실이고 되돌리는 도구가 없다. finalRoundMet는 「종국 라운드가 증명 도구를 또 불렀는지」일 뿐.
// 목표가 이미 모두 met면 종국 라운드에 증명할 대상이 없어 planner는 보통 「더 증명할 것 없음」이라 답하고,
// 이때 finalRoundMet=false는 어떤 반대 증거도 아니므로 성립한 달성을 부정하면 안 된다.
func settleTerminalStatus(metGoals, totalGoals int, reason string, finalRoundMet bool) string {
	if totalGoals > 0 {
		if metGoals >= totalGoals {
			return "done"
		}
		return "timeout"
	}
	if reason == "timeout" && !finalRoundMet {
		return "timeout"
	}
	// 예산 소진은 목표가 없어도 「미완료」로 timeout 저장 — 예산 중단이 done으로 보이지 않게.
	if reason == "budget" && !finalRoundMet {
		return "timeout"
	}
	// 수동 종료는 「미완료」로 timeout 저장(예산과 같은 기준), done으로 보이지 않게.
	if reason == "manual_finish" && !finalRoundMet {
		return "timeout"
	}
	return "done"
}

// settleTask runs the ordered settle sequence once (§4 steps ①–⑥).
func (e *Engine) settleTask(ctx context.Context, t *Task) {
	e.settleTaskWithReason(ctx, t, "timeout", "작업 타임아웃 상한 도달")
}

// ManualFinishTask는 운영자가 작업을 명시적으로 종료(자율 추진 중 목표가 외부 조건에 영구히 막힌 경우 포함).
// 목표 미달성이면 기존 종료 상태 기준대로 timeout(화면 「미완료·중지됨」)이며 goal met를 꾸며내지 않음.
// autopilot + deadline 없는 작업이 외부 조건에 영구히 막힐 때의 무한 루프 수정: planner는 수동 마무리에 따라
// 의도를 더 안 보내지만 autopilot 감시견이 매 라운드 깨운다. settle은 백그라운드 실행(실행 중 worker drain 필요),
// 호출은 바로 반환하며 작업 상태를 폴링. (내부판 v0.12.66 장점, 4차 P1)
func (e *Engine) ManualFinishTask(taskID, detail string) error {
	if e == nil || e.m == nil {
		return fmt.Errorf("엔진을 사용할 수 없습니다")
	}
	t, ok := e.m.Task(taskID)
	if !ok || t == nil {
		return fmt.Errorf("작업이 없습니다")
	}
	if isTerminalStatus(t.lifecycleSnapshot().Status) {
		return fmt.Errorf("작업이 이미 종료 상태라 끝낼 필요가 없습니다")
	}
	detail = strings.TrimSpace(detail)
	if detail == "" {
		detail = "수동으로 작업 종료"
	}
	go e.settleTaskWithReason(context.Background(), t, "manual_finish", detail)
	return nil
}

// settleTaskWithReason은 통일된 마무리 입구. reason:
//   - timeout      작업 절대 deadline(종료 상태는 목표 달성 현황: 모두 met→done, 아니면 timeout.
//     목표 없는 작업은 종국 라운드가 판정)
//   - goal_met     planner가 목표 달성을 명확히 판정 + 실행 중 의도 없음(종국 라운드 없이 바로 done)
//   - auto_idle / auto_coverage / auto_rounds 프로그램 자동 마무리(종료 상태는 마찬가지로 목표 달성 현황)
func (e *Engine) settleTaskWithReason(ctx context.Context, t *Task, reason, detail string) {
	if !e.markSettling(t.ID, reason) {
		return
	}
	t.clearSettle()
	label := reason
	switch reason {
	case "timeout":
		label = "타임아웃 상한 도달"
	case "goal_met":
		label = "planner가 목표 달성을 판정하고 실행 중 의도가 없음"
	case "auto_idle", "auto_coverage", "auto_rounds":
		label = "자동 마무리: " + detail
	case "budget":
		label = "작업 예산 소진: " + detail
	case "manual_finish":
		label = "수동으로 작업 종료"
	}
	log.Printf("[settle] task %s 마무리 진입(%s)", t.ID, label)
	if reason != "timeout" {
		summary := fmt.Sprintf("자동 마무리: %s", detail)
		if reason == "manual_finish" {
			summary = "수동으로 작업 종료: " + detail
		}
		e.emitActivity(t, db.Activity{Worker: "system", Kind: "text",
			Summary: summary})
	}
	// ④ 실행 중 worker/planner drain 대기(실행 중 run은 조여진 MaxDuration으로 스스로 마무리).
	// grace를 넘어도 안 비면 → 해당 작업 exec ctx 강제 cancel(settling 인식 분기가 올바로 분류).
	// 타임아웃이 아닌 마무리: 실행 중 worker에는 의지할 자체 마무리 단계가 없어, 먼저 「기록만 하고 끝내기」에
	// 들임(7차 A1, engine_settle.go 참조). markSettling 뒤에 둬야 함: 원인 코드가 등록됐고, 여기보다 늦게
	// 시작한 work는 runIntent가 settling을 재확인해 스스로 켬.
	if wrapsRunningWorkers(reason) {
		if n := e.beginWorkerWrapUp(t, reason); n > 0 {
			log.Printf("[settle] task %s 실행 중 worker %d개에 마무리 기록 통지함", t.ID, n)
		}
	}
	hardStop := time.Now().Add(settleDrainGrace)
	for e.inflightCount(t.ID) > 0 {
		if time.Now().After(hardStop) {
			log.Printf("[settle] task %s drain 타임아웃(%s), 실행 중 run 강제 취소", t.ID, settleDrainGrace)
			e.cancelExec(t.ID, agent.AbortSettleDrainTimeout)
			_ = sleepCtx(ctx, 3*time.Second) // worker 분기에 저장/분류할 시간을 조금 줌
			break
		}
		if sleepCtx(ctx, 500*time.Millisecond) {
			return // 엔진 전체 종료
		}
	}

	// ⑤ 종국 planner 라운드. goal_met는 planner의 최종 판정이라 더 안 돌림.
	// timeout은 타임아웃 마무리 문구, 자동 마무리는 「전략에 따른 마무리」 문구.
	met := reason == "goal_met"
	// 예산 마무리는 종국 planner를 안 돌림: 한 라운드 더 돌면 예산만 태우고 목표 판정은 무의미.
	if reason != "goal_met" && reason != "budget" && reason != "manual_finish" {
		met = e.runFinalPlannerRound(ctx, t, reason)
	}
	if !e.beginTaskOperation(t.ID) {
		// 삭제 장벽/동시 작업이 종료 상태 저장을 막음. settling은 이미 켜져(planner/worker 모두 멈춤) 안 지우면,
		// 삭제 abort가 롤백한 뒤 작업이 settling에 영구히 갇힌다: planner는 라운드마다 바로 return, worker는 헛돌고,
		// deadline 조정기는 이미 나가 프로세스 재시작뿐. 지우면 다음 라운드에 다시 마무리할 수 있다.
		e.settling.Delete(t.ID)
		t.requestSettle(reason, detail) // 삭제 롤백 뒤 다음 라운드가 마무리를 계속하므로 트리거를 잃으면 안 됨
		log.Printf("[settle] task %s 종료 상태 기록 시 삭제 배리어에 막힘, settling을 지우고 재시도 대기", t.ID)
		return
	}
	defer e.decInflight(t.ID)

	// ⑤′ 종료 상태 저장 전에 보고서 없는 취약점을 지목(종국 뒤에는 worker를 안 보내 사람이 채우라고 안내만 가능).
	e.warnFindingsWithoutReport(t)

	// ⑥ 종료 상태 확정(가드 포함): 목표가 있으면 DB의 달성 현황 기준(settleTerminalStatus 참조).
	// 레드팀판 v0.6.31에서 내려옴: 자동 마무리(idle/coverage/라운드)와 goal_met는 목표 미달성이면 모두 timeout,
	// 화면은 「미완료·중지됨」 표시 — 옛 「자동 마무리는 모두 done」이 「일부만 했는데 완료 표시」의 원인.
	// 원인 코드는 종료 상태와 함께 저장(7차 A10): 프런트엔드가 「사람 중지/라운드 상한/예산 소진」을 진짜 타임아웃과 구분.
	metGoals, totalGoals := taskGoalProgress(t)
	status := settleTerminalStatus(metGoals, totalGoals, reason, met)
	if status == "timeout" && metGoals < totalGoals {
		log.Printf("[settle] task %s 목표가 전부 달성되지 않음(%d/%d), 종료 상태를 done이 아닌 timeout(미완료)으로 기록", t.ID, metGoals, totalGoals)
	}
	won, err := e.m.SetTaskStatusGuardedReason(t.ID, status, reason)
	switch {
	case err != nil:
		// 종료 상태 DB 쓰기 실패: settling을 지우고 다시 등록해 작업이 마무리 중에 영구히 갇히지 않게.
		e.settling.Delete(t.ID)
		t.requestSettle(reason, detail)
		log.Printf("[settle] task %s 종료 상태 기록 실패(재시도 예약): %v", t.ID, err)
	case won:
		log.Printf("[settle] task %s 마무리 완료, 종료 상태=%s(%s)", t.ID, status, label)
		// 작업이 종료 상태가 되면 백그라운드 작업이 대상을 계속 치면 안 됨(승인 창 종료).
		if n := agent.KillJobsForTaskDir(filepath.Join(e.m.dir, "tasks", t.ID)); n > 0 {
			log.Printf("[settle] task %s 마무리 시 백그라운드 작업 %d개 정리", t.ID, n)
		}
		e.emitActivity(t, db.Activity{Worker: "system", Kind: "text",
			Summary: fmt.Sprintf("작업 마무리 완료: %s; 종료 상태 %s", label, status)})
		// 종료 상태 진입 시 settling 즉시 해제(미해제 시 reopen에서 409 '작업 마무리 중' 영구 발생 방지)
		e.settling.Delete(t.ID)
	default:
		log.Printf("[settle] task %s 마무리 시 이미 종료 상태, 기존 상태 유지", t.ID)
		e.settling.Delete(t.ID)
	}
}

// runFinalPlannerRound drives exactly ONE terminal planner round with the
// task-timeout planner words (final goal judgment; no new intents). Waits for the
// LLM to be ready (bounded by ctx) so a completable task isn't mis-judged timeout.
func (e *Engine) runFinalPlannerRound(ctx context.Context, t *Task, reason string) (met bool) {
	if e.IsDeleting(t.ID) {
		return false
	}
	planner, _ := e.snapshotFor(t)
	waitDeadline := time.Now().Add(90 * time.Second)
	for planner == nil {
		if time.Now().After(waitDeadline) {
			// LLM 체인을 못 쓸 때(provider 비활성/할당량 소진) 무한정 기다릴 수 없다: 작업이 settling에 영원히 머문다
			// (worker는 의도를 안 받고 planner는 깨움을 버리고 종료 상태를 못 씀). 「종국 판정 불가」로 처리해
			// 호출 측이 goal 실제 달성 현황으로 timeout/done을 저장.
			log.Printf("[settle] task %s 최종 planner 대기가 90s를 초과(LLM 사용 불가?), 최종 판정 건너뜀", t.ID)
			return false
		}
		if sleepCtx(ctx, deadlinePollInterval) {
			return false
		}
		if isTerminalStatus(e.m.TaskStatus(t.ID)) {
			return false
		}
		if e.IsDeleting(t.ID) {
			return false
		}
		planner, _ = e.snapshotFor(t)
	}
	// 독립 ctx(execCancel에 안 걸어 pause/강제 cancel이 이 마지막 라운드를 끊지 않게), Final로 마무리 문구 주입:
	// timeout은 작업 타임아웃 문구, 자동 마무리는 「전략에 따른 종료」 문구.
	fctx := e.clockCtx(ctx, t, true, reason)
	fctx = intercept.WithAutopilot(fctx, t.AutopilotEnabled) // 자율 추진 프롬프트 꼬리(settle 라운드)
	if !e.beginTaskOperation(t.ID) {
		return false
	}
	defer e.decInflight(t.ID)
	emit := func(r db.Activity) { e.emitActivity(t, r) }
	summary := fmt.Sprintf("작업 타임아웃 마무리·최종 판정(%d번째 라운드)", e.nextPlannerRound(t.ID))
	if reason != "timeout" {
		summary = fmt.Sprintf("자동 마무리·최종 판정(%d번째 라운드, 원인 %s)", e.nextPlannerRound(t.ID), reason)
	}
	e.emitActivity(t, db.Activity{Worker: "planner", Kind: "round", Summary: summary})
	tTaskID, _ := strconv.ParseInt(t.ID, 10, 64)
	e.BeginLLMCall(t.ID)
	// 종국 라운드도 일반 계획 라운드와 같은 벽시계 가드: fctx는 deadline 없는 server 루트 ctx인데 settleTask는
	// 이 단계를 기다려 종료 상태를 저장 — Plan이 멈추면(업스트림 반열림 연결/compactor 자기 데드락, 둘 다 운영에서
	// 일어난 사고) 작업이 settling에 영원히 머문다. 타임아웃 = 「미달성」으로 반환해 정상 타임아웃 마무리를 따르며,
	// 멈춘 goroutine 누수는 두 해악 중 가벼운 쪽.
	roundCtx, roundCancel := context.WithTimeout(fctx, plannerRoundLimit())
	defer roundCancel()
	res := runPlannerRound(roundCtx, func(pctx context.Context) (bool, string, error) {
		return planner.Plan(pctx, tTaskID, e.m.assets, t.Store, t.Goal, t.drainTriggers(), emit)
	})
	e.EndLLMCall(t.ID)
	if res.err != nil && roundCtx.Err() != nil {
		log.Printf("[deadline] task %s 최종 계획 타임아웃(%s), 미달성으로 보고 마무리 계속", t.ID, plannerRoundLimit())
		return false
	}
	if res.err != nil {
		log.Printf("[deadline] task %s 최종 계획 오류: %v", t.ID, res.err)
	} else if res.met {
		log.Printf("[deadline] task %s 최종 판정 목표 달성: %s", t.ID, res.reason)
	}
	return res.met
}
