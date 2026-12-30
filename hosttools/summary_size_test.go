package hosttools

import (
	"encoding/json"
	"strings"
	"testing"
)

// graph_overview의 용도 달린 도구 목록이 컨텍스트를 터뜨리면 안 됨 — 라운드마다 prompt에 들어감.
func TestSummaryStaysCompact(t *testing.T) {
	s := Summary()
	b, _ := json.Marshal(s)
	if len(b) > 4000 {
		t.Errorf("工具清单 %d 字节，太大会撑爆每轮 prompt", len(b))
	}
	// 항목마다 용도를 달아야 함(모델이 이 도구가 뭘 하는지 알아야 함)
	avail, _ := s["available"].([]string)
	withPurpose := 0
	for _, a := range avail {
		if strings.Contains(a, ": ") {
			withPurpose++
		}
	}
	if len(avail) > 0 && withPurpose < len(avail) {
		t.Errorf("只有 %d/%d 项带用途", withPurpose, len(avail))
	}
	t.Logf("available=%d missing=%d bytes=%d", len(avail), len(s["missing"].([]string)), len(b))
}
