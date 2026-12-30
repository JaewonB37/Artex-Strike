package server

// adminGuard는 관리 면 강화의 가장 바깥 껍데기: Host 검증이 경로 처리보다 먼저, 그다음 경로 접두를
// 검사하고 벗긴다. 스냅샷이 전부 끔이면 그대로 통과(Clean 안 함, Writer 감싸지 않음)해 기본 배치가
// v0.12.5와 필드 단위로 일치하게 한다.

import (
	"log"
	"net/http"
)

func (s *Server) adminGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := s.currentAdminPolicy()
		if !p.HostsEnabled && !p.PrefixEnabled {
			next.ServeHTTP(w, r)
			return
		}
		if p.HostsEnabled && !s.adminHostAllowed(p, r) {
			w.Header().Set("Cache-Control", "no-store")
			writeErr(w, http.StatusBadRequest, "invalid host")
			return
		}
		if p.PrefixEnabled {
			// 루프백 출처의 루트 헬스 체크가 유일한 면제(설치기/Docker healthcheck/모니터링).
			if (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
				r.URL.Path == "/api/health" && isLoopbackRequest(r) {
				next.ServeHTTP(w, r)
				return
			}
			r2, w2, stop := s.prepareAdminPrefix(p, w, r)
			if stop {
				return
			}
			r, w = r2, w2
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) adminHostAllowed(p adminPolicy, r *http.Request) bool {
	// 유일한 면제: 루프백 출처의 헬스 체크. 설치기, Docker healthcheck, 모니터링은 모두 루트
	// /api/health를 고정 탐지하며 출처가 루프백. Host 값으로 허용하지 않는다(리버스 프록시의 원본 Host는
	// 127.0.0.1:8787인 경우가 많아 값으로 허용하면 화이트리스트가 무효).
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		r.URL.Path == "/api/health" && isLoopbackRequest(r) {
		return true
	}
	host, ok := s.effectiveRequestHost(r)
	if !ok {
		log.Printf("[admin] Host를 해석할 수 없음 remote=%s path=%s", remoteHost(r), r.URL.Path)
		return false
	}
	if p.allowsHost(host) {
		return true
	}
	log.Printf("[admin] Host가 거부됨 remote=%s host=%q path=%s", remoteHost(r), host, r.URL.Path)
	return false
}
