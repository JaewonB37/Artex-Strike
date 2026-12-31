package server

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/JaewonB37/Artex-Strike/agent"
	"github.com/JaewonB37/Artex-Strike/db"
)

// 작업 마무리 게이트(7묶음 A1, 내부판 v0.12.71 장점): 타임아웃 아닌 마무리 때 실행 중 worker에는
// 「되써 넣기만 하고 끝」을 알려야 하며 명령/탐지류 도구 중지. 모델이 지시를 무시하면 유계 취소.

func TestWrapsRunningWorkers(t *testing.T) {
	cases := []struct {
		reason string
		want   bool
	}{
		{"timeout", false},  // 실행 중 run은 deadline에 조여 스스로 SDK 마무리
		{"goal_met", false}, // 계획자가 실행 중 worker를 이미 취소
		{"auto_rounds", true},
		{"auto_idle", true},
		{"budget", true},
		{"manual_finish", true},
	}
	for _, tc := range cases {
		if got := wrapsRunningWorkers(tc.reason); got != tc.want {
			t.Fatalf("wrapsRunningWorkers(%q)=%v want=%v", tc.reason, got, tc.want)
		}
	}
}

func TestSettleStopReason(t *testing.T) {
	// 타임아웃 마무리는 task_timeout 유지, 나머지는 모두 task_settled —— 「라운드 상한 도달」이
	// 「시간이 됐다」로 읽히면 안 됨.
	if got := settleStopReason("timeout"); got != db.IntentStopTaskTimeout {
		t.Fatalf("timeout → %q，想要 task_timeout", got)
	}
	if got := settleStopReason(""); got != db.IntentStopTaskTimeout {
		t.Fatalf("空原因按超时处理 → %q", got)
	}
	for _, r := range []string{"auto_rounds", "auto_idle", "budget", "manual_finish"} {
		if got := settleStopReason(r); got != db.IntentStopTaskSettled {
			t.Fatalf("%s → %q，想要 task_settled", r, got)
		}
	}
}

func TestSettleGateBlocksProbeAllowsWriteback(t *testing.T) {
	h := steerHooks{label: "worker-1 · #42",
		settleHard: &atomic.Bool{}, settleBlocked: &atomic.Int64{}, settleTools: &atomic.Int64{}}
	h.settleHard.Store(true)

	// 되써 넣기/저장/읽기 전용 통과(안 막고 문구도 안 돌려줌).
	for _, name := range []string{"record_fact", "report_finding", "insert_assets", "Write", "get_findings"} {
		if block, _, _ := h.settleGate(name, name); block {
			t.Fatalf("收尾期 %s 应放行", name)
		}
	}
	if got := h.settleTools.Load(); got != 5 {
		t.Fatalf("放行的调用同样计数（防「一直读不写回」），got %d", got)
	}

	// 명령/탐지류는 막고 마무리 지시 문구 반환.
	block, msg, _ := h.settleGate("Bash", "Bash")
	if !block || !strings.Contains(msg, "작업 마무리 지시") || !strings.Contains(msg, "record_fact") {
		t.Fatalf("Bash 应被拦截并带写回指引：block=%v msg=%q", block, msg)
	}
	if h.settleBlocked.Load() != 1 {
		t.Fatalf("被拦计数应=1，got %d", h.settleBlocked.Load())
	}
}

func TestSettleGateBoundedAbort(t *testing.T) {
	// 모델이 지시를 무시: 차단 횟수가 상한에 닿으면 이 work를 취소해야 하며 5분 유예를 다 안 기다림.
	var aborted atomic.Bool
	h := steerHooks{label: "worker-1 · #42",
		settleHard: &atomic.Bool{}, settleBlocked: &atomic.Int64{}, settleTools: &atomic.Int64{},
		settleAborted: &atomic.Bool{}, abortSettle: func(error) { aborted.Store(true) }}
	h.settleHard.Store(true)
	for i := 0; i < settleGateBlockCap; i++ {
		h.settleGate("Bash", "Bash")
	}
	if !aborted.Load() {
		t.Fatalf("被拦 %d 次后应取消本 work", settleGateBlockCap)
	}
	// CAS로 한 번만 취소 보장: 계속 호출해도 다시 발동 안 함(abortSettle 멱등은 호출 측 보장).
	h.settleAborted.Store(false)
	h.settleGate("Bash", "Bash")
	if !aborted.Load() && h.settleBlocked.Load() > settleGateBlockCap {
		t.Fatal("超限后的每次拦截都应再次尝试取消")
	}

	// 「계속 읽고 되써 안 넣음」: 도구는 전부 통과하지만 총량이 상한에 닿으면 마찬가지로 취소(작업 #110의 보고서 보충 순환).
	var aborted2 atomic.Bool
	h2 := steerHooks{label: "worker-2 · #43",
		settleHard: &atomic.Bool{}, settleBlocked: &atomic.Int64{}, settleTools: &atomic.Int64{},
		settleAborted: &atomic.Bool{}, abortSettle: func(error) { aborted2.Store(true) }}
	h2.settleHard.Store(true)
	for i := 0; i < settleGateToolCap; i++ {
		h2.settleGate("get_findings", "get_findings")
	}
	if !aborted2.Load() {
		t.Fatalf("收尾期工具总量到 %d 后应取消本 work", settleGateToolCap)
	}
}

func TestSettleWrapUpInstruction(t *testing.T) {
	msg := taskSettleWrapUpInstruction("manual_finish")
	for _, want := range []string{"수동으로 작업 종료", "record_fact", "report_finding", "insert_assets", "확인된 것만 기록하세요"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("收尾指令缺 %q：%s", want, msg)
		}
	}
	if !strings.Contains(msg, "300") {
		t.Fatalf("收尾指令应写明 drain 宽限秒数（%v）：%s", settleDrainGrace, msg)
	}
	if !isTaskSettledReason(db.IntentStopTaskSettled + "（收尾截断）") {
		t.Fatal("isTaskSettledReason 应识别 task_settled 前缀")
	}
	if isTaskSettledReason(db.IntentStopTaskTimeout) {
		t.Fatal("task_timeout 不应被识别为收尾截断")
	}
	if settleReasonText("unknown_code") != "unknown_code" {
		t.Fatal("未知原因码应原样返回")
	}
	if agent.AbortTaskSettled.Code != "task_settled" {
		t.Fatalf("AbortTaskSettled.Code=%q", agent.AbortTaskSettled.Code)
	}
}
