package native

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/JaewonB37/Artex-Strike/c2/protocol"
	"github.com/JaewonB37/Artex-Strike/db"
)

func c2TestDB(t *testing.T) *db.DB {
	t.Helper()
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("ARTEX_PG_DSN not set")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Skipf("postgres unavailable: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

// 전체 경로(공개판 승인 의미): 등록(HMAC) → pending → poll이 작업을 못 받음 →
// 승인 → 작업 하달 → poll 수신 → 결과 회신 → 재생 거부.
func TestHTTPBeaconRoundTrip(t *testing.T) {
	d := c2TestDB(t)
	task, err := d.CreateTask("C2 原生测试", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })

	const secret = "bootstrap-secret-0123456789abcdef"
	payloadToken := randomHex(16)
	port := freeTCPPort(t)
	row := &db.C2Listener{TaskID: task.ID, Name: "c2-test", Kind: "http",
		BindHost: "127.0.0.1", Port: port, PathToken: randomHex(12), Status: "stopped"}
	if err := d.CreateC2Listener(row); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteC2Listener(row.ID) })
	if err := d.CreateC2Payload(&db.C2Payload{ListenerID: row.ID, TokenHash: tokenHash(payloadToken),
		SecretRef: 1, OS: "linux", Format: "script", CreatedBy: "test"}); err != nil {
		t.Fatal(err)
	}

	m := New(d, func(ctx context.Context, credID int64) (string, error) { return secret, nil })
	t.Cleanup(m.StopAll)
	ctx := context.Background()
	if err := m.StartHTTP(ctx, row.ID); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("http://127.0.0.1:%d/c2/%s/", port, row.PathToken)

	// --- register ---
	reg, _ := json.Marshal(map[string]any{"payload_token": payloadToken, "ts": time.Now().Unix(),
		"nonce": "n-1", "host": "lab-1", "username": "root", "os": "linux", "arch": "amd64", "pid": 42})
	req, _ := http.NewRequest(http.MethodPost, base+"register", bytes.NewReader(reg))
	req.Header.Set("X-C2-Sign", protocol.Sign([]byte(secret), reg))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var regOut struct {
		SessionID string `json:"session_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&regOut)
	resp.Body.Close()
	if resp.StatusCode != 200 || regOut.SessionID == "" {
		t.Fatalf("register: %d %+v", resp.StatusCode, regOut)
	}

	// 서명 없으면 거부해야 함.
	bad, _ := http.NewRequest(http.MethodPost, base+"register", bytes.NewReader(reg))
	if r2, err := http.DefaultClient.Do(bad); err == nil {
		if r2.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unsigned register must be 401, got %d", r2.StatusCode)
		}
		r2.Body.Close()
	}

	key, err := protocol.DeriveSessionKey([]byte(secret), row.PathToken, regOut.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := d.ListC2Sessions(task.ID, row.ID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("session row: %v %+v", err, sessions)
	}
	// 공개판 승인 경계: 등록 후 반드시 pending이며 자동으로 온라인되면 안 됨.
	if sessions[0].Status != "pending" {
		t.Fatalf("registered session must be pending, got %q", sessions[0].Status)
	}
	// pending 세션은 작업 하달 불가.
	if _, err := m.EnqueueTask(ctx, sessions[0].ID, "id", "approved"); err == nil {
		t.Fatal("enqueue to a pending session must fail")
	}
	// 관리자 승인: pending → online.
	if err := m.ApproveSession(ctx, sessions[0].ID); err != nil {
		t.Fatal(err)
	}
	// 승인 완료, 이제 하달 가능.
	taskID, err := m.EnqueueTask(ctx, sessions[0].ID, "id", "approved")
	if err != nil {
		t.Fatal(err)
	}

	// --- poll(승인 후 작업을 받아야 함) ---
	env, _ := json.Marshal(map[string]any{"ts": time.Now().Unix(), "seq": 1})
	sealed, _ := protocol.Seal(key, env)
	body, _ := json.Marshal(map[string]any{"data": sealed})
	resp, err = http.Post(base+"poll?sid="+regOut.SessionID, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var pollOut struct {
		Data string `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&pollOut)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("poll: %d", resp.StatusCode)
	}
	pt, err := protocol.Open(key, pollOut.Data)
	if err != nil {
		t.Fatal(err)
	}
	var polled struct {
		Tasks []struct {
			ID      int64  `json:"id"`
			Command string `json:"command"`
		} `json:"tasks"`
	}
	_ = json.Unmarshal(pt, &polled)
	if len(polled.Tasks) != 1 || polled.Tasks[0].Command != "id" || polled.Tasks[0].ID != taskID {
		t.Fatalf("polled tasks: %+v", polled)
	}

	// --- result ---
	resEnv, _ := json.Marshal(map[string]any{"ts": time.Now().Unix(), "seq": 2,
		"task_id": polled.Tasks[0].ID, "status": "done", "output": "uid=0(root)", "error": ""})
	sealed, _ = protocol.Seal(key, resEnv)
	body, _ = json.Marshal(map[string]any{"data": sealed})
	resp, err = http.Post(base+"result?sid="+regOut.SessionID, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("result: %d", resp.StatusCode)
	}
	tasks, _ := d.ListC2Tasks(sessions[0].ID, 10)
	if len(tasks) != 1 || tasks[0].Status != "done" || tasks[0].Output != "uid=0(root)" {
		t.Fatalf("task row: %+v", tasks)
	}

	// 같은 seq 재생은 401이어야 함.
	resp, err = http.Post(base+"result?sid="+regOut.SessionID, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed result must be 401, got %d", resp.StatusCode)
	}
}

