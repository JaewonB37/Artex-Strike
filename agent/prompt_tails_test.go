package agent

import (
	"strings"
	"testing"
)

// 고정 꼬리 가드 테스트(v0.4.63): 스캐너 우선과 취약점 커버리지 행렬은 코드 주입
// 프롬프트라 UI 문구를 바꿔도 사라지지 않음. 여기서 핵심 앵커를 고정해 후속 리팩터가 잃지 않게.
func TestScannerAndCoverageTails(t *testing.T) {
	w := workerSystem("", "", "/tmp", "/tmp/run")
	for _, want := range []string{"스캐너 우선", "ffuf -u", "/opt/SecLists", "nuclei -u", "sqlmap -u", "스킬 라우팅"} {
		if !strings.Contains(w, want) {
			t.Errorf("worker system prompt missing %q", want)
		}
	}
	// nuclei 프롬프트의 정확성: v3.11.1에는 -random-agent도 -user-agent도 없음.
	// 예시에 이 flag가 있으면 약한 모델이 베껴 flag provided but not defined.
	if strings.Contains(w, "random-agent") {
		t.Errorf("worker 提示词不得含 random-agent（nuclei v3.11.1 无此 flag，照抄必报错）")
	}
	// 출구 프록시 기준: scan_with_nuclei는 -proxy를 자동으로 붙이고 수동 명령만 직접 붙여야 한다고 설명.
	for _, want := range []string{"-proxy", "scan_with_nuclei"} {
		if !strings.Contains(w, want) {
			t.Errorf("worker system prompt missing %q", want)
		}
	}
	p := plannerSystem("目标", "/tmp", "/tmp/run")
	for _, want := range []string{"취약점 커버리지 매트릭스", "SQL 인젝션", "SSRF/콜백", "파일 업로드", "약한 비밀번호", "ffuf/gobuster", "인가 경계와 재검토 우선"} {
		if !strings.Contains(p, want) {
			t.Errorf("planner system prompt missing %q", want)
		}
	}
}
