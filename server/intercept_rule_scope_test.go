package server

import (
	"strings"
	"testing"
)

// tool_scope 정규화: 공백 제거, 순서 유지 중복 제거, 빈 항목과 초과 거부.
// 불법 항목을 조용히 버리면 작성자가 규칙이 도구를 한정한 것으로 여기므로 모두 오류.
func TestNormalizeInterceptToolScope(t *testing.T) {
	cases := []struct {
		name    string
		in      []string
		want    []string
		wantErr bool
	}{
		{"空列表", []string{}, []string{}, false},
		{"单工具", []string{"Bash"}, []string{"Bash"}, false},
		{"去空白", []string{"  Bash\t"}, []string{"Bash"}, false},
		{"去重保序", []string{"Bash", "shell_open", "Bash"}, []string{"Bash", "shell_open"}, false},
		{"空项报错", []string{"Bash", "   "}, nil, true},
		{"单项超长报错", []string{strings.Repeat("x", maxInterceptToolScopeLen+1)}, nil, true},
		{"超数量上限报错", make([]string, maxInterceptToolScopeItems+1), nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := normalizeInterceptToolScope(c.in)
			if c.wantErr {
				if err == nil {
					t.Fatalf("期望报错，实际得到 %v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("未期望报错：%v", err)
			}
			if len(got) != len(c.want) {
				t.Fatalf("长度 %d，期望 %d", len(got), len(c.want))
			}
			for i := range c.want {
				if got[i] != c.want[i] {
					t.Fatalf("第 %d 项 %q，期望 %q", i, got[i], c.want[i])
				}
			}
		})
	}
}

// buildInterceptRuleInput의 presence 의미: 안 줌 ≠ 빈 배열.
// 전자는 DB 값 보존(ToolScopeSet=false), 후자는 명확히 비움.
func TestBuildInterceptRuleInputToolScopePresence(t *testing.T) {
	base := interceptRuleReq{
		Name: "r", MatchTarget: "tool_input", MatchType: "string",
		Pattern: "example-dump", Action: "deny",
	}

	// 안 줌 → 수정 안 함.
	in, err := buildInterceptRuleInput(base)
	if err != nil {
		t.Fatalf("未传 tool_scope 不应报错：%v", err)
	}
	if in.ToolScopeSet {
		t.Fatal("未传时不应置位 ToolScopeSet")
	}

	// 명시 빈 배열 → 비움(Set=true, scope 비어 있음).
	empty := []string{}
	req := base
	req.ToolScope = &empty
	in, err = buildInterceptRuleInput(req)
	if err != nil {
		t.Fatalf("空数组不应报错：%v", err)
	}
	if !in.ToolScopeSet || len(in.ToolScope) != 0 {
		t.Fatalf("空数组应置位并清空，实际 set=%v scope=%v", in.ToolScopeSet, in.ToolScope)
	}

	// 합법 목록 → 설정하고 정규화.
	list := []string{" Bash ", "Bash"}
	req = base
	req.ToolScope = &list
	in, err = buildInterceptRuleInput(req)
	if err != nil {
		t.Fatalf("合法列表不应报错：%v", err)
	}
	if !in.ToolScopeSet || len(in.ToolScope) != 1 || in.ToolScope[0] != "Bash" {
		t.Fatalf("列表应归一化为 [Bash]，实际 %v", in.ToolScope)
	}
}

// match_target=tool_name 규칙은 도구 이름으로 매칭하므로 도구 목록을 또 한정하면 「누구에게 적용」에
// 진실이 둘이 되어 거부해야 함.
func TestBuildInterceptRuleInputRejectsScopeOnToolNameTarget(t *testing.T) {
	scope := []string{"Bash"}
	req := interceptRuleReq{
		Name: "r", MatchTarget: "tool_name", MatchType: "string",
		Pattern: "Bash", Action: "deny", ToolScope: &scope,
	}
	if _, err := buildInterceptRuleInput(req); err == nil {
		t.Fatal("tool_name 目标携带非空 tool_scope 应报错")
	}

	// 빈 배열은 허용(제한 없음과 동등), 「범위 비우기」까지 거부하지 않음.
	empty := []string{}
	req.ToolScope = &empty
	if _, err := buildInterceptRuleInput(req); err != nil {
		t.Fatalf("tool_name 目标携带空 tool_scope 应允许：%v", err)
	}
}
