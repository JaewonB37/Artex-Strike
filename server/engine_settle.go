package server

import (
	"log"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
)

// 타임아웃이 아닌 마무리 때 실행 중 worker의 정리(내부판 v0.12.71 장점, 7차 A1).
//
// 타임아웃 마무리는 「run의 벽시계가 작업 deadline에 조여짐」으로 worker가 스스로 SDK 마무리에 들어간다.
// 그러나 라운드 상한 / 예산 소진 / 수동 종료 때는 실행 중 run의 예산이 아직 많이 남아 — 작업이 끝난다고
// 아무도 안 알려 drain 유예(settleDrainGrace=5분)가 다해 강제 취소될 때까지 계속 탐지한다.
// 내부판 작업 #110 실측: 40번째 라운드 마무리, 실행 중 의도 4개가 모두 exhausted/task_timeout에 기록 0,
// 그중 둘은 「보고서 증분 미저장」을 메우는 의도였다.
//
// 그래서 마무리 시작 때 두 가지를 함:
//   - 실행 중 work마다 마무리 지시 하나를 큐에 넣음(다음 비기록 도구 호출과 함께 전달)
//   - 그 work의 마무리 게이트를 켬: 다음 도구 호출부터 명령/탐지류는 모두 막고
//     기록, 저장(Write/Edit), 읽기 전용 도구만 통과.
//
// 모델이 지시를 무시하면 유계 포기(settleGateBlockCap / settleGateToolCap), 유예를 다 안 기다림.
// 기록한 내용은 모두 보존.
const (
	// settleGateBlockCap: 마무리 기간에 N번째에도 명령/탐지류를 시도하면 이 work 취소.
	settleGateBlockCap = 6
	// settleGateToolCap: 마무리 기간의 전체 도구 호출(통과한 읽기/기록 포함)이 N번이면 취소.
	// 기록은 배치에 친화적(record_fact 한 번에 10건)이라 40번이면 깊은 악용 체인 하나의 산출을 저장하기 충분하고,
	// 「읽기만 하고 안 쓰는」 루프(작업 #110의 보고서 보충 의도)는 여기서 잘린다.
	settleGateToolCap = 40
)

// taskSettleGateText는 마무리 기간에 명령/탐지류를 막을 때 모델에 돌려주는 거절 사유.
const taskSettleGateText = "【작업 마무리 지시】작업이 마무리 중이며, 명령·탐지류 도구가 비활성화되었으니 더 시도하지 마세요." +
	"지금은 마무리 기록만 하세요: 이미 확인했지만 기록하지 않은 결론을 DB에 기록하세요 — 탐색 결론/사실은 record_fact," +
	"확인된 취약점은 report_finding, 새 자산은 insert_assets; 제출하지 않은 보고서, PoC, 노트는 Write로 " +
	"현재 의도 디렉터리에 저장하세요. **확인된 것만 기록하세요**. 다 쓰면 한 문장으로 요약하고 종료하세요; 기록하지 않으면 이 작업 전체가 사라집니다."

// settleReasonText는 마무리 원인 코드를 모델/로그용 한 문장으로 바꾼다.
func settleReasonText(reason string) string {
	switch reason {
	case "auto_rounds":
		return "최대 계획 라운드에 도달"
	case "auto_idle":
		return "여러 라운드 연속 신규 없음"
	case "auto_coverage":
		return "자산 커버리지가 설정 임계값에 도달했습니다"
	case "budget":
		return "작업 예산 소진"
	case "manual_finish":
		return "수동으로 작업 종료"
	case "goal_met":
		return "작업 목표 달성됨"
	case "timeout":
		return "작업 타임아웃 상한 도달"
	default:
		return reason
	}
}

// taskSettleWrapUpInstruction은 마무리 시작 때 실행 중 worker의 큐에 넣는 지시.
func taskSettleWrapUpInstruction(reason string) string {
	return "【작업 마무리 지시】작업이 마무리 중입니다(" + settleReasonText(reason) + "), 최대 " +
		"약 " + itoaSeconds(settleDrainGrace) + " 초 더 기다립니다. 즉시 새 탐지와 명령을 멈추고 마무리만 하세요:" +
		"이미 확인했지만 기록하지 않은 결론을 DB에 기록하세요 — 탐색 결론/사실은 record_fact, 확인된 취약점은 report_finding," +
		"새 자산은 insert_assets; 제출하지 않은 보고서, PoC, 노트는 Write로 현재 의도 디렉터리에 저장하세요. **확인된 것만 기록하세요**." +
		"다 쓰면 한 문장으로 요약하고 종료하세요; 마무리 중에는 명령·탐지류 도구를 쓸 수 없으며, 기록하지 않으면 이 작업 전체가 사라집니다."
}

