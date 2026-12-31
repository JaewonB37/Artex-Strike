package intercept

import (
	"testing"

	"github.com/JaewonB37/Artex-Strike/db"
)

// 규칙 수준 적용 도구: 같은 글이 파일 쓰기 도구 본문에 있으면 데이터이고 shell 도구의
// 명령 필드에 있어야 명령. 이 범위 계층 전에는 tool_input이 입력 JSON 전체를 매칭해 둘을
// 구분 못 함 — 명령용 규칙이 보고서 본문에 발동.
func TestRuleMatchesToolScope(t *testing.T) {
	mk := func(scope []string) db.InterceptRule {
		return db.InterceptRule{
			ID: 1, Name: "导出类命令", Enabled: true, Priority: 100,
			MatchTarget: "tool_input", MatchType: "string",
			Pattern: "example-dump", Action: "deny",
			ToolScope: scope,
		}
	}
	cases := []struct {
		name     string
		scope    []string
		toolName string
		input    string
		want     bool
	}{
		{"限定 shell，shell 命中", []string{"Bash"}, "Bash", `{"command":"example-dump --all"}`, true},
		{"限定 shell，写文件不命中", []string{"Bash"}, "Write", `{"file_path":"r.md","content":"未使用 example-dump"}`, false},
		{"限定 shell，编辑不命中", []string{"Bash"}, "Edit", `{"file_path":"r.md","old_string":"example-dump"}`, false},
		{"空范围向后兼容：写文件仍命中", nil, "Write", `{"content":"example-dump"}`, true},
		{"空范围向后兼容：shell 也命中", []string{}, "Bash", `{"command":"example-dump"}`, true},
		{"多工具清单命中其一", []string{"Bash", "shell_open"}, "shell_open", `{"command":"example-dump"}`, true},
		{"多工具清单外的工具不命中", []string{"Bash", "shell_open"}, "Write", `{"content":"example-dump"}`, false},
		{"工具名大小写精确", []string{"Bash"}, "bash", `{"command":"example-dump"}`, false},
		{"未知工具名不 panic", []string{"Bash"}, "no-such-tool", `{}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ic := New(nil)
			ic.SetRulesInMemory([]db.InterceptRule{mk(c.scope)})
			if _, hit := ic.Match(c.toolName, []byte(c.input)); hit != c.want {
				t.Fatalf("命中=%v，期望 %v", hit, c.want)
			}
		})
	}
}

// 도구 범위에서 제외된 고우선 규칙이 같은 도구의 저우선 규칙을 단락하면 안 됨:
// shell 전용 allow가 파일 쓰기 도구를 면제하면 안 됨.
func TestToolScopeDoesNotShortCircuitOtherRules(t *testing.T) {
	ic := New(nil)
	ic.SetRulesInMemory([]db.InterceptRule{
		{ID: 1, Name: "shell 专用放行", Enabled: true, Priority: 100,
			MatchTarget: "tool_input", MatchType: "string", Pattern: "example-dump",
			Action: "allow", ToolScope: []string{"Bash"}},
		{ID: 2, Name: "全局禁止", Enabled: true, Priority: 10,
			MatchTarget: "tool_input", MatchType: "string", Pattern: "example-dump",
			Action: "deny"},
	})
	d, hit := ic.Match("Write", []byte(`{"content":"example-dump"}`))
	if !hit || d.Action != "deny" {
		t.Fatalf("写文件应落到全局禁止规则，实际 hit=%v action=%q", hit, d.Action)
	}
	// shell은 고우선 allow에 적중, 의미 불변.
	d2, hit2 := ic.Match("Bash", []byte(`{"command":"example-dump"}`))
	if !hit2 || d2.Action != "allow" {
		t.Fatalf("shell 应命中高优先级 allow，实际 hit=%v action=%q", hit2, d2.Action)
	}
}

// tool_name 대상도 도구 범위 제약(엔진은 match_target에 따라 차별 안 함).
func TestToolScopeAppliesToToolNameTarget(t *testing.T) {
	ic := New(nil)
	ic.SetRulesInMemory([]db.InterceptRule{{
		ID: 1, Name: "仅 shell", Enabled: true, Priority: 10,
		MatchTarget: "tool_name", MatchType: "string", Pattern: "Bash",
		Action: "deny", ToolScope: []string{"Bash"},
	}})
	if _, hit := ic.Match("Bash", []byte(`{}`)); !hit {
		t.Fatal("Bash 应命中")
	}
	// toolName이 "Bash"라도 범위에 없으면 미적중 — 필터가 매칭보다 앞임을 검증.
	ic2 := New(nil)
	ic2.SetRulesInMemory([]db.InterceptRule{{
		ID: 1, Name: "仅 shell", Enabled: true, Priority: 10,
		MatchTarget: "tool_name", MatchType: "string", Pattern: "Bash",
		Action: "deny", ToolScope: []string{"shell_open"},
	}})
	if _, hit := ic2.Match("Bash", []byte(`{}`)); hit {
		t.Fatal("不在 tool_scope 里的工具不应命中")
	}
}
