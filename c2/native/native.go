// Package native implements the PoJun-native C2 for script implants: HTTP
// beacon listeners with HMAC registration and AES-GCM envelopes, task delivery
// and result collection.
//
// 공개판의 안전 경계(내부판과의 차이):
//   - 임플란트 등록은 【자동 허용하지 않음】: 등록 후 pending 상태로 기록되고, 관리자(화면 / c2_session_approve
//     도구)가 명시적으로 approve해야 online이 된다. reject는 종료 상태로 만들고 세션 키를 폐기한다. 승인 전 poll은
//     빈 작업 목록만 돌려주며 어떤 역량도 노출하지 않는다.
//   - 세션 키는 HKDF(payload secret, listener token, session id)로 파생하며 서버는
//     메모리에만 보관한다. 재시작 후 implant는 다시 등록해야 한다(스크립트 임플란트의 수명은 짧다).
//   - 하트비트가 만료되면 자동으로 오프라인 처리한다. 오프라인/거부 세션에서 진행 중인 작업은 failed로 만들어 거짓 접수를 남기지 않는다.
package native

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chu0119/pojun/c2/protocol"
	"github.com/chu0119/pojun/db"
)

const (
	maxRegisterBody = 64 << 10
	maxEnvelopeBody = protocol.MaxBody
	maxOutput       = 4 << 20
	sessionIdleTTL  = 10 * time.Minute
	// maxSessionsPerListener는 리스너 하나의 메모리 내 세션 상한이다: 페이로드가 유출되어도 메모리가 무한정 쌓이지 않는다.
	maxSessionsPerListener = 1000
)

type SecretResolver func(ctx context.Context, credID int64) (string, error)

// Manager owns running listeners and in-memory session keys.
type Manager struct {
	pg      *db.DB
	resolve SecretResolver
	guard   *protocol.ReplayGuard

	mu      sync.Mutex
	// startMu serializes listener startup: two concurrent "start" clicks used to
	// both pass the map check and race on net.Listen; the loser surfaced a
	// bind-in-use error although the listener was actually up.
	startMu   sync.Mutex
	listeners map[int64]*httpListener
	sessions  map[string]*sessionState // session_id -> key/metadata

	sweepOnce  sync.Once
	sweepClose sync.Once
	sweepStop  chan struct{}
}

type sessionState struct {
	DBID       int64
	ListenerID int64
	Key        []byte
	Remote     string
	LastSeen   time.Time
	// approved는 메모리에서만 의미가 있다: 등록 후 pending이고, 관리자가 승인해야 true가 되어 작업 전달이 허용된다.
	// 서버를 재시작하면 키가 사라지므로 임플란트는 다시 등록해 새 승인을 거쳐야 한다.
	approved bool
}

type httpListener struct {
	row    db.C2Listener
	srv    *http.Server
	ln     net.Listener
	done   chan struct{}
	closed sync.Once
}

