// Package listener implements TCP callback receivers (역연결 수신기) for red team
// operations: catch reverse-shell callbacks and OOB connections while the agent
// does other work, and record every session as evidence.
//
// 설계 경계(일부러 안 하는 것):
//   - 대화형 shell 관리자는 만들지 않는다(그것은 C2 프레임워크의 일이며 Sliver/Mythic은 통합 대상이지
//     경쟁 대상이 아니다). 수신기는 「연결을 받고 + 증거를 남김」만 하고, 대화형 조작은 agent가 Bash의
//     nc/socat으로 직접 한다.
//   - 캡처에 상한이 있다(세션당 64KB 미리보기). 대상이 수신기를 데이터 펌프로 써 메모리를 터뜨리지 못하게.
//   - 포트 화이트리스트 기본 1024-65535(낮은 포트 바인드는 root가 필요하고 서비스 사용자에게는 없다.
//     80/443이 꼭 필요하면 hostd나 포트 포워딩).
//
// 동시성 모델: listener마다 accept goroutine 하나 + 연결마다 읽기 goroutine 하나.
// Manager.mu가 listeners map을 보호한다. Stop은 우아하게 종료(accept와 모든 연결을 닫음).
package listener

import (
	"context"
	"fmt"
	"net"
	"sort"
	"sync"
	"time"
)

const (
	// MaxCapturePerSession은 세션 하나가 캡처하는 바이트 상한(폭주 방지).
	MaxCapturePerSession = 64 * 1024
	// MaxSessionsPerListener는 수신기마다 보관하는 세션 상한이다. 수신기는 설계상 공인망에 열려 있어
	// 제한이 없으면 스캐너 하나가 세션 목록과 goroutine을 메모리가 바닥날 때까지 쌓을 수 있다.
	MaxSessionsPerListener = 2000
	// MinPort/MaxPort는 바인드를 허용하는 포트 범위.
	MinPort = 1024
	MaxPort = 65535
)

// Session은 역연결 한 번의 기록.
type Session struct {
	ID          string    `json:"id"`
	Remote      string    `json:"remote"`
	ConnectedAt time.Time `json:"connected_at"`
	LastActive  time.Time `json:"last_active"`
	BytesIn     int64     `json:"bytes_in"`
	// Preview는 캡처한 앞 MaxCapturePerSession 바이트(UTF-8 관용 디코드).
	// 리버스 shell의 초기 출력, OOB 요청 줄, banner가 여기에 있다.
	Preview string `json:"preview"`
	Open    bool   `json:"open"`

	conn net.Conn // 세션이 상한 초과로 밀려날 때 이것으로 끊어 읽기 goroutine이 자연히 끝나게 한다
}

// Listener는 실행 중인 역연결 수신기 하나.
type Listener struct {
	Name      string     `json:"name"`
	Port      int        `json:"port"`
	StartedAt time.Time  `json:"started_at"`
	Sessions  []*Session `json:"sessions"`

	mu   sync.Mutex
	ln   net.Listener
	ctx  context.Context
	stop context.CancelFunc
}

// appendSession은 새 연결을 기록한다. 세션 수가 상한이면 가장 오래된 닫힌 세션을 먼저 버리고,
// 모두 열려 있으면 가장 오래된 것을 버리며 끊어 세션 목록이 유한하게 한다.
func (l *Listener) appendSession(s *Session) {
	var evicted *Session
	l.mu.Lock()
	if len(l.Sessions) >= MaxSessionsPerListener {
		drop := 0
		for i := range l.Sessions {
			if !l.Sessions[i].Open {
				drop = i
				break
			}
		}
		evicted = l.Sessions[drop]
		l.Sessions = append(l.Sessions[:drop], l.Sessions[drop+1:]...)
	}
	l.Sessions = append(l.Sessions, s)
	l.mu.Unlock()
	if evicted != nil && evicted.conn != nil {
		_ = evicted.conn.Close()
	}
}

// Snapshot은 세션 목록의 사본을 반환한다(연결 시각 역순, 최신이 앞).
func (l *Listener) Snapshot() []Session {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Session, 0, len(l.Sessions))
	for i := len(l.Sessions) - 1; i >= 0; i-- {
		out = append(out, *l.Sessions[i])
	}
	return out
}

// Manager는 모든 수신기를 관리한다(프로세스 수준 싱글턴, server가 보유).
type Manager struct {
	mu        sync.Mutex
	listeners map[string]*Listener
}

// NewManager 생성.
func NewManager() *Manager {
	return &Manager{listeners: map[string]*Listener{}}
}

