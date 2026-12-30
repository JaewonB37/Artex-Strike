package db

import (
	"testing"
)

// 실제 DB 검증: seed + 마이그레이션 후 내장 규칙의 **DB 안** 실제 상태.
//
// 이 테스트는 「새 설치 후 규칙 모습」의 직접 증거 — 위의 분류 테스트는
// 코드의 정의 표를 단언하고 이것은 **저장 후 결과**를 단언. 둘이 다르면 seed나
// 마이그레이션 문제(예: 인자 어긋남으로 pattern이 빈 문자열).
//
// 실제 PG 필요(DB 없으면 다른 db 테스트와 함께 skip).
func TestSeededBuiltinRulesLandInDatabase(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	rules, err := d.ListInterceptRules()
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]InterceptRule{}
	for _, r := range rules {
		byName[r.Name] = r
	}

	// 내장 규칙은 모두 저장돼야 하며 동작/타임아웃이 정의 표와 일치.
	for _, def := range builtinInterceptRules {
		got, ok := byName[def.name]
		if !ok {
			t.Errorf("内置规则 %q 未落库", def.name)
			continue
		}
		if got.Action != def.action {
			t.Errorf("规则 %q 落库 action=%q，应为 %q", def.name, got.Action, def.action)
		}
		if got.TimeoutEnabled != def.timeoutEnabled {
			t.Errorf("规则 %q 落库 timeout_enabled=%v，应为 %v",
				def.name, got.TimeoutEnabled, def.timeoutEnabled)
		}
		if got.TimeoutSeconds != def.timeoutSeconds {
			t.Errorf("规则 %q 落库 timeout_seconds=%d，应为 %d",
				def.name, got.TimeoutSeconds, def.timeoutSeconds)
		}
		if got.TimeoutAction != def.timeoutAction {
			t.Errorf("规则 %q 落库 timeout_action=%q，应为 %q",
				def.name, got.TimeoutAction, def.timeoutAction)
		}
		// pattern도 빈 문자열이면 안 됨 — 인자 어긋남류 버그가 빈 문자열로 쓴 것.
		if got.Pattern == "" {
			t.Errorf("规则 %q 落库后 pattern 为空", def.name)
		}
	}

	// 명령 금지 / 판단 / 사람 확인 세 종류가 DB에 실제 항목이 있어야 함(v0.3.87부터 ask 복원).
	counts := map[string]int{}
	for _, r := range rules {
		for _, def := range builtinInterceptRules {
			if def.name == r.Name {
				counts[def.class]++
				break
			}
		}
	}
	for _, class := range []string{classHardDeny, classJudge, classAsk} {
		if counts[class] == 0 {
			t.Errorf("库里没有分类 %q 的内置规则", class)
		}
	}
	t.Logf("落库的内置规则分类统计: 明令禁止=%d 研判=%d 人工确认=%d",
		counts[classHardDeny], counts[classJudge], counts[classAsk])
}

// 업그레이드 경로 회귀: v0.3.86 새 설치(v4 flag 설정, 규칙은 카탈로그에서 제거) → v0.3.87
// 업그레이드 — V4 seed가 「콜백 수신기 시작·중지」 규칙을 이름으로 보충해야 함(Kali 실측 결함).
// 여기서는 이 순서를 모사: flag 설정 → 규칙 행 삭제 → V4 seed 실행 → 규칙 복귀 단언.
func TestListenerRuleRepairedOnUpgrade(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	flag := "intercept_default_rules_v4_listener"
	if err := d.SetSetting(flag, "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM intercept_rules WHERE name=$1`, "[builtin] Start/stop callback listener"); err != nil {
		t.Fatal(err)
	}
	if err := d.seedDefaultInterceptRulesV4(); err != nil {
		t.Fatal(err)
	}
	var action string
	err = d.QueryRow(`SELECT action FROM intercept_rules WHERE name=$1`, "[builtin] Start/stop callback listener").Scan(&action)
	if err != nil {
		t.Fatalf("升级后 listener 规则应被补种: %v", err)
	}
	if action != "ask" {
		t.Fatalf("listener 规则 action=%q，应为 ask", action)
	}
}
