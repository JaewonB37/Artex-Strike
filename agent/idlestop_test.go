package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

// 가짜 되써 넣기 원본: 테스트에서 되써 넣기 카운트를 수동으로 올림.
type fakeWrites struct {
	mu sync.Mutex
	w  WriteCounts
}

func (f *fakeWrites) get() WriteCounts {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.w
}

func (f *fakeWrites) addFacts(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.w.Facts += n
}

// 시작 유예 기간을 건너뛸 수 있어야 함 — 테스트가 진짜 3분을 기다리면 안 됨.
// 여기서는 start를 직접 바꿔 「실행 시간」이 유예 기간을 넘게 함.
func ageStopper(s *idleStopper, d time.Duration) {
	s.mu.Lock()
	s.start = time.Now().Add(-d)
	s.mu.Unlock()
}

// 연속 되써 넣기 없음이 문턱에 닿으면 반드시 마무리를 요구해야 함.
func TestIdleStopFiresAfterNoWrites(t *testing.T) {
	fw := &fakeWrites{}
	s := newIdleStopper(fw.get)
	ageStopper(s, time.Hour) // 시작 유예 기간을 넘김

	// 앞 두 라운드: 아직 문턱 전.
	for i := 0; i < idleStopRounds-1; i++ {
		if prevent, _ := s.check(); prevent {
			t.Fatalf("第 %d 轮就要求收场了（阈值 %d 未到）", i+1, idleStopRounds)
		}
	}
	prevent, reason := s.check()
	if !prevent {
		t.Fatalf("连续 %d 轮无写回后应要求收场", idleStopRounds)
	}
	if !strings.Contains(reason, "기록 없음") {
		t.Errorf("收场原因应说明无写回: %q", reason)
	}
}

// 되써 넣기가 있으면 카운트를 0으로 — 계속 산출하는 worker는 절대 마무리하면 안 됨.
// 「깊이 우선에 영향 없음」 설계의 핵심.
func TestIdleStopResetsOnWrite(t *testing.T) {
	fw := &fakeWrites{}
	s := newIdleStopper(fw.get)
	ageStopper(s, time.Hour)

	// 연속 두 라운드 되써 넣기 없음.
	s.check()
	s.check()
	// 셋째 라운드에 되써 넣기 → 카운트 0.
	fw.addFacts(1)
	if prevent, _ := s.check(); prevent {
		t.Fatal("有写回时不该要求收场")
	}
	// 다시 연속 idleStopRounds 라운드여야 마무리.
	for i := 0; i < idleStopRounds-1; i++ {
		if prevent, _ := s.check(); prevent {
			t.Fatalf("写回后计数应归零，第 %d 轮就收了", i+1)
		}
	}
	if prevent, _ := s.check(); !prevent {
		t.Fatal("再次连续无写回到阈值后应要求收场")
	}
}

// 시작 유예 기간 안에는 마무리 안 함 — worker의 첫 몇 라운드는 준비 작업일 수 있음.
func TestIdleStopHasGracePeriod(t *testing.T) {
	fw := &fakeWrites{}
	s := newIdleStopper(fw.get)
	// 막 시작(start = now), 유예 기간 안 지남.
	for i := 0; i < idleStopRounds+3; i++ {
		if prevent, _ := s.check(); prevent {
			t.Fatalf("起跑宽限期内不该收场（第 %d 轮）", i+1)
		}
	}
}

// 첫 발동은 「모델에게 되써 넣으라고 알림」이며 바로 종료가 아님 —
// 바로 종료하면 모델 손에 있는 「찾았지만 아직 안 쓴」 것이 전부 버려짐.
func TestIdleStopNudgesBeforeStopping(t *testing.T) {
	fw := &fakeWrites{}
	inner := &spyHook{}
	h := wrapIdleStop(inner, fw.get, nil)
	ageStopper(h.stop, time.Hour)

	ctx := context.Background()
	// 문턱에 닿는 라운드까지 실행: 이 호출은 prevent가 아닌 blocking(알림)을 반환.
	// 문턱은 idleStopRounds번째 라운드라 앞 idleStopRounds-1 라운드는 발동 안 함.
	var prevent bool
	var blocking []string
	for i := 0; i < idleStopRounds; i++ {
		prevent, blocking, _ = h.Stop(ctx, nil)
		if i < idleStopRounds-1 && (prevent || len(blocking) > 0) {
			t.Fatalf("第 %d 轮不该触发（阈值 %d）", i+1, idleStopRounds)
		}
	}
	if prevent {
		t.Fatal("第一次触发应先提示模型写回，不该直接终止")
	}
	if len(blocking) == 0 {
		t.Fatal("应返回一条 blocking 提示")
	}
	if !strings.Contains(blocking[0], "기록") {
		t.Errorf("提示语应说明要写回: %q", blocking[0])
	}
	// 알림 뒤에도 안 멈춤: 되써 넣을 기회를 idleStopPreventRounds-idleStopRounds 라운드 더 주고
	// prevent 라운드에야 진짜 마무리(v0.4.62: 「알림 후 즉시 종료」도 무한 block도 아님).
	p := false
	var msg string
	for i := 0; i < idleStopPreventRounds-idleStopRounds; i++ {
		p, _, msg = h.Stop(ctx, nil)
	}
	if !p {
		t.Fatalf("到 prevent 轮(%d)应真的终止", idleStopPreventRounds)
	}
	if msg == "" {
		t.Error("终止时应带收场原因")
	}
}

