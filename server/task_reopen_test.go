package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JaewonB37/Artex-Strike/db"
)

// ── 배치 7 A10: 종료 원인 DB 저장 ────────────────────────────────────────────────────
// 미완료 마무리(수동 중지/라운드 상한/예산 소진)는 이전까지 모두 timeout으로 통일되어 프런트엔드에서
// 「시간 초과됨」으로만 표시되었다. terminal_reason 컬럼에 실제 원인을 영속화하여 프런트엔드가 원인별로 표시한다.

func newReopenTestServer(t *testing.T) (*Server, *Manager) {
	t.Helper()
	m, err := NewManager(tempDir(t), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	td := tempDir(t)
	s := New(context.Background(), m, td, td, td)
	return s, m
}

func TestSetTerminalStatusGuardedRecordsReason(t *testing.T) {
	_, m := newReopenTestServer(t)
	pg := m.PG()
	task, err := pg.CreateTask("terminal reason test", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pg.DeleteTask(task.ID) }()

	won, err := pg.SetTerminalStatusGuardedWithReason(task.ID, "timeout", "manual_finish")
	if err != nil || !won {
		t.Fatalf("guarded terminal write failed: won=%v err=%v", won, err)
	}
	got, err := pg.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "timeout" || got.TerminalReason != "manual_finish" {
		t.Fatalf("status=%s terminal_reason=%q，想要 timeout/manual_finish", got.Status, got.TerminalReason)
	}
	// 두 번째 쓰기는 반영되지 않는다: 종료 원인은 첫 번째 기록자의 값을 유지한다.
	if won2, _ := pg.SetTerminalStatusGuardedWithReason(task.ID, "done", "goal_met"); won2 {
		t.Fatal("第二个终态写者不应赢")
	}
	got2, _ := pg.GetTask(task.ID)
	if got2.Status != "timeout" || got2.TerminalReason != "manual_finish" {
		t.Fatalf("first writer must keep its verdict: status=%s reason=%q", got2.Status, got2.TerminalReason)
	}
	// 비종료 상태로 복구할 때 원인을 지운다: 다음 마무리 시 새로 기록된다.
	if err := pg.SetStatus(task.ID, "paused"); err != nil {
		t.Fatal(err)
	}
	got3, _ := pg.GetTask(task.ID)
	if got3.TerminalReason != "" {
		t.Fatalf("非终态 SetStatus 必须清掉 terminal_reason，got %q", got3.TerminalReason)
	}
}

func TestSetTerminalStatusGuardedWithReasonRejectsUnknown(t *testing.T) {
	_, m := newReopenTestServer(t)
	pg := m.PG()
	task, err := pg.CreateTask("terminal reason unknown", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pg.DeleteTask(task.ID) }()

	if _, err := pg.SetTerminalStatusGuardedWithReason(task.ID, "timeout", "definitely-not-a-reason"); err == nil {
		t.Fatal("未知收尾原因码必须被拒绝（防任意文本灌进列）")
	}
	// 빈 원인은 기존 시그니처와 호환된다.
	if _, err := pg.SetTerminalStatusGuardedWithReason(task.ID, "timeout", ""); err != nil {
		t.Fatalf("空原因应回退旧行为: %v", err)
	}
	if err := pg.IncrementReopenCount(task.ID); err != nil {
		t.Fatal(err)
	}
	if err := pg.IncrementReopenCount(task.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := pg.GetTask(task.ID)
	if got.ReopenCount != 2 {
		t.Fatalf("reopen_count=%d want 2", got.ReopenCount)
	}
}

// ── 배치 7 A11: 종료 작업 복구 재실행(reopen, 진행 상황 유지) ────────────────────────────────
// resume은 paused만 허용하고 rerun은 실행 산출물을 지운다. reopen은 세 번째 경로다: 종료 상태→running,
// 취약점/사실/자산 유지, settling 메모리 상태 초기화, 예산 재설정은 admitTask(resume)에 위임한다.

func TestReopenTaskRouteRevivesTerminalTask(t *testing.T) {
	s, m := newReopenTestServer(t)
	task, err := m.CreateTaskWithOptions("reopen http", "goal", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.DeleteTask(task.ID, DeleteTaskOptions{}) }()
	taskID := mustTaskID(t, task.ID)

	// 종료 상태로 전환(「시간 초과됨으로 표시된」 작업 모사). Guarded 쓰기는 메모리 미러를 동기화하므로
	// lifecycle 스냅샷에서 바로 확인할 수 있다.
	if _, err := m.SetTaskStatusGuarded(task.ID, "timeout"); err != nil {
		t.Fatalf("terminal write: %v", err)
	}
	cur, _ := m.Task(task.ID)
	if cur == nil || !isTerminalStatus(cur.lifecycleSnapshot().Status) {
		t.Fatalf("precondition: task should be terminal, got %+v", cur)
	}

	call := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/tasks/x/reopen", strings.NewReader(body))
		req.SetPathValue("id", i64s(taskID))
		rec := httptest.NewRecorder()
		s.reopenTask(rec, req)
		return rec
	}

	// confirm 미포함 → 400(복구 재실행은 예산을 재설정하고 할당량을 계속 소모하므로 명시적 확인 필요).
	if rec := call(`{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("reopen without confirm status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 존재하지 않는 작업 → 404.
	req404 := httptest.NewRequest(http.MethodPost, "/api/tasks/x/reopen", strings.NewReader(`{}`))
	req404.SetPathValue("id", "999999999")
	rec404 := httptest.NewRecorder()
	s.reopenTask(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("reopen missing task status=%d body=%s", rec404.Code, rec404.Body.String())
	}
	// confirm 포함 → 200 및 작업이 running으로 복귀.
	rec := call(`{"confirm":true}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("reopen status=%d body=%s", rec.Code, rec.Body.String())
	}
	got, _ := m.Task(task.ID)
	if got == nil || got.lifecycleSnapshot().Status != "running" {
		t.Fatalf("task should be running after reopen: %+v", got)
	}
	// reopen 횟수 DB 기록.
	dbTask, err := m.PG().GetTask(taskID)
	if err != nil {
		t.Fatal(err)
	}
	if dbTask.ReopenCount != 1 {
		t.Fatalf("reopen_count=%d want 1", dbTask.ReopenCount)
	}
	// 다시 실행 → 이미 비종료 상태 → 409.
	if rec := call(`{"confirm":true}`); rec.Code != http.StatusConflict {
		t.Fatalf("reopen of non-terminal status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestReopenKeepsFindingsAndResetsProgress(t *testing.T) {
	s, m := newReopenTestServer(t)
	task, err := m.CreateTaskWithOptions("reopen keeps work", "goal", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = m.DeleteTask(task.ID, DeleteTaskOptions{}) }()
	taskID := mustTaskID(t, task.ID)

	// finding 하나 기록(마무리 단계에서 이미 산출된 성과 모사).
	fid, err := m.PG().AddFinding(taskID, 0, "reopen", "清理保留测试", "high", "s", "e", "w", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetTaskStatusGuarded(task.ID, "timeout"); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/tasks/x/reopen", strings.NewReader(`{"confirm":true}`))
	req.SetPathValue("id", i64s(taskID))
	rec := httptest.NewRecorder()
	s.reopenTask(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reopen status=%d body=%s", rec.Code, rec.Body.String())
	}

	// finding 유지 — reopen은 절대로 성과를 지워서는 안 된다.
	f, err := m.PG().GetFinding(fid)
	if err != nil || f == nil {
		t.Fatalf("finding must survive reopen: %v", err)
	}
	// 상태가 실제로 running으로 돌아왔고 completed_at이 비워졌다.
	got, err := m.PG().GetTask(taskID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" || got.CompletedAt != nil {
		t.Fatalf("after reopen status=%s completed_at=%v", got.Status, got.CompletedAt)
	}
}
