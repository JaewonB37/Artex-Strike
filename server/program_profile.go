package server

import (
	"errors"
	"log"
	"net/http"

	"github.com/chu0119/pojun/db"
)

// SRC/크라우드 테스트 program profile(v0.4.112): 작업 수준 읽기 전용 메타데이터 + 통제된 쓰기 입구 하나.
//
//	GET /api/tasks/{id}/program-profile -> {task_id, profile|null}
//	PUT /api/tasks/{id}/program-profile  body=ProgramProfile(빈 객체=삭제)
//
// profile은 승인 범위의 대체물이 아니며 프롬프트, 네이티브 HTTP의 X-Bug-Bounty/RPS/
// dry-run에만 영향. 저장 후 invalidateTaskAgents로 다음 planner/worker 조립이 새 값을 읽게 함.

func (s *Server) getTaskProgramProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.m.Task(id); !ok {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	profile, found, err := pg.GetTaskProgramProfile(id)
	if err != nil {
		log.Printf("[program] task %s profile 읽기 실패: %v", id, err)
		writeErr(w, http.StatusInternalServerError, "program profile 읽기 실패")
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task_id": id, "profile": profile})
}

func (s *Server) putTaskProgramProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.m.Task(id); !ok {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var profile db.ProgramProfile
	if err := decode(r, &profile); err != nil {
		writeErr(w, http.StatusBadRequest, "파라미터 오류: "+err.Error())
		return
	}
	if err := profile.Normalize(); err != nil {
		writeErr(w, http.StatusBadRequest, "program profile이 잘못되었습니다: "+err.Error())
		return
	}
	if err := pg.SaveTaskProgramProfile(id, &profile); err != nil {
		if errors.Is(err, db.ErrTaskNotFound) {
			writeErr(w, http.StatusNotFound, "task not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "program profile 저장 실패")
		return
	}
	// 다음 agent 조립 때 profile을 다시 읽음. 실행 중인 run은 안 바뀜(작업 설정 변경 의미와 동일).
	s.invalidateTaskAgents()
	log.Printf("[program] task %s profile 업데이트됨(platform=%q handle=%q rps=%.2f dry_run=%v)",
		id, profile.Platform, profile.Handle, profile.RPS, profile.DryRun)
	// 빈 profile은 null로 정규화해 프런트엔드가 반환값을 바로 현재 값으로 쓸 수 있게.
	if profile.IsZero() {
		writeJSON(w, http.StatusOK, map[string]any{"task_id": id, "profile": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task_id": id, "profile": &profile})
}
