package db

import (
	"regexp"
	"testing"
)

// 내장 규칙 표와 실제 분기 동작의 일치.
//
// 앞선 테스트(intercept_builtin_rules_test.go)는 「분류 필드가 맞나」를 단언하고
// 이것은 「분류별로 묶은 뒤 규칙마다 실제로 어느 경로를 타는가」를 단언 — 분류를
// 선언에서 검증 가능한 동작으로.
//
// 판별 방식: 명령 금지류 적중 → 모델 없이 판정 가능(action=deny 바로 차단),
// 판단류 적중 → action=judge, 모델에 넘김.

// 명령 금지류 규칙이 적중하면 규칙 자체의 action이 deny여야 함 — 모델은 이 경로에서
// 절대 호출되지 않음.
func TestHardDenyRulesResolveWithoutModel(t *testing.T) {
	for _, r := range builtinInterceptRules {
		if r.class != classHardDeny {
			continue
		}
		if r.action != "deny" {
			t.Errorf("明令禁止类规则 %q 的 action=%q，模型路径不会被走到（应为 deny）", r.name, r.action)
		}
	}
}

// 판단류 규칙이 적중하면 action이 judge여야 함 — 모델이 호출됨.
func TestJudgeRulesRouteToModel(t *testing.T) {
	for _, r := range builtinInterceptRules {
		if r.class != classJudge {
			continue
		}
		if r.action != "judge" {
			t.Errorf("研判类规则 %q 的 action=%q，不会走到模型（应为 judge）", r.name, r.action)
		}
	}
}

// 사람 확인류 규칙이 적중하면 ask — 모델 판정도 직접 거부도 아님.
func TestAskRulesRouteToHuman(t *testing.T) {
	for _, r := range builtinInterceptRules {
		if r.class != classAsk {
			continue
		}
		if r.action != "ask" {
			t.Errorf("人工确认类规则 %q 的 action=%q（应为 ask）", r.name, r.action)
		}
	}
}

// 핵심 동작 단언: 같은 명령이 「명령 금지」류 규칙에 적중하면 거부, 「판단」류에
// 적중하면 모델로 감 — 사용자가 원한 「무엇은 명령 금지, 무엇은 Agent 판단」.
func TestSameCommandDifferentRulesDifferentPaths(t *testing.T) {
	byName := builtinRulesByName()

	// rm -rf는 두 규칙에 모두 등장: 하나는 강제 금지(시스템 핵심 디렉터리 비우기), 하나는 판단
	// （재귀 강제 삭제 rm -rf). priority DESC, id ASC 매칭 순서에서 먼저 맞는 것이
	// 경로를 결정 — 여기서 두 규칙의 분류가 정말 다름, 즉 **경로가 다름**을 검증.
	hard := byName["[builtin] Clear critical system directories"]
	judge := byName["[builtin] Recursive force delete rm -rf"]
	if hard.class != classHardDeny || judge.class != classJudge {
		t.Fatalf("两条 rm 规则的分类不对：清空=%s 递归=%s", hard.class, judge.class)
	}
	if hard.action != "deny" || judge.action != "judge" {
		t.Fatalf("两条 rm 规则的动作不对：清空=%q 递归=%q", hard.action, judge.action)
	}

	// 두 규칙 모두 rm -rf /etc/*에 매칭 —— 경로는 priority가 결정.
	re := regexp.MustCompile(hard.pattern)
	if !re.MatchString(`rm -rf /etc/*`) {
		t.Error("硬禁规则应匹配 rm -rf /etc/*")
	}
	re2 := regexp.MustCompile(judge.pattern)
	if !re2.MatchString(`rm -rf /etc/*`) {
		t.Error("研判规则应匹配 rm -rf /etc/*")
	}
	// 강제 금지 쪽 priority가 더 높아(100) 실제 DB에서 먼저 적중 → 바로 거부.
	if hard.priority < judge.priority {
		t.Errorf("硬禁规则的 priority(%d)必须不低于研判规则(%d)，否则走向不确定",
			hard.priority, judge.priority)
	}
}

// 내장 규칙 표는 세 경로의 모든 분류를 덮어야 하며 각 분류가 비어 있지 않아야 함 —
// 하나라도 빠지면 「명령 금지 vs Agent 판단 vs 사람 확인」 중 한쪽이 비었다는 뜻.
// （v0.3.87부터 콜백 수신기가 실제 구현돼 ask류에 내장 규칙이 복원.)
func TestBuiltinRuleClassesAreAllPopulated(t *testing.T) {
	counts := map[string]int{}
	for _, r := range builtinInterceptRules {
		counts[r.class]++
	}
	for _, class := range []string{classHardDeny, classJudge, classAsk} {
		if counts[class] == 0 {
			t.Errorf("分类 %q 没有任何内置规则——「明令禁止/交 Agent 研判」有一边是空的", class)
		}
	}
}
