package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"

	"github.com/chu0119/pojun/db"
)

// decodeOptionalBody는 「선택 body」를 해석: 빈 body / EOF는 영값(finish는 reason 없이 가능).
// 정말 불법인 JSON은 여전히 400.
func decodeOptionalBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Body == nil {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		if err.Error() == "EOF" {
			return true
		}
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

// finishTaskManual은 운영자가 작업을 명시적으로 끝냄(자율 추진 중 목표가 외부 조건으로 영구 차단된 경우 포함).
// 목표 미달성이면 기존 기준대로 timeout 저장(화면 「미완료·중지됨」), goal met을 위조하지 않음.
// （내부판 v0.12.66 장점: 사람의 작업 종료 마감, autopilot 목표 미달 무한 루프 수정.)
func (s *Server) finishTaskManual(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, ok := s.m.Task(id)
	if !ok || t == nil {
		writeErr(w, 404, "task not found")
		return
	}
	if isTerminalStatus(t.lifecycleSnapshot().Status) {
		writeErr(w, 409, "작업이 이미 종료 상태라 끝낼 필요가 없습니다")
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if !decodeOptionalBody(w, r, &req) {
		return
	}
	if err := s.engine.ManualFinishTask(t.ID, req.Reason); err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	log.Printf("[task %s] 수동으로 작업 종료(manual_finish)", t.ID)
	writeJSON(w, 202, map[string]any{"ok": true, "status": "settling"})
}

// reopenTask는 운영자가 종료 상태 작업을 복구해 이어 실행(7차 A11, 내부판 v0.12.72 장점): 진행을 안 지우고
// 취약점/자산/그래프를 안 삭제하며 resume과 같은 종료 상태 부활 허가를 탐(타임아웃과 라운드 예산 초기화, settling
// 메모리 상태 비움). rerun과의 차이: rerun은 실행 산출을 전부 비우고 다시. 종료 상태 의도는 자동 부활 안 하며
// planner가 다시 배정.
func (s *Server) reopenTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, ok := s.m.Task(id)
	if !ok || t == nil {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if !decodeOptionalBody(w, r, &req) {
		return
	}
	if !req.Confirm {
		writeErr(w, http.StatusBadRequest, "복구·이어서 실행하면 작업의 타임아웃과 라운드 예산이 초기화되고 모델 할당량을 계속 소비하므로 confirm=true를 넘겨야 합니다")
		return
	}
	if s.engine.isSettling(t.ID) {
		writeErr(w, http.StatusConflict, "작업이 마무리 중입니다, 마무리 완료 후 복구하세요")
		return
	}
	lifecycle := t.lifecycleSnapshot()
	if !isTerminalStatus(lifecycle.Status) {
		writeErr(w, http.StatusConflict, "작업이 종료 상태가 아니라 복구·이어서 실행이 필요 없습니다(실행 중인 작업은 일시 중지/계속 사용)")
		return
	}
	if n, err := strconv.ParseInt(t.ID, 10, 64); err == nil {
		if err := s.m.pg.IncrementReopenCount(n); err != nil {
			log.Printf("[task] #%s reopen 카운트 기록 실패: %v", t.ID, err)
		} else {
			t.updateLifecycle(func(state *taskLifecycleState) { state.ReopenCount++ })
		}
	}
	queued, err := s.admitTask(t, "resume")
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	s.engine.ForgetEgress(t.ID)
	s.engine.emitActivity(t, db.Activity{Worker: "system", Kind: "text",
		Summary: fmt.Sprintf("작업을 종료 상태(%s)에서 복구·이어서 실행: 사실/취약점/자산이 모두 보존됨, 타임아웃과 라운드 예산은 초기화됨", lifecycle.Status)})
	status := "running"
	if queued {
		status = "queued"
	}
	log.Printf("[task] #%s 종료 상태 %s에서 복구·이어서 실행함(%s)", t.ID, lifecycle.Status, status)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": status, "queued": queued})
}
