package intercept

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// 규칙 수준 timeout 덮어쓰기(P0 수정: timeout_enabled/seconds/action이 죽은 필드였음).
//
// 배경: 규칙의 timeout_* 세 필드는 CRUD(db/intercept.go, server/intercept.go)에서만
// 입출력되고 판정 경로 intercept.judge()는 전혀 안 읽고 전역 settings
// (llm_judge_timeout_seconds / llm_judge_fail_action)만 읽음. 그래서 화면의 규칙마다
// 「타임아웃 60s / 타임아웃 후 deny」가 보이는데 실제 적용은 「전역 180s / 실패는 ask」.
// 사용자가 보는 것과 실제가 달라 필드가 없는 것보다 나쁨.
//
// 의미(이 파일이 잠금):
//   - 규칙 timeout_enabled=false → 전역 llm_judge_timeout_seconds + 전역
//     llm_judge_fail_action.
//   - 규칙 timeout_enabled=true  → 규칙 자체의 timeout_seconds + timeout_action.
//     규칙 작성자의 명시 선언이며 전역보다 우선.
//
// 이 두 테스트 묶음은 「죽은 필드」의 회귀 기준선: 전역 읽기로 되돌리면 빨강.

// judgeRuleWithTimeout은 「규칙이 judge 적중」 경로를 타며 규칙 수준 timeout 덮어쓰기를 가져감.
func judgeRuleWithTimeout(t *testing.T, rt RuleTimeout, reviewer Reviewer) (Decision, bool) {
	t.Helper()
	ic := New(nil)
	if reviewer != nil {
		ic.SetReviewer(reviewer)
	}
	return ic.JudgeRuleWithTimeout(context.Background(), "Bash", json.RawMessage(`{"command":"rm -rf /tmp/x"}`), rt)
}

// 규칙이 timeout(enabled=true)을 명시하면 판정 벽시계 상한은 전역 180s가 아니라
// 규칙 자체 값이어야 함.
func TestRuleTimeoutOverridesGlobalJudgeTimeout(t *testing.T) {
	var seen time.Duration
	ic := New(nil)
	ic.SetReviewer(func(ctx context.Context, profileID int64, prompt string, input ReviewInput) (Decision, error) {
		// ctx의 남은 마감 시간을 기록해 실제 적용된 벽시계 상한을 역산.
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Error("裁决 context 没有 deadline——超时上限没生效")
			return Decision{Action: "allow"}, nil
		}
		seen = time.Until(deadline)
		return Decision{Action: "allow", Message: "放行"}, nil
	})

	dec, ok := ic.JudgeRuleWithTimeout(context.Background(), "Bash",
		json.RawMessage(`{"command":"rm -rf /tmp/x"}`),
		RuleTimeout{Enabled: true, Seconds: 30, Action: "deny"})
	if !ok {
		t.Fatal("规则要求研判时应产出裁决")
	}
	if dec.Action != "allow" {
		t.Fatalf("裁决动作=%q want allow", dec.Action)
	}
	// 2s 스케줄 오차 허용(context 생성과 표본 사이에 비용).
	if seen < 28*time.Second || seen > 32*time.Second {
		t.Errorf("规则级超时未生效：实际墙钟上限 %v，期望约 30s", seen)
	}
}

// 규칙 timeout_enabled=false면 전역 설정이어야 함(규칙이 말 없으면 전역을 따름).
func TestRuleTimeoutDisabledFallsBackToGlobal(t *testing.T) {
	var seen time.Duration
	ic := New(nil)
	ic.SetReviewer(func(ctx context.Context, profileID int64, prompt string, input ReviewInput) (Decision, error) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Error("裁决 context 没有 deadline——全局超时也没生效")
			return Decision{Action: "allow"}, nil
		}
		seen = time.Until(deadline)
		return Decision{Action: "allow"}, nil
	})

	// 규칙이 timeout을 안 켬(enabled=false) → 전역 기본 180s.
	_, ok := ic.JudgeRuleWithTimeout(context.Background(), "Bash",
		json.RawMessage(`{"command":"rm -rf /tmp/x"}`),
		RuleTimeout{Enabled: false, Seconds: 30, Action: "deny"})
	if !ok {
		t.Fatal("规则要求研判时应产出裁决")
	}
	if seen < 170*time.Second || seen > 190*time.Second {
		t.Errorf("规则未启用 timeout 时应回落到全局 180s，实际 %v", seen)
	}
}

