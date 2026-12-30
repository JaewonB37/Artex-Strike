package vulnintel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// fallbackTransport는 프록시 전송 실패 때 직접 연결로 폴백.
//
// 필요한 이유: 외부 프록시는 만능이 아님. 실측(2026-10-21) 프록시 10.10.70.14:7897은
// api.github.com에는 정상(200)이지만 www.cisa.gov / services.nvd.nist.gov에는
// 「CONNECT 성공 후 TLS 핸드셰이크에서 unexpected eof」 — 터널은 열렸는데 데이터를 안 전달.
// 그래서 같은 동기화 라운드에서 GitHub 소스는 성공, NVD/KEV 소스는 전부 실패해 EOF로 나타남.
//
// 그런데 이 두 소스는 직접 연결로는 통함(NVD 200/0.9s, CISA 200/2.2s). 즉 여기서 프록시는
// 쓸모없을 뿐 아니라 원래 통하는 직접 연결 길을 막고 있었다.
//
// **전송 계층 실패**에만 폴백(연결 거부/리셋/EOF/타임아웃). HTTP 계층 오류
// （404/403/429)는 폴백 안 함 — 그것은 소스 자체의 문제라 길을 바꿔도 같은 답이며 폴백은
// 요청 하나를 둘로 만들어 할당량 소모와 속도 제한 위험만 늘림.
type fallbackTransport struct {
	proxy   http.RoundTripper
	direct  http.RoundTripper
	enabled bool
}

// parseProxyURL은 프록시 주소를 해석하고 검증. 세 client(NVD/KEV, GitHub, PoC)가 공용.
func parseProxyURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("vulnintel: bad proxy url: %w", err)
	}
	return u, nil
}

func newFallbackTransport(proxyURL string) (http.RoundTripper, error) {
	direct := http.DefaultTransport.(*http.Transport).Clone()
	// 직접 연결은 진짜 직접 연결이어야 함. http.DefaultTransport는 환경 변수
	// HTTP_PROXY / HTTPS_PROXY를 읽음 — 서비스 프로세스가 이 변수로 시작하면(systemd의
	// Environment=) 복제한 transport도 여전히 프록시를 가져 「직접 연결 폴백」이
	// 같은 고장 프록시로 돌아가 폴백 안 한 것과 같음. Proxy를 명시적으로 비워야 진짜 직접 연결.
	direct.Proxy = nil
	t := strings.TrimSpace(proxyURL)
	if t == "" {
		return direct, nil
	}
	u, err := parseProxyURL(t)
	if err != nil {
		return nil, err
	}
	proxied := http.DefaultTransport.(*http.Transport).Clone()
	proxied.Proxy = http.ProxyURL(u)
	return &fallbackTransport{proxy: proxied, direct: direct, enabled: true}, nil
}

func (t *fallbackTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.proxy.RoundTrip(req)
	if err == nil {
		return resp, nil
	}
	if !t.enabled || !isTransportFailure(err) {
		return resp, err
	}
	// 호출 측/라운드 전체 예산이 이미 끝났으면(또는 Client.Timeout이 요청을 취소했으면) 다른 길로
	// 재시도하지 않음 — 재시도는 즉시 실패하고 상위를 한 번 더 때릴 뿐.
	if req.Context().Err() != nil {
		return resp, err
	}
	// 프록시 실패 → 직접 연결로 한 번 재시도. 요청 body가 프록시에서 이미 소비됐으면(스트리밍) 재생이
	// 불완전할 수 있지만 인텔 소스는 모두 GET이라 body가 없어 안전.
	if req.Body != nil && req.GetBody == nil {
		return resp, err
	}
	if req.GetBody != nil {
		body, gerr := req.GetBody()
		if gerr != nil {
			return resp, err
		}
		req.Body = body
	}
	return t.direct.RoundTrip(req)
}

// isTransportFailure는 오류가 「길을 바꾸면 나을 수 있는」 부류인지 판단.
// HTTP 상태 코드 오류는 해당 없음(소스 문제지 길 문제가 아님).
func isTransportFailure(err error) bool {
	if err == nil {
		return false
	}
	// 타임아웃은 전형적인 「길을 바꾸면 나을 수 있음」: 로컬 프록시가 느리거나 멈출 때 직접 연결은 흔히 통함.
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	// 프록시가 돌려준 502(Bad Gateway)도 길 문제: 프록시가 상위 응답을 못 받음.
	var proxyErr interface{ StatusCode() int }
	if errors.As(err, &proxyErr) && proxyErr.StatusCode() == http.StatusBadGateway {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, m := range []string{
		"eof",                // TLS 핸드셰이크/읽기 중 상대가 끊음(프록시 터널이 전달 안 하는 전형 증상)
		"connection reset",   // 대상이나 중간 장비의 리셋
		"connection refused", // 포트를 아무도 안 들음
		"broken pipe",
		"no route to host",
		"network is unreachable",
		"i/o timeout",
		"tls handshake timeout",
		"unexpected eof",
		"proxyconnect",
		"transport connection broken",
		"client.timeout",            // net/http Client.Timeout(응답 헤더 대기/body 읽기 타임아웃 포함)
		"context deadline exceeded", // 요청 수준 타임아웃/마감 시간
	} {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}
