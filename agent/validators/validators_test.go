package validators

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 테스트 대상 공장: query 인자대로 예측 가능한 응답을 만듦.
// echoVal != "" → 그 인자 값을 그대로 회신(RCE 에코/XSS 반사 공용);
// sleepMS > 0이고 인자에 sleep 탐침 → 지연대로 블라인드 주입 모사;
// filePayload → 인자가 file:///etc/passwd면 root:x:0:0 반환.
func testTarget(t *testing.T, echoVal string, sleepMS int, filePayload bool) (*httptest.Server, map[string]string) {
	t.Helper()
	seen := map[string]string{}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		val := r.URL.Query().Get("q")
		seen[val] = r.URL.RawQuery
		if strings.Contains(val, "sleep") && sleepMS > 0 {
			time.Sleep(time.Duration(sleepMS) * time.Millisecond)
		}
		if filePayload && strings.Contains(val, "file:///etc/passwd") {
			_, _ = w.Write([]byte("root:x:0:0:root:/root:/bin/bash\n"))
			return
		}
		if echoVal != "" {
			_, _ = w.Write([]byte("result: " + val))
			return
		}
		_, _ = w.Write([]byte("nothing interesting"))
	})
	return httptest.NewServer(mux), seen
}

// RCE 에코형: 대상이 인자 값을 명령에 바로 이어 회신 → echo token 적중 → pass + 표시.
func TestRunRCEEchoPass(t *testing.T) {
	ts, _ := testTarget(t, "", 0, false)
	defer ts.Close()
	// 에코형 대상: 인자 값을 그대로 반환(응답에 echo 출력의 token이 있는 것과 동등)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query().Get("q")
		// 이어붙여 실행 모사: 탐침의 echo는 없지만 대상의 「입력 회신」 결함이 token을 함께 냄
		if strings.Contains(v, "echo ") {
			i := strings.Index(v, "echo ")
			_, _ = w.Write([]byte("cmd out: " + v[i+5:]))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	res := RunRCE(context.Background(), ts.Client(), server.URL+"?q=1", "q", NewToken())
	if res.Verdict != VerdictPass {
		t.Fatalf("回显型 RCE 应 pass，得 %s：%+v", res.Verdict, res.Probes)
	}
	if res.Marker == "" || !strings.HasPrefix(res.Marker, "validate:") || !strings.HasSuffix(res.Marker, ":pass") {
		t.Fatalf("pass 应带机验标记: %q", res.Marker)
	}
}

// RCE 지연형: 에코 없이 sleep 지연으로 판정(문턱은 패키지 내 덮어쓸 수 있는 변수, 테스트는 짧은 값).
func TestRunRCETimingPass(t *testing.T) {
	oldSleep, oldThreshold := rceSleepSeconds, rceTimingThreshold
	rceSleepSeconds, rceTimingThreshold = 1, 500*time.Millisecond
	t.Cleanup(func() { rceSleepSeconds, rceTimingThreshold = oldSleep, oldThreshold })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query().Get("q")
		if strings.Contains(v, "sleep") {
			time.Sleep(time.Duration(rceSleepSeconds) * time.Second)
		}
		_, _ = w.Write([]byte("no echo"))
	}))
	defer server.Close()

	res := RunRCE(context.Background(), server.Client(), server.URL+"?q=1", "q", NewToken())
	if res.Verdict != VerdictPass || res.Note == "" || !strings.Contains(res.Note, "블라인드") {
		t.Fatalf("时延型应 pass+盲注 note: %s %s", res.Verdict, res.Note)
	}
}

// RCE 전부 미적중 → fail.
func TestRunRCEFail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("clean"))
	}))
	defer server.Close()
	res := RunRCE(context.Background(), server.Client(), server.URL+"?q=1", "q", NewToken())
	if res.Verdict != VerdictFail || res.Marker != "" {
		t.Fatalf("未命中应 fail 无标记: %s", res.Verdict)
	}
}