// 승인 전 poll은 빈 작업 표만 반환(능력 비노출)하지만 하트비트는 이어야 함.
func TestPollBeforeApprovalReturnsEmptyAndKeepsHeartbeat(t *testing.T) {
	d := c2TestDB(t)
	task, err := d.CreateTask("C2 审批前 poll", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	const secret = "s"
	payloadToken := randomHex(16)
	port := freeTCPPort(t)
	row := &db.C2Listener{TaskID: task.ID, Name: "pre-approve", Kind: "http",
		BindHost: "127.0.0.1", Port: port, PathToken: randomHex(12), Status: "stopped"}
	if err := d.CreateC2Listener(row); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteC2Listener(row.ID) })
	if err := d.CreateC2Payload(&db.C2Payload{ListenerID: row.ID, TokenHash: tokenHash(payloadToken),
		SecretRef: 1, OS: "linux", Format: "script", CreatedBy: "test"}); err != nil {
		t.Fatal(err)
	}
	m := New(d, func(ctx context.Context, credID int64) (string, error) { return secret, nil })
	t.Cleanup(m.StopAll)
	if err := m.StartHTTP(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("http://127.0.0.1:%d/c2/%s/", port, row.PathToken)

	reg, _ := json.Marshal(map[string]any{"payload_token": payloadToken, "ts": time.Now().Unix(),
		"nonce": "n-p", "host": "h", "username": "u", "os": "linux", "arch": "amd64", "pid": 7})
	req, _ := http.NewRequest(http.MethodPost, base+"register", bytes.NewReader(reg))
	req.Header.Set("X-C2-Sign", protocol.Sign([]byte(secret), reg))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var regOut struct {
		SessionID string `json:"session_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&regOut)
	resp.Body.Close()
	sessions, _ := d.ListC2Sessions(task.ID, row.ID)
	if len(sessions) != 1 {
		t.Fatalf("sessions: %+v", sessions)
	}
	sessRow := sessions[0]
	// DB에 승인된 작업을 직접 넣음(EnqueueTask의 온라인 검증 우회, 권한 초과 쓰기 모사):
	// 그래도 승인 전 poll은 작업을 절대 내보내면 안 됨.
	ct := &db.C2Task{SessionID: sessRow.ID, Command: "secret-cmd", ApprovalStatus: "approved"}
	if err := d.CreateC2Task(ct); err != nil {
		t.Fatal(err)
	}

	key, _ := protocol.DeriveSessionKey([]byte(secret), row.PathToken, regOut.SessionID)
	env, _ := json.Marshal(map[string]any{"ts": time.Now().Unix(), "seq": 1})
	sealed, _ := protocol.Seal(key, env)
	body, _ := json.Marshal(map[string]any{"data": sealed})
	resp, err = http.Post(base+"poll?sid="+regOut.SessionID, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var pollOut struct {
		Data string `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&pollOut)
	resp.Body.Close()
	pt, err := protocol.Open(key, pollOut.Data)
	if err != nil {
		t.Fatal(err)
	}
	var polled struct {
		Tasks   []json.RawMessage `json:"tasks"`
		Pending bool              `json:"pending"`
	}
	_ = json.Unmarshal(pt, &polled)
	if len(polled.Tasks) != 0 || !polled.Pending {
		t.Fatalf("pre-approval poll must return empty tasks + pending, got %+v", polled)
	}
	// 하트비트는 이어야 함(pending 목록에서 살아 있음을 볼 수 있음).
	after, err := d.GetC2Session(sessRow.ID)
	if err != nil || after == nil {
		t.Fatalf("reload session: %v", err)
	}
	if after.Status != "pending" || time.Since(after.LastSeen) > time.Minute {
		t.Fatalf("pending session heartbeat must be touched: %+v", after)
	}
}

