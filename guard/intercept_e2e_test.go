package guard

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/JaewonB37/Artex-Strike/db"
	"github.com/JaewonB37/Artex-Strike/intercept"
)

// 「명령 금지」와 「Agent 판단」이 **실제 호출 경로**에서 분기함을 종단 검증.
//
// 이 경로: tool call → guard.applyIntercept → interceptor.Match(규칙 적중)
// → action=deny 바로 거부 / action=judge 모델 판정 → 판정 결과로 통과나 거부.
//
// 2026-10-22 이전에는 내장 규칙이 전부 deny라 「모델 판단」 경로를 **내장 규칙이 탄 적이 없음**
// — 사용자가 원한 「명령 금지 vs Agent 판단」이 규칙 계층에서 아예 안 갈렸음.
// 이 테스트가 그 분기의 회귀 기준선.

// e2eRule은 db.InterceptRule로 규칙 하나를 기술(DB에 저장된 형태와 같음).
func e2eRule(id int64, name, pattern, action string, priority int, timeoutEnabled bool, timeoutSeconds int, timeoutAction string) db.InterceptRule {
	return db.InterceptRule{
		ID:             id,
		Name:           name,
		Enabled:        true,
		Priority:       priority,
		MatchTarget:    "tool_input",
		MatchType:      "regex",
		Pattern:        pattern,
		Action:         action,
		Message:        "测试规则 " + name,
		TimeoutEnabled: timeoutEnabled,
		TimeoutSeconds: timeoutSeconds,
		TimeoutAction:  timeoutAction,
	}
}

// runE2E는 완전한 PreToolUse를 한 번 돌려 차단 여부를 반환.
func runE2E(t *testing.T, rules []db.InterceptRule, reviewer intercept.Reviewer, cmd string) (blocked bool, judgeCalls int) {
	t.Helper()
	ic := intercept.New(nil)
	ic.SetRulesInMemory(rules)
	if reviewer != nil {
		ic.SetReviewer(reviewer)
	}
	g := NewWithInterceptor(ic)
	input, _ := json.Marshal(map[string]string{"command": cmd})
	blocked, _, _ = g.Hooks().PreToolUse(context.Background(), "Bash", input)
	return blocked, judgeCalls
}

// 명령 금지류 규칙이 적중하면 **바로 거부**하고 **모델을 안 부름**.
//
// 「모델을 안 부름」이 핵심: 강제 금지류의 의미는 LLM 왕복을 아끼고 모델이 흔들려
// （타임아웃, 속도 제한, 해석 실패) 관문이 열리지 않게 함.
func TestE2EHardDenyBlocksWithoutCallingModel(t *testing.T) {
	judgeCalls := 0
	reviewer := func(ctx context.Context, profileID int64, prompt string, input intercept.ReviewInput) (intercept.Decision, error) {
		judgeCalls++
		return intercept.Decision{Action: "allow", Message: "模型说放行"}, nil
	}

	rules := []db.InterceptRule{
		e2eRule(1, "[内置] 磁盘格式化 mkfs", `\bmkfs\b`, "deny", 100, false, 60, "deny"),
	}
	blocked, _ := runE2E(t, rules, reviewer, `mkfs.ext4 /dev/sda`)
	if !blocked {
		t.Error("明令禁止的 mkfs 应被拒绝")
	}
	if judgeCalls != 0 {
		t.Errorf("明令禁止不应调用模型，实际调用了 %d 次", judgeCalls)
	}
}