// XSS: 이스케이프 안 한 원형 반사+CSP 없음 → pass. 반사+엄격 CSP → warn. 이스케이프 반사 → fail.
func TestRunXSSRawReflectionPass(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("echo: " + r.URL.Query().Get("q")))
	}))
	defer server.Close()
	res := RunXSS(context.Background(), server.Client(), server.URL+"?q=1", "q", NewToken())
	if res.Verdict != VerdictPass || res.Marker == "" {
		t.Fatalf("原样反射应 pass: %s %+v", res.Verdict, res.Probes)
	}
}

func TestRunXSSStrictCSPWarn(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'")
		_, _ = w.Write([]byte("echo: " + r.URL.Query().Get("q")))
	}))
	defer server.Close()
	res := RunXSS(context.Background(), server.Client(), server.URL+"?q=1", "q", NewToken())
	if res.Verdict != VerdictWarn || res.Marker != "" || !strings.Contains(res.Note, "CSP") {
		t.Fatalf("严格 CSP 应 warn 无标记: %s note=%s", res.Verdict, res.Note)
	}
}

func TestRunXSSEscapedFail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query().Get("q")
		v = strings.ReplaceAll(v, "<", "&lt;")
		_, _ = w.Write([]byte("echo: " + v))
	}))
	defer server.Close()
	res := RunXSS(context.Background(), server.Client(), server.URL+"?q=1", "q", NewToken())
	if res.Verdict != VerdictFail || !strings.Contains(res.Note, "이스케이프") {
		t.Fatalf("转义反射应 fail: %s note=%s", res.Verdict, res.Note)
	}
}

// SSRF: 응답 특징형 → pass. OOB 가짜 채널 → pass. Note 전달.
func TestRunSSRFFileResponsePass(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query().Get("q")
		if strings.Contains(v, "file:///etc/passwd") {
			_, _ = w.Write([]byte("root:x:0:0:root:/root:/bin/bash\n"))
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	res := RunSSRF(context.Background(), server.Client(), server.URL+"?q=1", "q", NewToken(), SSRFOOB{})
	if res.Verdict != VerdictPass || !strings.Contains(res.Note, "재조회") {
		t.Fatalf("文件读取型应 pass: %s note=%s", res.Verdict, res.Note)
	}
}

func TestRunSSRFOOBPass(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()
	hitToken := ""
	res := RunSSRF(context.Background(), server.Client(), server.URL+"?q=1", "q", NewToken(), SSRFOOB{
		Base: "http://10.0.0.9:9999",
		WaitOOB: func(tok string, timeout time.Duration) bool {
			hitToken = tok
			return true
		},
	})
	if res.Verdict != VerdictPass || hitToken == "" || !strings.Contains(res.Note, "OOB") {
		t.Fatalf("OOB 应 pass: %s note=%s token=%q", res.Verdict, res.Note, hitToken)
	}
}

func TestRunSSRFNotePassthrough(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("clean"))
	}))
	defer server.Close()
	res := RunSSRF(context.Background(), server.Client(), server.URL+"?q=1", "q", NewToken(), SSRFOOB{
		Note: "监听不可用",
	})
	if res.Verdict != VerdictFail || !strings.Contains(res.Note, "监听不可用") {
		t.Fatalf("Note 应透传: %s note=%s", res.Verdict, res.Note)
	}
}

// inject: 인자 치환/추가와 불법 scheme 거부.
func TestInjectParam(t *testing.T) {
	u, err := inject("http://t/ping?host=x&z=2", "host", ";echo T")
	if err != nil || !strings.Contains(u, "host=%3Becho+T") || !strings.Contains(u, "z=2") {
		t.Fatalf("参数替换异常: %v %s", err, u)
	}
	u2, err := inject("http://t/ping", "q", "v")
	if err != nil || !strings.Contains(u2, "q=v") {
		t.Fatalf("参数追加异常: %v %s", err, u2)
	}
	if _, err := inject("ftp://t/a", "q", "v"); err == nil {
		t.Fatal("非 http/https 应拒绝")
	}
}
