package server

import (
	"strings"
	"testing"
)

// DB CHECK 제약의 사전 검증. 회귀 배경: 계약 순찰에서
// POST /api/llm/profiles와 POST /api/mcp가 format/transport 불법 때
// 500 + SQLSTATE 23514(DB 제약 오류가 사용자에게 그대로)를 내고 POST
// /api/llm/profiles/active도 profile이 없을 때 500.
// 셋 모두 4xx여야 함: 호출 측이 「서버 내부 오류」가 아니라 이것으로 요청을 바로잡을 수 있어야.

func TestCheckEnumRejectsInvalidValues(t *testing.T) {
	if msg := checkEnum("format", "openai", validLLMProfileFormats); msg != "" {
		t.Fatalf("valid format rejected: %s", msg)
	}
	if msg := checkEnum("format", "gemini", validLLMProfileFormats); msg == "" {
		t.Fatal("invalid format accepted")
	} else if !strings.Contains(msg, "format") || !strings.Contains(msg, "gemini") {
		t.Fatalf("error message should name the field and the value: %s", msg)
	}
	if msg := checkEnum("format", "", validLLMProfileFormats); msg == "" {
		t.Fatal("empty format accepted")
	}
	if msg := checkEnum("transport", "sse", validMCPTransports); msg != "" {
		t.Fatalf("valid transport rejected: %s", msg)
	}
	if msg := checkEnum("transport", "grpc", validMCPTransports); msg == "" {
		t.Fatal("invalid transport accepted")
	}
}

// 합법 값 집합은 db/schema.sql의 CHECK와 일치해야 함. 아니면 사전 검증이 DB가
// 여전히 거부하는 값을 통과시켜(다시 500).
func TestValidSetsMatchSchemaConstraints(t *testing.T) {
	for _, f := range []string{"openai", "anthropic", "openai-responses"} {
		if !validLLMProfileFormats[f] {
			t.Errorf("format %q must be accepted (schema CHECK allows it)", f)
		}
	}
	if len(validLLMProfileFormats) != 3 {
		t.Errorf("format set size = %d, want 3", len(validLLMProfileFormats))
	}
	for _, tr := range []string{"stdio", "http", "sse"} {
		if !validMCPTransports[tr] {
			t.Errorf("transport %q must be accepted (schema CHECK allows it)", tr)
		}
	}
	if len(validMCPTransports) != 3 {
		t.Errorf("transport set size = %d, want 3", len(validMCPTransports))
	}
}
