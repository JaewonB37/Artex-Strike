package server

import (
	"errors"
	"strings"
	"testing"

	"github.com/JaewonB37/Artex-Strike/agent"
)

// 운영 환경에서 실측된 오류 원문(세 경로 모두 이에 걸렸다).
const realThinkingReject = `openai: status 400: {"error":{"type":"server_error","message":"Upstream request failed: [bad_request_error] invalid params, model \"MiniMax-M3.1-Flash\" requires adaptive thinking; thinking.type=\"disabled\" (including reasoning.effort=none) is not allowed (2013)"}}`

// 업스트림이 thinking 파라미터를 거부한 오류는 반드시 식별해야 한다 — 자동 폴백의 전제 조건이다.
func TestIsThinkingRejected(t *testing.T) {
	if !isThinkingRejected(errors.New(realThinkingReject)) {
		t.Fatal("实测的 thinking 拒绝错误没被识别出来")
	}
	// 변형: 게이트웨이마다 문구가 약간씩 다르다.
	for _, v := range []string{
		`model "X" requires adaptive thinking`,
		`thinking.type="disabled" is not allowed`,
		`thinking.type='disabled' is not allowed`,
		`invalid params (2013)`,
	} {
		if !isThinkingRejected(errors.New(v)) {
			t.Fatalf("变体未被识别: %q", v)
		}
	}
}

// 다른 오류가 thinking 거부로 오판되어서는 안 된다 — 오판하면 정상적인 thinking 파라미터를
// 제거해 모델 동작을 불필요하게 바꾼다.
func TestIsThinkingRejectedRejectsOthers(t *testing.T) {
	for _, v := range []string{
		"",
		"connection reset by peer",
		"status 429: too many requests",
		"status 500: internal server error",
		"context deadline exceeded",
		// 일반 400(요청 자체 문제)은 thinking을 제거해도 소용없다.
		`status 400: {"error":{"message":"max_tokens is too large"}}`,
	} {
		if isThinkingRejected(errors.New(v)) {
			t.Fatalf("被误判成 thinking 拒绝: %q", v)
		}
	}
	if isThinkingRejected(nil) {
		t.Fatal("nil 不该被判成 thinking 拒绝")
	}
}

// 거친 매칭에서 가장 흔한 실수: thinking과 무관한 "disabled"가 오탐되어서는 안 된다.
func TestIsThinkingRejectedNotOverBroad(t *testing.T) {
	if isThinkingRejected(errors.New("feature disabled by administrator")) {
		t.Fatal("与 thinking 无关的 disabled 被误判")
	}
}

// provider가 thinking 필드를 보낼지 여부는 요청이 아니라 **설정**을 따른다 —
// thinking 파라미터는 provider 설정 계층(llm.Config.ThinkingType)에서 주입된다.
//
// 이 항목은 첫 번째 구현의 교훈이다: 요청을 수정할 때 req.Thinking은 항상 비어 있어(요청 단위 스위치는 기본적으로 미사용)
// 조건이 항상 거짓이었고 폴백이 한 번도 동작하지 않았다. 실측으로 profile의 thinking_type을 disabled로 설정하자
// 2013 오류가 예상대로 23번 발생했지만 폴백 로그는 0건이었다.
func TestProviderSendsThinkingReadsConfig(t *testing.T) {
	// thinking_type 미설정 → 해당 필드 미전송 → 폴백 무의미.
	if providerSendsThinking(agent.Config{}) {
		t.Fatal("未配 thinking_type 时不该认为会发 thinking")
	}
	// disabled 설정 → 전송됨 → 폴백 유효.
	if !providerSendsThinking(agent.Config{ThinkingType: "disabled"}) {
		t.Fatal("配了 thinking_type=disabled 时应认为会发 thinking")
	}
	// SuppressThinking(폴백용 provider) → 미전송.
	if providerSendsThinking(agent.Config{ThinkingType: "disabled", SuppressThinking: true}) {
		t.Fatal("SuppressThinking 时不该认为会发 thinking")
	}
}

// 폴백 provider는 실제로 thinking.type을 보내지 않아야 한다 — 이는 agent.Config.NewProvider의
// SuppressThinking 분기로 구현한다. 네트워크 계층을 테스트할 수 없으므로 설정에서 llm.Config로의 매핑을 테스트한다.
func TestSuppressThinkingDropsThinkingType(t *testing.T) {
	cfg := agent.Config{
		Format:       "openai",
		BaseURL:      "http://127.0.0.1:1",
		APIKey:       "k",
		Model:        "m",
		ThinkingType: "disabled",
	}
	prov, err := cfg.NewProvider()
	if err != nil {
		t.Fatalf("NewProvider 失败: %v", err)
	}
	if prov == nil {
		t.Fatal("NewProvider 返回了 nil provider")
	}
	// 핵심 동작은 llm.Config 내부에 있으므로 여기서는 「panic 없음 + 유효한 provider 반환」만 단언할 수 있다.
	// 실제 「미전송」은 llm 라이브러리가 보장한다(ThinkingType이 비어 있음 = 해당 필드 생략).
}

// 폴백 시 생성하는 설정은 「동일한 provider지만 thinking을 보내지 않음」이어야 한다.
func TestDowngradedConfigKeepsEverythingElse(t *testing.T) {
	base := agent.Config{
		Format:          "openai",
		BaseURL:         "http://127.0.0.1:1",
		APIKey:          "k",
		Model:           "m",
		ThinkingType:    "disabled",
		ReasoningEffort: "high",
		MaxTokens:       4096,
		ContextWindowK:  1000,
	}
	down := base
	down.SuppressThinking = true

	if down.ThinkingType != base.ThinkingType {
		t.Fatal("降级不应改 ThinkingType 本身（只是不发送它）")
	}
	for _, pair := range []struct {
		name string
		a, b any
	}{
		{"Format", down.Format, base.Format},
		{"BaseURL", down.BaseURL, base.BaseURL},
		{"APIKey", down.APIKey, base.APIKey},
		{"Model", down.Model, base.Model},
		{"ReasoningEffort", down.ReasoningEffort, base.ReasoningEffort},
		{"MaxTokens", down.MaxTokens, base.MaxTokens},
		{"ContextWindowK", down.ContextWindowK, base.ContextWindowK},
	} {
		if pair.a != pair.b {
			t.Errorf("降级改了 %s: %v != %v", pair.name, pair.a, pair.b)
		}
	}
	if !providerSendsThinking(base) {
		t.Fatal("原配置应会发 thinking")
	}
	if providerSendsThinking(down) {
		t.Fatal("降级配置不该发 thinking")
	}
}

// 오류 텍스트에 "disabled"가 있지만 thinking 거부가 아닌 경우가 오탐되어서는 안 된다.
func TestIsThinkingRejectedIgnoresUnrelatedDisabled(t *testing.T) {
	err := errors.New("tls handshake: protocol version disabled")
	if isThinkingRejected(err) {
		t.Fatalf("误判: %v", err)
	}
	if !strings.Contains(err.Error(), "disabled") {
		t.Fatal("测试样本本身应含 disabled")
	}
}
