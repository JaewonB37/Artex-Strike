package server

// issue #110: 시간 초과 작업을 다시 시작할 수 없어 이전 작업과 연결된 새 작업을 만들어야 했다.
// 이 파일은 POST /api/tasks/{id}/restart의 왕복 동작을 검증한다:
//   - timeout 작업 재시작 성공(상태/시계/보류 플래그 초기화, 설명과 fact에 재시작 이력 기록)
//   - 잔류 running 의도를 open으로 초기화
//   - 재시작 후 Engine 루프와 deadline 코디네이터 재등록(engine.Run 적용)
//   - 비 timeout 상태 거부(멱등성: 중복 클릭 시 부작용 없음)
//   - done 작업은 영향 없음(기본 동작 변화 없음)

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JaewonB37/Artex-Strike/db"
)

func restartRequest(s *Server, taskID string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/tasks/"+taskID+"/restart", nil)
	req.SetPathValue("id", taskID)
	rec := httptest.NewRecorder()
	s.restartTask(rec, req)
	return rec
}

// mustSeedTimeoutTask는 「실행됨, 스탬프 완료, 시간 초과로 종료됨」 작업 상태를 구성한다:
// 예산 스탬프 → 7라운드 진행 기록 → running 의도 하나 유지 → timeout 종료 상태 전환.
func mustSeedTimeoutTask(t *testing.T, m *Manager, timeoutSeconds int) *Task {
	t.Helper()
	task, err := m.CreateTask("timeout restart roundtrip", "continue where the previous life stopped", nil, timeoutSeconds, 0)
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if _, err := m.StampTaskFirstRun(task.ID); err != nil {
		t.Fatalf("stamp first run: %v", err)
	}
	if _, err := m.pg.RecordTaskProgress(task.ID, 7, 3, 1, 2); err != nil {
		t.Fatalf("record progress: %v", err)
	}
	intentID, err := task.Store.AddIntent(map[string]any{"summary": "stuck by settle"}, 1, nil, "planner")
	if err != nil {
		t.Fatalf("add intent: %v", err)
	}
	if err := task.Store.SetIntentState(intentID, "running"); err != nil {
		t.Fatalf("mark intent running: %v", err)
	}
	if err := m.SetTaskStatus(task.ID, "timeout"); err != nil {
		t.Fatalf("mark timeout: %v", err)
	}
	t.Cleanup(func() { _, _ = m.DeleteTask(task.ID, DeleteTaskOptions{}) })
	return task
}

