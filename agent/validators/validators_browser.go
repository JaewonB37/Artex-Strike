package validators

import (
	"context"
	"os/exec"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// chromeCandidates는 헤드리스 브라우저의 흔한 실행 파일 이름이다(Kali chromium / Debian
// chromium-browser / 공식 chrome). hostd 도구 목록이 chromium을 설치하며, 찾지 못하면
// 브라우저 단언을 건너뛴다(반사 증거는 warn 유지).
var chromeCandidates = []string{
	"chromium", "chromium-browser", "google-chrome", "google-chrome-stable",
	"/usr/bin/chromium", "/usr/bin/chromium-browser", "/usr/bin/google-chrome-stable",
}

// ChromeAvailable은 이 머신에 쓸 수 있는 헤드리스 브라우저가 있는지 알려 준다.
func ChromeAvailable() bool {
	for _, c := range chromeCandidates {
		if _, err := exec.LookPath(c); err == nil {
			return true
		}
	}
	return false
}

// BrowserExecResult는 브라우저 실행 단언의 결과다.
type BrowserExecResult struct {
	Executed bool   `json:"executed"` // alert() 창이 실제로 뜸 = payload 실행 수준의 증거
	Skipped  bool   `json:"skipped"`  // 이 머신에 브라우저가 없음(또는 시작 실패) = 단언 건너뜀
	Detail   string `json:"detail"`
}

// ProbeBrowserExec은 헤드리스 브라우저로 프로브 페이지를 열고 alert() 창이 실제로 떴는지 단언한다.
// XSS 실행 수준의 증거다(반사 확인에서 한 걸음 더 나아가며 XBOW validators의 headless 단언에 대응).
// proxyURL이 비어 있지 않으면 브라우저 프로브가 그 프록시를 쓴다(플랫폼 출구와 일치하며 실제 IP를 남기지 않음, OPSEC 규율).
// 총예산 15s. 창이 뜨면 바로 응답하여(HandleJavaScriptDialog) 페이지가 막히지 않게 한다.
func ProbeBrowserExec(ctx context.Context, probeURL, proxyURL string) BrowserExecResult {
	if !ChromeAvailable() {
		return BrowserExecResult{Skipped: true, Detail: "이 머신에 chromium/chrome이 없어 실행 단언을 건너뜁니다(반사 증거는 warn 유지)"}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("no-sandbox", true), // Kali/컨테이너는 root로 실행될 수 있음
		chromedp.Flag("disable-gpu", true),
	)
	if proxyURL != "" {
		opts = append(opts, chromedp.ProxyServer(proxyURL))
	}
	for _, c := range chromeCandidates {
		if path, err := exec.LookPath(c); err == nil {
			opts = append(opts, chromedp.ExecPath(path)) // 명시적으로 지정하여 기본 탐지가 잘못 고르는 일을 막는다
			break
		}
	}

	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	taskCtx, cancelTask := chromedp.NewContext(allocCtx)
	defer cancelTask()

	var executed atomic.Bool
	dialogs := chromedp.Events(taskCtx, page.JavascriptDialogOpening)
	go func() {
		for _, err := range dialogs {
			if err != nil {
				return
			}
			executed.Store(true) // alert 창이 실제로 뜸 = payload가 이미 실행됨
			// 창에 반드시 응답해야 하며 그러지 않으면 페이지가 멈춘다(예제 패턴: 같은 taskCtx에서 Call).
			_, _ = chromedp.Call(taskCtx, page.HandleJavaScriptDialog, page.HandleJavaScriptDialogParams{Accept: true})
		}
	}()

	// v0.24: Run은 제네릭 단일 Action이므로 여러 단계는 Steps로 조합한다.
	var evErr error
	_, evErr = chromedp.Run(taskCtx, chromedp.Steps(
		chromedp.Navigate(probeURL),
		chromedp.Sleep(3*time.Second), // onload/onerror에 발동할 틈을 준다
	))
	if evErr != nil {
		if executed.Load() {
			return BrowserExecResult{Executed: true, Detail: "팝업 때문에 페이지 로드가 중단되었지만 alert() 팝업은 실제로 트리거되었습니다"}
		}
		return BrowserExecResult{Skipped: true, Detail: "브라우저 로드 실패: " + trimErr(evErr) + "(실행 단언 건너뜀)"}
	}
	return BrowserExecResult{
		Executed: executed.Load(),
		Detail: verdictText(executed.Load(),
			"헤드리스 브라우저가 프로브 페이지를 로드했고 alert() 팝업이 실제로 트리거됨 — XSS 실행 수준 증거",
			"페이지는 로드되었지만 팝업이 트리거되지 않았습니다(payload가 DOM 구조/CSP에 막혔을 수 있음)",
		),
	}
}

// trimErr은 chromedp 오류 텍스트를 줄인다.
func trimErr(err error) string {
	s := err.Error()
	if len(s) > 200 {
		return s[:200] + "…"
	}
	return s
}