// 거부는 종료 상태: poll 즉시 401, 재승인 불가, 이벤트 기록 남음.
func TestRejectSessionIsTerminal(t *testing.T) {
	d := c2TestDB(t)
	task, err := d.CreateTask("C2 拒绝终态", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	const secret = "s"
	payloadToken := randomHex(16)
	port := freeTCPPort(t)
	row := &db.C2Listener{TaskID: task.ID, Name: "reject", Kind: "http",
		BindHost: "127.0.0.1", Port: port, PathToken: randomHex(12), Status: "stopped"}
	if err := d.CreateC2Listener(row); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteC2Listener(row.ID) })
	if err := d.CreateC2Payload(&db.C2Payload{ListenerID: row.ID, TokenHash: tokenHash(payloadToken),
		SecretRef: 1, OS: "linux", Format: "script", CreatedBy: "test"}); err != nil {
		t.Fatal(err)
	}
	m := New(d, func(ctx context.Context, credID int64) (string, error) { return secret, nil })
	t.Cleanup(m.StopAll)
	if err := m.StartHTTP(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("http://127.0.0.1:%d/c2/%s/", port, row.PathToken)

	reg, _ := json.Marshal(map[string]any{"payload_token": payloadToken, "ts": time.Now().Unix(),
		"nonce": "n-r", "host": "bad-host", "username": "u", "os": "linux", "arch": "amd64", "pid": 8})
	req, _ := http.NewRequest(http.MethodPost, base+"register", bytes.NewReader(reg))
	req.Header.Set("X-C2-Sign", protocol.Sign([]byte(secret), reg))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var regOut struct {
		SessionID string `json:"session_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&regOut)
	resp.Body.Close()
	sessions, _ := d.ListC2Sessions(task.ID, row.ID)
	if len(sessions) != 1 {
		t.Fatalf("sessions: %+v", sessions)
	}
	sessRow := sessions[0]

	if err := m.RejectSession(context.Background(), sessRow.ID); err != nil {
		t.Fatal(err)
	}
	after, err := d.GetC2Session(sessRow.ID)
	if err != nil || after == nil {
		t.Fatalf("reload session: %v", err)
	}
	if after.Status != "rejected" {
		t.Fatalf("rejected session must be terminal 'rejected', got %q", after.Status)
	}
	// 거부 후 재승인은 실패해야 함(거짓 회신을 남기지 않음).
	if err := m.ApproveSession(context.Background(), sessRow.ID); err == nil {
		t.Fatal("approving a rejected session must fail")
	}
	// 거부 후 poll은 401이어야 함(키 폐기).
	key, _ := protocol.DeriveSessionKey([]byte(secret), row.PathToken, regOut.SessionID)
	env, _ := json.Marshal(map[string]any{"ts": time.Now().Unix(), "seq": 1})
	sealed, _ := protocol.Seal(key, env)
	body, _ := json.Marshal(map[string]any{"data": sealed})
	resp, err = http.Post(base+"poll?sid="+regOut.SessionID, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("poll after reject must be 401, got %d", resp.StatusCode)
	}
	// 승인 이벤트 기록.
	events, err := d.ListC2Events(row.ID, 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		if e.Category == "approval" && e.SessionID == sessRow.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("reject must write an approval event: %+v", events)
	}
}

// 메모리 키가 없는(서버 재시작 후 남은 pending 행) 승인은 실패해야 함 —
// 영영 작업을 못 받는 세션을 승인하면 거짓 회신을 보내는 것.
func TestApproveWithoutMemoryKeyFails(t *testing.T) {
	d := c2TestDB(t)
	task, err := d.CreateTask("C2 无密钥批准", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	row := &db.C2Listener{TaskID: task.ID, Name: "no-mem", Kind: "http",
		BindHost: "127.0.0.1", Port: freeTCPPort(t), PathToken: randomHex(8), Status: "stopped"}
	if err := d.CreateC2Listener(row); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteC2Listener(row.ID) })
	// pending 행을 직접 저장: 이 관리자는 등록을 본 적 없어 메모리에 키 없음.
	orph := &db.C2Session{ListenerID: row.ID, SessionID: randomHex(16), Host: "stale", Status: "pending"}
	if err := d.UpsertC2Session(orph); err != nil {
		t.Fatal(err)
	}
	m := New(d, func(ctx context.Context, credID int64) (string, error) { return "s", nil })
	t.Cleanup(m.StopAll)
	if err := m.ApproveSession(context.Background(), orph.ID); err == nil {
		t.Fatal("approving a session whose key is not in memory must fail")
	}
	// DB 상태가 바뀌면 안 됨.
	after, _ := d.GetC2Session(orph.ID)
	if after == nil || after.Status != "pending" {
		t.Fatalf("failed approve must not touch the row: %+v", after)
	}
	// 다만 중복 등록 행의 새 승인 경로는 영향 없음(db 계층의 pending 조건 갱신은 여전히 동작).
	if _, _, err := d.ApproveC2Session(orph.ID); err != nil {
		t.Fatalf("db-level approve should still work for fresh pending rows: %v", err)
	}
}

// 세션 간에 남의 작업을 완료하면 안 됨.
func TestResultCannotCompleteAnotherSessionTask(t *testing.T) {
	d := c2TestDB(t)
	task, err := d.CreateTask("C2 跨会话测试", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	listener := &db.C2Listener{TaskID: task.ID, Name: "x", Kind: "http", BindHost: "127.0.0.1",
		Port: 1, PathToken: randomHex(8), Status: "stopped"}
	if err := d.CreateC2Listener(listener); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteC2Listener(listener.ID) })
	s1 := &db.C2Session{ListenerID: listener.ID, SessionID: randomHex(8), Host: "a"}
	s2 := &db.C2Session{ListenerID: listener.ID, SessionID: randomHex(8), Host: "b"}
	if err := d.UpsertC2Session(s1); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertC2Session(s2); err != nil {
		t.Fatal(err)
	}
	ct := &db.C2Task{SessionID: s1.ID, Command: "id", ApprovalStatus: "approved"}
	if err := d.CreateC2Task(ct); err != nil {
		t.Fatal(err)
	}
	if err := d.CompleteC2TaskForSession(s2.ID, ct.ID, "done", "x", "", false); err == nil {
		t.Fatal("cross-session completion must fail")
	}
}

// 회귀(내부판 실측): DB의 세션 상태는 리스너가 멈출 때만 바뀌어 임플란트가 죽은 뒤
// 페이지가 영원히 「온라인」. 순찰은 하트비트 TTL로 만료 세션을 offline으로 둬야 하며
// 신선한 세션을 해치면 안 됨. pending도 같은 규칙으로 만료.
func TestSweepStaleC2Sessions(t *testing.T) {
	d := c2TestDB(t)
	task, err := d.CreateTask("C2 过期会话", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	row := &db.C2Listener{TaskID: task.ID, Name: "sweep", Kind: "http",
		BindHost: "127.0.0.1", Port: freeTCPPort(t), PathToken: randomHex(12), Status: "stopped"}
	if err := d.CreateC2Listener(row); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteC2Listener(row.ID) })

	fresh := &db.C2Session{ListenerID: row.ID, SessionID: randomHex(16), Host: "h1", Status: "online"}
	stale := &db.C2Session{ListenerID: row.ID, SessionID: randomHex(16), Host: "h2", Status: "online"}
	stalePending := &db.C2Session{ListenerID: row.ID, SessionID: randomHex(16), Host: "h3", Status: "pending"}
	if err := d.UpsertC2Session(fresh); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertC2Session(stale); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertC2Session(stalePending); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE c2_sessions SET last_seen = now() - interval '11 minutes' WHERE id IN ($1,$2)`, stale.ID, stalePending.ID); err != nil {
		t.Fatal(err)
	}
	orphan := &db.C2Task{SessionID: stale.ID, Command: "id", ApprovalStatus: "approved"}
	if err := d.CreateC2Task(orphan); err != nil {
		t.Fatal(err)
	}

	m := New(d, nil)
	if n := m.SweepStaleSessions(); n != 2 {
		t.Fatalf("应把 2 条过期会话（online+pending）置离线，实际 %d", n)
	}
	tasks, err := d.ListC2Tasks(stale.ID, 10)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("load orphan task: %v %+v", err, tasks)
	}
	if tasks[0].Status != "failed" {
		t.Fatalf("离线会话上的在途任务应置 failed，收到 %q", tasks[0].Status)
	}
	sessions, err := d.ListC2Sessions(0, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int64]string{}
	for _, s := range sessions {
		got[s.ID] = s.Status
	}
	if got[stale.ID] != "offline" || got[stalePending.ID] != "offline" {
		t.Fatalf("过期会话应 offline，收到 %v", got)
	}
	if got[fresh.ID] != "online" {
		t.Fatalf("新鲜会话不应被误伤，收到 %q", got[fresh.ID])
	}
}

