package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testCtx는 임의 URL을 통과시키는 검증기: 단위 테스트는 httptest의 127.0.0.1 주소를 쓰는데
// 공식 화이트리스트가 거부함 — 미러 다운로드 사슬의 URL 검증기는 ctx에 달려 있어(checkURLCtx)
// 같은 통과기를 달아 httptest 서버를 구동.
func testCtx() context.Context {
	return withChecker(context.Background(), func(*url.URL) error { return nil })
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestMain(m *testing.M) {
	// 시간 인자 단축: 백오프 밀리초, 유휴 watchdog 밀리초로 테스트가 3s를 실제로 안 기다림.
	retryBaseDelay = 20 * time.Millisecond
	retryMaxDelay = 50 * time.Millisecond
	idleReadTimeout = 800 * time.Millisecond
	os.Exit(m.Run())
}

func shaHex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// brokenServer는 n바이트를 반환한 뒤 연결을 끊어 약한 망의 끊김 모사. 다음 요청(Range 가능)은
// 정상 보충. (URL, 받은 Range 헤더 슬롯) 반환.
func brokenServer(t *testing.T, content []byte, cutAt int) (*httptest.Server, *atomic.Value) {
	t.Helper()
	var rangeSeen atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rv := r.Header.Get("Range")
		rangeSeen.Store(rv)
		if rv == "" {
			// 첫 번째: 전량 요청, cutAt 바이트를 쓰고 끊음.
			w.Header().Set("Content-Type", "application/zip")
			flusher, _ := w.(http.Flusher)
			if _, err := w.Write(content[:cutAt]); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
			panic(http.ErrAbortHandler) // 연결 리셋 → 클라이언트 unexpected EOF
		}
		// 이어받기 요청: Range 시작점대로 206 보충. 해석 실패면 전량 200.
		start := int64(0)
		if _, err := fmt.Sscanf(rv, "bytes=%d-", &start); err != nil || start < 0 || int(start) > len(content) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(content)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(content)-1, len(content)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(content[start:])
	}))
	t.Cleanup(srv.Close)
	return srv, &rangeSeen
}

// TestDownloadResumesFromPartial은 핵심 요구(issue #104) 검증: 끊긴 뒤 재시도가 중단점부터
// 이어받아 최종 SHA256이 전체 패키지와 같고 두 번째 요청에 Range 헤더.
func TestDownloadResumesFromPartial(t *testing.T) {
	content := bytes.Repeat([]byte("artex-strike-resume-test-"), 3000) // ~51KB
	cutAt := len(content) / 3
	srv, rangeSeen := brokenServer(t, content, cutAt)

	dir := t.TempDir()
	dst := filepath.Join(dir, "asset.zip.part")
	if err := os.WriteFile(dst, content[:cutAt], 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := downloadResilient(testCtx(), srv.Client(),
		[]string{srv.URL}, dst, int64(len(content)),
		func(Phase, int, string) {}, "asset.zip")
	if err != nil {
		t.Fatalf("downloadResilient: %v", err)
	}
	if got != shaHex(content) {
		t.Fatalf("sha mismatch: got %s want %s", got, shaHex(content))
	}
	if rv, _ := rangeSeen.Load().(string); !strings.HasPrefix(rv, "bytes=") {
		t.Fatalf("second request missing Range header, got %q", rv)
	}
	if st, err := os.Stat(dst); err != nil || st.Size() != int64(len(content)) {
		t.Fatalf("dst size=%v err=%v, want %d", st, err, len(content))
	}
}

// TestDownloadKeepsPartialOnFailure는 재시도 소진 후 .part가 남음(다음 업그레이드의 이어받기 시작점)을 검증.
func TestDownloadKeepsPartialOnFailure(t *testing.T) {
	// 서버가 전량 응답 중간에 늘 끊음: 먼저 Flush해 응답 헤더와 첫 바이트가 클라이언트에 실제 도착하게 함
	// （아니면 연결이 Do 단계에서 리셋돼 로컬에 임시 파일조차 안 만듦).
	content := bytes.Repeat([]byte("x"), 4096)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(content[:100])
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		panic(http.ErrAbortHandler)
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	dst := filepath.Join(dir, "asset.zip.part")
	_, err := downloadResilient(testCtx(), srv.Client(),
		[]string{srv.URL}, dst, int64(len(content)),
		func(Phase, int, string) {}, "asset.zip")
	if err == nil {
		t.Fatal("expected error after retries exhausted")
	}
	st, statErr := os.Stat(dst)
	if statErr != nil || st.Size() == 0 {
		t.Fatalf("partial file must survive for resume, size=%v err=%v", st, statErr)
	}
}

// TestDownload416WithCompletePart는 중단점이 기대 크기와 같을 때 416이 바로 로컬 검증으로 감을 확인.
func TestDownload416WithCompletePart(t *testing.T) {
	content := []byte("complete-content")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	dst := filepath.Join(dir, "asset.zip.part")
	if err := os.WriteFile(dst, content, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := downloadResilient(testCtx(), srv.Client(),
		[]string{srv.URL}, dst, int64(len(content)),
		func(Phase, int, string) {}, "asset.zip")
	if err != nil {
		t.Fatalf("416 short-circuit: %v", err)
	}
	if got != shaHex(content) {
		t.Fatalf("sha mismatch via 416 path")
	}
}

// TestDownloadRetriesOn5xx는 5xx가 재시도를 발동하고 복구 후 성공함을 검증.
func TestDownloadRetriesOn5xx(t *testing.T) {
	content := []byte("hello-after-5xx")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(content)
	}))
	t.Cleanup(srv.Close)

	got, err := downloadResilient(testCtx(), srv.Client(),
		[]string{srv.URL}, filepath.Join(t.TempDir(), "a.part"), int64(len(content)),
		func(Phase, int, string) {}, "a.zip")
	if err != nil {
		t.Fatalf("expected success on 3rd attempt: %v", err)
	}
	if got != shaHex(content) || calls.Load() != 3 {
		t.Fatalf("calls=%d sha-ok=%v", calls.Load(), got == shaHex(content))
	}
}

