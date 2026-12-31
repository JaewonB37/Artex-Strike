package server

import (
	"testing"
	"time"

	"github.com/JaewonB37/Artex-Strike/db"
)

// v0.4.28 중복 호출 탐지(PentAGI 메커니즘 자체 개발): 같은 도구+같은 입력이 연속 ≥3번이면 차단,
// 같은 건은 최대 2번 막은 뒤 대비로 통과. 입력이 바뀌면 즉시 초기화.
func TestRepeatTracker(t *testing.T) {
	rt := newRepeatTracker()
	in := []byte(`{"url": "https://a.example.com/x"}`)

	if _, block := rt.observe("http_probe", in); block {
		t.Fatal("1st identical call must pass")
	}
	if _, block := rt.observe("http_probe", in); block {
		t.Fatal("2nd identical call must pass")
	}
	if _, block := rt.observe("http_probe", in); !block {
		t.Fatal("3rd identical call must be blocked")
	}
	if _, block := rt.observe("http_probe", in); !block {
		t.Fatal("4th identical call must be blocked (2nd block)")
	}
	if _, block := rt.observe("http_probe", in); block {
		t.Fatal("5th identical call must pass after block cap (avoid livelock)")
	}
	// 입력 변화 → 초기화.
	if _, block := rt.observe("http_probe", []byte(`{"url": "https://b.example.com/y"}`)); block {
		t.Fatal("changed input must reset and pass")
	}
	// 도구 이름이 바뀌어도 초기화.
	if _, block := rt.observe("list_assets", []byte(`{"url": "https://b.example.com/y"}`)); block {
		t.Fatal("different tool must reset and pass")
	}
}

// 공백 차이로 중복 판정을 피하면 안 됨(JSON 정규화).
func TestRepeatTrackerWhitespaceInsensitive(t *testing.T) {
	rt := newRepeatTracker()
	rt.observe("Bash", []byte(`{"command":"id"}`))
	rt.observe("Bash", []byte(`{ "command" : "id" }`))
	if _, block := rt.observe("Bash", []byte("{\n  \"command\": \"id\"\n}")); !block {
		t.Fatal("whitespace-only differences must count as identical")
	}
}

// v0.4.28 의도 소프트 예산: usage 누적 도달 시 한 번만 알림. 미도달은 방해 안 함. 비활성이면 무효.
func TestIntentBudgetWatcher(t *testing.T) {
	in := 700
	out := 200

	var msgs []string
	steer := func(m string) error { msgs = append(msgs, m); return nil }
	w := intentBudgetWatcher(intentBudgetConfig{Enabled: true, Tokens: 1000}, steer, "test", time.Now(), nil)
	if w == nil {
		t.Fatal("watcher must be non-nil when enabled")
	}
	// 미도달 usage는 발동 안 함.
	w(db.Activity{Kind: "usage", InputTokens: &in, OutputTokens: &out})
	if len(msgs) != 0 {
		t.Fatalf("below budget must not steer, got %v", msgs)
	}
	// 도달하면 한 번 발동.
	in2 := 1200
	w(db.Activity{Kind: "usage", InputTokens: &in2, OutputTokens: &out})
	if len(msgs) != 1 {
		t.Fatalf("crossing budget must steer once, got %d", len(msgs))
	}
	// 이후 usage는 다시 알리지 않음.
	in3 := 1500
	w(db.Activity{Kind: "usage", InputTokens: &in3, OutputTokens: &out})
	if len(msgs) != 1 {
		t.Fatalf("must steer only once per intent, got %d", len(msgs))
	}
	// usage 아닌 활동은 영향 없음.
	w(db.Activity{Kind: "tool_use"})

	// 끄면 watcher를 안 만듦.
	if intentBudgetWatcher(intentBudgetConfig{Enabled: false, Tokens: 1000}, steer, "test", time.Now(), nil) != nil {
		t.Fatal("disabled budget must return nil watcher")
	}
}

// 설정 읽기 실패 때는 기본값, 예산이 치명적 장애가 되면 절대 안 됨.
func TestIntentBudgetDefaults(t *testing.T) {
	c := intentBudgetFromPG(nil)
	if !c.Enabled || c.Tokens != defaultIntentBudgetTokens {
		t.Fatalf("nil pg must yield defaults, got %+v", c)
	}
}