// itoaSeconds는 시간을 초 단위 정수의 10진 문자열로(마무리 지시 문구에만 사용).
func itoaSeconds(d time.Duration) string {
	n := int64(d / time.Second)
	if n < 0 {
		n = 0
	}
	return strconv.FormatInt(n, 10)
}

// wrapsRunningWorkers는 이 마무리 원인이 실행 중 worker의 정리를 요구하는지 알려줌. 타임아웃 마무리는 불필요
// (실행 중 run이 deadline에 조여 스스로 SDK 마무리). goal_met은 계획자가 실행 중 worker를 즉시 취소
// (handlePlannerRoundOutcome 참조)해 이 길을 안 탐.
func wrapsRunningWorkers(reason string) bool {
	return reason != "timeout" && reason != "goal_met"
}

// settleStopReason은 「작업 마무리로 취소된」 의도의 원인 코드를 고름. 라운드/예산/수동 마무리는
// 타임아웃이 아니다: task_timeout이라 쓰면 사용자가 「라운드 상한 도달」을 「시간 끝」으로 읽는다.
func settleStopReason(settleReason string) string {
	if settleReason == "" || settleReason == "timeout" {
		return db.IntentStopTaskTimeout
	}
	return db.IntentStopTaskSettled
}

// isTaskSettledReason은 종료 상태 원인이 「작업 마무리 때 잘림」인지 판단.
func isTaskSettledReason(reason string) bool {
	return strings.HasPrefix(strings.TrimSpace(reason), db.IntentStopTaskSettled)
}

// settleGate는 steerHooks의 작업 마무리 게이트(PreToolUse에서 호출, settleHard가 이미 켜짐).
// 상한 판정은 통과한 도구에도 적용 — 「읽기만 하고 안 씀」은 모든 도구가 통과이기 때문.
func (h steerHooks) settleGate(innerName, name string) (bool, string, []byte) {
	if h.settleTools != nil {
		h.settleTools.Add(1)
	}
	blockedTool := !agent.IsSettlementAllowedTool(innerName)
	if blockedTool && h.settleBlocked != nil {
		h.settleBlocked.Add(1)
	}
	var blocked, total int64
	if h.settleBlocked != nil {
		blocked = h.settleBlocked.Load()
	}
	if h.settleTools != nil {
		total = h.settleTools.Load()
	}
	if blocked >= settleGateBlockCap || total >= settleGateToolCap {
		if h.abortSettle != nil && (h.settleAborted == nil || h.settleAborted.CompareAndSwap(false, true)) {
			log.Printf("[work %s] 마무리 기간에도 끝나지 않음(차단 %d회 / 도구 %d회), 이 work 취소", h.label, blocked, total)
			h.abortSettle(agent.AbortTaskSettled)
		}
	}
	if !blockedTool {
		return false, "", nil
	}
	log.Printf("[work %s] 마무리 차단: %s(작업이 마무리 중이며 기록만 하고 탐지는 안 함)", h.label, name)
	return true, taskSettleGateText, nil
}

// armWorkWrapUp은 runIntent가 만든 마무리 게이트 스위치를 이 work에 등록. on=true는
// 등록 때 작업이 이미 마무리 중(마무리가 이 work보다 먼저 시작)이라는 뜻: 즉시 켠다. 아니면
// 완전한 능력으로 drain 유예 전체를 달린다.
func (e *Engine) armWorkWrapUp(intentID int64, flag *atomic.Bool, on bool) {
	e.workMu.Lock()
	if run := e.work[intentID]; run != nil {
		run.setWrapUpFlag(flag)
	}
	e.workMu.Unlock()
	if on {
		flag.Store(true)
	}
}

// beginWorkerWrapUp은 작업의 모든 실행 중 work를 마무리에 들인다: 마무리 지시를 큐에 넣고 게이트를 켠다.
// 처리한 work 수를 반환. markSettling 뒤에 호출해야 함 — 그보다 늦게 시작한 work는 runIntent가
// settling 상태를 재확인해 스스로 켜고, 먼저 시작한 것은 여기서 켜, 두 순서 모두 안 빠진다.
func (e *Engine) beginWorkerWrapUp(t *Task, reason string) int {
	type target struct {
		id  int64
		run *workExecution
	}
	e.workMu.Lock()
	targets := make([]target, 0, 4)
	for id, w := range e.work {
		if w != nil && w.taskID == t.ID {
			targets = append(targets, target{id: id, run: w})
		}
	}
	e.workMu.Unlock()
	msg := taskSettleWrapUpInstruction(reason)
	for _, tg := range targets {
		if err := e.SteerWork(tg.id, msg); err != nil {
			log.Printf("[settle] task %s 의도 #%d 마무리 지시 큐 등록 실패: %v", t.ID, tg.id, err)
		}
		tg.run.beginWrapUp()
	}
	return len(targets)
}
