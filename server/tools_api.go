// 호스트 도구 건강 검진 API: 로컬 PATH의 침투 도구 사용 가능 여부 목록을 반환.
// 바이너리 배치의 「시스템에 있는 것은 쓸 수 있다」를 명시화 — 프런트는 시스템 페이지에 표시하고
// agent 쪽은 같은 데이터를 graph_overview로 주입.
package server

import (
	"net/http"
	"os"

	"github.com/JaewonB37/Artex-Strike/hosttools"
)

func (s *Server) toolsInventory(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"tools":       hosttools.Inventory(),
		"summary":     hosttools.Summary(),
		"deploy_mode": deployMode(),
	})
}

// deployMode 현재 배치 형태 안내: Docker 컨테이너 안은 도구 집합이 고정, 호스트 바이너리 형태는
// 도구가 시스템을 따라 설치/삭제. 감지 근거: Dockerfile이 쓴 표시 파일.
func deployMode() string {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return "docker"
	}
	return "host"
}
