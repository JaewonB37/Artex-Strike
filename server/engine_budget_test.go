package server

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JaewonB37/Artex-Strike/db"
)

// v0.4.92 예산 강화: nudge에 숫자 / duration 차원 / hard 모드 설정.

func int64p(v int64) *int { x := int(v); return &x }

// token 예산 도달: nudge는 사용/상한 숫자를 담아야 함. hard 모드는 onHard 발동.
func TestIntentBudgetWatcherTokenNumbers(t *testing.T) {
	var steered string
	var hard atomic.Bool
	w := intentBudgetWatcher(intentBudgetConfig{Enabled: true, Tokens: 1000, Minutes: 0, HardMode: true},
		func(msg string) error { steered = msg; return nil },
		"test", time.Now(), func() { hard.Store(true) })
	if w == nil {
		t.Fatal("watcher 不应为 nil")
	}
	w(db.Activity{Kind: "usage", InputTokens: int64p(900)}) // 미도달: 발동 안 함
	if steered != "" || hard.Load() {
		t.Fatal("未到顶不应触发")
	}
	w(db.Activity{Kind: "usage", InputTokens: int64p(1200)}) // 도달
	if !strings.Contains(steered, "1200") || !strings.Contains(steered, "1000") {
		t.Fatalf("nudge 应带已用/上限数字: %q", steered)
	}
	if !hard.Load() {
		t.Fatal("hard 模式应触发 onHard")
	}
	// 두 번째 usage는 steer를 반복 안 함(한 번만)
	steered = ""
	w(db.Activity{Kind: "usage", InputTokens: int64p(2000)})
	if steered != "" {
		t.Fatalf("应只提醒一次: %q", steered)
	}
}

// 벽시계 차원: startedAt이 minutes보다 이름 → steer + hard 설정.
func TestIntentBudgetWatcherDuration(t *testing.T) {
	var steered string
	var hard atomic.Bool
	w := intentBudgetWatcher(intentBudgetConfig{Enabled: true, Tokens: 0, Minutes: 5, HardMode: true},
		func(msg string) error { steered = msg; return nil },
		"test", time.Now().Add(-6*time.Minute), func() { hard.Store(true) })
	w(db.Activity{Kind: "usage", InputTokens: int64p(1)})
	if !strings.Contains(steered, "5분") || !hard.Load() {
		t.Fatalf("墙钟预算应触发: %q hard=%v", steered, hard.Load())
	}
}

// soft 모드: 도달해도 steer만 하고 설정 안 함.
func TestIntentBudgetWatcherSoftMode(t *testing.T) {
	var hard atomic.Bool
	w := intentBudgetWatcher(intentBudgetConfig{Enabled: true, Tokens: 1000, HardMode: false},
		func(string) error { return nil }, "test", time.Now(), func() { hard.Store(true) })
	w(db.Activity{Kind: "usage", InputTokens: int64p(5000)})
	if hard.Load() {
		t.Fatal("soft 模式不应置位 hard")
	}
}

// hard 모드에서 steerHooks는 마무리 아닌 도구(http_request)를 막고 되써 넣기류(record_fact)는 통과.
func TestBudgetHardBlocksNonSettlementTools(t *testing.T) {
	var hard atomic.Bool
	hard.Store(true)
	h := steerHooks{
		budgetHard:    &hard,
		budgetLimit:   1000,
		budgetMinutes: 10,
		drain:         func() (string, bool) { return "", false },
	}
	blocked, msg, _ := h.PreToolUse(t.Context(), "http_request", []byte(`{}`))
	if !blocked || !strings.Contains(msg, "예산 소진") {
		t.Fatalf("hard 模式应拦截 http_request: blocked=%v msg=%q", blocked, msg)
	}
	blocked2, msg2, _ := h.PreToolUse(t.Context(), "record_fact", []byte(`{}`))
	if blocked2 {
		t.Fatalf("写回类应放行: %q", msg2)
	}
	// 미설정: 안 막음
	h2 := h
	h2.budgetHard = &atomic.Bool{}
	if b, _, _ := h2.PreToolUse(t.Context(), "http_request", []byte(`{}`)); b {
		t.Fatal("未置位不应拦截")
	}
}
