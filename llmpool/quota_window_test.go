package llmpool

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
)

// 요금제 사용량 창(5시간/주/월)의 본문에는 재설정 시각이 있음. 차단은 그때까지 유지해야 하며
// 1/5/30분 계단마다 또 부딪히지 않음: 창이 복구 안 됐으면 탐지마다 반드시 실패하는 요청.

func TestQuotaResetAt(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		msg  string
		want time.Duration // now 기준 상대 재설정 시간. 0 = 해석 불가
	}{
		{"5-hour window", `OpenCode Go usage limit reached (5-hour, resets in 3h 12m).`, 3*time.Hour + 12*time.Minute},
		{"monthly window", `OpenCode Go usage limit reached (monthly, resets in 4d 8h).`, 4*24*time.Hour + 8*time.Hour},
		{"minutes only", `resets in 30m`, 30 * time.Minute},
		{"minutes and seconds", `resets in 2m 30s`, 2*time.Minute + 30*time.Second},
		{"written units", `resets in 3 hours 12 minutes`, 3*time.Hour + 12*time.Minute},
		{"absolute timestamp", `Your limit resets at 2026-12-22T15:32:45.000Z.`, 3*time.Hour + 32*time.Minute + 45*time.Second},
		{"no hint", `rate limit exceeded`, 0},
		{"empty", ``, 0},
		// 터무니없는 기간(> 32일)과 이미 지난 시점은 신뢰 불가, 알 수 없음으로 처리.
		{"absurd duration", `resets in 400d 1h`, 0},
		{"timestamp in the past", `Your limit resets at 2020-01-01T00:00:00Z.`, 0},
	}
	for _, tc := range cases {
		got := QuotaResetAt(tc.msg, now)
		if tc.want == 0 {
			if !got.IsZero() {
				t.Errorf("%s: want no reset time, got %v", tc.name, got)
			}
			continue
		}
		if got.IsZero() {
			t.Errorf("%s: reset time not parsed", tc.name)
			continue
		}
		if d := got.Sub(now); d != tc.want {
			t.Errorf("%s: reset in %v, want %v", tc.name, d, tc.want)
		}
	}
}

func TestTripUntilKeepsBreakerOpenUntilQuotaResets(t *testing.T) {
	reg := NewRegistry(nil, nil)
	reset := time.Now().Add(3 * time.Hour)
	// 순간 문턱(429)도 재설정 시간이 있으면 즉시 차단: 세 번째 실패를 기다리면 벽을 두 번 더 부딪힘.
	if !reg.TripUntil(1, "usage limit reached", false, reset) {
		t.Fatal("带重置时间的失败应立即熔断")
	}
	if d := time.Until(reg.Get(1).OpenUntil); d < 3*time.Hour || d > 3*time.Hour+2*time.Minute {
		t.Fatalf("熔断应保持到重置时间（加少量余量），实际 %v", d)
	}
	// 쓸 만한 재설정 시간 없음 → Trip과 같은 소프트/하드 의미.
	if reg.TripUntil(2, "status 429", false, time.Time{}) {
		t.Fatal("无重置时间的瞬时失败不应第一次就熔断")
	}
	if !reg.TripUntil(2, "status 402", true, time.Time{}) {
		t.Fatal("无重置时间的确定性失败应立即熔断")
	}
	if d := time.Until(reg.Get(2).OpenUntil); d > time.Minute {
		t.Fatalf("无重置时间时应沿用冷却阶梯，实际 %v", d)
	}
	// 재설정 시간이 이미 지남: 안내를 신뢰 불가, 일반 실패 처리(순간 실패는 이로 차단 안 함).
	if reg.TripUntil(3, "usage limit reached", false, time.Now().Add(-time.Second)) {
		t.Fatal("重置时间已过的提示不应把瞬时失败变成熔断")
	}
}

