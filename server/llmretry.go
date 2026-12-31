package server

import (
	"time"

	"github.com/JaewonB37/Artex-Strike/agent"
	"github.com/JaewonB37/Artex-Strike/db"
)

// 재시도 전략의 서버 해석. docs/LLM重试设计.md 참조. 다섯 계층 중:
//   - 연결 수립 / 빈 응답 / 동일 provider 안전 창은 「엔드포인트를 따라감」: LLM 설정마다 전역 기본을
//     덮어쓸 수 있음(profile 항목이 비면 전역 상속, 전역도 없으면 내장 기본)
//   - 차단 / 의도 재실행은 프로세스 수준이며 전역 하나
//
// 전역 전략은 DB의 settings 한 행을 한 번 읽음. 호출 지점이 모두 저빈도 경로(provider 구성, work 마무리,
// 설정 저장)라 캐시 한 층을 더할 가치가 없음. 차단 인자는 예외 — 실패 경로에서 매번 읽어야 해서
// applyRetryPolicy가 Registry에 밀어 저장.

// retryPolicy reads the global policy; a nil DB yields the zero policy (all
// layers on their built-in defaults).
func (s *Server) retryPolicy() db.LLMRetryPolicy {
	if s.m == nil || s.m.pg == nil {
		return db.LLMRetryPolicy{}
	}
	return s.m.pg.LLMRetryPolicy()
}

// resolveRetry layers one profile's override on top of the global policy and
// converts the result into the form agent.Config carries. Rules combine field by
// field, so a profile that only pins an interval still inherits the global count.
func resolveRetry(o db.RetryOverride, pol db.LLMRetryPolicy) agent.RetryConfig {
	connect := o.Connect.Or(pol.Connect)
	empty := o.Empty.Or(pol.Empty)
	stream := o.Stream.Or(pol.Stream)
	return agent.RetryConfig{
		// 횟수는 여기서 「0=기본 / 음수=끔」의 원래 의미를 유지: SDK의 MaxRetries /
		// EmptyResponseRetries가 완전히 동형이라 SDK가 직접 해석하게 둔다.
		ConnectAttempts: connect.Attempts, ConnectInterval: connect.Interval(),
		EmptyAttempts: empty.Attempts, EmptyInterval: empty.Interval(),
		StreamAttempts: stream.Attempts, StreamInterval: stream.Interval(),
	}
}

// applyProfileRetry fills cfg.Retry for a profile read from the DB.
func (s *Server) applyProfileRetry(cfg *agent.Config, p *db.LLMProfile) {
	if p == nil {
		return
	}
	cfg.Retry = resolveRetry(p.Retry, s.retryPolicy())
}

// 차단(순환 냉각)의 기본값은 llmpool 내장과 일치 — 여기서는 「사용자가 값을 설정」했을 때만 덮음.
// 의도 재실행 기본값은 engine.go의 modelErrorRetries / modelErrorRetryBackoff.

// applyRetryPolicy pushes the process-wide layers of the policy into the objects
// that consume them on a hot path: the circuit-breaker registry. Called at
// startup and whenever the policy is saved.
func (s *Server) applyRetryPolicy() {
	pol := s.retryPolicy()
	if s.llmHealth != nil {
		s.llmHealth.SetPolicy(pol.Breaker.Attempts, pol.Breaker.Interval())
	}
}

// modelErrorRetryPolicy resolves the intent-level replay knobs (layer ⑤): how
// many times a model_error work is re-run and how long to back off between runs.
func (e *Engine) modelErrorRetryPolicy() (retries int, backoff time.Duration) {
	retries, backoff = modelErrorRetries, modelErrorRetryBackoff
	if e == nil || e.m == nil || e.m.pg == nil {
		return retries, backoff
	}
	rule := e.m.pg.LLMRetryPolicy().Intent
	if rule.Attempts != 0 {
		retries = max(rule.Attempts, 0)
	}
	if d := rule.Interval(); d > 0 {
		backoff = d
	}
	return retries, backoff
}

// emptyTurnNudgeLimit resolves how many empty-turn continuations one work may
// inject (see steerHooks.Stop). It deliberately reuses layer ②'s knob —— 「빈 응답
// 재시도 횟수」: 둘은 같은 일의 두 수단이다. SDK 계층은 「내용 블록이 하나도 없음」을 관리하고 수단은
// 같은 요청을 그대로 재전송. 여기는 「사고만 있고 본문도 도구도 없음」을 관리하고 수단은 지시를 덧붙여
// 모델이 기존 사고를 갖고 계속하게 함(이런 문맥 모양의 헛돌기에는 그대로 재전송이 무의미). 빈 판정
// 기준이 다른 것은 SDK가 「이벤트를 yield했는가」를 보고 사고 증분 자체가 이벤트이기 때문 — 하지만
// 사용자가 「빈 응답 몇 번 재시도」를 설정할 때 뜻하는 것은 「모델이 실질 내용을 안 내면 한 번 더」라
// 두 계층이 횟수 하나를 공유해야 이 직관에 맞는다.
//
// profile 덮어쓰기가 아닌 전역 전략을 읽음: run 하나가 중간에 장애 전환으로 profile을 바꿀 수 있고
// 이것은 의도 전체의 총량 게이트라 엔드포인트를 바꿀 때 따라 변하면 안 됨. 의미는 SDK의 emptyRetries()와 동형:
// 0 = 기본 defaultEmptyTurnNudges. -1(음수) = 헛돌기 이어가기 끔. >0 = 그 값.
func (e *Engine) emptyTurnNudgeLimit() int {
	if e == nil || e.m == nil || e.m.pg == nil {
		return defaultEmptyTurnNudges
	}
	switch n := e.m.pg.LLMRetryPolicy().Empty.Attempts; {
	case n == 0:
		return defaultEmptyTurnNudges
	case n < 0:
		return 0
	default:
		return n
	}
}
