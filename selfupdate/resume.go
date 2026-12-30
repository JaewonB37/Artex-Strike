package selfupdate

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 이 파일은 약한 망 회복력의 세 원시 기능을 구현한다: 이어받기, 재시도 백오프, 유휴 읽기 감시견.
//
// 설계 동기(issue #104): v0.4.123 이전의 원클릭 업데이트는 「GET 한 번 + .part 전량 쓰기 + 실패 시
// 삭제」라 40MB급 패키지는 약한 망에서 한 번 끊기면 0바이트부터 다시였고, 사용자가 「업그레이드가
// 자주 끊겨 성공 못 함」을 실측했다. install.sh 형태는 일찍부터 --retry 5와 curl -C -
// (install.sh:346/:792)가 있었고, 여기서 동등한 능력을 Go 원클릭 업데이트 경로에 보충한다.

var (
	// downloadAttempts는 대용량 파일(zip 자산)의 시도 횟수이며 「후보 URL 순환」을 덮는다:
	// 공식 출처 + 탐지 건강 미러, 실패할 때마다 다음 후보로.
	downloadAttempts = 5
	// smallAttempts는 작은 파일(SHA256SUMS, Release API 조회)의 재시도 횟수 —
	// 이들의 실패는 대개 순간 흔들림이라 소량 재시도면 충분.
	smallAttempts = 3
	// retryBaseDelay / retryMaxDelay는 지수 백오프의 시작점과 상한(지터 포함).
	// const가 아닌 var인 이유: 단위 테스트가 백오프를 밀리초로 줄여야 함.
	retryBaseDelay = 3 * time.Second
	retryMaxDelay  = 30 * time.Second
	// idleReadTimeout은 한 번 시도 안의 유휴 읽기 감시견: 연결이 반죽음(ACK는 받는데 데이터를 안 줌)이면
	// 30분 Client.Timeout이 다 차야 오류가 나는데 프런트엔드 SSE watchdog은 90s면 이미 죽음 판정 —
	// 백엔드가 프런트엔드보다 먼저 포기해야 이어받기 재시도가 발동한다.
	idleReadTimeout = 45 * time.Second
)