// 알림 뒤 모델이 정말 되써 넣음 → 더는 마무리하면 안 됨(모델이 정상 마무리 중).
func TestIdleStopStopsNudgingAfterWrite(t *testing.T) {
	fw := &fakeWrites{}
	h := wrapIdleStop(nil, fw.get, nil)
	ageStopper(h.stop, time.Hour)

	ctx := context.Background()
	var prevent bool
	var blocking []string
	for i := 0; i < idleStopRounds; i++ {
		prevent, blocking, _ = h.Stop(ctx, nil)
	}
	if prevent || len(blocking) == 0 {
		t.Fatal("第一次触发应是提示")
	}
	// 모델이 알림에 응해 결과를 되써 넣음.
	fw.addFacts(1)
	prevent, _, _ = h.Stop(ctx, nil)
	if prevent {
		t.Fatal("模型写回后不该再收场")
	}
}

// inner(차단 관제)가 멈추라면 반드시 멈춰야 함 — idle-stop이 관제 결정을 덮으면 안 됨.
func TestIdleStopRespectsInnerStop(t *testing.T) {
	// spyHook.Stop은 항상 false를 반환(호출 횟수만 셈)하므로 여기서는 실제로
	// 멈추라고 하는 inner를 씀.
	inner := &blockingHook{prevent: true, msg: "平台管控拦截"}
	fw := &fakeWrites{}
	h := wrapIdleStop(inner, fw.get, nil)
	ageStopper(h.stop, time.Hour)

	prevent, _, msg := h.Stop(context.Background(), nil)
	if !prevent {
		t.Fatal("inner 的停止决定必须透传")
	}
	if msg != "平台管控拦截" {
		t.Errorf("inner 的消息应透传: %q", msg)
	}
	if inner.stopCalls != 1 {
		t.Errorf("inner 应被调用一次,实际 %d", inner.stopCalls)
	}
}

// blockingHook은 미리 정한 대로 반환하는 hook(안쪽의 중단 결정 전달을 검증).
type blockingHook struct {
	prevent   bool
	msg       string
	stopCalls int
}

func (b *blockingHook) PreToolUse(context.Context, string, []byte) (bool, string, []byte) {
	return false, "", nil
}
func (b *blockingHook) PostToolUse(context.Context, string, []byte, []byte, bool) {}
func (b *blockingHook) Stop(context.Context, []llm.Message) (bool, []string, string) {
	b.stopCalls++
	return b.prevent, nil, b.msg
}

// inner가 「계속」이면 idle-stop 판단은 여전히 유효(두 계층 독립).
func TestIdleStopAppliesWhenInnerAllows(t *testing.T) {
	inner := &spyHook{}
	fw := &fakeWrites{}
	h := wrapIdleStop(inner, fw.get, nil)
	ageStopper(h.stop, time.Hour)

	ctx := context.Background()
	var prevent bool
	var blocking []string
	for i := 0; i < idleStopRounds; i++ {
		prevent, blocking, _ = h.Stop(ctx, nil)
	}
	if prevent {
		t.Fatal("第一次触发应是提示")
	}
	if len(blocking) == 0 {
		t.Fatal("应有 blocking 提示")
	}
}

// 도구 호출은 그대로 inner에 전달돼야 함 — idle-stop은 우회 경로라 차단에 영향 주면 안 됨.
func TestIdleStopForwardsToolHooks(t *testing.T) {
	inner := &spyHook{}
	fw := &fakeWrites{}
	h := wrapIdleStop(inner, fw.get, nil)
	ctx := context.Background()

	h.PreToolUse(ctx, "Bash", []byte(`{"command":"ls"}`))
	h.PostToolUse(ctx, "Bash", []byte(`{}`), []byte("ok"), false)

	if inner.preCalls != 1 || inner.postCalls != 1 {
		t.Fatalf("工具事件未透传: pre=%d post=%d", inner.preCalls, inner.postCalls)
	}
}

// 되써 넣기 함수가 nil이어도 panic하면 안 됨(방어적: ToolSet은 항상 있지만 의존하지 말 것).
func TestIdleStopNilWritesSafe(t *testing.T) {
	s := newIdleStopper(nil)
	ageStopper(s, time.Hour)
	for i := 0; i < idleStopRounds; i++ {
		s.check()
	}
	if prevent, _ := s.check(); !prevent {
		t.Fatal("nil 写回源时也应能判定收场")
	}
}

