package agent

import (
	"context"
	"strings"
	"testing"
	"time"
)

// prevent 상태에서 읽기 전용 컨텍스트 도구는 통과(Kali 증거: 약 150번의 정리성 조회가 맹목 차단 —
// 「연속 되써 넣기 없음」 마무리의 본뜻은 모델에게 되써 넣으라고 압박하는 것이지 눈 감고 마무리하라는 게 아님),
// 탐지/실행류 도구는 계속 차단. 되써 넣기류는 그대로 통과.
func newPreventStateHooks(t *testing.T) *idleStopHooks {
	t.Helper()
	fw := &fakeWrites{}
	inner := &spyHook{}
	h := wrapIdleStop(inner, fw.get, nil)
	ageStopper(h.stop, time.Hour)
	ctx := context.Background()
	// 알림 라운드와 prevent 문턱을 통과: 이제 peek()는 prevent 상태.
	for i := 0; i < idleStopPreventRounds; i++ {
		h.Stop(ctx, nil)
	}
	return h
}

func TestIdleStopPreventAllowsReadonlyTools(t *testing.T) {
	h := newPreventStateHooks(t)
	for _, name := range []string{
		"list_facts", "node_detail", "get_worker_trace", "list_findings",
		"traffic_get", "list_assets", "graph_overview", "search_tools",
	} {
		innerBefore := h.inner.(*spyHook).preCalls
		block, msg, _ := h.PreToolUse(t.Context(), name, nil)
		if block {
			t.Fatalf("prevent 态不应拦截只读工具 %s: %s", name, msg)
		}
		if h.inner.(*spyHook).preCalls == innerBefore {
			t.Fatalf("只读工具 %s 应继续走 guard 管控链", name)
		}
	}
}

func TestIdleStopPreventStillBlocksProbeTools(t *testing.T) {
	h := newPreventStateHooks(t)
	for _, name := range []string{"Bash", "http_request", "session_login", "scan_with_nuclei", "run_script"} {
		block, msg, _ := h.PreToolUse(t.Context(), name, nil)
		if !block {
			t.Fatalf("prevent 态应继续拦截探测/执行工具 %s", name)
		}
		if !strings.Contains(msg, "기록") {
			t.Fatalf("%s 的拦截提示应引导写回: %q", name, msg)
		}
	}
}

func TestIdleStopPreventAllowsWriteTools(t *testing.T) {
	h := newPreventStateHooks(t)
	for _, name := range []string{"record_fact", "report_finding", "insert_assets", "save_evidence"} {
		if block, _, _ := h.PreToolUse(t.Context(), name, nil); block {
			t.Fatalf("prevent 态不应拦截写回工具 %s", name)
		}
	}
}

// 읽기 전용 통과가 헛돌기 판정을 바꾸지 않음: PostToolUse는 정상으로 라운드를 올리고 preventRounds에 닿으면 여전히 강제 마무리.
func TestIdleStopPreventReadonlyDoesNotStallStop(t *testing.T) {
	fw := &fakeWrites{}
	inner := &spyHook{}
	h := wrapIdleStop(inner, fw.get, nil)
	ageStopper(h.stop, time.Hour)
	ctx := context.Background()
	for i := 0; i < idleStopPreventRounds; i++ {
		h.Stop(ctx, nil)
	}
	// prevent 상태에서 읽기 전용 도구를 반복: 라운드는 정상 진행(PostToolUse advance).
	for i := 0; i < 5; i++ {
		if block, _, _ := h.PreToolUse(t.Context(), "list_facts", nil); block {
			t.Fatalf("只读工具不应被拦")
		}
		h.PostToolUse(ctx, "list_facts", nil, nil, false)
	}
	// 최종적으로는 강제 마무리에 이르러야 함(cancel 경로는 wrapIdleStop의 cancel=nil로 차단으로 퇴화).
	block, msg, _ := h.PreToolUse(t.Context(), "Bash", nil)
	if !block {
		t.Fatal("prevent 深化后 Bash 仍应被拦")
	}
	if !strings.Contains(msg, "마무리") {
		t.Fatalf("深化提示应说明本轮结束: %q", msg)
	}
}
