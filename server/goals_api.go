package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/chu0119/pojun/db"
)

// 개요 「목표 관리」의 수동 CRUD API. agent 쪽 set_goals 도구와 같은 goal 노드를 쓰지만 입구는 사람이 UI에서
// 직접 추가·수정·삭제. 추가/수정 후에는 「작업 부활」 로직 재사용(admitTask resume: 종료 상태→running, 일시 중지
// 해제, 필요 시 대기열), 삭제는 부활 안 함(제품 결정). 각 변경 handler는 beginTaskOperation/decInflight를
// 거쳐 작업 삭제와의 경쟁을 피함(의도 CRUD와 동일).

// listGoals는 이 작업의 모든 목표(text/vulnclass/state 분해)를 반환해 목표 관리 카드가 렌더.
func (s *Server) listGoals(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	goals, err := t.Store.ListByKind(db.KindGoal, 10000)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"goals": goalDTOs(goals)})
}

// addGoal은 사람이 목표 하나를 추가: DB 저장(작업 루트 spawns 아래) → 「목표 추가」 트리거로 planner를 깨움
// → 작업 부활, 계획자가 새 목표로 달성 여부를 다시 판정.
func (s *Server) addGoal(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "작업이 삭제 중이라 목표를 추가할 수 없습니다")
		return
	}
	defer s.engine.decInflight(t.ID)

	var body struct {
		Text      string `json:"text"`
		VulnClass string `json:"vulnclass"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid JSON")
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		writeErr(w, 400, "목표 내용은 비어 있을 수 없습니다")
		return
	}
	if err := validateTaskText("목표 내용", text); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	payload := map[string]any{"text": text}
	if vc := strings.TrimSpace(body.VulnClass); vc != "" {
		payload["vulnclass"] = vc
	}
	id, err := t.Store.AddGoal(payload, "human")
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if of, _ := t.Store.OriginFactID(); of > 0 && id > 0 {
		_ = t.Store.Link(of, db.RelSpawns, id) // goal descends from the task root (origin fact)
	}
	t.NotifyGoal([]string{text}) // 「사람이 목표 추가: …」 트리거를 기록하고 planner 깨움
	s.reviveTask(t)              // 완료/일시 중지 작업을 실행 상태로 되돌려 계속
	node, _ := t.Store.GetNode(id)
	if node == nil {
		writeErr(w, 500, "목표 기록 후 읽기 실패")
		return
	}
	writeJSON(w, 200, goalDTO(node))
}

// editGoal은 사람이 목표 텍스트(와 vulnclass)를 수정: DB 수정 → 「사용자가 목표를 old에서 new로 수정」
// 트리거로 planner를 깨움 → 작업 부활, 계획자가 새 목표로 방향 조정.
func (s *Server) editGoal(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "작업이 삭제 중이라 목표를 수정할 수 없습니다")
		return
	}
	defer s.engine.decInflight(t.ID)

	gid, err := strconv.ParseInt(r.PathValue("gid"), 10, 64)
	if err != nil || gid <= 0 {
		writeErr(w, 400, "bad goal id")
		return
	}
	var body struct {
		Text      string `json:"text"`
		VulnClass string `json:"vulnclass"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid JSON")
		return
	}
	text := strings.TrimSpace(body.Text)
	if text == "" {
		writeErr(w, 400, "목표 내용은 비어 있을 수 없습니다")
		return
	}
	if err := validateTaskText("목표 내용", text); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	node, err := t.Store.GetNode(gid)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if node == nil || node.Kind != db.KindGoal {
		writeErr(w, 404, "대상이 없습니다")
		return
	}
	oldText := goalDTO(node).Text
	if err := t.Store.UpdateGoalPayload(gid, text, strings.TrimSpace(body.VulnClass)); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	t.NotifyGoalEdited(oldText, text) // 「사람이 목표를 old에서 new로 수정」 트리거를 기록하고 planner 깨움
	s.reviveTask(t)                   // 추가와 동일: 작업 부활 후 새 목표로 다시 판정
	updated, _ := t.Store.GetNode(gid)
	if updated == nil {
		writeErr(w, 500, "목표 업데이트 후 읽기 실패")
		return
	}
	writeJSON(w, 200, goalDTO(updated))
}

// deleteGoal은 사람이 목표 하나를 삭제(강제 삭제, 간선/앵커 연쇄 삭제): DB 삭제 → 「사용자가 목표 X 삭제」
// 트리거로 planner를 깨워 남은 목표를 다시 판정. 제품 결정상 삭제는 【작업을】 부활시키지 않음.
func (s *Server) deleteGoal(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "작업이 삭제 중이라 목표를 삭제할 수 없습니다")
		return
	}
	defer s.engine.decInflight(t.ID)

	gid, err := strconv.ParseInt(r.PathValue("gid"), 10, 64)
	if err != nil || gid <= 0 {
		writeErr(w, 400, "bad goal id")
		return
	}
	node, err := t.Store.GetNode(gid)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if node == nil || node.Kind != db.KindGoal {
		writeErr(w, 404, "대상이 없습니다")
		return
	}
	text := goalDTO(node).Text
	if err := t.Store.DeleteGoal(gid); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	t.NotifyGoalDeleted(text) // 「사람이 이 목표를 삭제: …」 트리거를 기록하고 planner 깨움(작업 부활 안 함)
	writeJSON(w, 200, map[string]bool{"ok": true})
}