// downloadResilient는 후보 URL 목록의 자산을 dst에 받아(이어받기) 전체 파일의 SHA256을 반환.
// 후보는 시도 횟수에 따라 순환: 첫 후보가 보통 가장 빠르며(탐지 건강 미러) 실패하면 다음.
// 모든 후보를 시도하고도 실패하면 횟수 상한까지 계속 순환(네트워크가 회복되면 첫 후보가 다시 가능).
//
// dst에 있는 부분 파일(.part)은 이어받는다: 기존 바이트 수를 계산해 Range 요청.
// 서버가 206이면 덧붙이고, 200이면 처음부터 다시, 416이며 크기가 정확히 기대값이면 바로 검증.
// 다운로드가 불완전하면 .part를 **보존**(다음 apply가 이어받음)하며, SHA256 검증 실패(내용 손상,
// 이어받기 무의미)일 때만 호출 측이 삭제.
func downloadResilient(ctx context.Context, c *http.Client, urls []string, dst string, size int64, prog Progress, name string) (string, error) {
	if len(urls) == 0 {
		return "", fmt.Errorf("사용 가능한 다운로드 주소가 없습니다")
	}
	var lastErr error
	for attempt := 1; attempt <= downloadAttempts; attempt++ {
		url := urls[(attempt-1)%len(urls)]
		got, done, err := downloadOnce(ctx, c, url, dst, size, prog, name, attempt)
		if done {
			return got, nil
		}
		if err != nil {
			lastErr = err
			if !retryableErr(err) {
				return "", err
			}
		}
		if attempt < downloadAttempts {
			delay := backoffDelay(attempt)
			prog(PhaseDownload, -1, fmt.Sprintf("다운로드 중단(%v), %s 후 %d번째 재시도, 이어받기 일부 보존됨…",
				err, delay.Truncate(time.Second), attempt+1))
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
	}
	return "", fmt.Errorf("%s 다운로드 실패(%d회 재시도함): %w", name, downloadAttempts, lastErr)
}

// downloadOnce는 다운로드를 한 번 시도. done=true는 dst가 완전함(새로 받았거나 이어받아 채웠거나,
// 끊긴 지점이 기대 크기와 정확히 같아 바로 무결성 검사 통과). 서버가 Range에 416을 주고 끊긴 지점이
// 기대 크기와 다르면 로컬 지점을 초기화해 한 번 더(재귀 아닌 반복, 상한 2홉).
func downloadOnce(ctx context.Context, c *http.Client, rawURL, dst string, size int64, prog Progress, name string, attempt int) (string, bool, error) {
	have := int64(0)
	if st, err := os.Stat(dst); err == nil && st.Mode().IsRegular() {
		have = st.Size()
	}
	// 범위 초과 보호: 로컬 지점이 기대보다 크면(지난번이 다른 버전/깨진 잔여) 처음부터 다시.
	if size > 0 && have > size {
		have = 0
	}
	if size == 0 && have > 0 {
		// 크기 메타데이터가 없는 자산은 지점이 유효한지 판단할 수 없어 보수적으로 처음부터.
		have = 0
	}

	// hop은 416 되돌림 처리: 소수 서버 구현은 Range를 안 받아 로컬 지점을 지우고 전량 재다운로드.
	for hop := 0; ; hop++ {
		reqCtx, cerr := checkerForURL(ctx, rawURL)
		if cerr != nil {
			return "", false, cerr
		}
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
		if err != nil {
			return "", false, err
		}
		if err := checkURLCtx(reqCtx, req.URL); err != nil {
			return "", false, err
		}
		req.Header.Set("User-Agent", "pojun-selfupdate")
		if have > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
		}

		resp, err := c.Do(req)
		if err != nil {
			return "", false, err
		}
		defer resp.Body.Close()

		switch {
		case resp.StatusCode == http.StatusPartialContent && have > 0:
			// 이어받기 성립, 덧붙여 쓰기.
		case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
			// 지점이 파일 전체 길이와 같거나 넘음: 파일이 이미 로컬에 있으니 상위 검증에 넘김.
			if size > 0 && have == size {
				sum, err := fileSHA256(dst)
				return sum, err == nil, err
			}
			resp.Body.Close()
			if hop > 0 || os.Remove(dst) != nil {
				return "", false, nonRetryable(fmt.Errorf("서버가 이어받기 범위에 416을 반환, 로컬 중단점을 재설정할 수 없음"))
			}
			have = 0
			continue // 로컬 지점을 지웠으니 다음 홉은 전량 재다운로드
		case resp.StatusCode == http.StatusOK:
			// 전량 응답: 로컬 지점이 있으면 서버가 Range를 지원 안 하는 것이므로 처음부터 다시 쓴다.
			have = 0
		case retryableStatus(resp.StatusCode):
			if wait := retryAfter(resp.Header.Get("Retry-After")); wait > 0 {
				select {
				case <-time.After(wait):
				case <-ctx.Done():
					return "", false, ctx.Err()
				}
			}
			return "", false, fmt.Errorf("HTTP %d", resp.StatusCode)
		default:
			return "", false, nonRetryable(fmt.Errorf("%s 다운로드: HTTP %d", name, resp.StatusCode))
		}

		flags := os.O_WRONLY
		if resp.StatusCode == http.StatusPartialContent && have > 0 {
			flags |= os.O_APPEND
		} else {
			flags |= os.O_CREATE | os.O_TRUNC
		}
		f, err := os.OpenFile(dst, flags, 0o644)
		if err != nil {
			return "", false, fmt.Errorf("임시 파일 열기: %w", err)
		}
		defer f.Close()

		resumed := have
		w := &progressWriter{total: size, prog: prog, name: name, last: time.Now(), resumed: resumed, attempt: attempt}
		body := newIdleReader(resp.Body, idleReadTimeout)
		if _, err := io.Copy(io.MultiWriter(f, w), body); err != nil {
			// 유휴 감시견과 네트워크 중단 모두 이 분류: .part를 보존, 이어받기 가능.
			if ctx.Err() == nil {
				return "", false, fmt.Errorf("다운로드 중단(%s 수신): %w", humanSize(w.written), err)
			}
			return "", false, ctx.Err()
		}
		if err := f.Sync(); err != nil {
			return "", false, fmt.Errorf("디스크 기록 실패: %w", err)
		}
		written := resumed + w.written
		if size > 0 && written != size {
			return "", false, fmt.Errorf("다운로드 불완전: 기대 %d바이트, 실제 %d바이트", size, written)
		}
		if size == 0 && w.written == 0 && resumed == 0 {
			return "", false, nonRetryable(fmt.Errorf("%s 다운로드에서 빈 응답을 받음", name))
		}
		sum, err := fileSHA256(dst)
		if err != nil {
			return "", false, fmt.Errorf("체크섬 계산: %w", err)
		}
		return sum, true, nil
	}
}

