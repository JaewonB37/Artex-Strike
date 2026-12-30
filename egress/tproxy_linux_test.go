//go:build linux

package egress

import (
	"net"
	"testing"
	"time"
)

// TestOriginalDstIPv4ClosedConnFails 닫힌 연결의 getsockopt는 반드시 실패
// （EBADF), Linux 구현이 실제로 커널 경로를 타며 오류를 올바로 반환하는지 검증.
// 주의: 진짜 REDIRECT 의미(커널이 conntrack을 고친 뒤 SO_ORIGINAL_DST가 원
// 대상을 반환)는 root + iptables 필요로 CI는 안 덮음 — 정확성은 코드 검토와 실기 자체 시험 기준
// （docs/transparent-proxy-forwarding.md의 자체 시험 절 참조).
func TestOriginalDstIPv4ClosedConnFails(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			done <- c
		} else {
			close(done)
		}
	}()
	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
	var server net.Conn
	select {
	case server = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("accept 超时")
	}
	if server == nil {
		t.Fatal("accept 失败")
	}
	_ = server.Close()
	if _, _, err := originalDstIPv4(server); err == nil {
		t.Fatal("已关闭连接上 SO_ORIGINAL_DST 应报错")
	}
}