func New(pg *db.DB, resolve SecretResolver) *Manager {
	return &Manager{pg: pg, resolve: resolve, guard: protocol.NewReplayGuard(),
		listeners: map[int64]*httpListener{}, sessions: map[string]*sessionState{},
		sweepStop: make(chan struct{})}
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// StartHTTP binds a listener and serves its beacon endpoints. Safe failure:
// a bind error leaves the DB row untouched and returns the error.
func (m *Manager) StartHTTP(ctx context.Context, listenerID int64) error {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	row, err := m.pg.GetC2Listener(listenerID)
	if err != nil || row == nil {
		return fmt.Errorf("리스너가 없습니다")
	}
	if row.Kind != "http" {
		return fmt.Errorf("리스너 %d이(가) HTTP 유형이 아닙니다", listenerID)
	}
	m.mu.Lock()
	_, exists := m.listeners[listenerID]
	m.mu.Unlock()
	if exists {
		// 이미 수신 중: 남아 있을 수 있는 error/stopped 상태를 바로잡아 화면에 오류가 계속 표시되지 않게 한다.
		_ = m.pg.SetC2ListenerStatus(listenerID, "running")
		return nil
	}
	addr := net.JoinHostPort(row.BindHost, strconv.Itoa(row.Port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("리스닝 %s 실패: %w", addr, err)
	}
	mux := http.NewServeMux()
	prefix := "/c2/" + row.PathToken + "/"
	mux.HandleFunc(prefix+"register", m.handleRegister(row))
	mux.HandleFunc(prefix+"poll", m.handlePoll(row))
	mux.HandleFunc(prefix+"result", m.handleResult(row))
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 이 리스너의 경로만 받는다. 다른 경로는 모두 404로 처리해 지문 식별과 오라우팅을 피한다.
		if !strings.HasPrefix(r.URL.Path, prefix) {
			http.NotFound(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxEnvelopeBody)
		mux.ServeHTTP(w, r)
	}), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second}
	hl := &httpListener{row: *row, srv: srv, ln: ln, done: make(chan struct{})}
	m.mu.Lock()
	m.listeners[listenerID] = hl
	m.mu.Unlock()
	// 세션 키는 메모리에만 있다: 프로세스 재시작/재바인딩 후 옛 세션의 키는 이미 없는데 DB에는
	// online이 남아 있다. 먼저 offline으로 바꾸지 않으면 화면에 눌러도 동작하지 않는 「온라인」 세션이 줄지어 보이고,
	// 새 세션에 작업을 내려도 401이 난다.
	if _, err := m.pg.Exec(`UPDATE c2_sessions SET status='offline' WHERE listener_id=$1 AND status='online'`, listenerID); err != nil {
		log.Printf("[c2] 리스너 %d의 이전 세션 상태 초기화 실패: %v", listenerID, err)
	}
	_ = m.pg.SetC2ListenerStatus(listenerID, "running")
	m.event(listenerID, 0, "info", "listener", "HTTP 리스너가 시작됨: "+addr)
	go func() {
		err := srv.Serve(ln)
		close(hl.done)
		m.mu.Lock()
		if m.listeners[listenerID] == hl {
			delete(m.listeners, listenerID)
		}
		m.mu.Unlock()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[c2] HTTP listener %d 종료: %v", listenerID, err)
			_ = m.pg.SetC2ListenerStatus(listenerID, "error")
			m.event(listenerID, 0, "error", "listener", "HTTP 리스너 종료: "+err.Error())
		}
	}()
	return nil
}

// StopHTTP closes one listener and marks its sessions offline.
func (m *Manager) StopHTTP(ctx context.Context, listenerID int64) error {
	m.mu.Lock()
	hl := m.listeners[listenerID]
	delete(m.listeners, listenerID)
	var dead []string
	for sid, s := range m.sessions {
		if s.ListenerID == listenerID {
			dead = append(dead, sid)
			delete(m.sessions, sid)
		}
	}
	m.mu.Unlock()
	if hl != nil {
		_ = hl.srv.Close()
	}
	_ = m.pg.SetC2ListenerStatus(listenerID, "stopped")
	for _, sid := range dead {
		// 세션 키를 폐기했으므로 재전송 커서도 함께 지워야 한다. 그렇지 않으면 seqs가 등록 횟수만큼 늘기만 한다.
		m.guard.ForgetSession(sid)
	}
	_, err := m.pg.Exec(`UPDATE c2_sessions SET status='offline' WHERE listener_id=$1 AND status IN ('online','pending')`, listenerID)
	// 세션을 더 쓸 수 없으므로 거기에 걸린 pending/delivered 작업은 영원히 결과가 없다.
	// 종료 상태로 만들지 않으면 UI에 계속 「전달 대기/전달됨」이 표시되고 작업 목록 정리도 막힌다.
	_, _ = m.pg.Exec(`UPDATE c2_tasks SET status='failed', error='세션이 오프라인 상태이며 작업이 완료되지 않음', finished_at=now()
WHERE status IN ('pending','delivered') AND session_id IN (SELECT id FROM c2_sessions WHERE listener_id=$1)`, listenerID)
	m.event(listenerID, 0, "info", "listener", "HTTP 리스너가 중지되었습니다")
	return err
}

