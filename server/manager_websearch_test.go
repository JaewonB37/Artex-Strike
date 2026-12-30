package server

import "testing"

// 독립 DeepSeek 검색 자격 증명이 활성 LLM 설정보다 우선. 네이티브 검색 API는 모델 안 씀.
func TestDeepSeekSearchCredsPrefersIndependentConfig(t *testing.T) {
	m := &Manager{webSearchBaseURL: "https://api.deepseek.com/anthropic", webSearchAPIKey: "sk-test", webSearchModel: "deepseek-flash"}
	base, key, model := m.deepSeekSearchCreds()
	if base != "https://api.deepseek.com/anthropic" || key != "sk-test" || model != "" {
		t.Fatalf("independent creds not used correctly: %q %q %q", base, key, model)
	}
	// Key만 있으면 공식 루트 주소를 쓰며 활성 설정에 의존 안 함.
	m = &Manager{webSearchAPIKey: "sk-test"}
	if base, key, _ := m.deepSeekSearchCreds(); base != deepSeekOfficialBaseURL || key != "sk-test" {
		t.Fatalf("key-only config should use the official root, got %q %q", base, key)
	}
	// base는 있고 key가 비면 → 미설정으로 보고 활성 설정으로 폴백(nil pg → 비어 있음).
	m = &Manager{webSearchBaseURL: "https://api.deepseek.com/anthropic"}
	if base, key, model := m.deepSeekSearchCreds(); base != "" || key != "" || model != "" {
		t.Fatalf("half-configured independent creds must fall back, got %q %q %q", base, key, model)
	}
	// 공식 평문 엔드포인트는 Bearer로 Key를 보내므로 거부해야 함.
	m = &Manager{webSearchBaseURL: "http://api.deepseek.com", webSearchAPIKey: "sk-test"}
	if base, key, _ := m.deepSeekSearchCreds(); base != "" || key != "" {
		t.Fatalf("plaintext official base must not be used, got %q %q", base, key)
	}
}

func TestDeepSeekBaseUsable(t *testing.T) {
	cases := []struct {
		base string
		want bool
	}{
		{"https://api.deepseek.com", true},
		{"https://api.deepseek.com/anthropic", true},
		{"http://api.deepseek.com", false},
		{"ftp://api.deepseek.com", false},
		{"", false},
		{"api.deepseek.com", true}, // 맨 도메인은 https로 정규화, 설정 페이지 미리보기와 일치
		{"https://gw.example.com", true},
		{"http://gw.example.com/ds", true}, // 명시 선택한 내부 게이트웨이는 평문 허용
	}
	for _, tc := range cases {
		if got := deepSeekBaseUsable(tc.base); got != tc.want {
			t.Errorf("deepSeekBaseUsable(%q) = %v, want %v", tc.base, got, tc.want)
		}
	}
}

// 쓸 자격 증명이 없으면 SDK가 세션 조립 단계에서 실패하게 두지 말고 도구를 바로 끔.
func TestWebSearchOptsDisablesDeepSeekWithoutUsableCreds(t *testing.T) {
	m := &Manager{webSearchOn: true, webSearchBackend: "deepseek"}
	if opts := m.WebSearchOpts(); opts.Enabled {
		t.Fatalf("deepseek without a key should be disabled: %+v", opts)
	}
	m = &Manager{webSearchOn: true, webSearchBackend: "deepseek", webSearchBaseURL: "http://api.deepseek.com", webSearchAPIKey: "sk-test"}
	if opts := m.WebSearchOpts(); opts.Enabled {
		t.Fatalf("deepseek with a plaintext official base should be disabled: %+v", opts)
	}
	m = &Manager{webSearchOn: true, webSearchBackend: "deepseek", webSearchAPIKey: "sk-test"}
	if opts := m.WebSearchOpts(); !opts.Enabled || opts.DeepSeekAPIKey != "sk-test" || opts.DeepSeekBaseURL != deepSeekOfficialBaseURL {
		t.Fatalf("usable independent creds should stay enabled: %+v", opts)
	}
}
