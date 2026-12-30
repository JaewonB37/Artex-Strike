package agent

import (
	"context"
	"fmt"
	"math"
	"time"
)

// TaskClock carries a task's absolute deadline into a worker/planner run so the run
// can clamp its own wall-clock budget to the task's remaining time and pick the
// right wrap-up words (per-run vs task-timeout). Attached to the run ctx by the
// engine. Zero value = no task-level timeout (behaves exactly as before).
type TaskClock struct {
	DeadlineUnix int64  // absolute deadline (unix seconds); 0 = no task timeout
	Final        bool   // coordinator-driven FINAL planner round (task ending now)
	FinalReason  string // "timeout" | "auto_idle" | "auto_coverage" | "auto_rounds"
	// TotalSeconds is the task's configured wall-clock budget (tasks.timeout_seconds).
	// Used to size the last-quarter nudge window (2–15 min); 0 = unknown → no nudge.
	TotalSeconds int
}

type taskClockKey struct{}

// WithTaskClock attaches a TaskClock to ctx for the run.
func WithTaskClock(ctx context.Context, tc TaskClock) context.Context {
	return context.WithValue(ctx, taskClockKey{}, tc)
}

// taskClockFrom reads the TaskClock (zero value if none attached).
func taskClockFrom(ctx context.Context) TaskClock {
	if v, ok := ctx.Value(taskClockKey{}).(TaskClock); ok {
		return v
	}
	return TaskClock{}
}

// clampMaxDuration folds a task deadline into a run's own wall-clock budget.
//   - ownBudget = the agent's own run_seconds (0 = unlimited).
//   - Returns eff = the MaxDuration to use (floored at 1s so we never pass ≤0, which
//     harness reads as "unlimited"), and clamped = whether the TASK deadline is the
//     binding constraint (remaining ≤ ownBudget, or ownBudget unlimited). When there
//     is no deadline, returns (ownBudget, false) unchanged.
func clampMaxDuration(deadlineUnix int64, ownBudget time.Duration) (eff time.Duration, clamped bool) {
	if deadlineUnix <= 0 {
		return ownBudget, false
	}
	remaining := time.Until(time.Unix(deadlineUnix, 0))
	if remaining < time.Second {
		remaining = time.Second // max(1, …): never pass ≤0 (harness treats 0 as unlimited)
	}
	// clamped when the task deadline binds this run's time: remaining ≤ own budget,
	// or the agent has no own time budget (then remaining always binds).
	clamped = ownBudget <= 0 || remaining <= ownBudget
	eff = remaining
	if ownBudget > 0 && ownBudget < remaining {
		eff = ownBudget
	}
	return eff, clamped
}

// ---------- 예산 마감 임박 안내(내부 버전 v0.12.58의 장점 도입: last-quarter 결정적 nudge) ----------
//
// 작업이 마지막 1/4 실경과 시간(윈도는 2–15분으로 제한)에 들어서면 planner/worker에 역할별
// 마무리 안내를 주입한다. planner.go의 「마감 임박 마무리」와 상호 보완적이다. last-quarter는 더 일찍 개입하고 worker
// 측을 커버한다. DVWA 실험의 「예산을 다 쓰고도 알려진 모듈을 빠뜨리는」 실패 패턴이 바로 이 결정적 안내에 대응한다.

// taskDeadlineNudge reads the nudge at time.Now(). Returns "" when the deadline
// is absent, TotalSeconds is unknown (unit tests/old callers), or remaining time
// is still outside the last-quarter window.
func taskDeadlineNudge(tc TaskClock, role string) string {
	return taskDeadlineNudgeAt(tc, role, time.Now())
}

func taskDeadlineNudgeAt(tc TaskClock, role string, now time.Time) string {
	if tc.DeadlineUnix <= 0 || tc.TotalSeconds <= 0 {
		return ""
	}
	remaining := time.Until(time.Unix(tc.DeadlineUnix, 0))
	if !now.IsZero() {
		remaining = time.Unix(tc.DeadlineUnix, 0).Sub(now)
	}
	if remaining <= 0 {
		return ""
	}
	total := time.Duration(tc.TotalSeconds) * time.Second
	window := total / 4
	if window < 2*time.Minute {
		window = 2 * time.Minute
	}
	if window > 15*time.Minute {
		window = 15 * time.Minute
	}
	if remaining > window {
		return ""
	}
	mins := int(math.Ceil(remaining.Minutes()))
	if mins < 1 {
		mins = 1
	}
	switch role {
	case "planner":
		return fmt.Sprintf("\n\n【예산 임박 알림(시스템, 약 %d분 남음, 작업의 마지막 1/4에 진입)】새 장기 체인/대형 사전/전체 느린 스캔을 더 열지 마세요. 이번 라운드에 작업 목표와 커버리지 매트릭스를 대조해 아직 다루지 않은 모듈/취약점 유형(블라인드 인젝션, 약한 세션/세션 재사용, CSRF, SSRF, 업로드, 권한 매트릭스 등)을 하나씩 나열하고, 다루지 않은 모듈마다 빠른 검증 의도를 1개씩 배정하세요(endpoint, 최소 payload, 성공 기준 명시). 기존 finding에 증거/보고서가 부족하면 최소 증거 보완 의도를 하나 보충하세요. 모든 목표를 이미 다뤘다면 prove_goal을 우선하세요.", mins)
	case "worker":
		return fmt.Sprintf("\n\n【예산 임박 알림(시스템, 약 %d분 남음)】현재 의도의 최소 검증 가능한 증명을 먼저 끝내고 기록하세요. 새 긴 스캔을 열지 마세요. 작업 목표에 이 의도로 빠르게 검증할 수 있는 미처리 모듈(블라인드 인젝션, 약한 세션, CSRF, 권한 우회 매트릭스 등)이 있으면 최소 검증을 먼저 하고 report_finding 하세요. 증거가 부족하면 fact와 차단 원인을 정확히 기록하세요.", mins)
	default:
		return fmt.Sprintf("\n\n【예산 임박 알림(시스템, 약 %d분 남음)】검증된 결과를 우선 마무리하고 기록하세요. 새 장기 작업을 열지 마세요.", mins)
	}
}
