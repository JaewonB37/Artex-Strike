package server

import "net/http"

// 사이드바 실시간 정세(S2, 내부판 908b1eee/d474c53d에서 하향 이식): 작업 실행 수 / C2 온라인 세션 /
// 사용 가능 출구 수. 페이지 폴링은 저빈도(15s)라 여기서는 싼 COUNT만 하며 대상과 큰 테이블은 안 건드림.
func (s *Server) sidebarStatus(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"tasks_running": 0, "c2_online": 0, "proxy_usable": 0}
	if s.m != nil && s.m.pg != nil {
		var n int
		if err := s.m.pg.QueryRow(`SELECT count(*) FROM tasks
WHERE deleted_at IS NULL AND completed_at IS NULL AND paused=false`).Scan(&n); err == nil {
			out["tasks_running"] = n
		}
		// S3에서 하향 이식한 네이티브 C2: 온라인 = status=online이고 하트비트가 신선(2분).
		if err := s.m.pg.QueryRow(`SELECT count(*) FROM c2_sessions
WHERE status='online' AND last_seen > now() - interval '2 minutes'`).Scan(&n); err == nil {
			out["c2_online"] = n
		}
	}
	if s.m != nil && s.m.traffic != nil {
		out["proxy_usable"] = s.usableProxyCount(s.m.traffic.ProxyPoolStatus())
	}
	writeJSON(w, http.StatusOK, out)
}
