package tlsmgr

import (
	"bufio"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

// SniffListener serves TLS and plain HTTP on the same TCP port. The first byte
// of a connection is inspected: 0x16 (TLS handshake record) is handed to
// tls.Server; everything else is treated as HTTP so the caller can redirect it.
//
// 분류는 독립 goroutine에서 함: 느린/반쯤 열린 연결은 자기 것만 점유하고 Accept를 막지 않음
// （아니면 공격자가 데이터를 안 보내는 연결을 잔뜩 열어 새 연결을 굶겨 죽임).
type SniffListener struct {
	net.Listener
	TLSConfig   *tls.Config
	PeekTimeout time.Duration

	once      sync.Once
	results   chan sniffResult
	doneOnce  sync.Once
	done      chan struct{}
	closeOnce sync.Once
}

type sniffResult struct {
	conn  net.Conn
	fatal error
}

// Accept implements net.Listener.
func (l *SniffListener) Accept() (net.Conn, error) {
	l.start()
	select {
	case r := <-l.results:
		if r.fatal != nil {
			return nil, r.fatal
		}
		return r.conn, nil
	case <-l.doneCh():
		return nil, net.ErrClosed
	}
}

// Close는 하위 리슨을 닫고 대기 중인 모든 goroutine을 깨움.
func (l *SniffListener) Close() error {
	err := l.Listener.Close()
	l.closeOnce.Do(func() { close(l.doneCh()) })
	return err
}

func (l *SniffListener) doneCh() chan struct{} {
	l.doneOnce.Do(func() { l.done = make(chan struct{}) })
	return l.done
}

func (l *SniffListener) deliver(r sniffResult) {
	select {
	case l.results <- r:
	case <-l.doneCh():
		if r.conn != nil {
			_ = r.conn.Close()
		}
	}
}

func (l *SniffListener) start() {
	l.once.Do(func() {
		l.results = make(chan sniffResult, 128)
		go func() {
			var backoff time.Duration
			for {
				c, err := l.Listener.Accept()
				if err != nil {
					// 닫기는 종료 상태. 임시 오류(EMFILE/ENFILE 등)는 계속 재시도하며
					// 펌프를 빠져나가 http.Server가 아무도 안 쓰는 channel을 영원히 기다리게 하면 안 됨.
					if errors.Is(err, net.ErrClosed) {
						l.deliver(sniffResult{fatal: err})
						return
					}
					if isTemporaryAcceptError(err) {
						if backoff == 0 {
							backoff = 5 * time.Millisecond
						} else if backoff < time.Second {
							backoff *= 2
						}
						time.Sleep(backoff)
						continue
					}
					l.deliver(sniffResult{fatal: err})
					return
				}
				backoff = 0
				go func(c net.Conn) {
					if conn := l.classify(c); conn != nil {
						l.deliver(sniffResult{conn: conn})
					}
				}(c)
			}
		}()
	})
}

// classify는 첫 바이트를 읽어 프로토콜을 결정. 실패하면 그 연결만 버림(http.Server에 반환하면 절대 안 됨).
func (l *SniffListener) classify(c net.Conn) net.Conn {
	timeout := l.PeekTimeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	br := bufio.NewReader(c)
	_ = c.SetReadDeadline(time.Now().Add(timeout))
	first, err := br.Peek(1)
	_ = c.SetReadDeadline(time.Time{})
	if err != nil {
		_ = c.Close()
		return nil
	}
	bc := &bufferedConn{Conn: c, r: br}
	if first[0] == 0x16 { // TLS handshake record
		return tls.Server(bc, l.TLSConfig)
	}
	return bc
}

func isTemporaryAcceptError(err error) bool {
	var ne net.Error
	if errors.As(err, &ne) && ne.Temporary() {
		return true
	}
	return errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) ||
		errors.Is(err, syscall.ENOBUFS) || errors.Is(err, syscall.ENOMEM)
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// RedirectHandler wraps app: TLS requests go to app; plain HTTP requests get a
// 301 to the same host/port over HTTPS. It never proxies or downgrades.
func RedirectHandler(app http.Handler, httpsAddr string, allowedHosts ...string) http.Handler {
	port := httpsPort(httpsAddr)
	allowed := map[string]bool{}
	for _, h := range allowedHosts {
		if h = normalizeHost(h); h != "" {
			allowed[h] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			app.ServeHTTP(w, r)
			return
		}
		// 로컬 루프백 평문 직통: nginx가 proxy_pass http://127.0.0.1:8787을 쓰면 평문 원본 요청이라
		// 일괄 301이면 리버스 프록시 배치가 끊김(nginx 기본 Host가 127.0.0.1:8787).
		// 루프백은 로컬 신뢰 경계이며 직통해도 원격 평문 트래픽이 들어오지 않음. 원격 평문은 여전히 301.
		if isLoopbackRequest(r) {
			app.ServeHTTP(w, r)
			return
		}
		host := normalizeHost(r.Host)
		if host == "" {
			http.Error(w, "HTTPS가 필요합니다", http.StatusBadRequest)
			return
		}
		// 로컬/설정된 호스트 이름으로만 리다이렉트: 아니면 Host: evil.example이 301을
		// 오픈 리다이렉트로 만듦(캐시될 수도 있음). 화이트리스트가 비어도 로컬만 허용 —
		// 「설정 안 함」이 「모든 Host 신뢰」는 아님.
		if !hostAllowed(host, allowed) && !isLocalRedirectHost(host) {
			http.Error(w, "HTTPS가 필요합니다", http.StatusBadRequest)
			return
		}
		if strings.Contains(host, ":") { // IPv6 리터럴은 대괄호를 다시 붙여야 함
			host = "[" + host + "]"
		}
		target := "https://" + host
		if port != "" && port != "443" {
			target += ":" + port
		}
		target += r.URL.RequestURI()
		http.Redirect(w, r, target, http.StatusMovedPermanently)
	})
}

func normalizeHost(host string) string {
	host = strings.TrimSpace(host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// NormalizeHost는 정규화 의미를 관리면 Host 화이트리스트(issue #34)에 노출: 포트 제거,
// 대괄호 제거, 소문자, 끝 점 제거. 정규화만 내보내고 hostAllowed는 안 내보냄 — 후자는
// IP/CIDR 의미가 없고 화이트리스트 매칭은 server 쪽이 구현.
func NormalizeHost(host string) string { return normalizeHost(host) }

func hostAllowed(host string, allowed map[string]bool) bool {
	if allowed[host] {
		return true
	}
	for p := range allowed {
		if strings.HasPrefix(p, "*.") {
			suffix := p[1:] // ".example.com"
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}
		}
	}
	return false
}

func isLocalRedirectHost(host string) bool {
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsUnspecified() {
			return true
		}
		ifaces, _ := net.Interfaces()
		for _, iface := range ifaces {
			addrs, _ := iface.Addrs()
			for _, a := range addrs {
				if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.Equal(ip) {
					return true
				}
			}
		}
		return false
	}
	if h, err := os.Hostname(); err == nil && strings.EqualFold(strings.TrimSuffix(h, "."), host) {
		return true
	}
	return false
}

func httpsPort(addr string) string {
	if _, port, err := net.SplitHostPort(addr); err == nil {
		return port
	}
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		return addr[i+1:]
	}
	return ""
}

// isLoopbackRequest는 요청이 로컬 루프백에서 왔는지 판단(리버스 프록시/상태 점검).
func isLoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}
