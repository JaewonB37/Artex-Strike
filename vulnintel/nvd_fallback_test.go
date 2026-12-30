package vulnintel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// 「프록시가 응답 헤더는 먼저 반환하지만 큰 응답 본문을 전송할 때 멈추는」 상황을 모의한다:
// 첫 홉이 Client.Timeout 안에 전체 응답을 못 받으면 fetch는 같은 쿼리로 직결 재시도해야 하며 전체 동기화가 실패하면 안 된다.
type stallRoundTripper struct {
	calls atomic.Int32
}

func (s *stallRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	s.calls.Add(1)
	<-req.Context().Done()
	return nil, req.Context().Err()
}

func TestNVDFetchRetriesDirectAfterPrimaryTimeout(t *testing.T) {
	// 직결 오리진: 유효한 NVD 레코드 하나를 반환한다.
	var directHits atomic.Int32
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"totalResults":1,"resultsPerPage":2000,"startIndex":0,"vulnerabilities":[{"cve":{"id":"CVE-2026-0001","descriptions":[{"lang":"en","value":"test"}]}}]}`))
	}))
	defer direct.Close()

	primary := &stallRoundTripper{}
	c := &NvdClient{
		Base:   direct.URL,
		APIKey: "test-key-nvd-fallback", // 비어 있지 않은 key로 공유 속도 제한 간격을 700ms로 고정해 테스트가 6.5s 끌리지 않게 한다.
		HTTP:   &http.Client{Timeout: 40 * time.Millisecond, Transport: primary},
		Direct: &http.Client{Timeout: 2 * time.Second},
	}

	got, err := c.FetchByCVEID(context.Background(), "CVE-2026-0001")
	if err != nil {
		t.Fatalf("fetch 应在代理超时后改直连成功: %v", err)
	}
	if primary.calls.Load() != 1 {
		t.Fatalf("主路径调用=%d，应只尝试 1 次", primary.calls.Load())
	}
	if directHits.Load() != 1 {
		t.Fatalf("直连回退调用=%d，应重试 1 次", directHits.Load())
	}
	if len(got.Vulnerabilities) != 1 || got.Vulnerabilities[0].CVE.ID != "CVE-2026-0001" {
		t.Fatalf("直连回退结果不对: %+v", got)
	}
}

// HTTP 4xx는 소스 측 응답이므로 직결 재시도하면 안 된다(할당량만 더 쓰고 답도 같음).
func TestNVDFetchDoesNotRetryDirectOnHTTPError(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("not found"))
	}))
	defer primary.Close()
	var directHits atomic.Int32
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		_, _ = w.Write([]byte(`{"totalResults":0,"vulnerabilities":[]}`))
	}))
	defer direct.Close()

	c := &NvdClient{
		Base:   primary.URL,
		APIKey: "test-key-nvd-no-404",
		HTTP:   primary.Client(),
		Direct: &http.Client{Timeout: 2 * time.Second},
	}
	if _, err := c.FetchByCVEID(context.Background(), "CVE-2026-0002"); err == nil {
		t.Fatal("404 应返回错误")
	}
	if directHits.Load() != 0 {
		t.Fatalf("404 不应直连重试，实际直连 %d 次", directHits.Load())
	}
}

func TestIsRetryableNVDFetchError(t *testing.T) {
	retry := []string{
		`Get "https://services.nvd.nist.gov/rest/json/cves/2.0": net/http: request canceled (Client.Timeout exceeded while awaiting headers)`,
		`nvd api decode: context deadline exceeded`,
		`Get "https://services.nvd.nist.gov/...": unexpected EOF`,
		`nvd api status 503: service unavailable`,
		`Get "https://services.nvd.nist.gov/...": i/o timeout`,
	}
	for _, msg := range retry {
		if !isRetryableNVDFetchError(errString(msg)) {
			t.Errorf("应可重试: %s", msg)
		}
	}
	noRetry := []string{
		`nvd api status 403: forbidden`,
		`nvd api status 404: not found`,
		`nvd api status 429: too many requests`,
		`invalid character 'x' looking for beginning of value`,
	}
	for _, msg := range noRetry {
		if isRetryableNVDFetchError(errString(msg)) {
			t.Errorf("不应重试: %s", msg)
		}
	}
	if isRetryableNVDFetchError(nil) {
		t.Error("nil 不应重试")
	}
}
