package agent

import (
	"testing"

	actool "github.com/Autumn-27/norma/tool"
)

// oast_token / oast_poll은 worker/planner/mainagent 세 목록에 등록해야 함 —
// worker는 payload 주입 후 콜백 증거를 폴링, planner는 목표 판정 때 대역 외 적중을 확인,
// 사람 개입 루프에서도 token을 발급해 블라인드를 검증해야 함(AGENTS.md 「도구를 구현하면 반드시 등록」).
func TestOASTToolsRegisteredInAllToolSets(t *testing.T) {
	ts := NewToolSet(nil, "")
	has := func(list []actool.CoreTool) bool {
		token, poll := false, false
		for _, c := range list {
			switch c.Name() {
			case "oast_token":
				token = true
			case "oast_poll":
				poll = true
			}
		}
		return token && poll
	}
	if !has(ts.WorkerTools()) {
		t.Error("worker 工具集里没有 oast_token/oast_poll")
	}
	if !has(ts.PlannerTools()) {
		t.Error("planner 工具集里没有 oast_token/oast_poll")
	}
	if !has(ts.MainAgentTools()) {
		t.Error("mainagent 工具集里没有 oast_token/oast_poll")
	}
}

// 도구 카탈로그 씨앗은 oast 도구 둘을 포함해야 함(seed는 세 목록에서 전개하며 여기가 회귀 잠금).
func TestOASTToolsSeededInCatalog(t *testing.T) {
	byKey := map[string]bool{}
	for _, s := range BuiltinToolSeeds() {
		byKey[s.Key] = true
	}
	if !byKey["oast_token"] || !byKey["oast_poll"] {
		t.Fatal("oast_token/oast_poll 未进入 BuiltinToolSeeds——工具目录将无法绑定到 agent")
	}
}
