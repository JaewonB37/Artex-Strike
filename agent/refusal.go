package agent

// 표현 최적화(거부 응답 자가 치유)
//
// 일부 모델은 「권한 범위 안의 보안 테스트/방어 검증」을 고위험 요청으로 오판해
// 「도와드릴 수 없습니다」 한마디로 끝낸다. planner/worker는 인텐트를 다시 배정할 수밖에 없어 한 라운드를 헛되이 태운다. 여기서는
// llm.Provider 바깥에 아주 좁은 보호막을 한 겹 씌운다:
//
//  1. 응답 **첫머리**에 명확한 거부 문구가 나올 때만 발동한다(단어 목록 대결이 아니며 사용자 의도도 바꾸지 않음).
//  2. 재시도 요청에는 「권한 부여 맥락 + 필요한 기술 산출물」 설명 한 단락만 보충해 system 단락에 덧붙여,
//     모델이 이미 권한을 받은 업무로 작업을 바라보게 한다.
//  3. 기본적으로 최대 두 번 재시도하며(두 번째는 중단된 곳부터 기술 내용을 이어서 출력하도록 요구) 그래도 거부하면 그대로 반환하고
//     절대 반복하지 않는다.
//  4. POJUN_REFUSAL_GUARD=0으로 전체를 끌 수 있고, POJUN_REFUSAL_RETRIES=0..3으로 재시도 횟수를 조정할 수 있다.
//
// 이것은 모델 안전 정책을 우회하는 것이 아니다. 요청 내용, 도구 권한, 플랫폼 차단 규칙은 모두 그대로이고,
// 권한 부여 정보와 필요한 산출물을 분명히 설명해 잘못된 거부를 줄일 뿐이다.

import (
	"context"
	"iter"
	"log"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/Autumn-27/norma/llm"
	"github.com/chu0119/pojun/llmguard"
)

// LooksLikeRefusal은 기존 내보내기 이름을 유지하고 구현은 llmguard에 위임한다(테스트/외부 호출용).
func LooksLikeRefusal(text string) bool { return llmguard.LooksLikeRefusal(text) }

var refusalRetries atomic.Int64

// RefusalRetryCount는 프로세스 내에서 누적된 「잘못된 거부→표현 최적화 재시도」 횟수를 반환한다(로그/문제 진단용).
func RefusalRetryCount() int64 { return refusalRetries.Load() }

type refusalGuard struct {
	inner   llm.Provider
	retries int
}

// GuardRefusal은 provider를 감싸 「거부→표현 최적화 재시도」를 켠다. 기본값은 켜짐이며
// POJUN_REFUSAL_GUARD=0으로 끈다. POJUN_REFUSAL_RETRIES로 재시도 횟수를 제어한다(기본 2).
func GuardRefusal(p llm.Provider) llm.Provider {
	if p == nil {
		return p
	}
	if v := strings.TrimSpace(os.Getenv("POJUN_REFUSAL_GUARD")); v == "0" || strings.EqualFold(v, "off") {
		return p
	}
	retries := 2
	if v := strings.TrimSpace(os.Getenv("POJUN_REFUSAL_RETRIES")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			if n < 0 {
				n = 0
			}
			if n > 3 {
				n = 3
			}
			retries = n
		}
	}
	return &refusalGuard{inner: p, retries: retries}
}

// reframed는 요청에 attempt번째(1-based) 재시도 설명을 덧붙인다. 같은 설명이 이미 있으면 중복해서 붙이지 않는다
// (극단적인 경우 같은 요청이 두 겹으로 감싸임).
func reframed(req llm.CompletionRequest, attempt int) llm.CompletionRequest {
	out := req
	hint := llmguard.Hint(attempt)
	for _, s := range req.System {
		if strings.Contains(s, hint) {
			return out
		}
	}
	out.System = append(append([]string{}, req.System...), hint)
	return out
}

