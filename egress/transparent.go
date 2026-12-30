package egress

// 투명 프록시 전달(아웃바운드 신원 은닉 핵심): ARTEX-CC의 traffic/socks5.go와
// traffic/transparent.go 설계를 이식했고(원 저장소는 코드는 완전했지만 호출하는 곳이 없었다),
// Pojun egress 경로에서 다시 구현해 연결했다.
//
// 구성(Transparent.Open이 차례로 띄움):
//  1. 로컬 SOCKS5 서버(socks5.go) — 도구 프록시 트래픽(curl/sqlmap/ALL_PROXY 등)을 받는다.
//     CONNECT 대상 도메인은 로컬에서 해석하지 않고 상위 체인에 그대로 넘긴다(socks5h 의미);
//  2. 투명 TCP REDIRECT 수신(tproxy_*.go, Linux만) — iptables가 로컬 아웃바운드 TCP SYN을
//     밀어넣고 SO_ORIGINAL_DST로 원래 목적지를 복원해 체인으로 다이얼한다. nmap half-open 같은
//     맨 socket은 프록시 환경 변수를 안 보므로 이 계층만 막을 수 있다;
//  3. DNS 전달기(dnsproxy.go) — 53/udp를 REDIRECT해 받은 질의를 체인의 TCP DNS로 원격 해석
//     서버에 전달해 로컬 해석기 누출면이 0;
//  4. 상위 체인(chain.go) — 위 셋의 유일한 아웃바운드 통로이며 사용자 프록시 풀 입구
//     (로컬 sing-box mixed-port 또는 외부 SOCKS5)를 가리킨다.
//
// 플랫폼 호환: 투명 TCP와 iptables는 Linux만(tproxySupported). Windows/macOS는 자동으로
// 「SOCKS5 + DNS 전달」 모드로 퇴화한다 — HTTP류와 SOCKS5 지원 도구는 여전히 체인을 타지만 맨
// socket은 강제 차단할 수 없다(문서에 설명 있음). 시작 실패는 fail-closed: 호출 측
// (server.Manager.ProxyAddr)이 Running()=false면 센티널 프록시를 주입해 요청을 실패시키며 직접 연결로
// 절대 되돌아가지 않는다.

