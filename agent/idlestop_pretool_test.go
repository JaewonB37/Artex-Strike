package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

// 계속 도구를 부르는 worker도 헛돌기 판정으로 마무리할 수 있어야 함.
//
// 회귀 배경(2026-10-21 운영 실측): 작업 5의 의도 5개가 34~58라운드를 돌며
// **한 번도 되써 넣지 않음**(tool_result에는 Bash/Read/WebFetch만 있고 record_fact /
// report_finding / insert_assets가 한 번도 없음)인데 마무리되지 않음.
//
// 근본 원인: idlestop은 harness의 **Stop** hook에 걸려 있고 SDK는
// `len(toolUses) == 0`(모델이 그 라운드에 도구를 안 부름)일 때만 Stop을 호출
// (harness/query.go:466). 계속 일하는 worker는 라운드마다 도구를 부름 →
// **Stop이 영영 안 불림** → 헛돌기 판정이 무용.
//
// 반면 PreToolUse(harness/tools.go:78)는 **도구 호출 직전마다** 불리는 훅이며
// steer_work의 교정 메커니즘도 거기에 걸려 동작. 헛돌기 판정은 거기로 옮겨야 함.
func TestIdleStopFiresWhileWorkerKeepsCallingTools(t *testing.T) {
	fw := &fakeWrites{}
	hooks := wrapIdleStop(nil, fw.get, func(reason string) {})
	ageStopper(hooks.stop, time.Hour) // 시작 유예 기간을 넘김

	// 계속 도구를 부르는 worker를 모사: 라운드마다 PreToolUse를 통과하고 도구도 실행되지만
	// 되써 넣기가 계속 없음. **그동안 Stop을 호출하지 않음**(이 상황에서 SDK는 부르지 않음).
	for round := 0; round < idleStopRounds+2; round++ {
		block, msg, _ := hooks.PreToolUse(context.Background(), "Bash", []byte(`{"command":"true"}`))
		if block {
			// 막히면 헛돌기 판정이 적용된 것: 모델에게 마무리하고 되써 넣으라고 알림.
			if !strings.Contains(msg, "기록") {
				t.Errorf("拦截消息应说明要写回: %q", msg)
			}
			if !strings.Contains(msg, "멈추") && !strings.Contains(msg, "마무리") {
				t.Errorf("拦截消息应要求停止探测: %q", msg)
			}
			return
		}
		// 도구가 「실행」됐지만 되써 넣기 없음 → 다음 라운드도 증분 0.
		hooks.PostToolUse(context.Background(), "Bash", []byte(`{}`), []byte(`ok`), false)
	}
	t.Fatalf("连续 %d 轮调工具且零写回后，空转判据应拦住本次工具调用", idleStopRounds+2)
}

// 계속 산출하는 worker는 PreToolUse에 절대 막히면 안 됨 — 심층 탐색에 영향 없음.
func TestIdleStopDoesNotBlockProductiveWorker(t *testing.T) {
	fw := &fakeWrites{}
	hooks := wrapIdleStop(nil, fw.get, func(string) {})
	ageStopper(hooks.stop, time.Hour)

	for round := 0; round < 10; round++ {
		fw.addFacts(1) // 라운드마다 되써 넣기 있음
		block, _, _ := hooks.PreToolUse(context.Background(), "Bash", []byte(`{}`))
		if block {
			t.Fatalf("第 %d 轮有写回却被拦住——持续产出的 worker 必须能一直跑", round+1)
		}
		hooks.PostToolUse(context.Background(), "Bash", []byte(`{}`), []byte(`ok`), false)
	}
}

// PreToolUse의 차단은 「되써 넣기 0이 문턱에 도달」할 때만 일어나며 완충을 한 번 줘야 함:
// 첫 차단은 알림이고 모델이 그래도 안 멈추면 두 번째에 진짜 마무리.
func TestIdleStopPreToolUseNudgesThenStops(t *testing.T) {
	fw := &fakeWrites{}
	stoppedReason := ""
	hooks := wrapIdleStop(nil, fw.get, func(reason string) { stoppedReason = reason })
	ageStopper(hooks.stop, time.Hour)

	// 문턱은 연속 idleStopRounds 라운드 되써 넣기 없음이라 앞 몇 라운드는 통과.
	// 카운트는 PostToolUse(도구 실행 후)가 올리고 판정은 PreToolUse(도구 실행 전) —
	// 그래서 「N번째 도구 실행」의 차단은 「N+1번째 PreToolUse」에서. 루프를
	// idleStopRounds+1번 돌리면 반드시 차단에 부딪힘.
	var block bool
	var msg string
	for i := 0; i < idleStopRounds+1; i++ {
		block, msg, _ = hooks.PreToolUse(context.Background(), "Bash", []byte(`{}`))
		if block {
			break
		}
		// 도구 실행(되써 넣기 0) → 카운트 한 라운드 진행.
		hooks.PostToolUse(context.Background(), "Bash", []byte(`{}`), []byte(`ok`), false)
	}
	if !block {
		t.Fatalf("连续 %d 轮零写回后应拦住本次工具调用", idleStopRounds)
	}
	if msg == "" {
		t.Error("拦截时必须给出提示文案")
	}
	if stoppedReason != "" {
		t.Error("第一次拦截不应直接收场（要给模型写回的机会）")
	}

	// 모델이 알림을 받고도 안 멈춤(계속 되써 넣기 0): 먼저 계속 차단 알림, prevent 라운드에야
	// 진짜 마무리(v0.4.62: nudge 3라운드 + prevent 5라운드, 더는 무한 block 논쟁 안 함).
	var block2 bool
	// nudge 후 prevent-nudge 라운드를 더 진행. cancel은 「prevent 라운드에 이르는 그
	// PreToolUse」에서 일어남(peek 판정)이라 루프 뒤에 PreToolUse를 한 번 더 발동.
	for i := 0; i < idleStopPreventRounds-idleStopRounds; i++ {
		block2, _, _ = hooks.PreToolUse(context.Background(), "Bash", []byte(`{}`))
		if !block2 {
			t.Fatalf("提示后第 %d 轮仍零写回，应继续拦截", i+1)
		}
		hooks.PostToolUse(context.Background(), "Bash", []byte(`{}`), []byte(`ok`), false)
	}
	block2, _, _ = hooks.PreToolUse(context.Background(), "Bash", []byte(`{}`))
	if !block2 {
		t.Fatal("到 prevent 轮仍应拦截")
	}
	if stoppedReason == "" {
		t.Errorf("到 prevent 轮(%d)应真收场并记原因", idleStopPreventRounds)
	}
}