// StopAll is used on server shutdown.
func (m *Manager) StopAll() {
	m.sweepClose.Do(func() { close(m.sweepStop) })
	m.mu.Lock()
	ids := make([]int64, 0, len(m.listeners))
	for id := range m.listeners {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		_ = m.StopHTTP(context.Background(), id)
	}
}

// ResumeRunning restarts listeners left in running state after a process restart.
func (m *Manager) ResumeRunning(ctx context.Context) {
	rows, err := m.pg.ListC2Listeners(0)
	if err != nil {
		return
	}
	for _, l := range rows {
		// error도 재시도해야 한다: 지난번 시작 때 옛 프로세스가 아직 포트를 잡고 있었으면 바인딩 실패가
		// error로 남는다. status==running일 때만 복구하면 리스너가 영구히 멈춰 수동 재시작이 필요해진다.
		if l.Kind == "http" && (l.Status == "running" || l.Status == "error") {
			if err := m.StartHTTP(ctx, l.ID); err != nil {
				log.Printf("[c2] 리스너 %d 복구 실패: %v", l.ID, err)
				_ = m.pg.SetC2ListenerStatus(l.ID, "error")
			}
		}
	}
	m.startStaleSweeper()
}

// SweepStaleSessions marks sessions past the heartbeat TTL as offline.
//
// DB rows were only flipped to offline when a listener stopped, so an implant
// that got killed (or a container that went away) kept showing 「在线」 forever
// in the UI. pending 세션도 똑같이 하트비트로 판정한다: 하트비트가 멈췄다면 임플란트는 이미 없는 것이고,
// 영원히 오지 않을 pending을 남기면 관리자가 죽은 세션을 승인하게 만들 뿐이다.
func (m *Manager) SweepStaleSessions() int64 {
	if m == nil || m.pg == nil {
		return 0
	}
	// 메모리를 먼저 비운다: 키/커서를 「다음 등록」 때만 회수하면 프로세스가 오래 돌수록 계속 늘어난다.
	m.pruneStaleSessions()
	res, err := m.pg.Exec(
		`UPDATE c2_sessions SET status='offline' WHERE status IN ('online','pending') AND last_seen < now() - make_interval(secs => $1)`,
		int(sessionIdleTTL.Seconds()))
	if err != nil {
		log.Printf("[c2] 만료 세션 오프라인 전환 실패: %v", err)
		return 0
	}
	// 만료된 세션에서 진행 중인 작업은 결과가 올 수 없으므로 함께 실패 처리한다(멱등).
	_, _ = m.pg.Exec(`UPDATE c2_tasks SET status='failed', error='세션 하트비트 타임아웃, 작업이 완료되지 않음', finished_at=now()
WHERE status IN ('pending','delivered') AND session_id IN (
  SELECT id FROM c2_sessions WHERE status='offline' AND last_seen < now() - make_interval(secs => $1))`,
		int(sessionIdleTTL.Seconds()))
	n, err := res.RowsAffected()
	if err != nil {
		return 0
	}
	return n
}

// pruneStaleSessions drops expired in-memory sessions and their replay cursors.
func (m *Manager) pruneStaleSessions() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for sid, st := range m.sessions {
		if time.Since(st.LastSeen) >= sessionIdleTTL {
			delete(m.sessions, sid)
			m.guard.ForgetSession(sid)
		}
	}
}

// startStaleSweeper runs SweepStaleSessions once a minute until StopAll.
func (m *Manager) startStaleSweeper() {
	m.sweepOnce.Do(func() {
		go func() {
			t := time.NewTicker(time.Minute)
			defer t.Stop()
			for {
				select {
				case <-m.sweepStop:
					return
				case <-t.C:
					m.SweepStaleSessions()
				}
			}
		}()
	})
}

