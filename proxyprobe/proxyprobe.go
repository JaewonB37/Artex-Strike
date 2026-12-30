// Package proxyprobe: 아웃바운드 프록시의 연결 자가 테스트.
//
// 별도 패키지인 이유: 프록시 사용처가 둘이다 — install.sh 설치 시점(curl)과 실행 시점(Go http.Client).
// 양쪽의 「통한다」 기준이 같아야 한다. 아니면 「설치 때는 통했는데 실행 때는 연결 안 됨」의 괴리가
// 생긴다. 판정 기준을 여기에 모은다.
//
// 판정은 GitHub API를 쓴다: 설치 절차가 원래 접근해야 하므로 자가 테스트와 실제 용도가 같다.
// HTTP 200/301/302는 모두 통함(403은 GitHub 속도 제한이며 링크 자체는 통한다).
package proxyprobe

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

// Result는 프록시 자가 테스트 한 번의 결과.
type Result struct {
	OK        bool   `json:"ok"`
	Proxy     string `json:"proxy"`
	Scheme    string `json:"scheme"`
	LatencyMS int64  `json:"latency_ms"`
	Status    int    `json:"status"`
	ExitIP    string `json:"exit_ip,omitempty"`
	Error     string `json:"error,omitempty"`
	Hint      string `json:"hint,omitempty"`
}

// DefaultProbeURL은 기본 탐지 대상: GitHub release API(설치 절차가 원래 접근).
const DefaultProbeURL = "https://api.github.com/repos/projectdiscovery/nuclei/releases/latest"

// Validate는 프록시 주소 형식을 검사한다. 빈 문자열 = 직접 연결, nil 반환.
//
// http/https/socks5/socks5h만 허용: 이 셋은 hostd 다운로더, apt의 Acquire 프록시, curl -x가 모두
// 이해하는 교집합이다. 다른 것(ss://, vless:// 등)은 어떤 구성요소도 못 쓰며, 조용한 실패는 오류보다 나쁘다.
func Validate(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if strings.ContainsAny(raw, "\n\r\t ") {
		return "", fmt.Errorf("프록시 주소에 잘못된 공백 문자가 포함됨")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("프록시 주소를 해석할 수 없음: %v", err)
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", fmt.Errorf("프록시 프로토콜 미지원: %q(http/https/socks5/socks5h 지원)", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("프록시 주소에 host:port가 없음")
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		return "", fmt.Errorf("프록시 주소에 host:port가 없음")
	}
	if host == "" || port == "" {
		return "", fmt.Errorf("프록시 주소에 host:port가 없음")
	}
	return u.String(), nil
}

// Normalize는 사용자가 대충 쓴 형태를 표준 URL로 보충한다:
//   "10.0.0.14:7897"        → http://10.0.0.14:7897(로컬 프록시는 대개 http 혼합 포트)
//   "10.0.0.14:7897/"       → 동일
//   "socks5://h:1080"       → 그대로
// 빈 문자열은 그대로 반환(=직접 연결).
func Normalize(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.Trim(s, "\"'")
	s = strings.TrimRight(s, "/")
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	return s
}

// ClientFor는 프로토콜에 따라 프록시가 달린 HTTP 클라이언트를 만든다. hostd 다운로더가 재사용하도록
// export해, 「설치 시점 다운로드」와 「실행 시점 자가 테스트」가 같은 프록시 의미를 쓰게 한다.
//
// socks5는 x/net/proxy의 SOCKS5 dialer를 써야 한다: net/http의 ProxyURL은 HTTP CONNECT 프록시만
// 알아 socks5://를 주면 "unsupported protocol scheme"이 난다 — 「socks 프록시를 넣었는데 다운로드는
// 여전히 실패」로 나타나고 사용자는 프로토콜 불일치임을 전혀 알 수 없다.
func ClientFor(proxyURL string, timeout time.Duration) (*http.Client, error) {
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if proxyURL != "" {
		u, err := url.Parse(proxyURL)
		if err != nil {
			return nil, err
		}
		switch u.Scheme {
		case "socks5", "socks5h":
			d, err := newSocksDialer(u)
			if err != nil {
				return nil, err
			}
			tr.Proxy = nil // SOCKS는 dial 계층에서 이미 적용됨
			tr.DialContext = d.DialContext
		default:
			tr.Proxy = http.ProxyURL(u)
		}
	}
	return &http.Client{Timeout: timeout, Transport: tr}, nil
}

// clientFor는 ClientFor의 패키지 내 별칭.
func clientFor(proxyURL string, timeout time.Duration) (*http.Client, error) {
	return ClientFor(proxyURL, timeout)
}

type socksDialer struct{ d proxy.Dialer }

func (s *socksDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return s.d.Dial(network, addr)
}