import (
	"errors"
	"log"
	"net"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TransparentConfig는 투명 프록시 전달의 전체 설정이다(config.json의
// egress.transparent 절에 대응. 필드 의미는 config.example.json의 주석 참조).
type TransparentConfig struct {
	// Enabled는 server 쪽이 config.json을 읽을 때 쓴다. egress 패키지에서는 Open이 곧 활성화.
	Enabled bool
	// ListenSocks5 로컬 SOCKS5 수신(기본 127.0.0.1:1080).
	ListenSocks5 string
	// ListenTCP 투명 TCP REDIRECT 수신(기본 127.0.0.1:1081, Linux만).
	ListenTCP string
	// ListenDNS DNS 전달 UDP 수신(기본 127.0.0.1:1053).
	ListenDNS string
	// Upstream 상위 프록시 체인 입구: socks5://[user:pass@]host:port(sing-box
	// mixed-port 또는 외부 socks5). 비면 → Open 실패(fail-closed).
	Upstream string
	// RemoteDNS 원격 DNS 서버 host:port(기본 1.1.1.1:53, 도메인 가능).
	RemoteDNS string
	// NetNS 선택: iptables 규칙을 적용할 네트워크 네임스페이스(Linux, 비면 로컬).
	NetNS string
	// ApplyIPTables 플랫폼이 REDIRECT 규칙을 자동으로 걸고 정리할지(기본 끔. 끄면 시작 로그에
	// 동등한 규칙을 출력해 수동 실행할 수 있게 한다). Linux만 유효.
	ApplyIPTables bool
	// ExcludeCIDRs REDIRECT 면제 대역(기본은 루프백과 RFC1918 사설망 포함, withDefaults 참조).
	ExcludeCIDRs []string
	// MaxConcurrent 각 수신기의 동시 실행 상한(기본 64).
	MaxConcurrent int
	// HandshakeTimeout / DialTimeout / IdleTimeout / DNSTimeout（默认 10s/30s/2m/10s）。
	HandshakeTimeout time.Duration
	DialTimeout      time.Duration
	IdleTimeout      time.Duration
	DNSTimeout       time.Duration
}

func (c TransparentConfig) withDefaults() TransparentConfig {
	if strings.TrimSpace(c.ListenSocks5) == "" {
		c.ListenSocks5 = defaultSocks5Addr
	}
	if strings.TrimSpace(c.ListenTCP) == "" {
		c.ListenTCP = defaultTransparentTCPAddr
	}
	if strings.TrimSpace(c.ListenDNS) == "" {
		c.ListenDNS = defaultDNSForwardAddr
	}
	if strings.TrimSpace(c.RemoteDNS) == "" {
		c.RemoteDNS = defaultDNSRemoteServer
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
	if c.DNSTimeout <= 0 {
		c.DNSTimeout = defaultDNSTimeout
	}
	if c.ExcludeCIDRs == nil {
		// 루프백과 RFC1918 사설망을 기본 면제: 내부망 대상(전형적 인가 테스트 대상)은 강제 가로채지 않고
		// 공인망 대상은 모두 체인을 탄다. 전부 가로채려면 exclude_cidrs: []를 명시 설정.
		c.ExcludeCIDRs = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}
	}
	return c
}

// Transparent는 투명 프록시 전달의 실행 핸들이다. Open 뒤 각 수신기가 병렬 서비스하고,
// Close는 역순으로 회수한다(iptables 규칙 정리 포함, best-effort).
type Transparent struct {
	cfg   TransparentConfig
	chain *upstreamChain
	socks *socks5Server
	tcp   *tcpRedirectServer
	dns   *dnsForwarder

	mu      sync.Mutex
	lastErr error // Open 실패 사유(fail-closed 상태 표시용)
}

// NewTransparent는 핸들을 만든다(포트를 열지 않음. Open에서 유효).
func NewTransparent(cfg TransparentConfig) *Transparent {
	return &Transparent{cfg: cfg.withDefaults()}
}

// Open은 상위를 해석하고 SOCKS5, 투명 TCP(Linux), DNS 전달기를 차례로 띄운다.
// ApplyIPTables면(Linux만) REDIRECT 규칙을 건다. 어느 단계든 실패하면 띄운 수신기를 되돌리고
// 오류를 기록한다 — 호출 측은 fail-closed해야 한다.
func (t *Transparent) Open() error {
	if t == nil {
		return errors.New("투명 프록시 핸들이 비어 있음")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.socks != nil {
		return errors.New("투명 프록시가 시작됨")
	}

	chain, err := newUpstreamChain(t.cfg.Upstream, t.cfg.DialTimeout)
	if err != nil {
		t.lastErr = err
		return err
	}
	t.chain = chain

	rollback := func(err error) error {
		t.lastErr = err
		t.closeLocked()
		return err
	}

	socks, err := startSOCKS5(SOCKS5Config{
		Addr:             t.cfg.ListenSocks5,
		MaxConcurrent:    t.cfg.MaxConcurrent,
		HandshakeTimeout: t.cfg.HandshakeTimeout,
		DialTimeout:      t.cfg.DialTimeout,
		IdleTimeout:      t.cfg.IdleTimeout,
		Dial:             chain.dial,
	})
	if err != nil {
		return rollback(err)
	}
	t.socks = socks

	if tproxySupported {
		tcp, err := startTCPRedirect(TCPRedirectConfig{
			Addr:             t.cfg.ListenTCP,
			MaxConcurrent:    t.cfg.MaxConcurrent,
			HandshakeTimeout: t.cfg.HandshakeTimeout,
			DialTimeout:      t.cfg.DialTimeout,
			IdleTimeout:      t.cfg.IdleTimeout,
			Dial:             chain.dial,
			Drop:             t.loopGuard(),
		})
		if err != nil {
			return rollback(err)
		}
		t.tcp = tcp
	} else {
		log.Printf("[egress] 투명 TCP REDIRECT는 Linux만 지원(현재 %s/%s): 베어 소켓은 강제 인터셉트할 수 없어 SOCKS5+DNS 모드로 폴백", runtime.GOOS, runtime.GOARCH)
	}

	dns, err := startDNSForwarder(dnsForwardConfig{
		Addr:          t.cfg.ListenDNS,
		Remote:        t.cfg.RemoteDNS,
		Dial:          chain.dial,
		Timeout:       t.cfg.DNSTimeout,
		MaxConcurrent: t.cfg.MaxConcurrent,
	})
	if err != nil {
		return rollback(err)
	}
	t.dns = dns

	if t.cfg.ApplyIPTables {
		if !tproxySupported {
			log.Printf("[egress] apply_iptables는 Linux에서만 유효, 현재 플랫폼은 무시(REDIRECT 강제 인터셉트 없음)")
		} else if err := applyRedirectRules(buildRedirectRules(t.cfg), t.cfg.NetNS); err != nil {
			return rollback(err)
		}
	}

	t.lastErr = nil
	log.Printf("[egress] 투명 프록시 포워딩 활성화됨: socks5=%s tcp=%s dns=%s upstream=%s remote_dns=%s netns=%q apply_iptables=%v",
		t.socks.addr(), tcpAddr(t.tcp), t.dns.addr(), chain.upstreamHostPort(), t.cfg.RemoteDNS, t.cfg.NetNS, t.cfg.ApplyIPTables)
	if tproxySupported && !t.cfg.ApplyIPTables {
		log.Printf("[egress] 알림: apply_iptables가 꺼져 있어 베어 소켓이 강제 인터셉트되지 않음; 동등 규칙은 applyRedirectRules/buildRedirectRules로 생성 가능(docs/투명 프록시 포워딩.md 참고)")
	}
	return nil
}

// Close는 모든 수신기를 멈추고 iptables 규칙을 정리한다(best-effort, 반복 호출 가능).
func (t *Transparent) Close() error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closeLocked()
}

func (t *Transparent) closeLocked() error {
	var firstErr error
	if t.cfg.ApplyIPTables && tproxySupported {
		removeRedirectRules(buildRedirectRules(t.cfg), t.cfg.NetNS)
	}
	if t.dns != nil {
		if err := t.dns.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		t.dns = nil
	}
	if t.tcp != nil {
		if err := t.tcp.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		t.tcp = nil
	}
	if t.socks != nil {
		if err := t.socks.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		t.socks = nil
	}
	t.chain = nil
	return firstErr
}

// Running은 시작에 성공해 서비스 중인지 알려준다(false면 호출 측은 fail-closed해야 함).
func (t *Transparent) Running() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.socks != nil && t.lastErr == nil
}

// LastError는 Open 실패 사유를 반환한다(nil = 정상).
func (t *Transparent) LastError() error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastErr
}