// TestDownloadNoRetryOn404는 확정 4xx에 재시도 시간 낭비 없음을 검증.
func TestDownloadNoRetryOn404(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	_, err := downloadResilient(testCtx(), srv.Client(),
		[]string{srv.URL}, filepath.Join(t.TempDir(), "a.part"), 10,
		func(Phase, int, string) {}, "a.zip")
	if err == nil {
		t.Fatal("expected error")
	}
	if calls.Load() != 1 {
		t.Fatalf("404 must not retry, got %d calls", calls.Load())
	}
}

// TestDownloadRotatesCandidates는 후보 순환 검증: 첫 후보가 계속 끊기고 둘째가 채움.
func TestDownloadRotatesCandidates(t *testing.T) {
	content := []byte("content-from-second-candidate")
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(content)
	}))
	t.Cleanup(good.Close)
	bad, _ := brokenServer(t, content, len(content)+10) // EOF 전에 늘 끊음

	// bad가 앞: 첫 라운드 시도 실패 후 good으로 순환.
	got, err := downloadResilient(testCtx(), bad.Client(),
		[]string{bad.URL, good.URL}, filepath.Join(t.TempDir(), "a.part"), int64(len(content)),
		func(Phase, int, string) {}, "a.zip")
	if err != nil {
		t.Fatalf("candidate rotation failed: %v", err)
	}
	if got != shaHex(content) {
		t.Fatalf("sha mismatch after rotation")
	}
}

// TestMirrorWrapAndEmbedded는 미러 URL 조립과 내장 주소 벗기기를 검증.
func TestMirrorWrapAndEmbedded(t *testing.T) {
	const official = "https://github.com/JaewonB37/Artex-Strike/releases/download/v1/x.zip"
	wrapped, err := mirrorWrap("https://gh-proxy.com", official)
	if err != nil {
		t.Fatal(err)
	}
	want := "https://gh-proxy.com/" + official
	if wrapped != want {
		t.Fatalf("wrapped=%s want %s", wrapped, want)
	}
	mu, err := mirrorWrapParse(want)
	if err != nil {
		t.Fatal(err)
	}
	emb, err := embeddedGitHubURL(mu)
	if err != nil {
		t.Fatalf("embeddedGitHubURL: %v", err)
	}
	if emb.String() != official {
		t.Fatalf("embedded=%s want %s", emb.String(), official)
	}
	// 경유의 불법 대상은 거부해야 함.
	evil, _ := mirrorWrapParse("https://gh-proxy.com/https://evil.com/payload")
	if _, err := embeddedGitHubURL(evil); err == nil {
		t.Fatal("embedded non-GitHub URL must be rejected")
	}
}

