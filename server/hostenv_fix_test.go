package server

import (
	"strings"
	"testing"

	"github.com/JaewonB37/Artex-Strike/db"
)

// TestHostFixFirstMessage: 첫 메시지는 수리 규율과 누락 목록을 모두 담아야 함 — 모델은 이것을 받은
// 뒤에야 무엇을 설치할지 정함.
func TestHostFixFirstMessage(t *testing.T) {
	msg := hostFixFirstMessage()
	for _, want := range []string{"진단하고 복구하세요", "hostenv_inventory", "hostenv_install", "hostenv_job", "manual"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("first message missing %q:\n%s", want, msg)
		}
	}
}

// TestHostFixConversationIdempotent: 전역 hostfix 대화는 열 때마다 한 스레드 재사용
// （origin=hostenv, task_id NULL).
func TestHostFixConversationIdempotent(t *testing.T) {
	dsn, _, err := db.TestDSN()
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	c, err := d.FindOriginConversation(hostFixAgentKey, hostFixOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if c == nil {
		c, err = d.CreateOriginConversation(hostFixAgentKey, "AI 环境修复", nil, hostFixOrigin)
		if err != nil {
			t.Fatal(err)
		}
	}
	// 다시 조회/생성해도 같은 것을 재사용해야 함.
	got, err := d.FindOriginConversation(hostFixAgentKey, hostFixOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.ID != c.ID {
		t.Fatalf("ensure not idempotent: first=%d got=%v", c.ID, got)
	}
	if got.TaskID != nil {
		t.Fatalf("hostfix conversation must be task-less, got task %d", *got.TaskID)
	}
	if got.Origin != hostFixOrigin {
		t.Fatalf("origin=%q want %q", got.Origin, hostFixOrigin)
	}
	t.Cleanup(func() { _ = d.DeleteConversation(got.ID) })
}
