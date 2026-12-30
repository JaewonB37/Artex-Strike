package agent

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/chu0119/pojun/db"
)

// validateFindingEvidence 높은 심각도의 증거 문턱(v0.4.5, Shannon의 L3 문턱 참고):
// critical/high는 최소 분량을 채운 검증 가능한 증거가 있어야 하며, "한 문장으로 심각한 취약점 보고"를 막는다.
// medium/low에는 문턱을 두지 않는다. 저위험은 설명이 한 문장뿐인 경우가 많아 과도한 검증은 정상 보고를 방해한다.
// 빈 문자열을 반환하면 통과이고, 아니면 모델에 되돌려 줄 교정 안내문이다(모델은 같은 세션에서 증거를 보충하거나 심각도를 낮출 수 있다).
func validateFindingEvidence(severity, evidence string) string {
	n := utf8.RuneCountInString(strings.TrimSpace(evidence))
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical":
		if n < 200 {
			return "증거가 critical 등급을 뒷받침하기에 부족합니다: evidence에는 검증 가능한 원본 증거(요청/응답 원문, 명령 출력, 반향 조각)가 최소 200자 필요합니다. 증거를 보완한 뒤 report_finding을 다시 호출하세요. 실제로 L2(입력이 백엔드 로직에 영향을 줌을 증명했으나 실제 영향은 얻지 못함)에만 도달했다면 severity를 medium으로 낮추고 익스플로잇 조건을 적으세요."
		}
	case "high":
		if n < 120 {
			return "증거가 high 등급을 뒷받침하기에 부족합니다: evidence에는 검증 가능한 원본 증거(요청/응답 원문, 명령 출력 또는 반향 조각)가 최소 120자 필요합니다. 보완한 뒤 report_finding을 다시 호출하세요. 간접 추론일 뿐이라면 severity를 medium으로 낮추고 명시하세요."
		}
	}
	return ""
}

// ═══ v0.4.52: 기계적 검증 근거(raptor 인식론 게이트 + CVEngine triage 3중 압착 참고) ═══

// EvidenceGrade는 증거의 결정적 등급이다(floor: 도구 출력이 정하며 AI는 이보다 높일 수 없다).
type EvidenceGrade int

const (
	EvidenceNone     EvidenceGrade = iota // 기계적 검증 근거 없음
	EvidenceVersion                       // 버전/banner 일치만 있음(신뢰할 수 없음: 배포판 backport는 버전 번호를 바꾸지 않는다)
	EvidenceBehavior                      // 동작 수준 검증 있음(nuclei 적중/HTTP 200+특징/CVSS 트리거)
	EvidenceReplay                        // 재현 가능한 리플레이 있음(curl 명령+응답, 스크린샷, 트래픽 ID)
)

// hasMechanicalVerification은 evidence에 기계적으로 재현할 수 있는 검증 근거가 있는지 확인한다.
// 근거의 정의(raptor [GATES]의 "tool output is the verdict" 참고):
//  1. HTTP 상태 코드+응답 특징 포함(예: "200", "403", "HTTP/1.1 200 OK")
//  2. curl/httpx/nuclei/sqlmap 명령 출력 포함(도구 이름+핵심 출력 줄)
//  3. base64/hex/hash/JSON 구조화 데이터 포함
//  4. 파일 경로+파일 크기/MD5 포함(다운로드류 증거)
//
// 이들은 결정적 신호다. LLM이 evidence를 지어낼 때 모든 형태를 동시에 위조하기는 어렵다.
func hasMechanicalVerification(evidence string) bool {
	lower := strings.ToLower(evidence)
	signals := []string{
		"http/1.", "http/2", // HTTP 원시 응답 헤더
		"curl -", "curl ", // curl 명령
		"sqlmap",                                                   // sqlmap 출력
		"nuclei",                                                   // nuclei 템플릿 적중
		"status: 200", "status: 403", "status: 301", "status: 302", // 상태 코드
		"\"code\":", "\"status\":", // JSON 응답 필드
		"location:", "set-cookie:", "content-type:", // HTTP 응답 헤더 필드
	}
	for _, sig := range signals {
		if strings.Contains(lower, sig) {
			return true
		}
	}
	return false
}

