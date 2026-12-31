package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/JaewonB37/Artex-Strike/db"
)

func (s *Server) taskAttackTimeline(w http.ResponseWriter, r *http.Request) {
	tid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || tid <= 0 {
		writeErr(w, 400, "invalid task id")
		return
	}
	pg := s.m.PG()
	if pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	events, err := pg.TaskAttackTimeline(tid)
	if err != nil {
		writeInternalError(w, "redteam", err)
		return
	}
	writeJSON(w, 200, map[string]any{"task_id": tid, "events": events})
}

func (s *Server) taskAttackNavigator(w http.ResponseWriter, r *http.Request) {
	tid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || tid <= 0 {
		writeErr(w, 400, "invalid task id")
		return
	}
	pg := s.m.PG()
	if pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	layer, err := pg.TaskAttackNavigator(tid)
	if err != nil {
		writeInternalError(w, "redteam", err)
		return
	}
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="artex-strike-task-%d-attack-navigator.json"`, tid))
	}
	writeJSON(w, 200, layer)
}

func (s *Server) taskAttackPath(w http.ResponseWriter, r *http.Request) {
	tid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || tid <= 0 {
		writeErr(w, 400, "invalid task id")
		return
	}
	pg := s.m.PG()
	if pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	summary, err := pg.TaskAttackPath(tid)
	if err != nil {
		writeInternalError(w, "redteam", err)
		return
	}
	writeJSON(w, 200, summary)
}

func (s *Server) taskCredentialMatrix(w http.ResponseWriter, r *http.Request) {
	tid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || tid <= 0 {
		writeErr(w, 400, "invalid task id")
		return
	}
	pg := s.m.PG()
	if pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	rows, err := pg.ListTaskCredentialMatrix(tid)
	if err != nil {
		writeInternalError(w, "redteam", err)
		return
	}
	writeJSON(w, 200, map[string]any{"task_id": tid, "credentials": rows})
}

func (s *Server) findingUpdateRedTeamMeta(w http.ResponseWriter, r *http.Request) {
	fid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || fid <= 0 {
		writeErr(w, 400, "invalid finding id")
		return
	}
	pg := s.m.PG()
	if pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	var req struct {
		MitreTechniques []string `json:"mitre_techniques"`
		DetectionStatus string   `json:"detection_status"`
		DetectionNotes  string   `json:"detection_notes"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, "invalid request body")
		return
	}
	if err := pg.UpdateFindingRedTeamMeta(fid, req.MitreTechniques, req.DetectionStatus, req.DetectionNotes); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	st := strings.ToLower(strings.TrimSpace(req.DetectionStatus))
	if st == "" {
		st = "untested"
	}
	writeJSON(w, 200, map[string]any{
		"ok":               true,
		"finding_id":       fid,
		"mitre_techniques": db.NormalizeMitreIDs(req.MitreTechniques),
		"detection_status": st,
		"detection_notes":  strings.TrimSpace(req.DetectionNotes),
	})
}

func (s *Server) roePolicyGet(w http.ResponseWriter, r *http.Request) {
	pg := s.m.PG()
	if pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	p, err := pg.GetRoEPolicy()
	if err != nil {
		writeInternalError(w, "redteam", err)
		return
	}
	allowed, reason := p.CheckWindow(time.Now())
	writeJSON(w, 200, map[string]any{
		"policy":         p,
		"window_allowed": allowed,
		"window_reason":  reason,
	})
}

func (s *Server) roePolicyPut(w http.ResponseWriter, r *http.Request) {
	pg := s.m.PG()
	if pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	var p db.RoEPolicy
	if err := decode(r, &p); err != nil {
		writeErr(w, 400, "invalid request body")
		return
	}
	if err := pg.SaveRoEPolicy(p); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	saved, _ := pg.GetRoEPolicy()
	allowed, reason := saved.CheckWindow(time.Now())
	writeJSON(w, 200, map[string]any{
		"ok":             true,
		"policy":         saved,
		"window_allowed": allowed,
		"window_reason":  reason,
	})
}