func TestRestartTimeoutTaskRoundTrip(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer m.Close()
	defer restoreConcurrencySetting(t, m)()
	if err := m.SetConcurrency(false, defaultConcurrencyLimit); err != nil {
		t.Fatal(err)
	}

	task := mustSeedTimeoutTask(t, m, 120)
	s := newAdmissionTestServer(m, nil)
	// 이전 실행이 남긴 Engine 잔류 상태 모사: 마무리 게이트, 이전 deadline, 스탬프 완료, 코디네이터 플래그.
	s.engine.settling.Store(task.ID, true)
	s.engine.deadline.Store(task.ID, task.lifecycleSnapshot().DeadlineAt)
	s.engine.stamped.Store(task.ID, true)
	s.engine.coordStarted.Store(task.ID, true)
	task.requestSettle("timeout", "stale settle from the previous life")

	expIDBefore := task.ExpID
	rec := restartRequest(s, task.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("restart status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		ID             string `json:"id"`
		Status         string `json:"status"`
		Queued         bool   `json:"queued"`
		ResetIntents   int64  `json:"reset_intents"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ID != task.ID || payload.Status != "running" || payload.Queued {
		t.Fatalf("restart payload=%+v, want id=%s running queued=false", payload, task.ID)
	}
	if payload.ResetIntents != 1 || payload.TimeoutSeconds != 120 {
		t.Fatalf("restart payload=%+v, want reset_intents=1 timeout_seconds=120", payload)
	}

	// DB 초기화 계약: 종료 상태에서 running으로 복귀, 세 시계 초기화, 보류 플래그 전부 해제, exploration_id 유지.
	stored, err := m.pg.GetTask(mustTaskID(t, task.ID))
	if err != nil {
		t.Fatal(err)
	}
	if stored == nil {
		t.Fatal("task vanished after restart")
	}
	if stored.Status != "running" || stored.Paused || stored.Queued || stored.PeakHold {
		t.Fatalf("stored lifecycle not reset: %+v", stored)
	}
	if stored.FirstRunAt != nil || stored.DeadlineAt != nil || stored.CompletedAt != nil {
		t.Fatalf("stored clocks not cleared: first=%v deadline=%v completed=%v", stored.FirstRunAt, stored.DeadlineAt, stored.CompletedAt)
	}
	if stored.ExplorationID != expIDBefore {
		t.Fatalf("exploration changed: before=%d after=%d", expIDBefore, stored.ExplorationID)
	}
	// 시간 초과 원인 보존: 이전 예산과 완료 라운드 수를 설명에 기록한다.
	if !strings.Contains(stored.Description, "【타임아웃 재시작】") ||
		!strings.Contains(stored.Description, "7 라운드 계획") ||
		!strings.Contains(stored.Description, "timeout_seconds=120초") {
		t.Fatalf("description missing restart history: %q", stored.Description)
	}

	// 그래프 측: 재시작 fact가 작업 루트 아래에 연결되었고 exploration_id는 변하지 않는다(그래프 유지).
	foundRestartFact := false
	facts, err := task.Store.ListByKind(db.KindFact, 10000)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range facts {
		if strings.Contains(string(f.Payload), "task_restart") && strings.Contains(string(f.Payload), "타임아웃 재시작") {
			foundRestartFact = true
		}
	}
	if !foundRestartFact {
		t.Fatal("restart fact node was not written to the exploration graph")
	}

	// 잔류 의도가 open으로 초기화되어 worker가 다시 수임할 수 있다.
	node, err := task.Store.GetNode(mustIntentID(t, task, "stuck by settle"))
	if err != nil || node == nil {
		t.Fatalf("read back intent: node=%v err=%v", node, err)
	}
	if node.State != "open" {
		t.Fatalf("residual running intent not reset: state=%q", node.State)
	}

	// 메모리 상태와 Engine 게이트: 상태가 running으로 동기화되고 이전 게이트가 모두 해제되며 루프와 코디네이터가 재등록된다.
	state := task.lifecycleSnapshot()
	if state.Status != "running" || state.FirstRunAt != 0 || state.DeadlineAt != 0 || state.CompletedAt != 0 {
		t.Fatalf("memory lifecycle not reset: %+v", state)
	}
	if s.engine.isSettling(task.ID) {
		t.Fatal("restart retained the stale settling gate")
	}
	if _, ok := s.engine.deadline.Load(task.ID); ok {
		t.Fatal("restart retained the stale in-memory deadline")
	}
	if _, ok := s.engine.stamped.Load(task.ID); ok {
		t.Fatal("restart retained the stale first-run stamp")
	}
	if !s.engine.Started(task.ID) {
		t.Fatal("engine.Run was not invoked: task loops not registered")
	}
	if _, ok := s.engine.coordStarted.Load(task.ID); !ok {
		t.Fatal("restart did not re-register the deadline coordinator")
	}
	if reason, _ := task.peekSettle(); reason != "" {
		t.Fatalf("restart retained stale pending settle %q", reason)
	}
	// 다시 스탬프하면 「현재 시각 기준」의 새 예산을 받아야 한다.
	dl, err := m.StampTaskFirstRun(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if dl <= 0 {
		t.Fatalf("re-stamp returned no deadline: %d", dl)
	}

	// 멱등성: 작업이 이미 running이므로 중복 재시작은 거부되어야 하며 부작용이 없어야 한다.
	rec = restartRequest(s, task.ID)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate restart status=%d body=%s, want 409", rec.Code, rec.Body.String())
	}
}

func TestRestartRejectsNonTimeoutTask(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer m.Close()

	for _, status := range []string{"done", "failed", "running", "paused", "created"} {
		task, err := m.CreateTask(fmt.Sprintf("restart reject %s", status), "must stay untouched", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = m.DeleteTask(task.ID, DeleteTaskOptions{}) })
		if err := m.SetTaskStatus(task.ID, status); err != nil {
			t.Fatal(err)
		}
		s := newAdmissionTestServer(m, nil)
		rec := restartRequest(s, task.ID)
		if rec.Code != http.StatusConflict {
			t.Fatalf("restart %s task status=%d body=%s, want 409", status, rec.Code, rec.Body.String())
		}
		stored, err := m.pg.GetTask(mustTaskID(t, task.ID))
		if err != nil {
			t.Fatal(err)
		}
		if stored == nil || stored.Status != status {
			t.Fatalf("rejected restart mutated task %s: stored=%+v", status, stored)
		}
		if strings.Contains(stored.Description, "【타임아웃 재시작】") {
			t.Fatalf("rejected restart appended restart history to a %s task", status)
		}
	}
}

func TestRestartPreservesGraphAndFindings(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer m.Close()

	task := mustSeedTimeoutTask(t, m, 60)
	// 확인된 fact 하나(이전 실행의 산출물 모사).
	if _, err := task.Store.AddNode(db.KindFact, map[string]any{"summary": "上一年代的产出"}, 0, "confirmed", "worker", nil); err != nil {
		t.Fatal(err)
	}
	s := newAdmissionTestServer(m, nil)
	if rec := restartRequest(s, task.ID); rec.Code != http.StatusOK {
		t.Fatalf("restart status=%d body=%s", rec.Code, rec.Body.String())
	}
	facts, err := task.Store.ListByKind(db.KindFact, 10000)
	if err != nil {
		t.Fatal(err)
	}
	foundOld, foundRestart := false, false
	for _, f := range facts {
		if strings.Contains(string(f.Payload), "上一年代的产出") {
			foundOld = true
		}
		if strings.Contains(string(f.Payload), "task_restart") {
			foundRestart = true
		}
	}
	if !foundOld {
		t.Fatal("restart wiped the pre-existing exploration facts")
	}
	if !foundRestart {
		t.Fatal("restart did not append its own fact")
	}
}

// mustIntentID는 요약으로 테스트 의도의 노드 id를 찾는다.
func mustIntentID(t *testing.T, task *Task, summary string) int64 {
	t.Helper()
	intents, err := task.Store.ListByKind(db.KindIntent, 10000)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range intents {
		if strings.Contains(string(n.Payload), summary) {
			return n.ID
		}
	}
	t.Fatalf("intent with summary %q not found", summary)
	return 0
}