// hasVersionOnlyEvidence는 버전 일치만 있는지 확인한다(CVEngine match_policy의
// "version ≠ vulnerability" 규칙 참고. 배포판 backport는 버전 번호를 바꾸지 않는다).
func hasVersionOnlyEvidence(evidence string) bool {
	lower := strings.ToLower(evidence)
	versionSignals := []string{"version", "banner", "server:", "x-powered-by", "powered-by"}
	hasVersion := false
	hasExploit := false
	for _, sig := range versionSignals {
		if strings.Contains(lower, sig) {
			hasVersion = true
			break
		}
	}
	exploitSignals := []string{"curl -", "200", "403", "http/1.", "response", "output"}
	for _, sig := range exploitSignals {
		if strings.Contains(lower, sig) {
			hasExploit = true
			break
		}
	}
	return hasVersion && !hasExploit
}

// validateMechanicalEvidence 기계적 검증 근거 확인(v0.4.52, raptor 인식론 게이트 참고):
// critical/high 취약점은 기계적으로 재현할 수 있는 검증 근거(HTTP 응답/curl 출력/도구 출력)를 반드시 첨부해야 한다.
// 단순 버전 일치는 취약점 증거가 될 수 없다(CVEngine match_policy: 배포판 backport는 버전 번호를 바꾸지 않는다).
// 빈 문자열을 반환하면 통과이고, 아니면 모델에 되돌려 줄 교정 안내문이다.
func validateMechanicalEvidence(severity, evidence string) string {
	if strings.TrimSpace(evidence) == "" {
		return "" // 빈 evidence는 validateFindingEvidence가 처리한다
	}
	lower := strings.ToLower(severity)
	if lower != "critical" && lower != "high" {
		return "" // medium/low는 기계적 검증 확인을 하지 않는다
	}
	if hasMechanicalVerification(evidence) {
		return "" // 기계적 검증 근거가 있어 통과
	}
	if hasVersionOnlyEvidence(evidence) {
		return "증거가 버전/banner 일치뿐이며 동작 수준의 검증이 없습니다 — 배포판의 backport 패치는 버전 번호를 바꾸지 않으므로 버전 일치 ≠ 취약점입니다." +
			"http_probe나 curl로 대상에 실제 요청을 보내 HTTP 상태 코드/응답 특징/명령 출력을 evidence에 적으세요." +
			"버전 일치만 있고 검증이 없다면 medium으로 낮추고 「버전 일치, 동작 미검증」이라고 명시하세요."
	}
	return "critical/high 증거에 기계적으로 재현 가능한 검증 근거(HTTP 상태 코드/curl 명령 출력/도구 탐지 결과)가 없습니다." +
		"도구로 대상을 실제로 트리거하고 반환된 상태 코드/응답 헤더/핵심 필드를 evidence에 적으세요 —" +
		"「존재할 수 있음」은 finding이 아니고 「실제로 얻음」이어야 finding입니다. 아니면 medium으로 낮추세요."
}

// FindingRecorder is injected by the host; agents never synthesize or copy
// evidence bodies themselves. Its implementation owns the atomic write.
type FindingRecorder interface {
	Record(context.Context, db.RecordFindingInput, []db.TrafficRef) (*db.RecordedFinding, error)
}

const findingTrafficGuidance = "\n\n**취약점 트래픽 증거(선택)**: report_finding으로 취약점을 보고할 때, 취약점 결론을 뒷받침함을 직접 확인한 HTTP 요청/응답이 있으면 traffic_refs로 재현 순서대로 실제 ID를 연결할 수 있습니다. 도메인과 시간은 후보 선별에만 쓰고 연관성을 추정하지 않습니다. TCP 등 비 HTTP 취약점이거나 수집되지 않았거나 정확히 일치하는 것이 없으면 생략하거나 []를 넘기고, evidence에 명령 출력·로그 등 다른 검증 가능한 증거를 남기며 연결하지 않은 이유를 설명하는 것을 권장합니다. ID를 추측하지 말고, 패킷을 보충하려고만 탐지를 반복하지도 마세요."

func (t *ToolSet) SetFindingRecorder(r FindingRecorder)   { t.findingRecorder = r }
func (w *Worker) SetFindingRecorder(r FindingRecorder)    { w.findingRecorder = r }
func (p *Planner) SetFindingRecorder(r FindingRecorder)   { p.findingRecorder = r }
func (m *MainAgent) SetFindingRecorder(r FindingRecorder) { m.findingRecorder = r }
