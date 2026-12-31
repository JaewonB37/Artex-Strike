package server

// writeErrT는 사용자에게 보이는 오류의 다국어 경계(v0.4.138):
// Server.uiLocale로 i18n 카탈로그에서 문구를 가져오며 키가 없으면 중국어→키 이름으로 폴백.
// 첫 묶음은 고빈도 경로(인증/작업 제어/설정 검증/common 409)를 덮고 나머지 writeErr는
// 중국어를 유지하며 점진 이행. r은 시그니처에 두어 향후 per-user locale 확장용.

import (
	"net/http"

	"github.com/JaewonB37/Artex-Strike/i18n"
)

// writeErrT는 key로 카탈로그에서 현재 인스턴스 언어의 문구를 가져와 writeErr(기본 400).
// args는 i18n.T의 보간 인자(짝수 개의 "name,value" 또는 순서 {}).
func (s *Server) writeErrT(w http.ResponseWriter, r *http.Request, key string, args ...any) {
	writeErr(w, http.StatusBadRequest, i18n.T(s.uiLocale(), key, args...))
}

// writeErrTStatus는 writeErrT와 같되 HTTP 상태 코드를 명시(401/403/404/409/503…).
func (s *Server) writeErrTStatus(w http.ResponseWriter, r *http.Request, code int, key string, args ...any) {
	writeErr(w, code, i18n.T(s.uiLocale(), key, args...))
}