// 복구 때 error 상태도 재시도: 업그레이드/재시작 순간 옛 프로세스가 포트를 점유할 수 있어 첫 바인딩
// 실패가 error를 남김. running만 복구하면 리스너가 영구 정지.
func TestResumeRunningRetriesErrorListener(t *testing.T) {
	d := c2TestDB(t)
	task, err := d.CreateTask("C2 resume error 测试", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	port := freeTCPPort(t)
	row := &db.C2Listener{TaskID: task.ID, Name: "resume-error", Kind: "http",
		BindHost: "127.0.0.1", Port: port, PathToken: randomHex(12), Status: "error"}
	if err := d.CreateC2Listener(row); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteC2Listener(row.ID) })
	// 프로세스 재시작 전의 온라인 세션: 키가 옛 프로세스와 함께 유실돼 리스너 복구 때 먼저 offline으로 둬야 함.
	// 아니면 UI에 영원히 401인 「온라인」 세션이 줄지어 남음.
	stale := &db.C2Session{ListenerID: row.ID, SessionID: randomHex(16), Host: "old-host", Status: "online"}
	if err := d.UpsertC2Session(stale); err != nil {
		t.Fatal(err)
	}
	m := New(d, func(ctx context.Context, credID int64) (string, error) { return "s", nil })
	t.Cleanup(m.StopAll)
	m.ResumeRunning(context.Background())
	got, err := d.GetC2Listener(row.ID)
	if err != nil || got == nil {
		t.Fatalf("load listener: %v", err)
	}
	if got.Status != "running" {
		t.Fatalf("error listener not retried on resume: status=%s", got.Status)
	}
	sess, err := d.GetC2Session(stale.ID)
	if err != nil || sess == nil {
		t.Fatalf("load stale session: %v", err)
	}
	if sess.Status != "offline" {
		t.Fatalf("stale session must be offline after resume, got %q", sess.Status)
	}
}

// 동시에 「시작」을 두 번 누르면 옛 구현은 리스너가 이미 도는데도 한 요청이 bind-in-use 오류를 받았음.
// startMu 이후로는 모든 호출이 성공 반환하고 리슨 인스턴스는 하나.
func TestStartHTTPConcurrentIsIdempotent(t *testing.T) {
	d := c2TestDB(t)
	task, err := d.CreateTask("C2 并发启动测试", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	row := &db.C2Listener{TaskID: task.ID, Name: "c2-concurrent", Kind: "http",
		BindHost: "127.0.0.1", Port: freeTCPPort(t), PathToken: randomHex(12), Status: "stopped"}
	if err := d.CreateC2Listener(row); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteC2Listener(row.ID) })
	m := New(d, func(ctx context.Context, credID int64) (string, error) { return "s", nil })
	t.Cleanup(m.StopAll)
	const n = 8
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() { errs <- m.StartHTTP(context.Background(), row.ID) }()
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent start #%d: %v", i, err)
		}
	}
	m.mu.Lock()
	count := len(m.listeners)
	m.mu.Unlock()
	if count != 1 {
		t.Fatalf("expected exactly one running listener, got %d", count)
	}
}
