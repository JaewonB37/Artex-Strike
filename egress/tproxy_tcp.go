package egress

// 투명 TCP 전달(iptables REDIRECT의 착지점).
//
// 클라이언트는 전혀 모른다: Linux에서 iptables -t nat OUTPUT 체인이 로컬 아웃바운드 TCP SYN의
// 목적지 포트를 바꿔 이 수신기로 밀어넣으며 연결 자체는 맨 TCP다(nmap half-open SYN처럼 프록시
// 환경 변수를 안 보는 맨 socket도 못 빠져나간다). 서버는 SO_ORIGINAL_DST로 REDIRECT 전의 원래
// 목적지 IP:PORT를 복원해 상위 프록시 체인으로 다이얼하고 양방향 전달한다.
//
// 플랫폼 호환: 원래 목적지 복원(SO_ORIGINAL_DST)은 Linux 전용 시스템 콜이며 tproxy_linux.go에
// 있다. 다른 플랫폼은 tproxy_other.go의 스텁이며 투명 TCP 수신을 시작하지 않고 전체가
// 「로컬 SOCKS5 + DNS 전달」 모드로 퇴화한다(transparent.go의 Open 참조).

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrTransparentTCPNotLinux: Linux가 아닌 플랫폼에서 투명 TCP 전달을 명시 활성화하면 반환.
var ErrTransparentTCPNotLinux = errors.New("투명 TCP 포워딩(SO_ORIGINAL_DST)은 Linux만 지원; 이 플랫폼은 SOCKS5 모드로 폴백")

// ErrTransparentTCPIPv6Unsupported: 투명 전달은 현재 IPv4만 지원.
var ErrTransparentTCPIPv6Unsupported = errors.New("투명 TCP 포워딩은 현재 IPv4만 지원")

// 투명 TCP 기본 파라미터(로컬 SOCKS5와 동일).
const (
	defaultTransparentTCPAddr = "127.0.0.1:1081"

	// afInet 对应 Linux struct sockaddr_in.sin_family 的 AF_INET。
	afInet = 2
	// sockaddrInSize 是 Linux 上 sizeof(struct sockaddr_in)。
	sockaddrInSize = 16
)

// TCPRedirectConfig는 투명 TCP 수신기를 설정한다.
type TCPRedirectConfig struct {
	// Addr은 IPv4 수신 주소(기본 127.0.0.1:1081)이며 iptables REDIRECT가 이를 가리킨다.
	Addr string
	// MaxConcurrent는 동시에 활성인 전달 스트림을 제한(기본 64).
	MaxConcurrent int
	// HandshakeTimeout은 원래 목적지 복원 단계를 제한(기본 10s).
	HandshakeTimeout time.Duration
	// DialTimeout은 프록시 체인을 거치는 아웃바운드 다이얼을 제한(기본 30s).
	DialTimeout time.Duration
	// IdleTimeout은 전달 단계의 양방향 유휴 타임아웃(기본 2m).
	IdleTimeout time.Duration
	// Dial은 상위 프록시 체인으로 원래 목적지에 연결을 연다.
	Dial func(ctx context.Context, target string) (net.Conn, error)
	// Drop이 true면 연결을 바로 버린다. 운영 환경의 자기 고리 방지용: 복원한 원래 목적지가
	// 상위/수신기 자신을 가리키면(iptables 규칙 누락) 계속 전달하면 다이얼 고리가 생긴다.
	Drop func(ip net.IP, port int) bool
	// origDst는 원래 목적지를 복원한다. 운영 환경은 SO_ORIGINAL_DST(tproxy_linux.go)이고
	// 테스트는 가짜 구현을 주입한다(그래서 이 파일은 크로스 플랫폼으로 컴파일·테스트 가능).
	origDst func(conn net.Conn) (net.IP, int, error)
}