// ApproveSession flips a pending session to online (승인). The in-memory key
// must still exist — a process restart throws keys away, and approving a session
// whose key is gone would hand out a 「승인됨」 receipt that can never work.
func (m *Manager) ApproveSession(ctx context.Context, sessionDBID int64) error {
	m.mu.Lock()
	var st *sessionState
	for _, cand := range m.sessions {
		if cand.DBID == sessionDBID {
			st = cand
			break
		}
	}
	m.mu.Unlock()
	if st == nil {
		return errors.New("세션 키가 메모리에 없습니다(서버가 재시작되었거나 세션이 만료되었을 수 있음). 임플란트가 다시 등록한 뒤 승인하세요")
	}
	listenerID, who, err := m.pg.ApproveC2Session(sessionDBID)
	if err != nil {
		if errors.Is(err, db.ErrC2SessionNotPending) {
			return errors.New("세션이 승인 대기 상태가 아닙니다")
		}
		return err
	}
	m.mu.Lock()
	st.approved = true
	m.mu.Unlock()
	m.event(listenerID, sessionDBID, "info", "approval",
		fmt.Sprintf("세션 #%d (%s)이(가) 온라인 승인됨", sessionDBID, who))
	return nil
}

// RejectSession flips a pending session to its terminal rejected state and
// throws the session key away: poll 401s from now on, and the operator must
// revoke the payload if the host is not expected back.
func (m *Manager) RejectSession(ctx context.Context, sessionDBID int64) error {
	listenerID, host, err := m.pg.RejectC2Session(sessionDBID)
	if err != nil {
		if errors.Is(err, db.ErrC2SessionNotPending) {
			return errors.New("세션이 승인 대기 상태가 아닙니다")
		}
		return err
	}
	m.mu.Lock()
	var sid string
	for s, cand := range m.sessions {
		if cand.DBID == sessionDBID {
			sid = s
			delete(m.sessions, s)
			break
		}
	}
	m.mu.Unlock()
	if sid != "" {
		m.guard.ForgetSession(sid)
	}
	m.event(listenerID, sessionDBID, "warn", "approval",
		fmt.Sprintf("세션 #%d (%s)이(가) 거부됨(종료 상태)", sessionDBID, host))
	return nil
}

type registerReq struct {
	PayloadToken string `json:"payload_token"`
	TS           int64  `json:"ts"`
	Nonce        string `json:"nonce"`
	Host         string `json:"host"`
	Username     string `json:"username"`
	OS           string `json:"os"`
	Arch         string `json:"arch"`
	PID          int    `json:"pid"`
}

func tokenHash(tok string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(tok)))
	return hex.EncodeToString(sum[:])
}

func (m *Manager) handleRegister(listener *db.C2Listener) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxRegisterBody))
		if err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		var req registerReq
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if err := protocol.CheckTS(req.TS); err != nil {
			http.Error(w, "stale", http.StatusUnauthorized)
			return
		}
		payload, pl, err := m.pg.C2PayloadByToken(tokenHash(req.PayloadToken))
		if err != nil || payload == nil || pl == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if pl.ID != listener.ID || !constantEq(pl.PathToken, listener.PathToken) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		secret, err := m.resolve(r.Context(), payload.SecretRef)
		if err != nil || secret == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !protocol.VerifySign([]byte(secret), body, r.Header.Get("X-C2-Sign")) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		m.mu.Lock()
		err = m.guard.UseNonce(req.Nonce, req.TS)
		m.mu.Unlock()
		if err != nil {
			http.Error(w, "replay", http.StatusUnauthorized)
			return
		}
		// 리스너마다의 메모리 내 세션 상한: 페이로드가 유출되어도 메모리가 무한정 쌓이지 않는다.
		m.mu.Lock()
		live := 0
		for sid, st := range m.sessions {
			if time.Since(st.LastSeen) >= sessionIdleTTL {
				delete(m.sessions, sid)
				m.guard.ForgetSession(sid)
				continue
			}
			if st.ListenerID == listener.ID {
				live++
			}
		}
		m.mu.Unlock()
		if live >= maxSessionsPerListener {
			http.Error(w, "too many sessions", http.StatusTooManyRequests)
			return
		}
		sessionID := randomHex(16)
		key, err := protocol.DeriveSessionKey([]byte(secret), listener.PathToken, sessionID)
		if err != nil {
			http.Error(w, "internal", http.StatusInternalServerError)
			return
		}
		// 공개판의 승인 경계: 등록은 pending 행 + 이벤트만 남기고 자동 허용하지 않는다. 임플란트 쪽은
		// session_id를 받은 뒤 평소처럼 poll하지만, 승인 전 poll은 언제나 빈 작업 목록만 받는다(역량 노출 없음).
		sess := db.C2Session{ListenerID: listener.ID, SessionID: sessionID, Host: req.Host,
			Username: req.Username, OS: req.OS, Arch: req.Arch, PID: req.PID,
			RemoteAddr: remoteHost(r), Status: "pending"}
		if err := m.pg.UpsertC2Session(&sess); err != nil {
			log.Printf("[c2] 세션 쓰기 실패: %v", err)
			http.Error(w, "internal", http.StatusInternalServerError)
			return
		}
		m.mu.Lock()
		m.sessions[sessionID] = &sessionState{DBID: sess.ID, ListenerID: listener.ID, Key: key,
			Remote: remoteHost(r), LastSeen: time.Now(), approved: false}
		m.mu.Unlock()
		m.event(listener.ID, sess.ID, "warn", "session",
			fmt.Sprintf("임플란트 등록 승인 대기 #%d %s@%s (%s/%s)", sess.ID, req.Username, req.Host, req.OS, req.Arch))
		writeJSON(w, map[string]any{"session_id": sessionID, "poll_seconds": 5,
			"server_ts": time.Now().Unix()})
	}
}