// Socks5Addr은 로컬 SOCKS5 수신 주소를 반환한다(예 127.0.0.1:1080. 시작 전이면 빈 값).
func (t *Transparent) Socks5Addr() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.socks == nil {
		return ""
	}
	return t.socks.addr()
}

// Socks5URL은 ALL_PROXY / EGRESS_PROXY에 바로 넣을 수 있는 로컬 SOCKS5 주소를 반환한다.
// 로컬 SOCKS5 서버는 그 자체로 socks5h 의미(도메인 원격 해석)이며, socks5만 인정하는
// Go http.Transport 같은 소비자에 맞춰 scheme은 socks5를 쓴다.
func (t *Transparent) Socks5URL() string {
	if a := t.Socks5Addr(); a != "" {
		return "socks5://" + a
	}
	return ""
}

// loopGuard는 투명 TCP의 자기 고리 방지 판정을 만든다: 복원한 원래 목적지가 수신 포트 셋이나
// 상위 자신을 가리키면(iptables 면제 누락) 모두 버린다 — 아니면 다이얼이 다시 REDIRECT에 걸려
// 고리가 된다. 상위가 도메인이면 생성 때 한 번 해석한다(메타데이터 용도, 대상 트래픽에 관여하지 않음).
func (t *Transparent) loopGuard() func(ip net.IP, port int) bool {
	drop := map[string]bool{}
	add := func(addr string) {
		host, portStr, err := net.SplitHostPort(strings.TrimSpace(addr))
		if err != nil {
			return
		}
		ips := []net.IP{net.ParseIP(strings.Trim(host, "[]"))}
		if ips[0] == nil {
			if resolved, err := net.LookupIP(host); err == nil {
				ips = resolved
			}
		}
		for _, ip := range ips {
			if ip != nil {
				drop[net.JoinHostPort(ip.String(), portStr)] = true
			}
		}
	}
	for _, a := range []string{t.cfg.ListenSocks5, t.cfg.ListenTCP, t.cfg.ListenDNS} {
		add(a)
	}
	if hostPort := upstreamHostPort(t.cfg.Upstream); hostPort != "" {
		add(hostPort)
	}
	return func(ip net.IP, port int) bool {
		if ip == nil {
			return false
		}
		return drop[net.JoinHostPort(ip.String(), strconv.Itoa(port))]
	}
}

func tcpAddr(s *tcpRedirectServer) string {
	if s == nil {
		return "n/a(비Linux는 활성화 안 함)"
	}
	return s.addr()
}

// upstreamHostPort는 상위 설정에서 host:port를 뽑는다(socks5://user:pass@host:port →
// host:port. "sing-box" 같은 키워드는 그대로 반환하며 해석 가능 여부는 호출 측이 정한다).
func upstreamHostPort(raw string) string {
	raw = strings.TrimSpace(raw)
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return raw
}
