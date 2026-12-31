package server

// 투명 프록시 포워딩의 ProxyAddr 연결 테스트: 활성화되고 준비되었으면 로컬 SOCKS5를 반환하고,
// 활성화되었지만 시작에 실패하면 fail-closed(센티널)로 동작하며 절대 직접 연결로 폴백하지 않는다.

import (
	"encoding/binary"
	"io"
	"net"
	"testing"

	"github.com/JaewonB37/Artex-Strike/egress"
)

// startFakeSocks5Upstream은 최소 가짜 업스트림을 띄운다. greeting/no-auth + CONNECT
// 핸드셰이크를 완료하고 연결을 유지한다(대상은 검증하지 않고 Open 이후 체인이 동작하는지만 보장).
func startFakeSocks5Upstream(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 512)
				if _, err := io.ReadFull(conn, buf[:2]); err != nil || buf[0] != 0x05 {
					return
				}
				if _, err := io.ReadFull(conn, buf[:int(buf[1])]); err != nil {
					return
				}
				if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
					return
				}
				if _, err := io.ReadFull(conn, buf[:4]); err != nil {
					return
				}
				switch buf[3] {
				case 0x01:
					if _, err := io.ReadFull(conn, buf[:4]); err != nil {
						return
					}
				case 0x03:
					if _, err := io.ReadFull(conn, buf[:1]); err != nil {
						return
					}
					if _, err := io.ReadFull(conn, buf[:int(buf[0])]); err != nil {
						return
					}
				case 0x04:
					if _, err := io.ReadFull(conn, buf[:16]); err != nil {
						return
					}
				}
				if _, err := io.ReadFull(conn, buf[:2]); err != nil {
					return
				}
				_ = binary.BigEndian.Uint16(buf[:2])
				if _, err := conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
					return
				}
				_, _ = io.Copy(io.Discard, conn)
			}(c)
		}
	}()
	return ln.Addr().String()
}

// 투명 프록시 준비 완료: ProxyAddr은 로컬 SOCKS5 주소를 반환한다(socks5 scheme,
// Go http.Transport 등 소비자와 호환).
func TestProxyAddrTransparentRunning(t *testing.T) {
	up := startFakeSocks5Upstream(t)
	tp := egress.NewTransparent(egress.TransparentConfig{
		Enabled:      true,
		ListenSocks5: "127.0.0.1:0",
		ListenTCP:    "127.0.0.1:0",
		ListenDNS:    "127.0.0.1:0",
		Upstream:     "socks5://" + up,
	})
	if err := tp.Open(); err != nil {
		t.Fatal(err)
	}
	defer tp.Close()
	m := &Manager{transparent: tp}
	if got := m.ProxyAddr(); got != tp.Socks5URL() {
		t.Fatalf("ProxyAddr = %q，应为本地 SOCKS5 %q", got, tp.Socks5URL())
	}
}

// 투명 프록시 켜짐 + 시작 실패: fail-closed 센티널, 절대 직접 연결하지 않음(신원 은닉 우선).
func TestProxyAddrTransparentFailClosed(t *testing.T) {
	tp := egress.NewTransparent(egress.TransparentConfig{
		Enabled:      true,
		ListenSocks5: "127.0.0.1:0",
		Upstream:     "", // 업스트림 없음: Open 반드시 실패
	})
	if err := tp.Open(); err == nil {
		t.Fatal("无上游应启动失败")
	}
	defer tp.Close()
	m := &Manager{transparent: tp}
	if got := m.ProxyAddr(); got != strictEgressBlockProxy {
		t.Fatalf("ProxyAddr = %q，应返回严格出口哨兵（fail-closed）", got)
	}
}

// 투명 프록시 비활성: 동작 불변(전역 프록시 폴백 등 기존 분기 유지).
func TestProxyAddrWithoutTransparentUnchanged(t *testing.T) {
	m := &Manager{globalProxy: "http://10.0.0.1:3128"}
	if got := m.ProxyAddr(); got != "http://10.0.0.1:3128" {
		t.Fatalf("ProxyAddr = %q", got)
	}
}
