package server

// 타임아웃 작업 재시작(issue #110: 타임아웃 작업은 다시 시작할 수 없어 옛 작업을 연관한 새 작업만 열 수 있었음).
//
// POST /api/tasks/{id}/restart는 status=timeout 작업을 실행 가능 상태로 되돌리고 엔진 루프를
// 다시 켠다. 「목표 추가/의도 재실행이 덤으로 부활」(goals.go admitTask의 종료 상태 분기)과의
// 차이: 재시작은 명시적 1급 작업이며 요구 사항:
//   - timeout 상태만 허용(done/failed는 여기 안 옴. 각자의 의미가 있음);
//   - queued/peak_hold 등 모든 걸림 표시 초기화(설계 필드 목록에 맞춤);
//   - 재시작 전 옛 timeout_seconds + 완료 라운드를 작업 설명과 탐색 그래프 fact에 써
//     planner가 새 작업이 아닌 같은 작업의 연속임을 알게;
//   - 남은 running 의도를 open으로 되돌림(Store.ResetRunningIntents 재사용);
//   - 감사 이벤트(activity) 기록, 멱등(DB 원자 가드, 중복 클릭 부작용 없음).
//
// 인증: 다른 /api 라우트와 동일하며 mux 전체가 s.requireAuth 뒤에 마운트돼 따로 감쌀 필요 없음.

import (
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/chu0119/pojun/db"
)

// timeoutBudgetLabel renders the task's wall-clock budget for humans.
func timeoutBudgetLabel(seconds int) string {
	if seconds > 0 {
		return fmt.Sprintf("%d초", seconds)
	}
	return "무제한"
}

// buildRestartNote는 작업 설명과 탐색 그래프 fact에 쓸 재시작 설명을 만듦. 옛 예산,
// 종료 시각, 완료 계획 라운드 수와 그래프 산출 규모를 담아 planner가 「새 작업이 아닌 연속」을 판단.
func buildRestartNote(t *Task, completedUnix int64, rounds int64, facts, findings int64) string {
	finishedAt := "알 수 없는 시각"
	if completedUnix > 0 {
		finishedAt = time.Unix(completedUnix, 0).Format("2006-01-02 15:04:05")
	}
	return fmt.Sprintf(
		"\n【타임아웃 재시작】이 작업은 %s에 타임아웃 상한에 도달해 종료되었습니다(이전 예산 timeout_seconds=%s, 종료 전 %d 라운드 계획 완료, 그래프에 이미 fact %d건, finding %d건). 사용자가 수동으로 작업을 재시작해 탐색을 계속합니다: 이것은 같은 작업의 연속이며 새 작업이 아니므로, 기존 그래프와 발견을 재사용하고 이미 완료한 작업을 반복하지 마세요.",
		finishedAt, timeoutBudgetLabel(t.TimeoutSeconds), rounds, facts, findings)
}