type envelope struct {
	TS  int64 `json:"ts"`
	Seq int64 `json:"seq"`
}

func (m *Manager) sessionFor(listenerID int64, sid string) (*sessionState, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sid]
	if !ok || s.ListenerID != listenerID {
		return nil, false
	}
	if time.Since(s.LastSeen) > sessionIdleTTL {
		delete(m.sessions, sid)
		m.guard.ForgetSession(sid)
		return nil, false
	}
	return s, true
}

// touchSession updates LastSeen under the manager lock. Poll/result handlers used
// to assign it directly while register/sessionFor read it under the lock
// (data race; -race would flag it).
func (m *Manager) touchSession(sid string, s *sessionState) {
	m.mu.Lock()
	if cur, ok := m.sessions[sid]; ok && cur == s {
		s.LastSeen = time.Now()
	}
	m.mu.Unlock()
}

func (m *Manager) handlePoll(listener *db.C2Listener) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		sid := r.URL.Query().Get("sid")
		s, ok := m.sessionFor(listener.ID, sid)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxEnvelopeBody))
		if err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		var enc struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(body, &enc) != nil {
			http.Error(w, "bad envelope", http.StatusBadRequest)
			return
		}
		pt, err := protocol.Open(s.Key, enc.Data)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var env envelope
		if json.Unmarshal(pt, &env) != nil || protocol.CheckTS(env.TS) != nil {
			http.Error(w, "stale", http.StatusUnauthorized)
			return
		}
		m.mu.Lock()
		err = m.guard.NextSeq(sid, env.Seq)
		m.mu.Unlock()
		if err != nil {
			http.Error(w, "replay", http.StatusUnauthorized)
			return
		}
		m.touchSession(sid, s)
		// 승인되지 않은 세션도 하트비트는 평소대로 갱신하지만(pending 목록에서 살아 있음이 보인다) 작업은 전달하지 않는다:
		// 승인이 역량 경계이며, 승인 대기 중에 임플란트에게는 「작업 없음」으로만 보인다.
		if !s.approved {
			_ = m.pg.TouchC2Session(s.DBID, s.Remote, "pending")
			resp, _ := json.Marshal(map[string]any{"ts": time.Now().Unix(), "tasks": []any{}, "pending": true})
			sealed, serr := protocol.Seal(s.Key, resp)
			if serr != nil {
				http.Error(w, "internal", http.StatusInternalServerError)
				return
			}
			writeJSON(w, map[string]any{"data": sealed})
			return
		}
		_ = m.pg.TouchC2Session(s.DBID, s.Remote, "online")
		tasks, err := m.pg.TakePendingC2Tasks(s.DBID, 5)
		if err != nil {
			http.Error(w, "internal", http.StatusInternalServerError)
			return
		}
		type wireTask struct {
			ID      int64  `json:"id"`
			Command string `json:"command"`
		}
		out := make([]wireTask, 0, len(tasks))
		for _, t := range tasks {
			out = append(out, wireTask{ID: t.ID, Command: t.Command})
		}
		resp, _ := json.Marshal(map[string]any{"ts": time.Now().Unix(), "tasks": out})
		sealed, err := protocol.Seal(s.Key, resp)
		if err != nil {
			http.Error(w, "internal", http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"data": sealed})
	}
}

