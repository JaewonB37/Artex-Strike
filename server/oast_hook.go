package server

import (
	"fmt"
	"strings"
	"time"

	pgdb "github.com/chu0119/pojun/db"
)

// oastFindingDraft는 port_oast의 콜백 적중 훅: 콜백을 저장한 뒤 Pojun 발견 초안
// (findings 테이블, status=pending)을 자동 생성해, 「대역 외 적중」이 oast_interactions에 누워 agent가
// 떠올리길 기다리지 않고 취약점 원장과 보고 경로로 바로 들어가게 함.
//
// 설계 요점:
//   - 같은 token은 초안 하나만(첫 콜백). 이후 콜백은 OASTFirstFindingID로 같은 것에 걸려
//     스캐너/다회 접속 도배를 피함. 콜백 자체는 oast_interactions에 모두 기록(증거 체인 append-only).
//   - 초안은 사실만 진술(token, 시간, 출발지 IP, UA, 적중 규칙). 취약점 유형은 「其他」, 등급 low —
//     대역 외 콜백은 「요청이 일어남」을 증명하지만 유형(SSRF/XXE/RCE)은 agent가 주입 지점과 연관시켜야
//     결론이 나므로 초안(pending)으로 남겨 planner/사람이 처리.
//   - task_id<=0(작업 소속 없는 시스템 테스트)은 interaction만 기록하고 초안을 안 만듦.
func (m *Manager) oastFindingDraft(it pgdb.OASTInteraction) (int64, error) {
	// 이미 초안 있음 → 재사용(멱등).
	if existing, err := m.pg.OASTFirstFindingID(it.Token); err != nil {
		return 0, err
	} else if existing > 0 {
		return existing, nil
	}
	if it.TaskID <= 0 {
		return 0, nil
	}

	// 적중 규칙: 경로 콜백 /t/<token> 또는 호스트 이름 콜백 <token>.zone.
	rule := "경로 콜백 /t/" + it.Token
	if it.Host != "" && strings.HasPrefix(it.Host, it.Token+".") {
		rule = "호스트명 콜백 " + it.Host
	}
	received := it.Received
	if received.IsZero() {
		received = time.Now()
	}
	summary := fmt.Sprintf("대역 외 콜백 적중: token %s이(가) %s에 %s에서 온 %s 요청을 받음",
		it.Token, received.Format(time.RFC3339), it.Peer, it.Method)
	evidence := fmt.Sprintf("token: %s\n"+
		"콜백 시간: %s\n"+
		"출처 IP: %s\n"+
		"적중 규칙: %s\n"+
		"메서드: %s\n"+
		"Host: %s\n"+
		"Path: %s\n"+
		"User-Agent: %s\n"+
		"Body(잘린 미리보기):\n%s",
		it.Token, received.Format(time.RFC3339), it.Peer, rule,
		it.Method, it.Host, it.Path, it.UserAgent, truncateFindingBody(it.Body))
	return m.pg.AddFinding(it.TaskID, 0, "기타", "OAST 대역 외 콜백 적중", "low",
		summary, evidence, "oast", nil)
}

// truncateFindingBody는 초안 evidence의 본문 미리보기 길이를 제한(전체 본문은
// oast_interactions에 있으며 token으로 역조회).
func truncateFindingBody(s string) string {
	const max = 2048
	if len(s) <= max {
		return s
	}
	return s[:max] + "\n…(잘림, 전체 본문은 oast_interactions 참고)"
}
