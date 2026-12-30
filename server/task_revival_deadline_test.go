package server

import (
	"testing"
	"time"
)

// TestTerminalRevivalResetsDeadline은 작업 13(2026-11-05) 장애의 회귀 테스트다:
//
// 재현: 작업이 11-04에 「목표 전체 달성」으로 done이 되었지만 first_run_at/deadline_at이
// 11-04의 8시간 예산에 남아 있었다. 11-05에 사람이 「취약점 심화」 후속 의도를 제출하자 admitTask가
// done을 running으로 복구했으나, 기존 코드는 timeout 복구 시에만 시계를 초기화했기 때문에 복구된 coordinator가
// 만료된 deadline을 읽고 1초 뒤 다시 마무리(종료 라운드 「새 의도를 더 생성하지 말 것」)해
// 수동 의도가 조용히 삼켜지고 작업이 timeout으로 끝났다.
//
// 수정 후: 모든 종료 상태(done/failed/timeout) 복구 시 first_run_at/deadline_at을 초기화하고,
// Engine per-run 게이트(settling/deadline/stamped/coordStarted)와 잔류 중인
// 보류 마무리 요청을 지운다. 다음 실제 실행 시 전체 예산을 새로 스탬프한다.
func TestTerminalRevivalResetsDeadline(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer m.Close()
	defer restoreConcurrencySetting(t, m)()
	// 동시성 제한 해제: 복구 시 FIFO에 넣지 않고 즉시 시작한다(이 테스트는 시계/게이트 초기화만 검증).
	if err := m.SetConcurrency(false, 0); err != nil {
		t.Fatal(err)
	}

	task, err := m.CreateTask("terminal revival deadline regression", "follow-up must get a fresh budget", nil, 3600, 0)
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	defer func() { _, _ = m.DeleteTask(task.ID, DeleteTaskOptions{}) }()

	// 장애 전 상태 모사: 이미 실행(스탬프 완료)되었고 목표 전체 달성으로 done이 되었으며 deadline이 이미 만료됨.
	if _, err := m.StampTaskFirstRun(task.ID); err != nil {
		t.Fatalf("initial stamp: %v", err)
	}
	// 종료 상태는 정식 경로(DB+메모리 동기화)로 전환하고 시계를 만료된 값으로 변경한다.
	if err := m.SetTaskStatus(task.ID, "done"); err != nil {
		t.Fatalf("mark done: %v", err)
	}
	expiredFirst := time.Now().Add(-26 * time.Hour)
	expiredDeadline := time.Now().Add(-18 * time.Hour)
	if _, err := m.pg.Exec(
		`UPDATE tasks SET first_run_at=$2, deadline_at=$3 WHERE id=$1`,
		task.ID, expiredFirst, expiredDeadline); err != nil {
		t.Fatalf("seed expired clocks: %v", err)
	}

	// 이전 라운드가 Engine 메모리에 남긴 잔류 상태: deadline 맵, 최초 스탬프, 코디네이터 플래그,
	// 보류 마무리 요청 — 장애 당일 이 네 가지 모두 복구 직후 재마무리를 유발했다.
	s := newAdmissionTestServer(m, nil)
	s.engine.deadline.Store(task.ID, expiredDeadline.Unix())
	s.engine.stamped.Store(task.ID, true)
	s.engine.coordStarted.Store(task.ID, true)
	s.engine.settling.Store(task.ID, true)
	task.requestSettle("auto_idle", "stale settle from the previous life")

	// UI 「취약점 심화」와 동일한 진입점 사용: admitTask(resume).
	queued, err := s.admitTask(task, "resume")
	if err != nil {
		t.Fatalf("admit revived task: %v", err)
	}
	if queued {
		t.Fatal("revived task should start immediately with concurrency disabled")
	}

	// DB: 두 시계 모두 초기화되어야 하며 상태는 running이다.
	var status string
	var firstNull, deadlineNull bool
	if err := m.pg.QueryRow(
		`SELECT status, first_run_at IS NULL, deadline_at IS NULL FROM tasks WHERE id=$1`,
		task.ID).Scan(&status, &firstNull, &deadlineNull); err != nil {
		t.Fatalf("read back task: %v", err)
	}
	if status != "running" {
		t.Fatalf("status = %q, want running", status)
	}
	if !firstNull || !deadlineNull {
		t.Fatalf("terminal revival must clear clocks: first_run_at null=%v deadline_at null=%v", firstNull, deadlineNull)
	}

	// 메모리 상태 동기화: deadline 코디네이터가 lifecycleSnapshot을 읽으므로 반드시 함께 초기화되어야 한다.
	state := task.lifecycleSnapshot()
	if state.Status != "running" {
		t.Fatalf("memory status = %q, want running", state.Status)
	}
	if state.FirstRunAt != 0 || state.DeadlineAt != 0 {
		t.Fatalf("memory clocks not reset: FirstRunAt=%d DeadlineAt=%d", state.FirstRunAt, state.DeadlineAt)
	}

	// Engine 게이트: 네 가지 잔류 상태를 모두 지워야 한다. 그렇지 않으면 복구된 작업이 이전 deadline/settling에 걸려 멈춘다.
	if s.engine.isSettling(task.ID) {
		t.Fatal("revival retained the stale settling gate")
	}
	if _, ok := s.engine.deadline.Load(task.ID); ok {
		t.Fatal("revival retained the stale in-memory deadline")
	}
	if _, ok := s.engine.stamped.Load(task.ID); ok {
		t.Fatal("revival retained the stale first-run stamp")
	}
	// 새 계획/실행이 시작되면 코디네이터가 재등록된다. 여기서는 이전 플래그가 지워졌는지만 보장한다.
	if reason, _ := task.peekSettle(); reason != "" {
		t.Fatalf("revival retained stale pending settle %q", reason)
	}

	// 다시 스탬프하면 이전 deadline을 이어받지 않고 「현재 시각 기준」의 새 예산을 받아야 한다.
	dl, err := m.StampTaskFirstRun(task.ID)
	if err != nil {
		t.Fatalf("re-stamp first run: %v", err)
	}
	if dl <= 0 {
		t.Fatal("stamp returned no deadline for a task with timeout_seconds=3600")
	}
	if dl < time.Now().Add(50*time.Minute).Unix() {
		t.Fatalf("fresh deadline %d looks stale (expected ≈ now+1h)", dl)
	}
}
