package agent

import (
	"strings"
	"testing"
)

// v0.4.37부터 활동 로그의 명령 요약은 원문 유지(1차 증거는 추적 가능해야 해 마스킹 안 함).
func TestCmdHeadKeepsPlaintext(t *testing.T) {
	cases := []struct {
		in      string
		wantHas string
	}{
		{"sshpass -p 'dolphin!@#' ssh root@10.0.0.1", "dolphin!@#"},
		{"mysql -uroot -p'S3cret!' -h127.0.0.1", "S3cret!"},
		{"curl -H 'Authorization: Bearer abc123XYZ' http://x", "abc123XYZ"},
	}
	for _, c := range cases {
		got := cmdHead(c.in)
		if !strings.Contains(got, c.wantHas) {
			t.Errorf("命令原文被改写: in=%q got=%q want含 %q", c.in, got, c.wantHas)
		}
	}
}

// 요약은 첫 줄만 취하고 길이를 제한해 여러 줄 스크립트가 통째로 활동 흐름에 안 들어감.
func TestCmdHeadFirstLineAndTruncate(t *testing.T) {
	got := cmdHead("echo one\necho two")
	if strings.Contains(got, "echo two") || !strings.Contains(got, "echo one") {
		t.Fatalf("cmdHead must keep only first line, got %q", got)
	}
	long := strings.Repeat("A", 200)
	got = cmdHead(long)
	if !strings.HasSuffix(got, "…") || len([]rune(got)) > 97 {
		t.Fatalf("cmdHead must truncate with ellipsis, got len=%d", len([]rune(got)))
	}
}
