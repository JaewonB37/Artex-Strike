package agent

import (
	"context"
	"errors"
	"fmt"
)

// AbortCause names why an agent run's context was cancelled. Every cancellation
// site should attach one so the activity trace can report the real initiator.
type AbortCause struct {
	Code  string
	Short string
	Text  string
}

func (c *AbortCause) Error() string { return c.Text }

func cause(code, short, text string) *AbortCause {
	return &AbortCause{Code: code, Short: short, Text: text}
}

// Causef builds a cause that includes runtime-specific detail.
func Causef(code, short, format string, args ...any) *AbortCause {
	return &AbortCause{Code: code, Short: short, Text: fmt.Sprintf(format, args...)}
}

var (
	// Task-level execution context.
	AbortPausedByUser = cause("paused_by_user", "사용자가 작업을 일시 중지함",
		"사용자가 작업 제어 API(POST /api/tasks/{id}/control, action=pause)로 작업을 일시 중지했습니다. 이번 Planner/Worker 실행은 의도적으로 취소되었으며, 실행 중이던 의도는 frontier(open)로 돌아가고 작업 재개 후 다시 할당되어 처음부터 실행됩니다")
	AbortPausedByOrchestrator = cause("paused_by_orchestrator", "오케스트레이션 Agent가 작업을 일시 중지함",
		"오케스트레이션 Agent가 pause_task 도구를 호출해 이 작업을 일시 중지했습니다. 이번 Planner/Worker 실행은 의도적으로 취소되었으며, 실행 중이던 의도는 frontier(open)로 돌아가 재개 후 다시 실행됩니다")
	AbortTaskDeleted = cause("task_deleted", "작업이 삭제됨",
		"작업을 삭제하는 중입니다(DELETE /api/tasks/{id}). 삭제 차단벽이 이 작업에서 실행 중이던 Planner, Worker, 메인 Agent를 취소했으며, 이번 실행 결과는 더 이상 사용되지 않습니다")
	// AbortPausedEgressUnreachable은 플랫폼 측 「대상 연속 도달 불가」 회로 차단이다(v0.4.137 하향 배포):
	// 최근 윈도 안의 모든 대상 요청이 연결 단계에서 실패하고 성공한 요청이 하나도 없으면 자동으로 일시 중지해 token을 계속 태우지 않게 한다.
	AbortPausedEgressUnreachable = cause("paused_egress_unreachable", "대상에 계속 도달할 수 없어 플랫폼이 자동 일시 중지함",
		"최근 15분 동안 이 작업의 대상 요청이 모두 연결 단계에서 실패했고(timeout/refused/no route) 성공한 요청이 없어, 토큰 소모를 막기 위해 플랫폼이 작업을 자동 일시 중지했습니다. 이미 기록된 사실, 자산, 취약점, 증거는 모두 보존됩니다. 출구를 바꾸거나 대상이 복구되면 작업 페이지에서 「계속」을 눌러 재개하세요")
	AbortPausedOnReload = cause("paused_on_reload", "백엔드가 작업의 일시 중지 상태를 복원함",
		"백엔드가 시작 시 DB에 저장된 상태에 따라 작업 일시 중지를 복원했습니다. 이번 실행은 취소되었으며, 정상적인 경우 복원 단계에는 실행 중인 Agent가 없습니다")
	AbortGoalMet = cause("goal_met", "플래너가 작업 목표 달성으로 판정함",
		"플래너가 작업 목표 달성으로 판정해 작업을 done으로 설정한 뒤, 아직 실행 중인 Worker를 취소했습니다. 이 의도들은 실패가 아닌 stopped로 표시됩니다")
	AbortSettleDrainTimeout = cause("settle_drain_timeout", "작업 마무리 대기 시간이 소진됨",
		"작업 마무리 시 실행 중인 Worker가 정상 종료하기를 기다렸지만 drain 유예(5분)로도 부족해 강제 취소했습니다. 의도는 exhausted로 표시되며, 마무리 단계에서 이미 기록된 사실과 자산은 보존됩니다")
	// AbortTaskSettled(내부 버전 v0.12.71의 장점 도입, 7차 배치 A1): 작업이 라운드 수/예산/수동 종료로
	// 마무리에 들어가 플랫폼이 이 인텐트에 「결과만 기록하고 종료」를 요구했는데, 마무리 윈도 안에서도 끝내지 않아(새 탐지를
	// 반복 시도하거나 계속 읽기만 하고 기록하지 않음) 앞당겨 취소된 경우다. 이미 기록된 내용은 모두 보존되고, 인텐트는
	// exhausted(task_settled)로 표시된다.
	AbortTaskSettled = cause("task_settled", "작업이 마무리되어 이 의도가 종료됨",
		"작업이 마무리 단계에 들어갔습니다(최대 계획 라운드 도달/예산 소진/수동 종료). 플랫폼이 먼저 이 의도에 확인된 결론을 기록하도록 요구했지만, 마무리 창 안에 끝나지 않아 실행을 취소했습니다. 이미 기록된 사실, 자산, 취약점, 증거는 모두 보존됩니다")

	// Per-work context.
	AbortIdleStop = cause("idle_stop", "증분 없음 자동 종료",
		"이 의도는 여러 라운드 연속으로 아무것도 기록하지 않았고(사실/자산/취약점/증거), 산출률이 0이 되었습니다. 시스템이 먼저 기록 후 마무리하라고 안내했지만 안내 후에도 기록 없음이 이어져 이번 라운드를 스스로 종료했습니다. 이미 기록된 내용은 모두 보존됩니다. 의도는 exhausted(idle_stop)로 기록되며, 플래너는 이를 근거로 이 방향을 다른 각도로 계속 탐색할지 판단합니다")
	AbortKilledByPlanner = cause("killed_by_planner", "플래너가 이 의도를 종료함",
		"플래너가 kill_work를 호출해 이 의도를 직접 종료했습니다. 보통 방향이 빗나갔거나 더 진행할 가치가 없다는 뜻입니다. 의도는 stopped로 표시되며 자동으로 다시 할당되지 않습니다")
	AbortWorkPausedByUser = cause("work_paused_by_user", "사용자가 이 Worker 의도를 일시 중지함",
		"사용자가 실행 중인 Worker를 일시 중지했습니다. 이번 호출은 취소되고 의도는 paused가 됩니다. 이미 등록된 의도, 사실, 취약점, 활동 기록은 모두 보존되며 재개 후 처음부터 다시 실행됩니다")
	AbortWorkCancelledByUser = cause("work_cancelled_by_user", "사용자가 이 Worker 의도를 삭제함",
		"사용자가 실행 중인 Worker를 삭제했습니다. 이번 호출은 취소되며, Worker가 쓰기 영역을 벗어나면 서버가 사용자가 선택한 삭제 방식으로 의도를 처리합니다 — 가짜 삭제는 삭제됨으로만 표시하고 산출물을 모두 보존하며, 실제 삭제는 이 의도와 이 의도만으로 뒷받침되는 하위 노드를 연쇄 삭제합니다")
	AbortWorkFinished = cause("work_finished", "Worker가 정상 종료되어 context를 해제함",
		"Worker가 정상 종료되었고 엔진이 detachWork에서 context 자원을 해제했습니다. 실행 중단이 아닙니다. 중단 메시지에 나타났다면 취소와 종료 이벤트 사이에 경쟁 상태가 있었다는 뜻입니다")
	AbortPausedRaceGuard = cause("paused_race_guard", "작업 일시 중지 중 새 실행 시작 거부",
		"작업이 일시 중지 상태일 때 엔진은 새 실행 context 발급을 거부합니다. claim과 일시 중지 사이의 경쟁으로 Worker가 계속 시작되는 것을 막기 위함이며, 이미 할당된 의도는 frontier로 돌아갑니다")

	// Main Agent and standalone conversation contexts.
	AbortChatStoppedByUser = cause("chat_stopped_by_user", "사용자가 이번 대화를 중지함",
		"사용자가 중지를 눌러 이번 메인 Agent 또는 대화 Agent 실행을 직접 중단했습니다. 이미 생성된 활동 기록은 보존되며 다음 메시지를 계속 보낼 수 있습니다")
	AbortChatPausedWithTask = cause("chat_paused_with_task", "작업 일시 중지로 메인 Agent 대화가 중단됨",
		"사용자가 작업을 일시 중지할 때 실행 중이던 메인 Agent 대화도 함께 취소되었습니다. 이미 생성된 활동 기록은 보존되며, 작업을 재개해도 이번 메시지는 자동으로 재실행되지 않습니다")
	AbortChatTurnFinished = cause("chat_turn_finished", "이번 대화가 정상 종료되어 context를 해제함",
		"이번 대화가 정상 종료되어 서버가 이번 라운드의 context 자원을 해제하는 중입니다. 실행 중단이 아닙니다. 중단 메시지에 나타났다면 취소와 종료 이벤트 사이에 경쟁 상태가 있었다는 뜻입니다")
	// AbortChatLoopGuard(7차 배치 A12, 내부 버전 v0.12.74의 장점 도입): 대화 세션에서 같은 도구가
	// 거의 동일한 인자로 연속 호출되어 하드 임계값에 도달한 경우다(전형적 예: create_custom_tool 생성은 성공했지만 이번 라운드의
	// 도구 목록은 이미 고정되어, 모델이 호출하지 못하자 실패로 오판하고 반복해서 다시 만듦. 내부 버전 작업 #111 실측 41라운드에
	// input token 113.8만 소모). 플랫폼이 이번 라운드 세션을 중단해 손실을 막는다. 활동 기록은 보존되며, 사용자가 메시지를
	// 다시 보내면 이어서 진행할 수 있다.
	AbortChatLoopGuard = cause("chat_loop_guard", "플랫폼이 반복 루프를 감지해 이번 대화를 중단함",
		"같은 도구가 거의 같은 파라미터로 연속 여러 번 호출되었거나(또는 같은 결정적 오류가 반복됨), 할당량을 계속 소모하지 않도록 플랫폼이 이번 대화를 중단했습니다. 생성된 활동 기록은 모두 보존됩니다. 이것은 장애가 아닙니다 — 다른 방법이나 파라미터를 쓰거나, 막힌 지점을 사용자에게 설명한 뒤 다시 시작하세요")

	// Process-level and per-run hard backstop.
	AbortShutdown = cause("shutdown", "백엔드 프로세스가 종료되는 중",
		"백엔드 프로세스가 SIGINT 또는 SIGTERM을 받아 재시작, 업데이트 또는 종료 중입니다. 실행 중인 모든 Agent가 취소되며, 재시작 후 남아 있는 running 의도는 open으로 초기화되어 다시 실행됩니다")
	AbortRunHardTimeout = cause("run_hard_timeout", "단일 실행의 하드 타임아웃 안전장치가 작동함",
		"단일 실행이 소프트 벽시계 예산과 추가 유예를 넘었습니다. 모델 요청이나 어떤 도구가 오랫동안 반환되지 않아 정상적인 라운드 경계 마무리를 수행할 수 없었다는 뜻입니다. 중단 직전 반환되지 않은 마지막 도구 호출을 중점적으로 확인하세요")
)

// AbortReason resolves the named cause attached to a cancelled run context.
func AbortReason(ctx context.Context) (code, short, text string, ok bool) {
	c := context.Cause(ctx)
	if c == nil {
		return "", "", "", false
	}
	var ac *AbortCause
	if errors.As(c, &ac) {
		return ac.Code, ac.Short, ac.Text, true
	}
	switch {
	case errors.Is(c, context.DeadlineExceeded):
		return "deadline_exceeded", "상위 context가 deadline에 도달함",
			"상위 context가 deadline에 도달했지만 설정한 쪽이 WithTimeoutCause로 명명된 원인을 붙이지 않았습니다: " + c.Error(), true
	case errors.Is(c, context.Canceled):
		return "canceled_no_cause", "취소한 쪽이 명명된 원인을 붙이지 않음",
			"상위 context가 취소되었지만 취소한 쪽이 context.WithCancelCause로 명명된 원인을 붙이지 않았습니다. agent/cancelcause.go에 원인을 등록하고 해당 취소 지점에 연결하세요", true
	default:
		return "other", firstLine(c.Error(), 80), c.Error(), true
	}
}
