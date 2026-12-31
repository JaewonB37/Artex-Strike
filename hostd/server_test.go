package hostd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 회귀: 작업의 부모 ctx는 프로세스 수명에서 와야 하며 HTTP 요청의 ctx면 **안 됨**.
// 과거에 r.Context()를 Start에 넘겨 handler 반환 즉시 ctx가 취소돼 대기 중 작업이
// 바로 cancelled가 됐음(실기에서 hashcat 설치 때 겪음).
func TestJobNotCancelledByRequestContext(t *testing.T) {
	// PATH를 비움: 모든 도구가 「없음」으로 탐지되고 실행해도 실행 파일을 못 찾아
	// 작업이 빨리 failed로 떨어짐 — 호스트에 뭐가 설치됐든 무관하고 부작용도 없음.
	t.Setenv("PATH", "")

	srv := NewServer(context.Background(), log.New(io.Discard, "", 0))
	mux := srv.Handler()

	// 「시작하자마자 끝난」 요청 ctx, handler 반환 후 상태 모사.
	reqCtx, cancelReq := context.WithCancel(context.Background())
	body, _ := json.Marshal(map[string]string{"tool_id": "masscan"})
	req := httptest.NewRequest(http.MethodPost, "/jobs", bytes.NewReader(body)).WithContext(reqCtx)
	req.Header.Set("Content-Type", "application/json")

	w := httptest.NewRecorder()
	// 요청 ctx를 먼저 취소한 뒤 호출: 구현이 요청 ctx를 잘못 쓰면 작업이 즉시 취소됨
	cancelReq()
	mux.ServeHTTP(w, req)

	if len(srv.jobs) == 0 {
		t.Fatalf("应当受理任务，却没有任何任务；响应=%s", w.Body.String())
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, j := range srv.List() {
			j.mu.Lock()
			st := j.State
			j.mu.Unlock()
			if st == StateCancelled {
				t.Fatalf("任务被请求 ctx 取消（回归）：state=%s log=%q", st, j.Log)
			}
			if st == StateDone || st == StateFailed {
				return // 종료 상태이며 cancelled가 아님, 기대대로
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("任务在 10s 内未达终态")
}

// healthz는 생존 확인 계약이며 프론트가 이것으로 「설치」 버튼 표시를 결정.
func TestHealthz(t *testing.T) {
	srv := NewServer(context.Background(), log.New(io.Discard, "", 0))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("healthz 应 200，得到 %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "artex-strike-hostd") {
		t.Errorf("healthz 响应异常: %s", w.Body.String())
	}
}

// 감사 B9: 자기 교체는 대상 다운그레이드를 거부 — 도우미 버전이 대상 tag보다 높으면 400, 주 프로그램의
// 버전 정렬 루프(수동 롤백한 주 프로그램에서 돌 수 있음)에 옛 판으로 끌려가지 않음.
func TestSelfUpgradeRejectsDowngrade(t *testing.T) {
	srv := NewServer(context.Background(), log.New(io.Discard, "", 0))
	srv.Version = "v0.4.89"
	post := func(tag string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"tag": tag})
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/self-upgrade", bytes.NewReader(body)))
		return w
	}
	if w := post("v0.4.88"); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "다운그레이드 거부") {
		t.Fatalf("降级请求应 400：code=%d body=%s", w.Code, w.Body.String())
	}
	// 업그레이드와 같은 버전은 여전히 통과(다운로드 전 마지막 관문까지 — 여기서 교체 CAS가 잠금을 잡으면 202 즉시 반환).
	if w := post("v0.4.90"); w.Code != http.StatusAccepted {
		t.Fatalf("升级请求应放行 202：code=%d body=%s", w.Code, w.Body.String())
	}
	// 위 202가 upgrading 잠금을 차지함. 청소: CAS 복귀를 바로 기다림(goroutine은 다운로드 실패).
	for i := 0; i < 100 && !srv.upgrading.CompareAndSwap(true, false); i++ {
		time.Sleep(10 * time.Millisecond)
	}
}