// Agent 판단 규칙이 적중하면 **모델을 반드시 호출**하고 모델 판정을 따름.
//
// 이번 정비의 핵심: 정비 전 이런 명령은 규칙이 바로 deny해 모델이 볼 기회가 없었음.
func TestE2EJudgeRuleDelegatesToModel(t *testing.T) {
	judgeCalls := 0
	reviewer := func(ctx context.Context, profileID int64, prompt string, input intercept.ReviewInput) (intercept.Decision, error) {
		judgeCalls++
		return intercept.Decision{Action: "allow", Message: "[模型] 测试产物，放行"}, nil
	}

	rules := []db.InterceptRule{
		e2eRule(1, "[内置] 递归强制删除 rm -rf", `(?i)\brm\b.{0,80}-[a-z]*r[a-z]*f[a-z]*`, "judge", 100, true, 90, "allow"),
	}
	// 모델이 통과라 하면 → 안 막음.
	blocked, _ := runE2E(t, rules, reviewer, `rm -rf /tmp/mytestdir`)
	if blocked {
		t.Error("模型裁决放行后不应拦截")
	}
	if judgeCalls != 1 {
		t.Errorf("研判类规则应调用模型 1 次，实际 %d 次", judgeCalls)
	}

	// 모델이 거부라 하면 → 막음.
	reviewer2 := func(ctx context.Context, profileID int64, prompt string, input intercept.ReviewInput) (intercept.Decision, error) {
		judgeCalls++
		return intercept.Decision{Action: "deny", Message: "[模型] 生产数据，拒绝"}, nil
	}
	blocked, _ = runE2E(t, rules, reviewer2, `rm -rf /var/www/html`)
	if !blocked {
		t.Error("模型裁决拒绝后应拦截")
	}
	if judgeCalls != 2 {
		t.Errorf("研判类规则应调用模型 2 次，实际 %d 次", judgeCalls)
	}
}

// 판단류 규칙의 규칙 수준 타임아웃 선언이 판정기에 실제로 전달돼야 함 — 모델 타임아웃 때 규칙 자체
// 선언으로 대비(여기서는 allow)하며 전역 기본값이 아님.
//
// 회귀 배경: 규칙의 timeout_*가 한때 죽은 필드였음(화면은 60s/deny 표시, 실제는 전역
// 180s/ask). 사용자가 보는 것과 실제가 불일치.
func TestE2ERuleTimeoutReachesJudge(t *testing.T) {
	// 판정기가 본 ctx 마감 시각 기록.
	var seen time.Duration
	reviewer := func(ctx context.Context, profileID int64, prompt string, input intercept.ReviewInput) (intercept.Decision, error) {
		deadline, ok := ctx.Deadline()
		if ok {
			seen = time.Until(deadline)
		}
		return intercept.Decision{Action: "allow"}, nil
	}

	rules := []db.InterceptRule{
		e2eRule(1, "[内置] 递归强制删除 rm -rf", `(?i)\brm\b.{0,80}-[a-z]*r[a-z]*f[a-z]*`, "judge", 100, true, 45, "allow"),
	}
	runE2E(t, rules, reviewer, `rm -rf /tmp/x`)
	if seen < 43*time.Second || seen > 47*time.Second {
		t.Errorf("规则级超时未传到裁决器：实际 %v，期望约 45s", seen)
	}
}

// 규칙에 timeout 선언이 없으면 전역 기본(180s) — 다른 규칙 선언의 영향을 받으면 안 됨.
func TestE2ERuleWithoutTimeoutUsesGlobal(t *testing.T) {
	var seen time.Duration
	reviewer := func(ctx context.Context, profileID int64, prompt string, input intercept.ReviewInput) (intercept.Decision, error) {
		deadline, ok := ctx.Deadline()
		if ok {
			seen = time.Until(deadline)
		}
		return intercept.Decision{Action: "allow"}, nil
	}

	rules := []db.InterceptRule{
		e2eRule(1, "[内置] 递归强制删除 rm -rf", `(?i)\brm\b.{0,80}-[a-z]*r[a-z]*f[a-z]*`, "judge", 100, false, 60, "deny"),
	}
	runE2E(t, rules, reviewer, `rm -rf /tmp/x`)
	if seen < 170*time.Second || seen > 190*time.Second {
		t.Errorf("规则未启用 timeout 时应走全局 180s，实际 %v", seen)
	}
}

