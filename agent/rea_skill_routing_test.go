package agent

import (
	"strings"
	"testing"
)

// rea 스킬 라인(issue #119)의 라우팅 꼬리 가드: skillRoutingGuidance는 worker의
// 「손대기 전에 해당 방법론부터 로드」 고정 꼬리(prompt_chain.go가 skill_routing 구간으로 등록).
// 새 skill은 여기에 상황 안내가 있어야 하며 아니면 약한 모델이 바이너리/App 상황에서
// 스킬을 로드할 생각을 못 함 — skill_index는 이름만 나열하고 상황 키워드가 「열기」를 발동.
func TestSkillRoutingGuidesReaSkills(t *testing.T) {
	for _, want := range []string{
		`Skill("rea-binary-reversing")`,
		`Skill("rea-app-behavior-analysis")`,
		`Skill("rea-vuln-verification")`,
	} {
		if !strings.Contains(skillRoutingGuidance, want) {
			t.Errorf("skillRoutingGuidance 缺少路由条目 %s——命中场景时不会引导加载", want)
		}
	}
	// 상황 발동 단서도 있어야 함(바이너리/펌웨어, 동적 행위, 역분석 후 검증).
	for _, kw := range []string{"ELF", "펌웨어", "Hook", "최소 PoC", "서명 재계산"} {
		if !strings.Contains(skillRoutingGuidance, kw) {
			t.Errorf("skillRoutingGuidance 缺少场景线索 %q", kw)
		}
	}
}

// rea 라우팅 항목과 apk-reverse/binary-mobile-reversing의 경계:
// 모바일 Java/리소스 계층은 기존 스킬, 네이티브 바이너리는 rea-binary-reversing —
// 꼬리에는 기존 항목을 남기고 rea 항목은 「APK 아님」을 명시해 상황 겹침에 약한 모델이 둘 중 하나를 고르지 않게.
func TestReaRoutingCoexistsWithMobileRouting(t *testing.T) {
	for _, want := range []string{
		`Skill("binary-mobile-reversing")`,
		`Skill("apk-reverse")`,
		"APK 아님",
	} {
		if !strings.Contains(skillRoutingGuidance, want) {
			t.Errorf("skillRoutingGuidance 缺少 %q（rea 与移动端技能的边界被破坏）", want)
		}
	}
}