// 도구 호출을 차단할 때도 inner(guard 관제 사슬)는 정상 호출돼야 함 — 우리의
// 헛돌기 판정 때문에 차단 규칙을 우회하면 안 됨.
func TestIdleStopPreToolUseStillCallsInner(t *testing.T) {
	fw := &fakeWrites{}
	inner := &recordingHookRunner{}
	hooks := wrapIdleStop(inner, fw.get, func(string) {})
	ageStopper(hooks.stop, time.Hour)

	// 되써 넣기 0이 문턱 도달 → 우리 판정이 막아야 함.
	for i := 0; i < idleStopRounds; i++ {
		if block, _, _ := hooks.PreToolUse(context.Background(), "Bash", []byte(`{}`)); !block {
			hooks.PostToolUse(context.Background(), "Bash", []byte(`{}`), []byte(`ok`), false)
		}
	}

	// inner는 최소 한 번 호출됐어야 함(사슬이 단락되지 않았음을 뜻함).
	if inner.preCalls == 0 {
		t.Error("inner.PreToolUse 未被调用——拦截链被短路了")
	}
}

// recordingHookRunner는 PreToolUse가 불린 횟수를 기록.
type recordingHookRunner struct {
	preCalls int
}

func (r *recordingHookRunner) PreToolUse(ctx context.Context, name string, input []byte) (bool, string, []byte) {
	r.preCalls++
	return false, "", nil
}

func (r *recordingHookRunner) PostToolUse(ctx context.Context, name string, input, result []byte, isErr bool) {
}

func (r *recordingHookRunner) Stop(ctx context.Context, messages []llm.Message) (bool, []string, string) {
	return false, nil, ""
}

var _ harness.HookRunner = (*recordingHookRunner)(nil)

// 되써 넣기 도구는 헛돌기 판정에 절대 막히면 안 됨.
//
// 회귀 위험: worker가 성과를 잔뜩 모아 record_fact로 되써 넣으려는데 막히면 = 성과 전부 유실.
// 헛돌기보다 나쁨 — 헛돌기는 시간 낭비일 뿐이지만 되써 넣기 차단은 데이터 유실.
func TestIdleStopNeverBlocksWriteBackTools(t *testing.T) {
	fw := &fakeWrites{}
	hooks := wrapIdleStop(nil, fw.get, func(string) {})
	ageStopper(hooks.stop, time.Hour)

	// 먼저 카운트를 문턱까지 올림(연속 되써 넣기 0).
	for i := 0; i < idleStopRounds+1; i++ {
		if block, _, _ := hooks.PreToolUse(context.Background(), "Bash", []byte(`{}`)); !block {
			hooks.PostToolUse(context.Background(), "Bash", []byte(`{}`), []byte(`ok`), false)
		}
	}

	for _, name := range []string{"record_fact", "insert_assets", "report_finding"} {
		block, msg, _ := hooks.PreToolUse(context.Background(), name, []byte(`{}`))
		if block {
			t.Errorf("写回工具 %q 被空转判据拦住了（msg=%q）——成果会丢", name, msg)
		}
	}
}

// 되써 넣기 도구는 헛돌기 카운트를 올리지 않음 — 되써 넣기 자체가 「산출 있음」(writes 증가가 refreshLocked에서
// 카운트를 0으로)이라 +1을 더하면 안 됨. 아니면 「산출 있는 한 라운드」가 두 라운드로 계산돼
// 문턱이 3라운드에서 1.5라운드로 줄어듦.
func TestIdleStopWriteBackDoesNotAdvanceCounter(t *testing.T) {
	fw := &fakeWrites{}
	hooks := wrapIdleStop(nil, fw.get, func(string) {})
	ageStopper(hooks.stop, time.Hour)

	// 탐지 도구 두 라운드(되써 넣기 0) → 카운트 2.
	for i := 0; i < 2; i++ {
		hooks.PreToolUse(context.Background(), "Bash", []byte(`{}`))
		hooks.PostToolUse(context.Background(), "Bash", []byte(`{}`), []byte(`ok`), false)
	}
	roundsAfterProbes := hooks.stop.rounds
	if roundsAfterProbes != 2 {
		t.Fatalf("两轮探测后计数 = %d, want 2", roundsAfterProbes)
	}

	// 되써 넣기 도구 한 번: 카운트는 안 바뀌어야 함(되써 넣기는 writes를 늘림 → refreshLocked가 0으로).
	hooks.PreToolUse(context.Background(), "record_fact", []byte(`{}`))
	hooks.PostToolUse(context.Background(), "record_fact", []byte(`{}`), []byte(`ok`), false)
	if hooks.stop.rounds != roundsAfterProbes {
		t.Errorf("写回工具推进了计数：%d → %d（写回不推进）",
			roundsAfterProbes, hooks.stop.rounds)
	}
}