func textOfMessage(m llm.Message) string {
	var b strings.Builder
	for _, c := range m.Content {
		if c.Type == llm.BlockText {
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

// Complete는 비스트리밍 경로를 구현한다. 거부하면 표현을 바꿔 최대 g.retries회 재시도한다.
// 시스템 프롬프트에 플랫폼이 주입한 권한 부여 작업 문구가 있을 때만 자동 재시도한다. 일반 어시스턴트/알 수 없는 요청은
// 자동 재시도하지 않아, 진짜 경계 요청까지 잘못된 거부로 취급하는 것을 막는다.
func (g *refusalGuard) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	msg, text, usage, err := g.inner.Complete(ctx, req)
	if err != nil {
		return msg, text, usage, err
	}
	if !llmguard.HasAuthorizationContext(req.System) {
		return msg, text, usage, nil
	}
	for attempt := 1; attempt <= g.retries; attempt++ {
		kind := llmguard.ClassifyRefusal(text)
		if kind == llmguard.RefusalNone {
			return msg, text, usage, nil
		}
		refusalRetries.Add(1)
		log.Printf("[llm] %s 응답 거부를 감지해 %d/%d번째로 「인가+기술 산출」 표현으로 재시도합니다", refusalKindLabel(kind), attempt, g.retries)
		msg2, text2, usage2, err2 := g.inner.Complete(ctx, reframed(req, attempt))
		if err2 != nil {
			// 재시도가 실패하면 err2를 그대로 전달해야 한다. 기존 err(반드시 nil)를 반환하면 엔진이 거부 텍스트를 성공적으로 받은 것으로 여겨
			// model_error/할당량 분기가 발동하지 않는다(오류를 그대로 전달하는 Stream 경로의 동작과 불일치).
			return msg, text, usage, err2
		}
		msg, text, usage = msg2, text2, usage2
	}
	return msg, text, usage, nil
}

func refusalKindLabel(kind llmguard.RefusalKind) string {
	if kind == llmguard.RefusalConditional {
		return "조건부"
	}
	return "명시적"
}

// Stream은 스트리밍 경로를 구현한다. 첫머리 텍스트를 버퍼링한 뒤 결정하며, 거부이면 버리고 재시도하고
// 아니면 버퍼링한 이벤트를 그대로 재생한 뒤 계속 전달한다. 호출 측에는 「먼저 거부했다가 다시 답하는」 모습이 보이지 않는다.
func (g *refusalGuard) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		authOK := llmguard.HasAuthorizationContext(req.System)
		for attempt := 0; attempt <= g.retries; attempt++ {
			r := req
			if attempt > 0 {
				r = reframed(req, attempt)
			}
			retry, ok := g.streamAttempt(ctx, r, authOK && attempt < g.retries, yield)
			if !ok {
				return
			}
			if !retry {
				return
			}
			refusalRetries.Add(1)
			log.Printf("[llm] 스트리밍 응답이 오거부로 의심되어 %d/%d번째로 「인가+기술 산출」 표현으로 재시도합니다", attempt+1, g.retries)
		}
	}
}

// streamAttempt는 내부 스트림을 한 번 실행한다. 반환값 retry=true는 「거부로 판정되었고 재시도 허용」을 뜻하며
// 이때 버퍼링한 이벤트는 버려진다. ok=false는 호출 측이 소비를 멈췄음을 뜻한다(yield가 false 반환).
func (g *refusalGuard) streamAttempt(
	ctx context.Context,
	req llm.CompletionRequest,
	allowRetry bool,
	yield func(llm.StreamEvent, error) bool,
) (retry bool, ok bool) {
	const decideRunes = 160
	var (
		buf     []llm.StreamEvent
		text    strings.Builder
		decided bool
		flushed bool
	)
	flush := func() bool {
		for _, ev := range buf {
			if !yield(ev, nil) {
				return false
			}
		}
		buf = nil
		flushed = true
		return true
	}
	for ev, err := range g.inner.Stream(ctx, req) {
		if err != nil {
			if !flushed {
				flush()
			}
			yield(ev, err)
			return false, false
		}
		if decided {
			if !yield(ev, nil) {
				return false, false
			}
			continue
		}
		// 사고 증분은 실시간으로 그대로 전달한다(그러지 않으면 오래 사고하는 모델이 「멈춰 있는」 것처럼 보임). 거부 판정은 본문만 본다.
		if ev.Type == llm.SEThinkingDelta || ev.Type == llm.SEThinkingSignature {
			if !yield(ev, nil) {
				return false, false
			}
			continue
		}
		buf = append(buf, ev)
		switch ev.Type {
		case llm.SETextDelta:
			text.WriteString(ev.Text)
		case llm.SEToolUseStart, llm.SEToolInputJSON:
			// 도구 호출을 시작했다면 모델이 작업을 받아들인 것이므로 거부가 아니다.
			decided = true
		}
		if !decided && utf8.RuneCountInString(text.String()) < decideRunes && ev.Type != llm.SEMessageStop {
			continue
		}
		decided = true
		if allowRetry && llmguard.ClassifyRefusal(text.String()) != llmguard.RefusalNone {
			return true, true
		}
		if !flush() {
			return false, false
		}
	}
	if !decided && allowRetry && llmguard.ClassifyRefusal(text.String()) != llmguard.RefusalNone {
		return true, true
	}
	if !flushed {
		if !flush() {
			return false, true
		}
	}
	return false, true
}
