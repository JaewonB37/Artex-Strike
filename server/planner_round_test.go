package server

import (
	"context"
	"testing"
	"time"
)

// 계획 라운드가 멈췄을 때도 planner 루프는 계속 응답해야 한다.
//
// 회귀 배경(2026-10-21 운영 장애): planner가 1시간 5분 동안 응답 없음——서비스는 정상
// 실행 중이고 작업 상태도 running이지만 planner 로그가 전혀 없었다. goroutine dump를 보니
// agent/compaction.go의 자기 교착 상태에 걸려 있었다(tryStart가 c.mu를 잡은 채 다시 락을 거는
// cooldownFor를 호출).
//
// 핵심: **교착된 goroutine은 영원히 반환하지 않으므로 ctx 취소가 듣지 않는다**. 따라서 「계획 라운드에
// 벽시계 상한을 두는」 ctx 기반 보호는 교착에 전혀 효과가 없다——Plan을 직접 호출하면
// runRound가 영원히 막히고, 이후 모든 깨우기(에지 + 하트비트)가 그 뒤에 쌓인다.
//
// 수정 방법: Plan을 독립 goroutine에서 실행하고, 메인 측은 select로 ctx를 기다린다; ctx가 끝나면 **이번
// 라운드를 포기**하고 planner 루프를 계속 돌린다(멈춘 goroutine은 누수되지만 planner가 다시는
// 침묵하지 않는다).
func TestRunPlannerRoundAbandonsStuckPlan(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	release := make(chan struct{})
	defer close(release)

	start := time.Now()
	out := runPlannerRound(ctx, func(context.Context) (bool, string, error) {
		// 교착 상태 시뮬레이션: 반환하지도 않고 ctx에도 응답하지 않는다.
		<-release
		return true, "should never be seen", nil
	})
	elapsed := time.Since(start)

	if elapsed > 3*time.Second {
		t.Fatalf("runPlannerRound waited %v for a stuck plan — it must give up when ctx ends", elapsed)
	}
	if out.err == nil {
		t.Fatal("an abandoned round must report an error")
	}
	if out.met {
		t.Error("an abandoned round must not claim the goal was met")
	}
}

// 정상 반환되는 계획 라운드는 결과를 그대로 전달해야 하며, 타임아웃 로직에 삼켜지면 안 된다.
func TestRunPlannerRoundPassesThroughResult(t *testing.T) {
	out := runPlannerRound(context.Background(), func(context.Context) (bool, string, error) {
		return true, "goal reached", nil
	})
	if !out.met {
		t.Error("met must be preserved")
	}
	if out.reason != "goal reached" {
		t.Errorf("reason = %q, want %q", out.reason, "goal reached")
	}
	if out.err != nil {
		t.Errorf("err = %v, want nil", out.err)
	}
}

// 계획 라운드가 오류를 반환하면 오류도 그대로 전달해야 한다(타임아웃으로 바뀌면 안 된다).
func TestRunPlannerRoundPassesThroughError(t *testing.T) {
	want := context.Canceled
	out := runPlannerRound(context.Background(), func(context.Context) (bool, string, error) {
		return false, "", want
	})
	if out.err != want {
		t.Errorf("err = %v, want %v", out.err, want)
	}
	if out.met {
		t.Error("met must be false on error")
	}
}

// 벽시계 상한은 주입 가능해야 한다. 그렇지 않으면 「멈춰도 루프를 죽이지 않는다」를 테스트에서 검증할 수 없다
// (운영 값은 15분).
func TestPlannerRoundLimitOverride(t *testing.T) {
	if plannerRoundLimit() != plannerRoundTimeout {
		t.Errorf("default limit = %v, want %v", plannerRoundLimit(), plannerRoundTimeout)
	}
	old := plannerRoundTimeoutOverride
	plannerRoundTimeoutOverride = 3 * time.Second
	t.Cleanup(func() { plannerRoundTimeoutOverride = old })
	if plannerRoundLimit() != 3*time.Second {
		t.Errorf("overridden limit = %v, want 3s", plannerRoundLimit())
	}
}
