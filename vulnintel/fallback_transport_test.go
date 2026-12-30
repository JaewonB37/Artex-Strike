package vulnintel

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// 프록시 전송 계층이 실패하면 반드시 직결로 폴백해야 한다.
//
// 회귀 배경(2026-10-21 실측): 아웃바운드 프록시 10.10.70.14:7897은
// api.github.com에는 정상이지만(200), www.cisa.gov / services.nvd.nist.gov에는
// 「CONNECT 200 반환 후 TLS 핸드셰이크 unexpected eof」가 발생했다. 터널은 열리지만 데이터를
// 전달하지 않았다. 같은 동기화 라운드에서 GitHub 소스는 성공하고 NVD/KEV 소스는 전부 실패했는데,
// 이 두 소스는 직결로는 원래 통하는 상태였다. 여기서 프록시는 도움이 안 될 뿐 아니라 되던 길까지 막았다.
func TestFallbackTransportFallsBackToDirect(t *testing.T) {
	// 직결 대상: 정상적으로 200을 반환하는 httptest 서버.
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("direct-ok"))
	}))
	defer direct.Close()

	// 프록시: CONNECT 성공 직후 바로 끊음 —— 실제 장애 형태를 재현한다.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			w.WriteHeader(http.StatusOK)
			return
		}
		// 일반 프록시 요청: 똑같이 끊는다.
		if hj, ok := w.(http.Hijacker); ok {
			conn, _, err := hj.Hijack()
			if err == nil {
				conn.Close()
				return
			}
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()

	tr, err := newFallbackTransport(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: tr}

	resp, err := client.Get(direct.URL)
	if err != nil {
		t.Fatalf("fallback did not reach the direct server: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}

// HTTP 계층 오류는 **폴백하면 안 된다**: 404/403/429는 소스 자체의 문제라 경로를 바꿔도
// 답이 같으며, 폴백하면 요청 1회가 2회가 되어 할당량만 낭비한다(NVD 익명은 30초당
// 5회뿐이다).
func TestFallbackTransportDoesNotRetryHTTPErrors(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer proxy.Close()

	tr, err := newFallbackTransport(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: tr}

	resp, err := client.Get("http://example.invalid/x")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (proxy answer must pass through)", resp.StatusCode)
	}
}

// 전송 계층 오류 분류는 정확해야 한다: 「경로를 바꾸면 될 수도 있는」 경우에만 폴백한다.
func TestIsTransportFailure(t *testing.T) {
	fatal := []string{
		`Get "https://x": EOF`,
		`Get "https://x": unexpected EOF`,
		`dial tcp 1.2.3.4:443: connect: connection refused`,
		`read tcp: connection reset by peer`,
		`net/http: TLS handshake timeout`,
		`Get "https://x": i/o timeout`,
		`Get "https://x": net/http: request canceled (Client.Timeout exceeded while awaiting headers)`,
		`nvd api decode: context deadline exceeded`,
	}
	for _, msg := range fatal {
		if !isTransportFailure(errString(msg)) {
			t.Errorf("should be a transport failure: %s", msg)
		}
	}
	benign := []string{
		`Get "https://x": 404 Not Found`,
		`unexpected status 403`,
		`Get "https://x": 429 Too Many Requests`,
		`invalid character 'x'`,
	}
	for _, msg := range benign {
		if isTransportFailure(errString(msg)) {
			t.Errorf("should NOT be a transport failure: %s", msg)
		}
	}
	if isTransportFailure(nil) {
		t.Error("nil must not be a transport failure")
	}
}

type errString string

func (e errString) Error() string { return string(e) }

// 빈 프록시 = 직결이며, 불필요한 래핑 계층을 추가하면 안 된다.
func TestFallbackTransportWithoutProxyIsDirect(t *testing.T) {
	tr, err := newFallbackTransport("")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tr.(*fallbackTransport); ok {
		t.Error("empty proxy should not build a fallback transport")
	}
	// 오류를 내거나 nil을 반환해서도 안 된다.
	if tr == nil {
		t.Fatal("nil transport")
	}
}

// 「직결 폴백」은 진짜 직결이어야 한다.
//
// http.DefaultTransport는 환경 변수 HTTP_PROXY / HTTPS_PROXY를 읽으므로, 서비스 프로세스가
// 이 변수들을 안고 기동되면(systemd Environment=) 복제된 transport도 여전히 프록시를 탄다.
// 그러면 「직결 폴백」이 다시 같은 불량 프록시로 돌아가 폴백이 무의미해진다. 실제 장애 사례:
// 단위 테스트는 전부 통과했지만(테스트 프로세스에는 해당 환경 변수가 없음) 운영 환경에서는 계속 EOF가 났다.
func TestFallbackDirectIgnoresEnvProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://10.255.255.1:1")
	t.Setenv("HTTPS_PROXY", "http://10.255.255.1:1")
	t.Setenv("http_proxy", "http://10.255.255.1:1")
	t.Setenv("https_proxy", "http://10.255.255.1:1")

	tr, err := newFallbackTransport("http://10.10.70.14:7897")
	if err != nil {
		t.Fatal(err)
	}
	fb, ok := tr.(*fallbackTransport)
	if !ok {
		t.Fatalf("expected *fallbackTransport, got %T", tr)
	}
	direct, ok := fb.direct.(*http.Transport)
	if !ok {
		t.Fatalf("direct transport should be *http.Transport, got %T", fb.direct)
	}
	if direct.Proxy != nil {
		t.Error("direct transport must not carry the environment proxy")
	}
	// 프록시 경로는 반대로 반드시 프록시를 타야 한다.
	proxied, ok := fb.proxy.(*http.Transport)
	if !ok {
		t.Fatalf("proxy transport should be *http.Transport, got %T", fb.proxy)
	}
	if proxied.Proxy == nil {
		t.Error("proxy transport must carry the configured proxy")
	}
}