func mirrorWrapParse(raw string) (*url.URL, error) {
	return url.Parse(raw)
}

// TestMirrorCheckerAllowsEmbeddedRejectsForeign은 미러 검증기의 통과/거부 경계를 검증.
func TestMirrorCheckerAllowsEmbeddedRejectsForeign(t *testing.T) {
	mirror, _ := url.Parse("https://gh-proxy.com")
	chk := mirrorChecker(mirror)
	// 공식 도메인 직통.
	if err := chk(mustURL(t, "https://github.com/JaewonB37/Artex-Strike/releases/download/v1/x.zip")); err != nil {
		t.Fatalf("official URL must pass: %v", err)
	}
	// 미러 + 내장 공식 주소 통과.
	if err := chk(mustURL(t, "https://gh-proxy.com/https://github.com/JaewonB37/Artex-Strike/releases/download/v1/x.zip")); err != nil {
		t.Fatalf("mirror with embedded official URL must pass: %v", err)
	}
	// 미러 + 내장 불법 대상 거부(SSRF 경유).
	if err := chk(mustURL(t, "https://gh-proxy.com/https://evil.com/payload")); err == nil {
		t.Fatal("mirror with embedded foreign URL must be rejected")
	}
	// 다른 도메인 거부.
	if err := chk(mustURL(t, "https://evil.com/x")); err == nil {
		t.Fatal("foreign host must be rejected")
	}
}

// TestAssetURLCandidatesHealthyMirrorFirst는 탐지 정상 미러가 공식 출처 앞,
// 탐지 실패 미러가 공식 출처 뒤로 감을 검증.
func TestAssetURLCandidatesHealthyMirrorFirst(t *testing.T) {
	// mirrorWrap은 https:// 접두만 받아 미러 후보는 TLS 테스트 서버 사용.
	// 클라이언트는 인증서 검증을 건너뜀(서로 다른 자체 서명 서버 둘 시험).
	alive := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(alive.Close)
	dead := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(dead.Close)

	const official = "https://github.com/JaewonB37/Artex-Strike/releases/download/v1/x.zip"
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	urls := assetURLCandidates(testCtx(), client,
		[]string{alive.URL, dead.URL},
		Asset{Name: "x.zip", URL: official, Size: 1},
	)
	if len(urls) != 3 {
		t.Fatalf("want 3 candidates (official + 2 mirrors), got %d: %v", len(urls), urls)
	}
	if urls[0] != alive.URL+"/"+official {
		t.Fatalf("healthy mirror must be first, got %s", urls[0])
	}
	if urls[1] != official {
		t.Fatalf("official must follow unhealthy mirror, got %s", urls[1])
	}
	if urls[2] != dead.URL+"/"+official {
		t.Fatalf("unhealthy mirror must be last, got %s", urls[2])
	}
}

// TestGetWithRetryRetriesNetworkError는 작은 파일 GET의 네트워크류 재시도를 검증.
func TestGetWithRetryRetriesNetworkError(t *testing.T) {
	var calls atomic.Int32
	content := []byte("sums")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(content)
	}))
	t.Cleanup(srv.Close)
	body, err := getWithRetry(testCtx(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatalf("getWithRetry: %v", err)
	}
	defer body.Close()
	buf, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if !bytes.Equal(buf, content) {
		t.Fatalf("body=%q want %q", buf, content)
	}
}

// TestFetchReleaseRetriesOn5xx는 Release API 조회의 가벼운 재시도를 검증.
func TestFetchReleaseRetriesOn5xx(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9","assets":[]}`))
	}))
	t.Cleanup(srv.Close)

	// fetchRelease의 checkURL은 api.github.com만 통과 —— ctx에 미러 검증기를 다는 것은
	// 불가(그것도 내장 github 요구). 공식 URL이 httptest를 가리키게 만드는 것도 불가라
	// 화이트리스트 우회: httptest URL + 사용자 정의 ctx 검증기.
	rel, err := fetchRelease(testCtx(), srv.Client(), srv.URL, "测试")
	if err != nil {
		t.Fatalf("fetchRelease: %v", err)
	}
	if rel.TagName != "v9.9.9" || calls.Load() != 2 {
		t.Fatalf("tag=%s calls=%d", rel.TagName, calls.Load())
	}
}
