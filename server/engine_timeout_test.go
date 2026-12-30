package server

import "testing"

// TestSettleTerminalStatus는 마무리 종료 상태의 진리표를 덮음.
//
// 핵심 칸은 「목표 있음, 전부 met, reason=timeout, 종국 라운드가 다시 증명 안 함」 — 옛 구현은
// timeout 판정(목표를 모두 달성했는데 미완료로 기록), 새 구현은 DB 기준으로 done. 나머지
// 조합 출력은 옛 구현과 칸마다 일치.
func TestSettleTerminalStatus(t *testing.T) {
	cases := []struct {
		name          string
		metGoals      int
		totalGoals    int
		reason        string
		finalRoundMet bool
		want          string
	}{
		// 목표 없음: 옛 의미대로 종국 라운드가 판정.
		{"goalless-timeout-not-proven", 0, 0, "timeout", false, "timeout"},
		{"goalless-timeout-proven", 0, 0, "timeout", true, "done"},
		{"goalless-goal-met", 0, 0, "goal_met", true, "done"},
		{"goalless-auto-idle", 0, 0, "auto_idle", false, "done"},

		// 목표 있고 전부 met: DB가 사실, 종국 라운드에 거부권 없음.
		{"all-met-timeout-not-proven", 5, 5, "timeout", false, "done"},
		{"all-met-timeout-proven", 5, 5, "timeout", true, "done"},
		{"all-met-auto-idle", 5, 5, "auto_idle", false, "done"},
		{"all-met-auto-rounds", 5, 5, "auto_rounds", false, "done"},
		{"all-met-goal-met", 5, 5, "goal_met", true, "done"},

		// 미달성 목표 있음: 모두 timeout, 종국 라운드의 met이 뒤집을 수 없음.
		{"partial-timeout-not-proven", 2, 5, "timeout", false, "timeout"},
		{"partial-timeout-proven", 2, 5, "timeout", true, "timeout"},
		{"partial-auto-rounds", 4, 5, "auto_rounds", false, "timeout"},
		{"partial-goal-met-should-not-happen", 1, 3, "goal_met", true, "timeout"},

		// 목표는 있는데 하나도 미달성(abandoned 기준 포함: met 아니면 모두 미달성).
		{"none-met-timeout-proven", 0, 3, "timeout", true, "timeout"},
		{"none-met-auto-coverage", 0, 3, "auto_coverage", false, "timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := settleTerminalStatus(tc.metGoals, tc.totalGoals, tc.reason, tc.finalRoundMet); got != tc.want {
				t.Fatalf("settleTerminalStatus(%d, %d, %q, %v) = %q, want %q",
					tc.metGoals, tc.totalGoals, tc.reason, tc.finalRoundMet, got, tc.want)
			}
		})
	}
}
