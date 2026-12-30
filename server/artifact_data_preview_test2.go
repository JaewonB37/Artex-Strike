package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 큰 파일은 앞 20MB만 읽는다(truncated는 상위가 TotalRows와 함께 판단, 여기서는 안 터지는지 검증).
func TestParseLargeTextHead(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "big.log")
	f, _ := os.Create(p)
	line := strings.Repeat("x", 200) + "\n"
	for i := 0; i < dataPreviewMaxLines*3; i++ {
		_, _ = f.WriteString(line)
	}
	f.Close()
	b, _ := os.ReadFile(p)
	r := parseTextPreview(string(b))
	if !r.Truncated || r.TotalRows != dataPreviewMaxLines*3 {
		t.Fatalf("meta=%+v", r)
	}
}