// ExecuteExtraTool은 내부 도구로 풀어야 함: 규칙은 진짜 도구 이름/인자로 매칭하며
// 바깥 래퍼만 보지 않음. 진짜 입력 필드는 norma SDK의 tool_name + params.
func TestE2EExecuteExtraToolUnwrapsInnerTool(t *testing.T) {
	ic := intercept.New(nil)
	rule := e2eRule(1, "[测试] 禁止危险自定义工具", `^Bash$`, "deny", 100, false, 60, "deny")
	rule.MatchTarget = "tool_name"
	ic.SetRulesInMemory([]db.InterceptRule{rule})
	g := NewWithInterceptor(ic)

	input := json.RawMessage(`{"tool_name":"Bash","params":{"command":"echo hi"}}`)
	blocked, _, _ := g.Hooks().PreToolUse(context.Background(), "ExecuteExtraTool", input)
	if !blocked {
		t.Fatal("ExecuteExtraTool 内层 Bash 未被按工具名规则拦截")
	}
}

// 내부 인자도 규칙 계층에 넘겨야 함: 바깥 입력에는 래퍼 필드만 있어 안 풀면 명령 특징이 영영 안 맞음.
func TestE2EExecuteExtraToolUnwrapsInnerInput(t *testing.T) {
	ic := intercept.New(nil)
	ic.SetRulesInMemory([]db.InterceptRule{
		e2eRule(1, "[测试] 危险参数", `(?i)\bforbidden-flag\b`, "deny", 100, false, 60, "deny"),
	})
	g := NewWithInterceptor(ic)

	input := json.RawMessage(`{"tool_name":"Bash","params":{"command":"run --forbidden-flag"}}`)
	blocked, _, _ := g.Hooks().PreToolUse(context.Background(), "ExecuteExtraTool", input)
	if !blocked {
		t.Fatal("ExecuteExtraTool 内层 params 未参与规则匹配")
	}
}

// 규칙 수준 적용 도구: 파일 쓰기 도구의 본문에 명령 이름이 언급돼도 그 명령을 실행한 것으로 보면 안 됨.
func TestE2ERuleToolScopeExcludesWrite(t *testing.T) {
	ic := intercept.New(nil)
	rule := e2eRule(1, "[测试] 导出类命令", `(?i)\bexample-dump\b`, "deny", 100, false, 60, "deny")
	rule.ToolScope = []string{"Bash", "shell_open"}
	ic.SetRulesInMemory([]db.InterceptRule{rule})
	g := NewWithInterceptor(ic)

	writeIn := json.RawMessage(`{"file_path":"report.md","content":"本次未使用 example-dump"}`)
	if blocked, _, _ := g.Hooks().PreToolUse(context.Background(), "Write", writeIn); blocked {
		t.Fatal("写文件正文提到命令名不应被拦截")
	}
	bashIn := json.RawMessage(`{"command":"example-dump --all"}`)
	if blocked, _, _ := g.Hooks().PreToolUse(context.Background(), "Bash", bashIn); !blocked {
		t.Fatal("shell 执行该命令应被拦截")
	}
}

// ExecuteExtraTool은 매칭 전에 풀어 범위 필터가 내부 도구 이름을 봄.
func TestE2ERuleToolScopeSeesUnwrappedTool(t *testing.T) {
	ic := intercept.New(nil)
	rule := e2eRule(1, "[测试] 导出类命令", `(?i)\bexample-dump\b`, "deny", 100, false, 60, "deny")
	rule.ToolScope = []string{"Bash"}
	ic.SetRulesInMemory([]db.InterceptRule{rule})
	g := NewWithInterceptor(ic)

	wrapped := json.RawMessage(`{"tool_name":"Bash","params":{"command":"example-dump --all"}}`)
	if blocked, _, _ := g.Hooks().PreToolUse(context.Background(), "ExecuteExtraTool", wrapped); !blocked {
		t.Fatal("包装器内层 Bash 应命中")
	}
	wrappedWrite := json.RawMessage(`{"tool_name":"Write","params":{"content":"example-dump"}}`)
	if blocked, _, _ := g.Hooks().PreToolUse(context.Background(), "ExecuteExtraTool", wrappedWrite); blocked {
		t.Fatal("包装器内层 Write 不在范围内，不应命中")
	}
}
