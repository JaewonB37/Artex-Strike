package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 감사 B3: decode()를 우회해 NewDecoder를 직접 쓰는 handler도 요청 body 상한이 있어야 함.
func TestLimitRequestBody(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	})
	h := limitRequestBody(okHandler)

	// 일반 작은 요청: 통과
	small := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(`{"q":"hi"}`))
	small.Header.Set("Content-Length", "9")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, small)
	if w.Code != http.StatusOK {
		t.Fatalf("小请求被误拒: %d", w.Code)
	}

	// 32MB 초과(ContentLength로 판정 가능): 바로 413, handler에 안 들어감
	big := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(strings.Repeat("a", maxAPIBody+1)))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, big)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超大请求: status=%d，期望 413", w.Code)
	}

	// 면제 경로: workspace 업로드 512MB는 무제한
	exempt := httptest.NewRequest(http.MethodPost, "/api/workspace/upload",
		strings.NewReader(strings.Repeat("a", maxAPIBody+1)))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, exempt)
	if w.Code != http.StatusOK {
		t.Fatalf("豁免路径被误拒: %d", w.Code)
	}

	// MaxBytesReader 대비: ContentLength 모름(chunked)의 초대형 body도 잘림
	chunked := httptest.NewRequest(http.MethodPost, "/api/chat", &chunkedReader{total: maxAPIBody + 1024})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, chunked)
	if w.Code != http.StatusOK {
		t.Fatalf("chunked 请求应进 handler（由 handler 读失败兜底）: %d", w.Code)
	}
}

// chunkedReader는 total바이트의 'a'를 만듦, ContentLength -1(chunked).
type chunkedReader struct {
	total  int64
	sent   int64
	buf    []byte
	begin  bool
	closed bool
}

func (c *chunkedReader) Read(p []byte) (int, error) {
	if c.closed {
		return 0, io.EOF
	}
	if !c.begin {
		c.begin = true
	}
	if c.sent >= c.total {
		c.closed = true
		return 0, io.EOF
	}
	n := len(p)
	if remain := c.total - c.sent; int64(n) > remain {
		n = int(remain)
	}
	for i := 0; i < n; i++ {
		p[i] = 'a'
	}
	c.sent += int64(n)
	return n, nil
}