// 마무리 원인은 「연속 몇 라운드 되써 넣기 없음」을 분명히 써야 함 — planner가 이로써
// 「벽시계에 잘림」과 「이 방향 자체에 건질 게 없음」을 구분하며 이 둘은 의사결정에서 정반대.
func TestIdleStopReasonExplainsWhy(t *testing.T) {
	fw := &fakeWrites{}
	s := newIdleStopper(fw.get)
	ageStopper(s, time.Hour)
	for i := 0; i < idleStopRounds; i++ {
		s.check()
	}
	_, reason := s.check()
	for _, want := range []string{"연속", "기록 없음", "산출률"} {
		if !strings.Contains(reason, want) {
			t.Errorf("收场原因缺少 %q: %q", want, reason)
		}
	}
}

// idleStopMessage는 세 가지를 분명히 해야 함: 왜 멈추는지, 무엇을 할지, 무엇을 하지 말지.
// 표현이 모델 행동에 직접 영향: 「예산 소진으로 종료」라고 하면 모델이 벌 받는다고 여겨
// 검증 안 한 추측까지 결론으로 쓰는 경향이 생김.
func TestIdleStopMessageContent(t *testing.T) {
	for _, want := range []string{"기록", "insert_assets", "record_fact", "save_evidence", "부정적 결과", "마세요"} {
		if !strings.Contains(idleStopMessage, want) {
			t.Errorf("收场提示缺少 %q: %s", want, idleStopMessage)
		}
	}
}

// 안내 문구에 「예산 소진」류 표현이 있으면 안 됨 — 모델이 벌 받는다고 오해해
// 검증 안 한 추측까지 결론으로 쓰게 됨.
func TestIdleStopMessageDoesNotSayBudget(t *testing.T) {
	for _, bad := range []string{"预算耗尽", "被终止", "超时"} {
		if strings.Contains(idleStopMessage, bad) {
			t.Errorf("收场提示不应含 %q: %s", bad, idleStopMessage)
		}
	}
}

// idleStopHooks가 harness.HookRunner 인터페이스를 만족하는지 확인.
var _ = func(h *idleStopHooks) harness.HookRunner { return h }

// v0.4.62(issue #2): 알림 후에도 되써 넣기가 없으면 prevent 라운드에서 run context를 cancel해야 함 —
// 도구 호출만 block하면 모델이 라운드마다 hook과 논쟁하며 token을 태움(운영 실측 단일 의도가
// 「연속 20라운드」까지 막혔고 journal에 마무리 로그 2583건).
func TestIdleStopCancelsRunAfterPreventRounds(t *testing.T) {
	fw := &fakeWrites{}

	var cancelled []error
	h := wrapIdleStop(nil, fw.get, func(string) {}, func(err error) { cancelled = append(cancelled, err) })
	ageStopper(h.stop, time.Hour) // 시작 유예 기간을 넘김(age는 hooks가 실제 쓰는 stopper에 적용해야 함)

	// nudge 라운드까지 진행(rounds==idleStopRounds): 첫 PreToolUse는 block하고 알려야 함.
	for i := 0; i < idleStopRounds; i++ {
		h.PostToolUse(context.Background(), "Bash", nil, nil, false)
	}
	block, msg, _ := h.PreToolUse(context.Background(), "Bash", nil)
	if !block || !strings.Contains(msg, "기록") {
		t.Fatalf("nudge 轮应提示写回: block=%v msg=%q", block, msg)
	}
	if len(cancelled) != 0 {
		t.Fatalf("nudge 轮不应 cancel")
	}

	// 알림 후 되써 넣기 없이 prevent 라운드까지 진행: cancel(AbortIdleStop)해야 함.
	for i := idleStopRounds; i < idleStopPreventRounds; i++ {
		h.PostToolUse(context.Background(), "Bash", nil, nil, false)
	}
	_, _, _ = h.PreToolUse(context.Background(), "Bash", nil)
	if len(cancelled) == 0 {
		t.Fatalf("到 prevent 轮(%d)应 cancel run context", idleStopPreventRounds)
	}
	if !errors.Is(cancelled[0], AbortIdleStop) {
		t.Fatalf("cancel cause 应为 AbortIdleStop，实际 %v", cancelled[0])
	}
}

// 알림 후 되써 넣기 → 카운트 초기화, 더는 cancel 안 함(모델에게 되써 넣을 기회를 남김).
func TestIdleStopWriteAfterNudgeResets(t *testing.T) {
	fw := &fakeWrites{}
	s := newIdleStopper(fw.get)
	ageStopper(s, time.Hour)

	var cancelled []error
	h := wrapIdleStop(nil, fw.get, func(string) {}, func(err error) { cancelled = append(cancelled, err) })

	for i := 0; i < idleStopRounds-1; i++ {
		h.PostToolUse(context.Background(), "Bash", nil, nil, false)
	}
	h.PreToolUse(context.Background(), "Bash", nil) // nudge
	fw.addFacts(1)                                  // 모델이 되써 넣음
	h.PostToolUse(context.Background(), "record_fact", nil, nil, false)
	// 여러 라운드를 더 진행해도 cancel하면 안 됨(카운트 초기화됨).
	for i := 0; i < idleStopPreventRounds+2; i++ {
		h.PostToolUse(context.Background(), "Bash", nil, nil, false)
	}
	if len(cancelled) != 0 {
		t.Fatalf("写回后不应再 cancel: %v", cancelled)
	}
}
