package server

import (
	"context"
	"errors"
	"testing"

	"github.com/JaewonB37/Artex-Strike/agent"
)

// TestHandlePlannerRoundOutcomeRegistersSettleBeforeCancelExec은 마무리 판정의
// 등록 순서를 고정: cancelExec이 취소하는 것이 이번 라운드의 ectx라 먼저 취소하고 ectx.Err()를 보면 goal_met
// 마무리가 met 라운드에 영영 등록 안 됨(작업은 하트비트/타임아웃 끝을 기다려야 함).
func TestHandlePlannerRoundOutcomeRegistersSettleBeforeCancelExec(t *testing.T) {
	e := NewEngine(nil)
	task := &Task{ID: "t1"}
	ectx := e.execContextFor(context.Background(), task.ID)

	e.handlePlannerRoundOutcome(task, 1, nil, plannerRoundOutcome{met: true, reason: "all goals met"}, context.Background(), ectx)

	if reason, _ := task.peekSettle(); reason != "goal_met" {
		t.Fatalf("挂起收尾 reason=%q，期望 goal_met（登记被 cancelExec 遮掉了）", reason)
	}
	if ectx.Err() == nil {
		t.Fatal("判定目标达成后在跑 worker 未被取消")
	}
	if code, _, _, ok := agent.AbortReason(ectx); !ok || code != "goal_met" {
		t.Fatalf("取消原因 code=%q ok=%v，期望 goal_met", code, ok)
	}
}

// TestHandlePlannerRoundOutcomeSkipsSettleAfterExternalCancel 이번 라운드가 외부에서 취소됐으면
// （pause / 마무리 강제 취소) 마무리를 등록하면 안 됨: 아니면 pause 중 쌓인 goal_met이
// resume 직후 작업을 거둠.
func TestHandlePlannerRoundOutcomeSkipsSettleAfterExternalCancel(t *testing.T) {
	e := NewEngine(nil)
	task := &Task{ID: "t2"}
	ectx := e.execContextFor(context.Background(), task.ID)
	e.Pause(task.ID, agent.AbortPausedByUser)

	e.handlePlannerRoundOutcome(task, 1, nil, plannerRoundOutcome{met: true, reason: "all goals met"}, context.Background(), ectx)

	if reason, _ := task.peekSettle(); reason != "" {
		t.Fatalf("外部取消后仍登记了收尾 %q", reason)
	}
}

// TestHandlePlannerRoundOutcomeIgnoresGoalMetOnPlannerError 반쯤 성공한 라운드로 마무리하면 안 됨:
// Plan이 prove_goal이 GoalMet을 설정한 뒤에야 LLM/전송 오류로 non-nil err를 반환할 수 있음
// （agent/planner.go가 tsx.GoalMet을 그대로 전달). 이때 마무리 등록도 worker 죽이기도 안 됨.
func TestHandlePlannerRoundOutcomeIgnoresGoalMetOnPlannerError(t *testing.T) {
	e := NewEngine(nil)
	task := &Task{ID: "t3"}
	ectx := e.execContextFor(context.Background(), task.ID)

	e.handlePlannerRoundOutcome(task, 1, nil, plannerRoundOutcome{met: true, err: errors.New("llm down")}, context.Background(), ectx)

	if reason, _ := task.peekSettle(); reason != "" {
		t.Fatalf("规划出错却登记了收尾 %q", reason)
	}
	if ectx.Err() != nil {
		t.Fatal("规划出错却取消了在跑 worker")
	}
}

// TestMaybePendingSettleRechecksGoalsBeforeGoalMet은 goal_met 마무리 전 DB
// 재확인을 고정: planner의 「목표 달성」 판정은 **당시** 목표 집합 기준인데 새 목표는 먼저 저장한 뒤
// NotifyGoal이 메모리 발동을 덧붙여 그 사이에 창이 있음. 그 동안 open 목표가 하나 늘면 옛
// 목표 집합으로 마무리해 방금 추가한 목표를 작업과 함께 종결(settleTaskWithReason이
// taskGoalProgress로 달성 상황을 다시 계산해 옛 기준으로 새 목표를 닫는 셈).
func TestMaybePendingSettleRechecksGoalsBeforeGoalMet(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer m.Close()

	task, err := m.CreateTask("settle recheck", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if task.Store == nil {
		t.Fatal("task.Store 为 nil")
	}
	// 아직 미달성 목표 하나.
	if _, err := task.Store.AddNode("goal", map[string]any{"text": "still open"}, 0, "open", "test", nil); err != nil {
		t.Fatal(err)
	}

	task.requestSettle("goal_met", "planner 判定目标达成")

	e := NewEngine(m)
	if e.maybePendingSettle(context.Background(), task) {
		t.Fatal("仍有 open 目标却执行了收尾")
	}
	// 재확인 불통과면 보류 마무리를 취소해 계획 라운드에 넘겨 다시 판정. 아니면 다음 깨움에 또 시도.
	if reason, _ := task.peekSettle(); reason != "" {
		t.Fatalf("复核撤销后仍留有挂起收尾 %q", reason)
	}
}

// TestMaybePendingSettleSettlesGoalMetWhenAllGoalsMet은 앞의 정방향 대조:
// 모든 목표가 met이면 goal_met 마무리를 소비해 종료 상태 done — 「목표 달성 후
// 즉시 마무리」 사슬의 종점이며 이게 없으면 앞 사례는 절반짜리.
func TestMaybePendingSettleSettlesGoalMetWhenAllGoalsMet(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer m.Close()

	task, err := m.CreateTask("settle all met", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if task.Store == nil {
		t.Fatal("task.Store 为 nil")
	}
	id, err := task.Store.AddNode("goal", map[string]any{"text": "done"}, 0, "open", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Store.SetNodeState(id, "met"); err != nil {
		t.Fatal(err)
	}

	task.requestSettle("goal_met", "planner 判定目标达成")

	e := NewEngine(m)
	if !e.maybePendingSettle(context.Background(), task) {
		t.Fatal("全部目标已 met 却未执行收尾")
	}
	if got := task.lifecycleSnapshot().Status; got != "done" {
		t.Fatalf("终态=%q，期望 done", got)
	}

	// 엔지니어링 검토 P1-2(내부판 v0.12.93 장점): 종료 상태로 갈 때 settling을 지워야 함 — 아니면
	// manual finish 뒤 「이어 실행(reopen)」을 누르면 영원히 409 「작업 마무리 중」.
	if e.isSettling(task.ID) {
		t.Fatal("终态落库后 settling 仍残留，reopen 会永久 409")
	}
}
