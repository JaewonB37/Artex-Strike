package server

import (
	"strings"

	"github.com/Autumn-27/norma/llm"
	"github.com/JaewonB37/Artex-Strike/agent"
)

// thinking 거부 오류의 식별과 자동 낮춤.
//
// ## 이 함정이 별도 파일 가치가 있는 이유
//
// MiniMax-M3.1처럼 **adaptive thinking을 강제**하는 모델은
// thinking.type="disabled"(그리고 reasoning.effort=none)를 바로 거부:
//
//	400 {"error":{"type":"server_error","message":"Upstream request failed:
//	 [bad_request_error] invalid params, model \"MiniMax-M3.1-Flash\" requires
//	 adaptive thinking; thinking.type=\"disabled\" (including reasoning.effort=none)
//	 is not allowed (2013)"}}
//
// 이 함정은 ARTEX에서 **이미 세 번** 밟았다: 판정 경로(server/intercept.go),
// 압축 경로(agent/compaction.go), 우회 요약 경로(sidequestion/context.go) —
// 셋 다 각자 thinking 인자를 하드코드해 각자 한 번씩 고쳤지만 새 코드가 thinking을
// 하나라도 더 담으면 네 번째로 재발한다.
//
// 실측 대가는 가볍지 않음: 운영에서 설정 전환(LongCat → minimax-m3.1) 후 2시간 동안
// 판정 실패 787번, 압축 실패 130번, **전부 같은 400**. 판정 경로는 실패마다
// 「실패 정책대로 처리」를 타 787건의 도구 호출이 조용히 통과 —
// 판정 관문이 그 2시간 동안 완전히 무력했던 것과 같다.
//
// ## 여기서 대비하는 이유
//
// llmpool의 shouldFailover는 400을 「전환 안 함」으로 명확히 판정 —
// "a malformed or over-long request fails identically everywhere".
// 「요청 자체가 문제」에는 맞지만 thinking 거부는 **인자 설정 문제**이며
// 요청 문제가 아니다: thinking 필드를 떼면 같은 요청이 성공한다.
//
// 그래서 작업 쪽 LLM 호출의 통일 입구(taskLLMRuntime.Stream / Complete)에서
// 「감지 → provider 교체 → 그대로 재시도」를 하면 이런 오류는 자가 치유되며 모든
// 호출자가 thinking을 쓰지 말라고 기억할 필요가 없다.
//
// ## 낮춤이 요청 수정이 아닌 provider 교체여야 하는 이유
//
// thinking 인자는 **provider 설정 계층**에서 주입(llm.Config.ThinkingType,
// agent/provider.go의 NewProvider 참조)되며 **llm.CompletionRequest에 없다**.
// 요청의 req.Thinking은 항상 비어 있다(「이번 호출이 profile 설정을 덮어씀」용
// 요청 수준 스위치이며 profile 수준 thinking_type과는 다름).
//
// 그래서 첫 구현(req.Thinking 수정)은 **아예 발동하지 않음** — 조건
// requestHasThinking(req)가 항상 false. 실측: profile의 thinking_type을
// disabled로 설정하니 2013 오류는 예상대로 23번, 낮춤 로그는 0번.
//
// 올바른 낮춤은 **thinking.type을 안 보내는 provider를 다시 만들어**(agent.Config
// .SuppressThinking) 같은 호출 안에서 재시도.

// thinkingRejectedMarkers는 상위가 thinking 인자를 거부할 때의 특징 문자열.
//
// 게이트웨이마다 대소문자가 달라 소문자로 일치(실측에서 "requires adaptive
// thinking"과 "thinking.type=\"disabled\" is not allowed" 두 형태를 봄,
// 2013 오류 코드는 모델이 아니라 게이트웨이에서 온 것).
var thinkingRejectedMarkers = []string{
	"requires adaptive thinking",
	"thinking.type=\"disabled\"",
	"thinking.type='disabled'",
	"is not allowed (2013)",
	"2013)", // 대비: 일부 게이트웨이는 오류 코드만 돌려줌
}

// isThinkingRejected는 err가 「모델이 thinking 인자 거부」류 오류인지 보고.
//
// 오류 텍스트에서 특징 문자열만 찾고 HTTP 상태 코드는 안 봄: 상위가 400을
// server_error에 싸서 돌려줘 표준 라이브러리의 statusOf가 400을 못 뽑을 수 있는데
// 텍스트 특징은 실측 세 번의 함정에서 모두 안정적으로 나타남.
func isThinkingRejected(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, m := range thinkingRejectedMarkers {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}

// providerSendsThinking은 provider 설정이 thinking.type을 보내는지 보고.
//
// 판정 근거는 요청이 아닌 **설정**(agent.Config.ThinkingType) — 요청에는
// 이 인자가 절대 없기 때문(파일 머리 주석 참조).
func providerSendsThinking(cfg agent.Config) bool {
	if cfg.SuppressThinking {
		return false
	}
	return cfg.ThinkingType != ""
}

// ensure llm 참조 유지(낮춘 provider도 여전히 llm.Provider).
var _ llm.Provider = (llm.Provider)(nil)
