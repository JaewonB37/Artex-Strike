package mcphttp

import (
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

// MCP의 image content는 전에는 조용히 버려져(text만 이음) 스크린샷 도구가 "빈" 듯 보였음.
// 이제 그림은 image 블록으로 보존하고 텍스트 표시를 하나 더해 신뢰 불가 래퍼에 감쌀 텍스트가 있게.
func TestMCPResultBlocksKeepsImages(t *testing.T) {
	res := mcpResultBlocks(nil, []mcpContentBlock{
		{Type: "text", Text: "screenshot taken"},
		{Type: "image", Data: "iVBORw0KGgo=", MimeType: "image/png"},
	}, false)
	if res.IsError {
		t.Fatal("isError 应透传 false")
	}
	if len(res.Content) != 2 {
		t.Fatalf("期望文本 + 图片两块，得 %d", len(res.Content))
	}
	if res.Content[0].Type != llm.BlockText || !strings.Contains(res.Content[0].Text, "screenshot taken") {
		t.Fatalf("文本块丢失: %+v", res.Content[0])
	}
	if !strings.Contains(res.Content[0].Text, "도구가 이미지 1장 반환") {
		t.Fatalf("缺少图片计数标记: %q", res.Content[0].Text)
	}
	img := res.Content[1]
	if img.Type != llm.BlockImage || img.Source == nil || img.Source.MediaType != "image/png" {
		t.Fatalf("图片块不正确: %+v", img)
	}
	if img.Source.Data != "iVBORw0KGgo=" {
		t.Fatalf("base64 应原样保留，得 %q", img.Source.Data)
	}
}

// mimeType이 없으면 image/png로 대비. 빈 data는 생략 수에 기록.
func TestMCPResultBlocksDefaultsAndSkips(t *testing.T) {
	res := mcpResultBlocks(nil, []mcpContentBlock{
		{Type: "image", Data: "AAAA"},
		{Type: "image", Data: ""},
	}, false)
	if len(res.Content) != 2 {
		t.Fatalf("期望文本 + 1 张图片，得 %d", len(res.Content))
	}
	if res.Content[1].Source.MediaType != "image/png" {
		t.Fatalf("默认 media type = %q", res.Content[1].Source.MediaType)
	}
	if !strings.Contains(res.Content[0].Text, "그 외 1장") {
		t.Fatalf("应提示省略数量: %q", res.Content[0].Text)
	}
}

// 한 번에 최대 4장 보존. 초과분은 표시에 기록하며 텍스트는 영향 없음.
func TestMCPResultBlocksCapsImages(t *testing.T) {
	var content []mcpContentBlock
	for i := 0; i < 6; i++ {
		content = append(content, mcpContentBlock{Type: "image", Data: "AAAA", MimeType: "image/jpeg"})
	}
	res := mcpResultBlocks(nil, content, true)
	n := 0
	for _, b := range res.Content {
		if b.Type == llm.BlockImage {
			n++
		}
	}
	if n != mcpMaxImages {
		t.Fatalf("图片数 = %d，期望 %d", n, mcpMaxImages)
	}
	if !res.IsError {
		t.Fatal("isError 应透传 true")
	}
	if !strings.Contains(res.Content[0].Text, "그 외 2장") {
		t.Fatalf("应提示超限数量: %q", res.Content[0].Text)
	}
}
