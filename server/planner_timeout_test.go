package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// plannerRoundTimeout은 반드시 유한 값이어야 한다.
//
// 회귀 배경(운영 장애 2026-10-20): planner의 MaxDuration이
// clampMaxDuration(deadline, 0)에서 온다 —— 작업에 deadline이 없으면 0 = 무제한이다;
// 그런데 SDK의 MaxDuration은 라운드 경계에서만 검사하고 도구 실행만 제약하며, LLM 호출은
// deadline이 없는 l.ctx를 쓴다. 그래서 업스트림 반개방 연결(연결은 됐지만 영원히 응답 없음) 한 번에
// Plan()이 영원히 반환하지 않았다.
//
// runRound는 직렬이다: 이것이 반환하지 않으면 이후 모든 깨우기(에지 + 10분 하트비트)가 모두 안에 막혀
// 빠져나오지 못한다 → planner 영구 침묵. 실측상 6시간 동안 계획 라운드 0회, 새 의도 0건, 「실행 중
// Worker」가 계속 0이고 작업 상태는 running인데 아무것도 안 했다; 서비스를 재시작해야 복구됐다.
//
// 0이나 음수는 「상한 있음」을 다시 「무제한」으로 만들어 고친 의미가 없어진다.
func TestPlannerRoundTimeoutIsBounded(t *testing.T) {
	if plannerRoundTimeout <= 0 {
		t.Fatalf("规划轮必须有墙钟上限，当前 %v（0 = 不限时 = 没修）", plannerRoundTimeout)
	}
	// 너무 짧아도 안 된다: 실측상 한 계획 라운드가 3–5분(1M 컨텍스트 + 수십 회 도구 호출)이므로,
	// 상한이 너무 짧으면 정상 계획을 타임아웃으로 오판한다.
	if plannerRoundTimeout < 5*time.Minute {
		t.Fatalf("规划轮上限过短（%v），实测一轮要 3–5 分钟，会误杀正常规划", plannerRoundTimeout)
	}
	// 너무 길어도 안 된다: 업스트림이 멈췄을 때 오래 기다릴수록 작업이 침묵하는 시간이 길어진다.
	if plannerRoundTimeout > 30*time.Minute {
		t.Fatalf("规划轮上限过长（%v），上游卡死时恢复太慢", plannerRoundTimeout)
	}
}

// 타임아웃은 실제로 매달린 호출을 중단시킬 수 있어야 한다——그렇지 않으면 타임아웃은 표시만 남길 뿐 goroutine은
// 여전히 매달려 있고 증상은 그대로다.
//
// 실제 http.Server(요청을 받고 응답하지 않음)로 「업스트림 반개방 연결」을 시뮬레이션한다.
func TestPlannerTimeoutInterruptsHungCall(t *testing.T) {
	hang := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-hang:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(hang)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, nil)
		if err != nil {
			done <- err
			return
		}
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("ctx 超时后请求应返回错误")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 超时没有中断阻塞的请求——加超时只是标记，goroutine 仍挂着")
	}
}
