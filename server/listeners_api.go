// 리버스 연결 수신기 REST API: 목록/시작/중지/세션 조회. 승인 면은 모든 업무 API와 동일(JWT).
// 시작/중지의 agent 쪽 승인은 차단 규칙 「[内置] 启停回连接收器」(ask)가 책임.
package server

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/chu0119/pojun/listener"
)

type listenerView struct {
	Name      string             `json:"name"`
	Port      int                `json:"port"`
	StartedAt string             `json:"started_at"`
	Sessions  []listener.Session `json:"sessions"`
}

// GET /api/listeners — 실행 중인 모든 리스너(각 세션 스냅샷 포함).
func (s *Server) listenerList(w http.ResponseWriter, r *http.Request) {
	if s.listeners == nil {
		writeJSON(w, 200, map[string]any{"listeners": []listenerView{}})
		return
	}
	out := []listenerView{}
	for _, l := range s.listeners.List() {
		out = append(out, listenerView{
			Name:      l.Name,
			Port:      l.Port,
			StartedAt: l.StartedAt.UTC().Format("2006-01-02T15:04:05Z"),
			Sessions:  l.Snapshot(),
		})
	}
	writeJSON(w, 200, map[string]any{"listeners": out})
}

// POST /api/listeners — 启动 {"name","port"}。
func (s *Server) listenerStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		Port int    `json:"port"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "bad json: "+err.Error())
		return
	}
	if s.listeners == nil {
		writeErr(w, 503, "콜백 수신기가 초기화되지 않았습니다")
		return
	}
	l, err := s.listeners.Start(strings.TrimSpace(req.Name), req.Port)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	// ssh 중계 모드: 이 리스너의 SSH 리버스 터널을 관리(실패해도 수신은 롤백 안 함 —
	// 본 장비 포트는 이미 수신 중이고 터널은 나중에 고칠 수 있음. 오류는 응답에 담음).
	cb := s.ResolveConnectBack(l.Port)
	if s.c2RelayConfig().Mode == "ssh" {
		if terr := s.startRelayTunnel(l.Name, l.Port); terr != nil {
			cb.Via = "릴레이 터널 구축 실패: " + terr.Error()
		}
	}
	writeJSON(w, 200, map[string]any{
		"name": l.Name, "port": l.Port, "started_at": l.StartedAt.UTC().Format("2006-01-02T15:04:05Z"),
		"connect_back": cb,
	})
}

// GET /api/listeners/{name} — 세션 스냅샷.
func (s *Server) listenerSessions(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	sessions, ok := s.listeners.Get(name)
	if !ok {
		writeErr(w, 404, "리스너가 없습니다: "+name)
		return
	}
	writeJSON(w, 200, map[string]any{"name": name, "sessions": sessions})
}

// POST /api/listeners/{name}/stop — 중지하고 최종 스냅샷 반환.
func (s *Server) listenerStop(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	sessions, err := s.listeners.Stop(name)
	stopRelayTunnel(name) // ssh 중계 터널은 리스너와 함께 해체(터널 없으면 no-op)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"stopped": name, "sessions": sessions})
}
