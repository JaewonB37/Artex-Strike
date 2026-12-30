package llmpresets

import (
	"strings"
	"testing"
)

// 사전 설정 목록 완전성: 12개, id 유일, 형식 열거 합법, 사용자 정의 중계 base_url은 비움.
func TestPresetsWellFormed(t *testing.T) {
	all := All()
	if len(all) != 33 {
		t.Fatalf("프리셋 개수 = %d, 기대값 33", len(all))
	}
	seen := map[string]bool{}
	for _, p := range all {
		if seen[p.ID] {
			t.Fatalf("预设 id 重复: %s", p.ID)
		}
		seen[p.ID] = true
		switch p.Format {
		case "openai", "anthropic", "openai-responses":
		default:
			t.Fatalf("预设 %s format 非法: %q", p.ID, p.Format)
		}
		switch p.Category {
		case "official", "aggregate", "relay", "local", "custom":
		default:
			t.Fatalf("预设 %s category 非法: %q", p.ID, p.Category)
		}
	}
	if _, ok := seen["custom-relay"]; !ok {
		t.Fatal("缺 custom-relay 模板")
	}
	if _, ok := seen["mlx"]; !ok {
		t.Fatal("mlx 프리셋이 누락됨")
	}
	if _, ok := seen["opencode-zen"]; !ok {
		t.Fatal("缺 opencode-zen 预设")
	}
	if _, ok := seen["opencode-go"]; !ok {
		t.Fatal("缺 opencode-go 预设（与 Zen 标准网关是两个不同端点，必须分开）")
	}
	custom, _ := Get("custom-relay")
	if custom.BaseURL != "" {
		t.Fatalf("自定义中转 base_url 应留空，得 %q", custom.BaseURL)
	}
	// go/zen 구분(공식 문서 확인): Go=단일 입구 Anthropic 프로토콜. Zen=모델별 프로토콜 분리 표준 게이트웨이
	goP, ok := Get("opencode-go")
	if !ok || goP.Format != "anthropic" || !strings.Contains(goP.BaseURL, "opencode.ai/zen/go") {
		t.Fatalf("opencode-go 预设与实际用法不符: %+v", goP)
	}
	if !strings.Contains(goP.Note, "x-opencode-session") {
		t.Fatal("opencode-go 预设必须提示 session 头（实测缺它报 MissingSessionID）")
	}
	zenP, _ := Get("opencode-zen")
	if zenP.Format != "openai" || !strings.Contains(zenP.BaseURL, "opencode.ai/zen/v1") {
		t.Fatalf("opencode-zen 预设不符: %+v", zenP)
	}
}

// 메타데이터 추론: 정확 / 날짜 접미 접두 / 업체 접두 / 사전 설정 대비 / 미적중.
func TestLookupMeta(t *testing.T) {
	cases := []struct {
		model  string
		wantK  int
		source string
	}{
		{"deepseek-v4.1-flash", 1024, SourceMeta},      // OpenCode Zen 공식 실측 1M
		{"DeepSeek-V4.1-Flash", 1024, SourceMeta},      // 대소문자 무시
		{"claude-opus-4-8-20261101", 200, SourceMeta},  // 날짜 접미 접두 적중
		{"anthropic/claude-opus-4-5", 200, SourceMeta}, // 업체 접두 벗김
		{"gpt-4o", 128, SourceMeta},
	}
	for _, c := range cases {
		e, src := LookupMeta(c.model)
		if e.ContextK != c.wantK || src != c.source {
			t.Fatalf("LookupMeta(%q) = %dK/%s，期望 %dK/%s", c.model, e.ContextK, src, c.wantK, c.source)
		}
	}
	if _, src := LookupMeta("totally-unknown-model-xyz"); src != SourceNone {
		t.Fatalf("未知模型应 none，得 %s", src)
	}
	if e, _ := LookupMeta(""); e.ContextK != 0 {
		t.Fatal("空模型名应零值")
	}
	// 내장 스냅샷에는 없고 사전 설정에는 있는 모델 → preset 출처
	if _, src := LookupMeta("nvidia/nemotron-3-ultra-550b-a55b:free"); src == SourceMeta {
		t.Fatalf("快照外模型不应来自 meta")
	}
}