// validateName은 수신기 이름을 검사한다(경로류 주입 방지, 그냥 키일 뿐).
func validateName(name string) error {
	if name == "" || len(name) > 64 {
		return fmt.Errorf("이름은 1-64자여야 합니다")
	}
	for _, r := range name {
		ok := r == '-' || r == '_' || r == '.' ||
			(r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !ok {
			return fmt.Errorf("이름은 영숫자와 -_.만 허용됩니다")
		}
	}
	return nil
}

// Start는 수신기를 하나 시작한다. 포트는 MinPort-MaxPort 안이어야 하며 같은 이름이 있으면 오류.
func (m *Manager) Start(name string, port int) (*Listener, error) {
	if err := validateName(name); err != nil {
		return nil, err
	}
	if port < MinPort || port > MaxPort {
		return nil, fmt.Errorf("포트는 %d-%d이어야 합니다(낮은 포트는 특권 필요, 포트 포워딩 사용)", MinPort, MaxPort)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.listeners[name]; ok {
		return nil, fmt.Errorf("리스너 %q이(가) 이미 존재합니다", name)
	}
	// 다른 수신기가 같은 포트를 다투면 net.Listen에서 자연히 실패하므로 추가 중복 검사가 필요 없다.
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return nil, fmt.Errorf(":%d 바인딩 실패: %w", port, err)
	}
	ctx, stop := context.WithCancel(context.Background())
	l := &Listener{Name: name, Port: port, StartedAt: time.Now(), ln: ln, ctx: ctx, stop: stop}
	m.listeners[name] = l
	go l.acceptLoop()
	return l, nil
}

// acceptLoop는 역연결을 받는다. 연결마다 읽기 goroutine 하나.
func (l *Listener) acceptLoop() {
	for {
		conn, err := l.ln.Accept()
		if err != nil {
			return // 수신기가 닫힘
		}
		if l.ctx.Err() != nil {
			_ = conn.Close()
			return
		}
		go l.handleConn(conn)
	}
}

// handleConn은 세션 하나를 캡처한다: 원격 주소, 시각, 상한 있는 미리보기. 연결은 열어 두고
// (역연결 shell/banner는 보통 연결을 유지) 원격이 닫거나 수신기가 멈출 때 마무리한다.
func (l *Listener) handleConn(conn net.Conn) {
	s := &Session{
		ID:          fmt.Sprintf("%d", time.Now().UnixNano()),
		Remote:      conn.RemoteAddr().String(),
		ConnectedAt: time.Now(),
		Open:        true,
		conn:        conn,
	}
	l.appendSession(s)
	defer func() {
		// 필드 쓰기는 Snapshot의 읽기와 같은 잠금이어야 한다. 아니면 경합 읽기(-race가 보고).
		l.mu.Lock()
		s.Open = false
		l.mu.Unlock()
		_ = conn.Close()
	}()
	buf := make([]byte, 4096)
	var captured int
	for {
		if l.ctx.Err() != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, err := conn.Read(buf)
		if n > 0 {
			l.mu.Lock()
			s.LastActive = time.Now()
			s.BytesIn += int64(n)
			if captured < MaxCapturePerSession {
				take := n
				if captured+take > MaxCapturePerSession {
					take = MaxCapturePerSession - captured
				}
				s.Preview += string(buf[:take])
				// 출력 불가 쓰레기의 거친 처리는 직렬화 쪽에 맡긴다(JSON이 이스케이프). 여기서는 씻지 않는다.
				captured += take
			}
			l.mu.Unlock()
		}
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue // 읽기 타임아웃은 종료가 아니다: 역연결 shell은 오래 조용할 수 있다
			}
			return // 원격 종료
		}
	}
}

// Stop은 수신기 하나를 멈추고 최종 세션 스냅샷을 반환한다.
func (m *Manager) Stop(name string) ([]Session, error) {
	m.mu.Lock()
	l, ok := m.listeners[name]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("리스너 %q이(가) 없습니다", name)
	}
	delete(m.listeners, name)
	m.mu.Unlock()
	l.stop()
	_ = l.ln.Close()
	// 읽기 goroutine이 Open=false를 표시하며 마무리할 시간을 조금 준다.
	time.Sleep(200 * time.Millisecond)
	return l.Snapshot(), nil
}

// Get은 수신기 하나의 세션 스냅샷을 반환한다.
func (m *Manager) Get(name string) ([]Session, bool) {
	m.mu.Lock()
	l, ok := m.listeners[name]
	m.mu.Unlock()
	if !ok {
		return nil, false
	}
	return l.Snapshot(), true
}

// List는 실행 중인 모든 수신기를 반환한다(이름순).
func (m *Manager) List() []*Listener {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Listener, 0, len(m.listeners))
	for _, l := range m.listeners {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
