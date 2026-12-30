package listener

import (
	"fmt"
	"net"
	"testing"
	"time"
)

// 세션 수가 상한에 닿으면 무한 증가하지 말고 축출해야 함. 닫힌 세션을 우선 축출.
func TestAppendSessionCapsAndEvictsClosed(t *testing.T) {
	l := &Listener{}
	for i := 0; i < MaxSessionsPerListener; i++ {
		l.appendSession(&Session{ID: fmt.Sprintf("s%d", i), Open: false})
	}
	l.appendSession(&Session{ID: "newest", Open: true})
	snap := l.Snapshot()
	if len(snap) != MaxSessionsPerListener {
		t.Fatalf("sessions=%d，应恒为 %d", len(snap), MaxSessionsPerListener)
	}
	if snap[0].ID != "newest" {
		t.Fatalf("快照应按时间倒序，最新在前，实际首条 %q", snap[0].ID)
	}
	for _, s := range snap {
		if s.ID == "s0" {
			t.Fatal("最老的已关闭会话应先被淘汰")
		}
	}
}

// 전부 열려 있으면 가장 오래된 것을 축출하고 연결을 끊어 세션과 goroutine의 이중 누수 방지.
func TestAppendSessionEvictsOpenAndClosesConn(t *testing.T) {
	l := &Listener{}
	peer, openConn := net.Pipe()
	defer peer.Close()
	victim := &Session{ID: "victim", Open: true, conn: openConn}
	l.appendSession(victim) // 가장 오래된 것, 연결 있음
	for i := 0; i < MaxSessionsPerListener-1; i++ {
		l.appendSession(&Session{ID: fmt.Sprintf("open%d", i), Open: true})
	}
	l.appendSession(&Session{ID: "newest", Open: true})

	// 축출된 세션의 연결은 닫혀야 함: 상대 읽기가 계속 막히지 않고 즉시 실패.
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1)
	if _, err := peer.Read(buf); err == nil {
		t.Fatal("被淘汰会话的连接应已关闭")
	}
	snap := l.Snapshot()
	if len(snap) != MaxSessionsPerListener {
		t.Fatalf("sessions=%d，应恒为 %d", len(snap), MaxSessionsPerListener)
	}
	for _, s := range snap {
		if s.ID == "victim" {
			t.Fatal("最老的开着会话应被淘汰")
		}
	}
}