// newSocksDialer는 socks5 URL을 dialer로 바꾼다(인증 포함).
// socks5h와 socks5는 여기서 동등: DNS 해석은 프록시 쪽에 맡긴다(h = hostname 해석을 프록시에).
func newSocksDialer(u *url.URL) (*socksDialer, error) {
	var auth *proxy.Auth
	if u.User != nil {
		pw, _ := u.User.Password()
		auth = &proxy.Auth{User: u.User.Username(), Password: pw}
	}
	d, err := proxy.SOCKS5("tcp", u.Host, auth, proxy.Direct)
	if err != nil {
		return nil, err
	}
	return &socksDialer{d: d}, nil
}

// Probe는 프록시에 실제 요청을 한 번 보내 가용성과 진단 정보를 준다.
//
// probeURL이 비면 DefaultProbeURL 사용. exitIPURL이 비어 있지 않으면 요청을 하나 더 해 출구 IP를
// 얻는다(SOCKS5에서 사용자가 가장 궁금한 것은 「정말 프록시를 탔나」).
func Probe(ctx context.Context, proxyURL, probeURL, exitIPURL string) Result {
	res := Result{Proxy: proxyURL}
	if proxyURL == "" {
		res.OK = true
		res.Hint = "프록시 미설정, 직접 연결"
		return res
	}
	if u, err := url.Parse(proxyURL); err == nil {
		res.Scheme = u.Scheme
	}
	if probeURL == "" {
		probeURL = DefaultProbeURL
	}

	c, err := clientFor(proxyURL, 20*time.Second)
	if err != nil {
		res.Error = err.Error()
		res.Hint = hintFor(res.Scheme, res.Error)
		return res
	}

	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.Do(req)
	res.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		res.Error = err.Error()
		res.Hint = hintFor(res.Scheme, res.Error)
		return res
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	res.Status = resp.StatusCode

	switch {
	case resp.StatusCode == 200 || resp.StatusCode == 301 || resp.StatusCode == 302:
		res.OK = true
	case resp.StatusCode == 403:
		// GitHub 속도 제한: 링크는 통하며 제한만 걸린 것. 실패로 치지 않되 알려야 한다.
		res.OK = true
		res.Hint = "GitHub가 403 반환(속도 제한), 링크는 통하나 현재 제한됨"
	default:
		res.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		res.Hint = "프록시는 연결되나 대상이 비정상 상태 코드를 반환함, 프록시가 응답을 재작성했거나 차단되었을 수 있음"
	}

	if res.OK && exitIPURL != "" {
		if ip, err := fetchExitIP(ctx, c, exitIPURL); err == nil {
			res.ExitIP = ip
		}
	}
	return res
}

// fetchExitIP는 출구 IP를 한 번 읽는다. 실패해도 전체 판정에 영향 없음(제공하지 않는 출구가 많음).
func fetchExitIP(ctx context.Context, c *http.Client, u string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", err
	}
	ip := strings.TrimSpace(string(b))
	// 일부 서비스는 {"ip":"1.2.3.4"} 같은 JSON을 반환
	if i := strings.Index(ip, `"ip"`); i >= 0 {
		rest := ip[i+4:]
		if j := strings.Index(rest, `"`); j >= 0 {
			ip = rest[:j]
		}
	}
	if len(ip) > 64 {
		ip = ip[:64]
	}
	return strings.Trim(ip, `"`), nil
}

// hintFor는 오류 텍스트에 따라 실행 가능한 수정 제안을 준다.
func hintFor(scheme, errMsg string) string {
	low := strings.ToLower(errMsg)
	switch {
	case strings.Contains(low, "unsupported protocol scheme"):
		return "프록시 프로토콜과 구성 요소가 맞지 않음: apt는 http 프록시만 인식, socks5는 따로 설정하세요"
	case strings.Contains(low, "no such host"), strings.Contains(low, "dns"):
		return "프록시 호스트명 해석 실패, 주소가 올바른지 확인하세요"
	case strings.Contains(low, "connection refused"):
		return "프록시 포트에 리스닝하는 것이 없음, 포트 번호를 확인하세요"
	case strings.Contains(low, "timeout"), strings.Contains(low, "deadline exceeded"):
		return "프록시 연결 타임아웃: 차단되었거나 포트를 바꿔야 할 수 있음"
	case strings.Contains(low, "certificate"), strings.Contains(low, "tls"):
		return "TLS 핸드셰이크 실패: https 프록시는 인증서가 필요하거나 http://로 바꾸세요"
	case strings.Contains(low, "407"):
		return "프록시가 인증을 요구함: http://user:pass@host:port 형식으로 쓰세요"
	case strings.Contains(low, "permission denied"):
		return "이 프록시를 쓸 권한이 없음, 인증 정보가 필요할 수 있음"
	}
	if scheme == "socks5" || scheme == "socks5h" {
		return "SOCKS5 프록시를 사용할 수 없음, 포트와 인증 필요 여부를 확인하세요"
	}
	return "프록시를 사용할 수 없음, 주소·포트·인증 정보를 확인하세요"
}