func (c TCPRedirectConfig) withDefaults() TCPRedirectConfig {
	if strings.TrimSpace(c.Addr) == "" {
		c.Addr = defaultTransparentTCPAddr
	}
	if c.MaxConcurrent <= 0 {
		c.MaxConcurrent = defaultSocks5MaxConcurrent
	}
	if c.HandshakeTimeout <= 0 {
		c.HandshakeTimeout = defaultSocks5HandshakeTimeout
	}
	if c.DialTimeout <= 0 {
		c.DialTimeout = defaultSocks5DialTimeout
	}
	if c.IdleTimeout <= 0 {
		c.IdleTimeout = defaultSocks5IdleTimeout
	}
	if c.Dial == nil {
		var d net.Dialer
		c.Dial = func(ctx context.Context, target string) (net.Conn, error) {
			return d.DialContext(ctx, "tcp", target)
		}
	}
	if c.origDst == nil {
		c.origDst = originalDstIPv4
	}
	return c
}

type tcpRedirectServer struct {
	cfg  TCPRedirectConfig
	ln   net.Listener
	sem  chan struct{}
	stop chan struct{}
	once sync.Once
	wg   sync.WaitGroup

	mu     sync.Mutex
	active map[net.Conn]struct{}
}

// startTCPRedirect는 투명 TCP 수신기를 바인드해 시작한다.
func startTCPRedirect(cfg TCPRedirectConfig) (*tcpRedirectServer, error) {
	cfg = cfg.withDefaults()
	ln, err := net.Listen("tcp4", cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("투명 TCP 리스닝 %s 실패: %w", cfg.Addr, err)
	}
	s := &tcpRedirectServer{
		cfg:    cfg,
		ln:     ln,
		sem:    make(chan struct{}, cfg.MaxConcurrent),
		stop:   make(chan struct{}),
		active: map[net.Conn]struct{}{},
	}
	s.wg.Add(1)
	go s.serve()
	return s, nil
}

func (s *tcpRedirectServer) addr() string {
	if s == nil || s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

func (s *tcpRedirectServer) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.once.Do(func() {
		close(s.stop)
		closeErr = s.ln.Close()
		s.mu.Lock()
		for c := range s.active {
			_ = c.Close()
		}
		s.mu.Unlock()
	})
	s.wg.Wait()
	return closeErr
}

func (s *tcpRedirectServer) stopping() bool {
	select {
	case <-s.stop:
		return true
	default:
		return false
	}
}

func (s *tcpRedirectServer) track(c net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping() {
		return false
	}
	s.active[c] = struct{}{}
	return true
}

func (s *tcpRedirectServer) untrack(c net.Conn) {
	s.mu.Lock()
	delete(s.active, c)
	s.mu.Unlock()
}

func (s *tcpRedirectServer) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if s.stopping() || errors.Is(err, net.ErrClosed) {
				return
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			log.Printf("[egress] 투명 TCP accept 실패: %v", err)
			return
		}
		if !s.track(conn) {
			_ = conn.Close()
			return
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			defer s.untrack(c)
			defer c.Close()
			s.handleConn(c)
		}(conn)
	}
}

func (s *tcpRedirectServer) handleConn(client net.Conn) {
	// 1. 원래 목적지 복원(SO_ORIGINAL_DST), 핸드셰이크 타임아웃을 따른다.
	_ = client.SetDeadline(time.Now().Add(s.cfg.HandshakeTimeout))
	origIP, origPort, err := s.recoverOriginalDst(client)
	if err != nil {
		return
	}
	// 클라이언트가 수신 포트에 직접 연결(REDIRECT 없음)하면 origDst가 자신을 가리킨다: 고리 방지로 버린다.
	if isSelfRedirect(origIP, origPort, s.ln.Addr()) {
		return
	}
	// 복원한 목적지가 상위/수신기 자신(iptables 면제 누락)이면: 다이얼 고리 방지로 버린다.
	if s.cfg.Drop != nil && s.cfg.Drop(origIP, origPort) {
		return
	}

	// 2. 동시 실행 상한.
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	default:
		return
	}

	// 3. 프록시 체인으로 다이얼.
	target := net.JoinHostPort(origIP.String(), strconv.Itoa(origPort))
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.DialTimeout)
	defer cancel()
	upstream, err := s.cfg.Dial(ctx, target)
	if err != nil {
		log.Printf("[egress] 투명 TCP 다이얼 %s 실패: %v", target, err)
		return
	}
	if !s.track(upstream) {
		_ = upstream.Close()
		return
	}
	defer s.untrack(upstream)
	defer upstream.Close()

	// 4. 양방향 전달(클라이언트와 협상할 프로토콜이 없어 바로 바이트를 옮긴다).
	_ = client.SetDeadline(time.Time{})
	relayBidirectional(client, upstream, s.cfg.IdleTimeout)
}

