package agent

import (
	"strings"
	"testing"
)

// 능력 계약: 이 프롬프트의 고정 꼬리는 「찾고, 뚫고, 되써 넣는」 마지막 보험.
// 프롬프트를 바꾸면 먼저 여기를 돌려 업그레이드 후 조용한 퇴화를 방지(내부판 v0.12.47의 계약 테스트와 맞추며
// 공개판 변수와 문구에 맞춤. opsec governor의 3단 속도 단언은 이식 안 함 — 그 계층은 하향 안 됨).
func TestCapabilityContractPromptTails(t *testing.T) {
	worker := scannerFirstGuidance + skillRoutingGuidance + execFaceWorkerGuidance
	for _, want := range []string{
		"90초", "job_start", "job_status", "job_output", "스캐너 우선",
		"ffuf -u", "/opt/SecLists", "nuclei -u", "sqlmap -u",
		"재검증한 뒤 report_finding", "고가치 경로는 우선 수동으로 테스트",
		"swagger", "openapi.json", "/actuator",
		"session_login", "poc_scaffold",
	} {
		if !strings.Contains(worker, want) {
			t.Errorf("worker 能力尾巴缺少 %q", want)
		}
	}
	for _, want := range []string{
		"SQL 인젝션", "XSS", "SSRF", "파일 업로드", "명령 실행", "약한 비밀번호", "알려진 CVE", "비즈니스 로직",
		"깊이 우선", "스캔 적중 없음",
	} {
		if !strings.Contains(coverageMatrixPlannerGuidance, want) {
			t.Errorf("planner 覆盖矩阵缺少 %q", want)
		}
	}
}
