package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestClipPayloadStringsTruncatesLongStrings(t *testing.T) {
	big := strings.Repeat("A", payloadClipMaxBytes + 5000)
	raw, _ := json.Marshal(map[string]any{
		"id":      42,
		"evidence": big,
		"nested":  []any{"short", map[string]any{"detail": big}},
		"ok":      "fine",
	})
	out, changed := clipPayloadStrings(raw, payloadClipMaxBytes)
	if !changed {
		t.Fatal("expected changed=true")
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("out json: %v", err)
	}
	ev, _ := m["evidence"].(string)
	if len(ev) > payloadClipMaxBytes+200 || !strings.Contains(ev, "잘림") {
		t.Fatalf("evidence not clipped: len=%d tail=%q", len(ev), ev[max(0, len(ev)-60):])
	}
	nested := m["nested"].([]any)[1].(map[string]any)["detail"].(string)
	if !strings.Contains(nested, "잘림") {
		t.Fatal("nested detail not clipped")
	}
	if m["ok"] != "fine" || int(m["id"].(float64)) != 42 {
		t.Fatalf("short fields damaged: ok=%v id=%v", m["ok"], m["id"])
	}
}

func TestClipPayloadStringsNoopKeepsBytes(t *testing.T) {
	raw := json.RawMessage(`{"id":1,"text":"短文本","arr":[1,2,3]}`)
	out, changed := clipPayloadStrings(raw, payloadClipMaxBytes)
	if changed || string(out) != string(raw) {
		t.Fatalf("noop must keep original bytes, changed=%v", changed)
	}
}

func TestClipPayloadStringsRuneSafe(t *testing.T) {
	// 중국어 글자는 3바이트: 문턱이 다중 바이트 중간에 떨어져도 불법 UTF-8을 자르면 안 됨
	big := strings.Repeat("漏", 4000) // 12000 bytes > 6KB
	raw, _ := json.Marshal(map[string]any{"e": big})
	out, changed := clipPayloadStrings(raw, payloadClipMaxBytes)
	if !changed {
		t.Fatal("expected clip")
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("clipped output must stay valid JSON/UTF-8: %v", err)
	}
}