// 규칙 수준 timeout_action이 「모델 판정 실패/타임아웃」 후 동작을 결정.
// 강제 deny류 규칙은 「타임아웃 즉시 deny」여야 함 — 모델이 흔들려 mkfs를 통과시키면 안 됨.
func TestRuleTimeoutActionGovernsJudgeFailure(t *testing.T) {
	// 모델 불가(reviewer 오류 반환) → 「실패/타임아웃 후 동작」.
	ic := New(nil)
	ic.SetReviewer(func(ctx context.Context, profileID int64, prompt string, input ReviewInput) (Decision, error) {
		return Decision{}, context.DeadlineExceeded
	})

	dec, ok := ic.JudgeRuleWithTimeout(context.Background(), "Bash",
		json.RawMessage(`{"command":"mkfs.ext4 /dev/sda"}`),
		RuleTimeout{Enabled: true, Seconds: 5, Action: "deny"})
	if !ok {
		t.Fatal("模型失败时仍应按失败策略给出动作")
	}
	if dec.Action != "deny" {
		t.Fatalf("规则级 timeout_action=deny 未生效：裁决动作=%q want deny", dec.Action)
	}
}

// 규칙 수준 timeout_action=allow면 모델 실패 시 통과.
func TestRuleTimeoutActionAllowGovernsJudgeFailure(t *testing.T) {
	ic := New(nil)
	ic.SetReviewer(func(ctx context.Context, profileID int64, prompt string, input ReviewInput) (Decision, error) {
		return Decision{}, context.DeadlineExceeded
	})

	dec, ok := ic.JudgeRuleWithTimeout(context.Background(), "Bash",
		json.RawMessage(`{"command":"curl -X DELETE http://x/api/users/1"}`),
		RuleTimeout{Enabled: true, Seconds: 5, Action: "allow"})
	if !ok {
		t.Fatal("模型失败时仍应按失败策略给出动作")
	}
	if dec.Action != "allow" {
		t.Fatalf("规则级 timeout_action=allow 未生效：裁决动作=%q want allow", dec.Action)
	}
}

// 규칙 수준 timeout 덮어쓰기가 전역 설정을 오염하면 안 됨: 다음 덮어쓰기 없는 판정은 여전히 전역 값.
func TestRuleTimeoutOverrideDoesNotLeakToGlobal(t *testing.T) {
	ic := New(nil)
	var seen time.Duration
	ic.SetReviewer(func(ctx context.Context, profileID int64, prompt string, input ReviewInput) (Decision, error) {
		deadline, _ := ctx.Deadline()
		seen = time.Until(deadline)
		return Decision{Action: "allow"}, nil
	})

	// 먼저 규칙 덮어쓰기(30s)로 한 번.
	if _, ok := ic.JudgeRuleWithTimeout(context.Background(), "Bash",
		json.RawMessage(`{"command":"x"}`),
		RuleTimeout{Enabled: true, Seconds: 30, Action: "deny"}); !ok {
		t.Fatal("第一次裁决未生效")
	}
	// 이어 덮어쓰기 없이 한 번 — 전역 180s로 돌아와야 하며 직전 30s에 오염되면 안 됨.
	if _, ok := ic.JudgeRuleWithTimeout(context.Background(), "Bash",
		json.RawMessage(`{"command":"y"}`),
		RuleTimeout{Enabled: false}); !ok {
		t.Fatal("第二次裁决未生效")
	}
	if seen < 170*time.Second || seen > 190*time.Second {
		t.Errorf("规则级覆盖泄漏到了全局：实际 %v，期望约 180s", seen)
	}
}

// 대비 판정(규칙 적중 없음)은 어떤 규칙 수준 덮어쓰기의 영향도 안 받음 — 근거 규칙이 없어
// 전역만 따름.
//
// 주의: 전역 judge 스위치는 기본 끔이라 이때 대비는 아예 판정 안 함(기존 동작이며
// 이번 변경이 도입한 게 아님). 그래서 여기 단언은 「어떤 타임아웃」이 아니라 「판정 안 함」 —
// 타임아웃 값을 단언하려면 스위치를 켠 DB 인스턴스가 필요하며 그건 db 패키지 테스트.
func TestFallbackJudgeUsesGlobalTimeout(t *testing.T) {
	ic := New(nil)
	called := false
	ic.SetReviewer(func(ctx context.Context, profileID int64, prompt string, input ReviewInput) (Decision, error) {
		called = true
		return Decision{Action: "allow"}, nil
	})

	dec, ok := ic.Judge(context.Background(), "Bash", json.RawMessage(`{"command":"x"}`))
	if ok {
		t.Fatalf("全局 judge 关闭时兜底不应裁决，got action=%q", dec.Action)
	}
	if called {
		t.Error("全局 judge 关闭时不该调用 reviewer")
	}
}
