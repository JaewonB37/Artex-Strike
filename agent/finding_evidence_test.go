package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
)

// TestValidateFindingEvidence v0.4.5 증거 문턱: critical/high는 최소 분량을 충족해야 하며
// medium/low는 문턱 없음. 문턱은 글자 수(중국어는 글자 단위)이며 경계를 항목별로 고정.
func TestValidateFindingEvidence(t *testing.T) {
	long := strings.Repeat("证", 200)
	mid := strings.Repeat("据", 120)
	cases := []struct {
		name     string
		severity string
		evidence string
		wantErr  bool
	}{
		{"critical-empty", "critical", "", true},
		{"critical-short", "critical", strings.Repeat("证", 199), true},
		{"critical-exact", "critical", long, false},
		{"high-short", "high", strings.Repeat("证", 119), true},
		{"high-exact", "high", mid, false},
		{"high-uppercase", " HIGH ", mid, false},
		{"medium-short", "medium", "一句话说明", false},
		{"low-empty", "low", "", false},
		{"unknown-passthrough", "unknown", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			msg := validateFindingEvidence(c.severity, c.evidence)
			if (msg != "") != c.wantErr {
				t.Fatalf("severity=%q len=%d: got %q, wantErr=%v", c.severity, len([]rune(c.evidence)), msg, c.wantErr)
			}
			// 되돌림 메시지는 실행 가능한 두 출구(증거 보충 / 등급 낮춤)를 줘야 모델이 스스로 바로잡음.
			if msg != "" && !strings.Contains(msg, "medium으로 낮추") {
				t.Fatalf("打回提示缺少降级指引: %q", msg)
			}
		})
	}
}

// TestEvidenceGuidanceInjected 증거 규율은 tool guidance로: 트래픽 스위치 두 상태 모두
// 주입해야 함(자동 바인딩을 꺼도 보고자는 증거 문턱을 넘어야 함). reporter는 보고서 구조 보충을 추가로 받고
// 보고 도구가 없는 agent는 주입 안 함.
func TestEvidenceGuidanceInjected(t *testing.T) {
	oldPolicy := FindingTrafficBindingEnabled
	t.Cleanup(func() { FindingTrafficBindingEnabled = oldPolicy })
	ts := NewToolSet(nil, "fixture")
	findingTool := []actool.CoreTool{ts.addFinding()}

	for _, enabled := range []bool{false, true} {
		FindingTrafficBindingEnabled = func() bool { return enabled }
		_, g := findingWorkflowTools("worker", findingTool)
		if !strings.Contains(g, "L3") || !strings.Contains(g, "외부 운영 제약") || !strings.Contains(g, "관찰 ≠ 추론") {
			t.Fatalf("binding=%v: evidence discipline missing: %q", enabled, g)
		}
	}
	FindingTrafficBindingEnabled = func() bool { return true }
	// reporter의 보고서 구조 보충은 update_finding_report가 있을 때만 주입.
	fakeUpdate := writeTool("update_finding_report", "fake", map[string]any{"type": "object", "properties": map[string]any{}},
		func(context.Context, json.RawMessage) (actool.Result, error) { return actool.Text("ok"), nil })
	_, reporterG := findingWorkflowTools("reporter", append(append([]actool.CoreTool{}, findingTool...), fakeUpdate))
	if !strings.Contains(reporterG, "전제 조건") || !strings.Contains(reporterG, "영향 증명") {
		t.Fatalf("reporter annex missing: %q", reporterG)
	}
	_, noneG := findingWorkflowTools("worker", nil)
	if strings.Contains(noneG, "L3") || strings.Contains(noneG, "전제 조건") {
		t.Fatalf("guidance leaked to agents without reporting tools: %q", noneG)
	}
}