// restartTask는 POST /api/tasks/{id}/restart를 구현.
//
// 멱등 계약: db.RestartTimeoutTask의 UPDATE는 status='timeout' 가드가 있어 동시 중복
// 클릭은 승자가 하나. 진 쪽은 409를 받고 설명 추가/fact/activity 등 부작용을 안 냄.
func (s *Server) restartTask(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "작업이 삭제 중이라 재시작할 수 없습니다")
		return
	}
	defer s.engine.decInflight(t.ID)

	lifecycle := t.lifecycleSnapshot()
	if lifecycle.Status != "timeout" {
		writeErr(w, 409, fmt.Sprintf("타임아웃(timeout) 상태 작업만 재시작할 수 있습니다, 현재 상태는 %s", lifecycle.Status))
		return
	}

	// 재시작 이력(설명/fact에 쓸 소재)은 초기화 전에 수집해야 함: ResetTaskProgress가
	// 계획 라운드 번호를 0으로 만들면 재시작 후에는 옛 값을 못 읽음.
	rounds := int64(0)
	if p, err := s.m.pg.GetTaskProgress(t.ID); err == nil && p != nil {
		rounds = p.RoundNo
	}
	facts, findings, err := s.m.pg.CountExplorationProgress(t.ExpID)
	if err != nil {
		facts, findings = 0, 0 // 통계 실패는 재시작을 안 막고 이력 기록을 빈 값으로 낮춤
	}
	note := buildRestartNote(t, lifecycle.CompletedAt, rounds, facts, findings)

	won, err := s.m.RestartTimeoutTask(t.ID, note)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if !won {
		// 동시 중복 클릭(또는 다른 경로로 상태 변경): 작업이 이미 timeout이 아님.
		writeErr(w, 409, "작업이 타임아웃 상태가 아니라 재시작할 필요가 없습니다")
		return
	}

	// 그래프 쪽: fact 하나를 남겨 planner가 컨텍스트에서 재시작 배경을 보게(작업 루트 spawns 사슬 재사용).
	factID, factErr := t.Store.AddNode(db.KindFact, map[string]any{
		"summary": note, "event": "task_restart",
	}, 0, "confirmed", "system", nil)
	if factErr != nil {
		log.Printf("[restart] task %s 재시작 fact 기록 실패(설명은 기록됨, 재시작 계속): %v", t.ID, factErr)
	} else if of, _ := t.Store.OriginFactID(); of > 0 && factID > 0 {
		_ = t.Store.Link(of, db.RelSpawns, factID)
	}

	// 남은 running 의도를 open으로 되돌림(서비스 재시작/마무리 중단의 잔재). worker가 다시 인수.
	resetIntents, err := t.Store.ResetRunningIntents()
	if err != nil {
		log.Printf("[restart] task %s 잔류 running 의도 초기화 실패: %v", t.ID, err)
	}
	// 종료 상태 부활에 딸린 초기화: Engine의 per-run 게이트(settling/deadline/stamped/
	// coordStarted/plannerRound), 지난 라운드의 걸린 마무리 요청과 idle 카운트를 비움.
	s.engine.resetTerminalRevival(t.ID)
	t.clearSettle()
	if err := s.m.pg.ResetTaskProgress(t.ID); err != nil {
		log.Printf("[restart] task %s 진행 상태 초기화 실패: %v", t.ID, err)
	}

	// 감사 이벤트(activity): 재시작 동작 + 멱등 초기화한 의도 수 기록.
	s.engine.emitActivity(t, db.Activity{Worker: "system", Kind: "text",
		Summary: fmt.Sprintf("작업이 타임아웃 상태에서 재시작됨: 이전 예산 %s, 이전에 %d 라운드 계획 완료; 잔류 running 의도 %d건을 수령 대기로 재설정, 탐색 그래프와 발견은 모두 보존",
			timeoutBudgetLabel(t.TimeoutSeconds), rounds, resetIntents)})
	log.Printf("[restart] task %s이(가) timeout에서 재시작됨(이전 예산 %ds, %d 라운드 완료, 잔류 의도 %d건 재설정)",
		t.ID, t.TimeoutSeconds, rounds, resetIntents)

	// 엔진 시작: startAdmittedTask의 resume 분기와 동일 — Run(이미 시작했으면 깨우기만),
	// Resume(남은 일시 중지 장벽 제거 + Notify), deadline 조정기 재시작(resetTerminalRevival이
	// 옛 표시를 지웠으므로 다시 등록해야 새 예산이 강제 적용).
	s.engine.Run(s.ctx, t)
	s.engine.Resume(t)
	s.engine.startDeadlineCoordinator(s.ctx, t)
	// 기존 동시성 관리 절차 재사용: LLM 불가면 재시작 작업을 대기열 의미로 대기시킴(reconcileConcurrency).
	go s.reconcileConcurrency()

	writeJSON(w, 200, map[string]any{
		"id":              t.ID,
		"status":          "running",
		"queued":          false,
		"reset_intents":   resetIntents,
		"timeout_seconds": t.TimeoutSeconds,
	})
}