// 종단: 멤버가 요금제 사용량 창 보고 → 요청이 다음 멤버로 전환되고 그 멤버는 재설정 시각까지 차단.
func TestPlanUsageWindowTripsMemberUntilReset(t *testing.T) {
	a := &fakeProv{name: "a", errs: []error{fmt.Errorf(
		`anthropic: status 402: {"type":"error","error":{"type":"GoUsageLimitError","message":"OpenCode Go usage limit reached (5-hour, resets in 3h 12m)."}}`)}}
	b := okProv("b", "hello")
	reg := NewRegistry(nil, nil)
	p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, reg)

	got, err := drain(p.Stream(context.Background(), llm.CompletionRequest{}))
	if err != nil || got != "hello" {
		t.Fatalf("expected failover to succeed, got %q err=%v", got, err)
	}
	if d := time.Until(reg.Get(1).OpenUntil); d < 3*time.Hour+10*time.Minute || d > 3*time.Hour+15*time.Minute {
		t.Fatalf("用量窗口内的成员应熔断到重置时间，实际 %v", d)
	}
}

// 여전히 429인 사용량 창(전송 계층 정규화 전)도 3회 소프트 문턱이 아니라 재설정 시간대로 차단.
func TestPlanUsageWindowOn429TripsUntilReset(t *testing.T) {
	a := &fakeProv{name: "a", errs: []error{fmt.Errorf(
		`openai: status 429: {"error":{"message":"You've reached your weekly usage limit for your plan. Your limit resets in 1d 2h."}}`)}}
	b := okProv("b", "hello")
	reg := NewRegistry(nil, nil)
	p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, reg)

	if _, err := drain(p.Stream(context.Background(), llm.CompletionRequest{})); err != nil {
		t.Fatal(err)
	}
	if d := time.Until(reg.Get(1).OpenUntil); d < 26*time.Hour || d > 26*time.Hour+2*time.Minute {
		t.Fatalf("周额度成员应熔断到重置时间，实际 %v", d)
	}
}

// 일반 속도 제한의 「몇 초 후 재설정」 안내는 소프트 차단 의미를 안 바꿈: 짧은 창은 조금 기다리면 복구.
func TestShortResetHintKeepsSoftTripSemantics(t *testing.T) {
	a := &fakeProv{name: "a", errs: []error{fmt.Errorf(`status 429: rate limit exceeded, resets in 20s`)}}
	b := okProv("b", "hello")
	reg := NewRegistry(nil, nil)
	p := New([]*Member{member(1, "a", 10, a), member(2, "b", 5, b)}, reg)

	if _, err := drain(p.Stream(context.Background(), llm.CompletionRequest{})); err != nil {
		t.Fatal(err)
	}
	if reg.IsOpen(1) {
		t.Fatal("带几秒重置提示的普通限流不应第一次就熔断")
	}
}

// 소진 오류는 호출 측이 「풀 소진」으로 식별할 수 있어야 하며 마지막 멤버의 원 오류를 보존.
func TestExhaustedErrorKeepsLastCause(t *testing.T) {
	last := errors.New(`anthropic: status 402: {"type":"error","error":{"type":"GoUsageLimitError","message":"OpenCode Go usage limit reached (5-hour, resets in 3h 12m)."}}`)
	a := &fakeProv{name: "a", errs: []error{last}}
	p := New([]*Member{member(1, "a", 10, a)}, NewRegistry(nil, nil))
	_, err := drain(p.Stream(context.Background(), llm.CompletionRequest{}))
	if !errors.Is(err, ErrExhausted) {
		t.Fatalf("expected ErrExhausted, got %v", err)
	}
	if !errors.Is(err, last) {
		t.Fatalf("last member error should stay unwrappable, got %v", err)
	}
	// 영값(마지막 오류 미보존)도 안전히 서식화해야 함: export 타입이라 호출 측이 직접 만들 수 있음.
	var zero ExhaustedError
	if msg := zero.Error(); msg != ErrExhausted.Error() {
		t.Fatalf("zero ExhaustedError text=%q, want %q", msg, ErrExhausted.Error())
	}
	if !errors.Is(&zero, ErrExhausted) {
		t.Fatal("zero ExhaustedError should still match ErrExhausted")
	}
}
