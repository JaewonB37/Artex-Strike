package egress

// DNS 강제 원격 해석 전달기: 로컬 UDP DNS 수신(iptables가 53/udp를 REDIRECT하거나 시스템 해석기를
// 직접 지정)으로 받은 DNS 질의를 상위 프록시 체인을 통해 TCP DNS(RFC 1035 §4.2.2: 2바이트 길이
// 접두 + 메시지)로 원격 해석 서버에 전달하고 응답을 그대로 돌려준다.
//
// TCP인 이유: SOCKS5 체인은 스트림 지향이라 DNS 기본인 UDP 질의를 바로 전달할 수 없다.
// TCP DNS는 표준 프로토콜(모든 권한/재귀 해석기가 지원)이고 메시지 의미가 UDP와 완전히 같아,
// 전달기는 DNS 내용을 해석하지 않고 UDP↔TCP만 옮긴다. 질의 해석은 원격에서 일어나
// 로컬 시스템 해석기 누출면이 0이다(53/udp REDIRECT와 socks5h 체인 조합).

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"time"
)

// DNS 전달 기본 파라미터.
const (
	defaultDNSForwardAddr   = "127.0.0.1:1053"
	defaultDNSRemoteServer  = "1.1.1.1:53"
	defaultDNSTimeout       = 10 * time.Second
	defaultDNSMaxConcurrent = 64
	// maxUDPDNSResponse는 UDP 응답의 캡슐 상한(EDNS 통상 1232). 넘으면 TC 비트를 세워 자르고
	// 클라이언트가 프로토콜에 따라 TCP로 다시 질의한다(여전히 체인 경유).
	maxUDPDNSResponse = 1232
)

// dnsForwardConfig는 DNS 전달기를 설정한다.
type dnsForwardConfig struct {
	// Addr은 UDP 수신 주소(기본 127.0.0.1:1053).
	Addr string
	// Remote는 원격 DNS 서버 host:port(기본 1.1.1.1:53. 도메인도 지원하며 체인 다이얼 때
	// ATYP=0x03으로 상위가 해석).
	Remote string
	// Dial은 상위 프록시 체인으로 TCP 연결을 연다(SOCKS5/투명 TCP와 같은 체인 공용).
	Dial func(ctx context.Context, target string) (net.Conn, error)
	// Timeout은 질의당 예산(기본 10s).
	Timeout time.Duration
	// MaxConcurrent는 동시에 진행하는 원격 질의를 제한(기본 64).
	MaxConcurrent int
}

func (c dnsForwardConfig) withDefaults() dnsForwardConfig {
	if strings.TrimSpace(c.Addr) == "" {
		c.Addr = defaultDNSForwardAddr
	}
	if strings.TrimSpace(c.Remote) == "" {
		c.Remote = defaultDNSRemoteServer
	}
	if c.Timeout <= 0 {
		c.Timeout = defaultDNSTimeout
	}
	if c.MaxConcurrent <= 0 {
		c.MaxConcurrent = defaultDNSMaxConcurrent
	}
	return c
}

type dnsForwarder struct {
	cfg  dnsForwardConfig
	conn *net.UDPConn
	sem  chan struct{}
	stop chan struct{}
	once sync.Once
	wg   sync.WaitGroup
}

// startDNSForwarder는 UDP DNS 전달기를 바인드하고 시작한다.
func startDNSForwarder(cfg dnsForwardConfig) (*dnsForwarder, error) {
	cfg = cfg.withDefaults()
	if cfg.Dial == nil {
		return nil, errors.New("DNS 포워더에 프록시 체인 다이얼러가 없음")
	}
	addr, err := net.ResolveUDPAddr("udp", cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("DNS 포워딩 리스닝 주소가 잘못됨: %w", err)
	}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("DNS 포워딩 리스닝 %s 실패: %w", cfg.Addr, err)
	}
	f := &dnsForwarder{
		cfg:  cfg,
		conn: conn,
		sem:  make(chan struct{}, cfg.MaxConcurrent),
		stop: make(chan struct{}),
	}
	f.wg.Add(1)
	go f.serve()
	return f, nil
}

func (f *dnsForwarder) addr() string {
	if f == nil || f.conn == nil {
		return ""
	}
	return f.conn.LocalAddr().String()
}

func (f *dnsForwarder) Close() error {
	if f == nil {
		return nil
	}
	var closeErr error
	f.once.Do(func() {
		close(f.stop)
		closeErr = f.conn.Close()
	})
	f.wg.Wait()
	return closeErr
}

func (f *dnsForwarder) stopping() bool {
	select {
	case <-f.stop:
		return true
	default:
		return false
	}
}

func (f *dnsForwarder) serve() {
	defer f.wg.Done()
	buf := make([]byte, 4096)
	for {
		n, client, err := f.conn.ReadFromUDP(buf)
		if err != nil {
			if f.stopping() || errors.Is(err, net.ErrClosed) {
				return
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			log.Printf("[egress] DNS 포워딩 읽기 실패: %v", err)
			return
		}
		msg := make([]byte, n)
		copy(msg, buf[:n])
		f.wg.Add(1)
		go func(query []byte, from *net.UDPAddr) {
			defer f.wg.Done()
			f.handleQuery(query, from)
		}(msg, client)
	}
}

// handleQuery는 표준 질의(QR=0)에만 응답한다. 응답 메시지는 버린다(전달 반사면을 만들지 않음).
func (f *dnsForwarder) handleQuery(query []byte, from *net.UDPAddr) {
	if len(query) < 12 {
		return // 메시지가 너무 짧아 유효한 DNS 헤더가 아니다
	}
	if query[2]&0x80 != 0 {
		return // QR=1: 응답이며 질의가 아니다
	}
	select {
	case f.sem <- struct{}{}:
		defer func() { <-f.sem }()
	case <-f.stop:
		return
	default:
		return // 동시 실행 가득: 질의를 버리고 클라이언트가 타임아웃 후 재시도
	}

	ctx, cancel := context.WithTimeout(context.Background(), f.cfg.Timeout)
	defer cancel()
	conn, err := f.cfg.Dial(ctx, f.cfg.Remote)
	if err != nil {
		log.Printf("[egress] DNS 원격 조회 연결 실패: %v", err)
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(f.cfg.Timeout))

	// TCP DNS 프레임: 2바이트 길이 접두 + 메시지.
	frame := make([]byte, 2+len(query))
	frame[0] = byte(len(query) >> 8)
	frame[1] = byte(len(query))
	copy(frame[2:], query)
	if _, err := conn.Write(frame); err != nil {
		return
	}
	var lenBuf [2]byte
	if _, err := readFull(conn, lenBuf[:]); err != nil {
		return
	}
	respLen := int(lenBuf[0])<<8 | int(lenBuf[1])
	if respLen <= 0 || respLen > 65535 {
		return
	}
	resp := make([]byte, respLen)
	if _, err := readFull(conn, resp); err != nil {
		return
	}

	// UDP 캡슐 상한: 넘으면 프로토콜에 따라 TC 비트를 세워 자르고 클라이언트가 TCP로 재질의(체인 경유).
	if len(resp) > maxUDPDNSResponse {
		resp = resp[:maxUDPDNSResponse]
		resp[2] |= 0x02 // TC bit
	}
	_, _ = f.conn.WriteToUDP(resp, from)
}

// readFull은 io.ReadFull의 최소 인라인이다(읽기 두 곳 때문에 io를 들이지 않으려고).
func readFull(conn net.Conn, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := conn.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}