// getWithRetry는 작은 파일(SHA256SUMS 등)의 GET: 네트워크류 실패는 백오프 재시도, 4xx는 바로 실패.
func getWithRetry(ctx context.Context, c *http.Client, rawURL string) (io.ReadCloser, error) {
	var lastErr error
	for attempt := 1; attempt <= smallAttempts; attempt++ {
		if attempt > 1 {
			select {
			case <-time.After(backoffDelay(attempt - 1)):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		if err := checkURLCtx(ctx, req.URL); err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "pojun-selfupdate")
		resp, err := c.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode == http.StatusOK {
			return resp.Body, nil
		}
		resp.Body.Close()
		if !retryableStatus(resp.StatusCode) {
			return nil, nonRetryable(fmt.Errorf("HTTP %d", resp.StatusCode))
		}
		lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil, fmt.Errorf("%d회 재시도 후에도 실패: %w", smallAttempts, lastErr)
}

// retryableStatus는 HTTP 상태 코드가 재시도할 만한지 판단: 속도 제한과 서버 측 오류는 재시도,
// 나머지 4xx는 확정 실패(URL 오류, 권한 없음)라 재시도는 시간 낭비.
func retryableStatus(code int) bool {
	return code == http.StatusTooManyRequests || code == http.StatusRequestTimeout ||
		code >= 500
}

// retryableErr는 오류가 재시도할 만한지 판단. nonRetryable 표시가 붙은 오류(확정적 4xx,
// URL 화이트리스트 거부 등)는 즉시 올린다.
func retryableErr(err error) bool {
	if ne, ok := err.(*nonRetryableError); ok {
		return !ne.fatal
	}
	return true
}

type nonRetryableError struct {
	error
	fatal bool
}

func nonRetryable(err error) error { return &nonRetryableError{error: err, fatal: true} }

// retryAfter는 Retry-After 헤더를 해석(초 형식. 날짜 형식은 해석하지 않고 백오프 값 사용).
func retryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		d := time.Duration(n) * time.Second
		if d > 60*time.Second {
			d = 60 * time.Second
		}
		return d
	}
	return 0
}

// backoffDelay는 attempt번째 실패 뒤의 백오프 시간을 계산: 3s부터 지수 증가, 30s 상한,
// ±30% 지터로 여러 인스턴스의 동기 재시도를 방지.
func backoffDelay(attempt int) time.Duration {
	d := retryBaseDelay << (attempt - 1)
	if d > retryMaxDelay || d <= 0 {
		d = retryMaxDelay
	}
	jitter := time.Duration(float64(d) * 0.3 * (float64(int64(time.Now().UnixNano()%100)) / 100.0))
	return d - jitter/2 + jitter
}

// idleReader는 응답 body를 감싼다: idleTimeout 동안 바이트가 하나도 안 오면 오류를 내
// downloadOnce가 이번 시도를 빨리 버리고 이어받기 재시도에 들어가게 한다.
type idleReader struct {
	mu      sync.Mutex
	r       io.Reader
	last    time.Time
	timeout time.Duration
}

func newIdleReader(r io.Reader, timeout time.Duration) *idleReader {
	return &idleReader{r: r, last: time.Now(), timeout: timeout}
}

func (ir *idleReader) Read(p []byte) (int, error) {
	// 읽기 전에 유휴 시간을 검사: 지난 읽기 이후 데이터가 없으면 타임아웃.
	ir.mu.Lock()
	idle := time.Since(ir.last)
	ir.mu.Unlock()
	if idle > ir.timeout {
		return 0, fmt.Errorf("연결이 %s 넘게 유휴, 스트림 끊김으로 판정", ir.timeout.Truncate(time.Second))
	}
	n, err := ir.r.Read(p)
	if n > 0 {
		ir.mu.Lock()
		ir.last = time.Now()
		ir.mu.Unlock()
	}
	return n, err
}

// progressWriter는 재시도/이어받기 문맥을 더한다: attempt는 1부터, resumed는 이번 시도 전에
// 이미 있던 바이트 수. 문구는 SSE의 msg에 바로 들어가며 프런트엔드는 프로토콜을 바꿀 필요 없음.
type progressWriter struct {
	total   int64
	written int64
	resumed int64
	attempt int
	name    string
	prog    Progress
	last    time.Time
}

func (w *progressWriter) Write(b []byte) (int, error) {
	w.written += int64(len(b))
	if time.Since(w.last) < 300*time.Millisecond {
		return len(b), nil
	}
	w.last = time.Now()
	pct := -1
	total := w.resumed + w.written
	if w.total > 0 {
		pct = int(total * 100 / w.total)
	}
	prefix := ""
	if w.attempt > 1 || w.resumed > 0 {
		parts := make([]string, 0, 2)
		if w.attempt > 1 {
			parts = append(parts, fmt.Sprintf("%d번째 시도", w.attempt))
		}
		if w.resumed > 0 {
			parts = append(parts, fmt.Sprintf("%s 이어받음", humanSize(w.resumed)))
		}
		prefix = "（" + strings.Join(parts, " · ") + "）"
	}
	w.prog(PhaseDownload, pct, fmt.Sprintf("%s다운로드 중 %s / %s", prefix,
		humanSize(total), humanSize(w.total)))
	return len(b), nil
}
