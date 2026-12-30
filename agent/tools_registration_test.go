package agent

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// 모든 영역 도구는 BuiltinToolSeeds(도구 페이지에서 열거·바인딩 가능)나 고정
// PlanReviewTools에 있어야 함(unseededTools의 능력형 도구는 면제 — 실행 설정에 따라 동적 조립).
// 과거 listener/list_worker_traces가 모두 「구현했지만 미등록」에 걸림: 코드는 도는데
// 도구 페이지/Agent 바인딩에 안 보이고 모델이 영영 못 부름.
func TestEveryDomainToolIsSeeded(t *testing.T) {
	files, _ := filepath.Glob("tools_*.go")
	re := regexp.MustCompile(`(?:writeTool|readTool|readExpTool|writeExpTool|untrustedTool|guardedTool|writeToolRaw|writeExpToolRaw)\(\s*"([a-z0-9_]+)"`)
	defined := map[string]string{}
	for _, f := range files {
		if len(f) > 9 && f[len(f)-9:] == "_test.go" {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			defined[m[1]] = f
		}
	}
	seeds := map[string]bool{}
	for _, s := range BuiltinToolSeeds() {
		seeds[s.Key] = true
	}
	// planreview는 고정 읽기 전용/제어 전문가라 도구를 대외 바인딩에 안 열어 카탈로그에 안 넣음.
	for _, tl := range NewToolSet(nil, "").PlanReviewTools() {
		seeds[tl.Name()] = true
	}
	// unseededTools 면제: 능력형 도구(view_image 등)는 코드가 실행 설정에 따라 조립 여부를 정하며
	// 일부러 tools 테이블에 안 넣음(unseededTools 주석 참조), 「미등록」으로 안 침.
	for n := range unseededTools {
		seeds[n] = true
	}
	var miss []string
	for n, f := range defined {
		if !seeds[n] {
			miss = append(miss, n+" ("+f+")")
		}
	}
	if len(miss) > 0 {
		t.Fatalf("未进 BuiltinToolSeeds: %v", miss)
	}
}