// recoverOriginalDst는 원래 목적지를 복원한다. 타임아웃과 중지 감지가 있어 getsockopt가 막혀도 빠져나온다.
func (s *tcpRedirectServer) recoverOriginalDst(client net.Conn) (net.IP, int, error) {
	type res struct {
		ip   net.IP
		port int
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		ip, port, err := s.cfg.origDst(client)
		ch <- res{ip: ip, port: port, err: err}
	}()
	timer := time.NewTimer(s.cfg.HandshakeTimeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, 0, r.err
		}
		if r.ip == nil || r.ip.To4() == nil {
			return nil, 0, ErrTransparentTCPIPv6Unsupported
		}
		if r.port <= 0 || r.port > 65535 {
			return nil, 0, fmt.Errorf("원본 대상 포트가 잘못됨: %d", r.port)
		}
		if r.ip.To4().IsUnspecified() {
			return nil, 0, fmt.Errorf("원본 대상 IP가 지정되지 않음")
		}
		return r.ip.To4(), r.port, nil
	case <-timer.C:
		return nil, 0, context.DeadlineExceeded
	case <-s.stop:
		return nil, 0, net.ErrClosed
	}
}

// parseOriginalDstIPv4는 getsockopt(SOL_IP, SO_ORIGINAL_DST)가 반환한 Linux struct sockaddr_in을 해석한다:
//
//	bytes 0..1:  sin_family(호스트 바이트 순서 uint16, AF_INET=2여야 함)
//	bytes 2..3:  sin_port(네트워크 바이트 순서 uint16, 1..65535)
//	bytes 4..7:  sin_addr(4바이트 IPv4, 0.0.0.0 불가)
//	bytes 8..15: sin_zero
func parseOriginalDstIPv4(raw []byte) (net.IP, int, error) {
	if len(raw) < sockaddrInSize {
		return nil, 0, fmt.Errorf("SO_ORIGINAL_DST 버퍼가 너무 짧음: %d바이트, %d 필요", len(raw), sockaddrInSize)
	}
	family := binary.NativeEndian.Uint16(raw[0:2])
	if family != afInet {
		if family == 10 { // Linux AF_INET6
			return nil, 0, ErrTransparentTCPIPv6Unsupported
		}
		return nil, 0, fmt.Errorf("SO_ORIGINAL_DST 주소 패밀리 미지원: %d(AF_INET=%d 필요)", family, afInet)
	}
	port := int(binary.BigEndian.Uint16(raw[2:4]))
	if port <= 0 || port > 65535 {
		return nil, 0, fmt.Errorf("SO_ORIGINAL_DST 포트가 잘못됨: %d", port)
	}
	ip := net.IPv4(raw[4], raw[5], raw[6], raw[7]).To4()
	if ip == nil || ip.IsUnspecified() {
		return nil, 0, fmt.Errorf("SO_ORIGINAL_DST IP가 잘못됨: %v", ip)
	}
	return ip, port, nil
}

// isSelfRedirect는 복원한 원래 목적지가 투명 수신기 자신인지 판정한다(클라이언트가 REDIRECT 없이
// 수신 포트에 직접 연결한 전형적 형태). 맞으면 고리 방지로 버린다.
func isSelfRedirect(origIP net.IP, origPort int, localAddr net.Addr) bool {
	if origIP == nil || origPort <= 0 || localAddr == nil {
		return false
	}
	localTCP, ok := localAddr.(*net.TCPAddr)
	if !ok || localTCP == nil || localTCP.Port != origPort {
		return false
	}
	if localTCP.IP == nil || localTCP.IP.IsUnspecified() {
		return true
	}
	return origIP.Equal(localTCP.IP)
}
