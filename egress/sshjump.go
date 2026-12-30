package egress

// SSH 점프(v0.7.1): 인가된 호스트 한 대를 SOCKS5 출구로 쓴다.
//
// 방법: x/crypto/ssh로 점프 호스트에 연결 → 로컬 127.0.0.1:임의 포트 수신 → 최소 SOCKS5 서비스 구현
// → CONNECT마다 ssh.Client.Dial로 전달. 스캐너/worker는 프록시를 127.0.0.1:port로 지정하기만 하면
// 트래픽이 점프 호스트에서 나가며, 점프 호스트에 아무것도 설치할 필요가 없다.
//
// 경계: 명시 설정한 점프 호스트만 허용, 평문 키를 저장하지 않으며(키는 자격 증명 금고), 루프백만 수신.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

type Provider struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	User         string `json:"user"`
	CredentialID int64  `json:"credential_id,omitempty"`
}

type running struct {
	provider Provider
	ln       net.Listener
	client   *ssh.Client
	addr     string
	started  time.Time
}

type Manager struct {
	mu      sync.Mutex
	running map[int64]*running
}

func NewManager() *Manager { return &Manager{running: map[int64]*running{}} }

type Auth struct {
	Password   string
	PrivateKey string
}

// Start는 SSH 연결을 맺고 로컬에 SOCKS5를 띄운다. 로컬 프록시 주소(socks5://127.0.0.1:port)를 반환.
func (m *Manager) Start(ctx context.Context, p Provider, a Auth) (string, error) {
	if p.Host == "" || p.Port <= 0 || p.User == "" {
		return "", errors.New("점프 호스트 host/port/user는 필수입니다")
	}
	var methods []ssh.AuthMethod
	if a.PrivateKey != "" {
		signer, err := ssh.ParsePrivateKey([]byte(a.PrivateKey))
		if err != nil {
			return "", fmt.Errorf("개인 키 파싱 실패: %w", err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if a.Password != "" {
		methods = append(methods, ssh.Password(a.Password))
	}
	if len(methods) == 0 {
		return "", errors.New("비밀번호 또는 개인 키가 없습니다")
	}
	cfg := &ssh.ClientConfig{
		User:            p.User,
		Auth:            methods,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // 점프 호스트는 사용자가 명시 설정한다. 이후 지문 고정을 추가할 수 있다
		Timeout:         10 * time.Second,
	}
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	d := net.Dialer{}
	conn, err := d.DialContext(dialCtx, "tcp", net.JoinHostPort(p.Host, strconv.Itoa(p.Port)))
	if err != nil {
		return "", fmt.Errorf("점프 호스트 연결 실패: %w", err)
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, net.JoinHostPort(p.Host, strconv.Itoa(p.Port)), cfg)
	if err != nil {
		_ = conn.Close()
		return "", fmt.Errorf("SSH 핸드셰이크 실패: %w", err)
	}
	client := ssh.NewClient(c, chans, reqs)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = client.Close()
		return "", err
	}
	r := &running{provider: p, ln: ln, client: client, addr: ln.Addr().String(), started: time.Now()}
	m.mu.Lock()
	if old := m.running[p.ID]; old != nil {
		old.ln.Close()
		old.client.Close()
	}
	m.running[p.ID] = r
	m.mu.Unlock()
	go m.serve(ln, client)
	return "socks5://" + r.addr, nil
}

func (m *Manager) Stop(id int64) bool {
	m.mu.Lock()
	r := m.running[id]
	delete(m.running, id)
	m.mu.Unlock()
	if r == nil {
		return false
	}
	_ = r.ln.Close()
	_ = r.client.Close()
	return true
}

func (m *Manager) Status(id int64) (addr string, since time.Time, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.running[id]
	if r == nil {
		return "", time.Time{}, false
	}
	return "socks5://" + r.addr, r.started, true
}

func (m *Manager) serve(ln net.Listener, client *ssh.Client) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go handleSOCKS(c, client.Dial)
	}
}

// handleSOCKS는 최소 SOCKS5다(무인증, CONNECT, IPv4/도메인/IPv6).
func handleSOCKS(c net.Conn, dial func(network, addr string) (net.Conn, error)) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	buf := make([]byte, 512)
	if _, err := io.ReadFull(c, buf[:2]); err != nil {
		return
	}
	if buf[0] != 0x05 {
		return
	}
	n := int(buf[1])
	if _, err := io.ReadFull(c, buf[:n]); err != nil {
		return
	}
	if _, err := c.Write([]byte{0x05, 0x00}); err != nil {
		return
	}
	if _, err := io.ReadFull(c, buf[:4]); err != nil {
		return
	}
	if buf[1] != 0x01 { // CONNECT only
		_, _ = c.Write([]byte{0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	var host string
	switch buf[3] {
	case 0x01:
		if _, err := io.ReadFull(c, buf[:4]); err != nil {
			return
		}
		host = net.IP(buf[:4]).String()
	case 0x03:
		if _, err := io.ReadFull(c, buf[:1]); err != nil {
			return
		}
		l := int(buf[0])
		if _, err := io.ReadFull(c, buf[:l]); err != nil {
			return
		}
		host = string(buf[:l])
	case 0x04:
		if _, err := io.ReadFull(c, buf[:16]); err != nil {
			return
		}
		host = net.IP(buf[:16]).String()
	default:
		return
	}
	if _, err := io.ReadFull(c, buf[:2]); err != nil {
		return
	}
	port := int(binary.BigEndian.Uint16(buf[:2]))
	target := net.JoinHostPort(host, strconv.Itoa(port))
	up, err := dial("tcp", target)
	if err != nil {
		log.Printf("[egress] ssh jump dial %s: %v", target, err)
		_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer up.Close()
	_ = c.SetDeadline(time.Time{})
	if _, err := c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, c); done <- struct{}{} }()
	go func() { _, _ = io.Copy(c, up); done <- struct{}{} }()
	<-done
}