type resultPayload struct {
	TaskID    int64  `json:"task_id"`
	Status    string `json:"status"`
	Output    string `json:"output"`
	Error     string `json:"error"`
	Truncated bool   `json:"truncated"`
}

func (m *Manager) handleResult(listener *db.C2Listener) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		sid := r.URL.Query().Get("sid")
		s, ok := m.sessionFor(listener.ID, sid)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxEnvelopeBody))
		if err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		var enc struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(body, &enc) != nil {
			http.Error(w, "bad envelope", http.StatusBadRequest)
			return
		}
		pt, err := protocol.Open(s.Key, enc.Data)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var env envelope
		if json.Unmarshal(pt, &env) != nil || protocol.CheckTS(env.TS) != nil {
			http.Error(w, "stale", http.StatusUnauthorized)
			return
		}
		var res resultPayload
		if json.Unmarshal(pt, &res) != nil || res.TaskID <= 0 {
			http.Error(w, "bad result", http.StatusBadRequest)
			return
		}
		if !m.envelopeSeqOK(s, sid, env.Seq) {
			http.Error(w, "replay", http.StatusUnauthorized)
			return
		}
		m.touchSession(sid, s)
		_ = m.pg.TouchC2Session(s.DBID, s.Remote, "online")
		out, truncated := res.Output, res.Truncated
		if len(out) > maxOutput {
			out = out[:maxOutput]
			truncated = true
		}
		if err := m.pg.CompleteC2TaskForSession(s.DBID, res.TaskID, res.Status, out, res.Error, truncated); err != nil {
			if errors.Is(err, db.ErrC2TaskNotOpen) {
				http.Error(w, "task closed", http.StatusConflict)
				return
			}
			http.Error(w, "internal", http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	}
}

func (m *Manager) envelopeSeqOK(s *sessionState, sid string, seq int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.guard.NextSeq(sid, seq) == nil
}

// EnqueueTask queues one command for a session. approval should be "approved"
// (default) or "required" when the UI wants an explicit operator decision.
// online(승인됨) 세션만 작업을 받을 수 있고, pending/offline/rejected는 모두 거부한다.
func (m *Manager) EnqueueTask(ctx context.Context, sessionDBID int64, command, approval string) (int64, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return 0, errors.New("command는 필수입니다")
	}
	sess, err := m.pg.GetC2Session(sessionDBID)
	if err != nil || sess == nil {
		return 0, errors.New("C2 세션이 없습니다")
	}
	if sess.Status != "online" {
		if sess.Status == "pending" {
			return 0, errors.New("세션 승인 대기: 먼저 C2 페이지에서 승인한 뒤 작업을 내려보내세요")
		}
		return 0, errors.New("세션이 온라인이 아닙니다")
	}
	if approval != "required" && approval != "rejected" {
		approval = "approved"
	}
	t := &db.C2Task{SessionID: sessionDBID, Command: command, ApprovalStatus: approval}
	if err := m.pg.CreateC2Task(t); err != nil {
		return 0, err
	}
	m.event(sess.ListenerID, sess.ID, "info", "task", fmt.Sprintf("작업 #%d 큐 등록: %s", t.ID, firstLine(command, 80)))
	return t.ID, nil
}

func firstLine(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func (m *Manager) event(listenerID, sessionID int64, level, category, msg string) {
	_ = m.pg.AppendC2Event(db.C2Event{ListenerID: listenerID, SessionID: sessionID,
		Level: level, Category: category, Message: msg})
}

func constantEq(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func remoteHost(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
