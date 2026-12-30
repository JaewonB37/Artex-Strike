// Package agent wires real LLM-driven planner and work agents (on top of the
// agent-core SDK) to the dual SQLite graph. See docs/POJUN-架构设计.md
// §4.3 (planner) and §4.4 (work agent).
//
// Provider configuration is read from the environment so the system runs with
// any Anthropic- or OpenAI-format endpoint. If no key is configured, FromEnv
// returns ok=false and the exploration engine stays idle (an LLM is required).
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/compaction"
	"github.com/Autumn-27/norma/llm"
	acperm "github.com/Autumn-27/norma/permission"
	"github.com/Autumn-27/norma/transcript"
	"github.com/chu0119/pojun/llmrec"
)

// Config describes the LLM backend resolved from the environment.
type Config struct {
	Format  llm.Format
	BaseURL string
	APIKey  string
	Model   string
	// Proxy routes all LLM requests through the given proxy URL (http/https/socks5,
	// optionally with user:pass@ credentials). Empty means direct — it does NOT
	// fall back to the standard *_PROXY environment variables.
	Proxy string
	// RatePerSecond / RatePerMinute cap the shared request rate across ALL agents
	// using the provider (0 = that window unlimited).
	RatePerSecond float64
	RatePerMinute float64
	// ContextWindowK is the model's context window in K tokens (user-configured),
	// used to size compaction thresholds. 0 = default; see CompactionWindow.
	ContextWindowK int
	// ThinkingType은 사고 「스위치」 필드(thinking.type)를 독립적으로 제어한다:
	//   "" = 보내지 않음(기본값, 이 필드를 지원하지 않는 모델과 호환), "disabled" = 명시적으로 끔,
	//   "enabled" = 켬. ReasoningEffort와 완전히 분리되어 있다. 일부 인터페이스는 thinking 필드 없이
	//   강도 파라미터만으로 사고를 활성화하므로 둘을 각각 따로 설정할 수 있다.
	ThinkingType string
	// SuppressThinking은 thinking.type 필드를 강제로 【보내지 않는다】(ThinkingType을 덮어씀).
	//
	// 왜 필요한가: thinking 파라미터는 **provider 설정 계층**에서 주입되고(NewProvider 참고)
	// llm.CompletionRequest에는 없다. 따라서 「2013을 받으면 thinking을 떼고 재시도」는
	// 요청을 고쳐서 할 수 없고, thinking이 없는 provider를 다시 만들 수밖에 없다.
	//
	// 2013의 의미: 모델이 **adaptive thinking을 강제**하는 유형이라(MiniMax-M3.1 등)
	// 사고를 명시적으로 끄면 업스트림이 바로 거부한다:
	//   400 "requires adaptive thinking; thinking.type=\"disabled\" ... is not allowed (2013)"
	// 이 필드를 떼면 모델이 자기 기본값(즉 사고 켬)으로 동작해 요청이 성공한다.
	//
	// 이 스위치는 **일회성 강등 재시도**에만 쓴다. profile의 영속 설정은 바꾸지 않고(그것은
	// 사용자의 선택) 이번 호출만 다른 방식으로 보낸다.
	SuppressThinking bool
	// ReasoningEffort는 사고 「강도」 필드를 독립적으로 제어한다:
	//   "" = 보내지 않음(기본값), "low"/"medium"/"high"/"xhigh"/"max" = 해당 강도.
	//   OpenAI는 최상위 reasoning_effort로, Anthropic은 output_config.effort로 매핑한다.
	ReasoningEffort string
	// Stream은 이 profile이 스트리밍(SSE) 인터페이스를 쓸지 제어한다. true(기본값)= 스트리밍, false = 진짜
	// 비스트리밍(stream:false를 보내 전체 JSON을 한 번에 받으며 Provider.Complete 사용). 비스트리밍은
	// 일부 게이트웨이의 형편없는 SSE 구현(빈 프레임, 사고 필드 프레임 유실)을 피할 수 있지만, 대가로 실행 중 실시간 진행/실시간
	// token 집계를 잃는다. agentcore.Options.NonStreaming = !Stream으로 매핑한다.
	Stream bool
	// MaxTokens는 응답 한 번의 출력 상한(token)이다. 0 = 이 필드를 보내지 않고 서버 기본값에 맡긴다
	// (기존 동작). ContextWindowK와는 다르다. 후자는 모델의 총용량으로 로컬에서 압축 임계값을 계산할 때만 쓰고
	// 요청에는 나타나지 않지만, 이 값은 요청마다 함께 전송된다. agentcore.Options.MaxTokens로 매핑한다.
	MaxTokens int
	// MaxTokensField는 MaxTokens에 어떤 요청 필드 이름을 쓸지 고르며 format=openai에만 적용된다:
	//   "" = max_tokens(기본값), "max_completion_tokens" = 새 필드.
	// OpenAI 추론 모델(o 시리즈/GPT-5)은 후자만 인식해 max_tokens를 받으면 바로
	// unsupported_parameter 오류를 내지만, 대부분의 호환 게이트웨이는 전자만 인식한다. 그래서 자동 추론하지 않고 사용자가 엔드포인트별로 고르게 한다.
	MaxTokensField string
	// StripHistoryThinking은 요청 이력의 thinking 블록을 제거한다(anthropic 형식에만 적용).
	// Anthropic 공식 API는 도구 루프에서 thinking 블록을 되돌려 보낼 것을 요구한다. 그러나 DeepSeek/Zen 게이트웨이 등
	// 서드파티 anthropic 호환 엔드포인트는 이를 요구하지도 사용하지도 않는다. 실측상 긴 세션에서 재전송되는
	// thinking이 입력 token의 40% 이상을 차지하므로(docs/capability-control-experiment-dvwa-2026-12-16.md)
	// 떼어 내면 순수한 이득이다. 기본값은 false(공식 프로토콜 의미 유지)이며, profile/프리셋이 엔드포인트별로 켠다.
	StripHistoryThinking bool

	// SessionHeaderKey가 비어 있지 않으면 LLM 요청마다 사용자 정의 HTTP 헤더를 붙인다. 헤더 이름은 이 값이고
	// 헤더 값은 【현재 세션의 session id】다(chat 세션=conv-<id>, worker=exp<x>-worker-i<intent>
	// 등, WorkerSessionID 참고). session-id 헤더로 프롬프트 캐시/고정 라우팅을 하는 일부 게이트웨이에 쓴다.
	// 비어 있음 = 보내지 않음. 값은 transcript.WithSessionID가 요청 context에 걸고 RoundTripper가
	// 읽어 채우므로, 같은 공유 provider도 세션별로 다른 헤더 값을 보낼 수 있다.
	SessionHeaderKey string
	// UserAgent가 비어 있지 않으면 모든 LLM 요청의 User-Agent 헤더를 이것으로 바꾼다. 기본값은 비어 있음 =
	// SDK/Go의 "Go-http-client/1.1" 유지(기존 동작). 일부 게이트웨이/WAF는 기본
	// Go UA를 바로 차단하는데, 브라우저 UA를 넣으면 통과된다. quotaAwareTransport가 일괄 주입하며
	// 연결 재시도와 빈 응답 재시도가 보내는 모든 요청을 커버한다.
	UserAgent string
	// Retry는 이 설정의 해석된 재시도 파라미터다(profile 재정의 → 전역 정책 → 내장 기본값 순으로
	// server 측이 해석). 세 계층의 의미는 RetryConfig 참고. 제로 값 = 내장 기본값을 그대로 따름.
	Retry RetryConfig
	// TestTimeoutSeconds는 '연결 테스트'류 단발 호출의 벽시계 상한이다(0 = 기본 60초).
	// 로컬 저속 모델(콜드 로딩/대기열/긴 사고)의 경우 늘릴 수 있으며, TestConnection 및
	// 동일 기준 프로브 호출에만 적용된다.
	TestTimeoutSeconds int
	// Vision은 이 profile의 해석된 이미지 입력 능력이다. true=요청에 image 블록 유지, false=
	// 요청 전에 이미지를 텍스트 자리표시자로 교체. llmpresets가 「사용자 3상태 > 탐지 캐시 > 프리셋 >
	// 모델 이름 휴리스틱 > 기본 끔」 순으로 계산한다. 제로 값 false = 기존 동작(순수 텍스트, 바이트 단위로 동일).
	Vision bool
}

// RetryConfig는 LLM 설정 하나를 따라다니는 재시도 파라미터다. 각 계층의 「횟수」 의미는 통일되어 있다:
// 0 = 내장 기본 횟수 사용, 음수 = 이 계층 재시도 끔, >0 = 이 값 사용. 각 계층의 「간격」:
// 0 = 이 계층 원래의 지수 백오프 사용, >0 = 이 고정 간격으로 대체.
type RetryConfig struct {
	// ConnectAttempts/ConnectInterval: SDK 연결 재시도(연결 재설정/시간 초과/429/5xx, 스트림 시작 전).
	// llm.Config.MaxRetries / RetryInterval로 바로 매핑된다. 기본 3회, 0.5s부터 지수 증가(상한 8s).
	ConnectAttempts int
	ConnectInterval time.Duration
	// EmptyAttempts/EmptyInterval: SDK 빈 응답 재시도(완료됐지만 content block이 없음, openai
	// 형식만). llm.Config.EmptyResponseRetries / EmptyResponseInterval로 매핑된다.
	// 기본 2회, 같은 지수 사다리.
	EmptyAttempts int
	EmptyInterval time.Duration
	// StreamAttempts/StreamInterval: 같은 provider의 안전 윈도 재시도. 이 프로젝트가 SDK 위에 덧붙인
	// 계층으로, 「호출 측에 아직 어떤 출력도 전달하지 않은」 경우에만 스트림 끊김/과부하/스트림 내 429를 재실행한다. SDK는 이를 볼 수 없으며
	// server/task_llm.go가 소비한다. 기본 2회, 0.5s부터 지수 증가(상한 4s).
	StreamAttempts int
	StreamInterval time.Duration
}

// compaction window resolution bounds (in K tokens). Below the floor the
// threshold math (window − summary reserve − buffer) would go non-positive and
// compaction would fire every turn; above the cap it would never fire.
const (
	// defaultWindowK = 1000(1M): 이 플랫폼에서 자주 쓰는 모델은 minimax-m3.1-flash-free이고
	// 네이티브 컨텍스트가 1M이다(모델 자체 보고 1000000). 이전에는 200K(Claude 기본값)로 계산해
	// 상한에 한참 못 미쳤는데도 압축이 발동했다. 압축 자체가 LLM을 추가로 호출하는 무거운 작업이라
	// 예산을 헛되이 먹고 흐름을 늦춘다. 1M로 설정한 뒤 임계값이 ~174K에서 ~930K로 올랐다.
	//
	// 상한 maxWindowK는 이미 1000이고(사용자가 백만 컨텍스트를 꽉 채워 쓰기를 명시적으로 요구)
	// 임계값 계산은 1M에서 안전하다: effectiveWindow = 1M − 20K = 980K,
	// buffer 50K, 자동 압축 임계값 930K.
	defaultWindowK = 1000
	minWindowK     = 32   // floor so effectiveWindow stays comfortably positive
	maxWindowK     = 1000 // cap at 1M tokens (user request)
)

// defaultWindowKForModel은 모델 이름에 따라 압축 윈도의 보수적 기본값을 준다. 사용자가 명시적으로 설정한
// ContextWindowK가 항상 우선한다(내부 버전 v0.12.0 하향 배포: 모델별 압축 윈도 해석).
func defaultWindowKForModel(model string) int {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case m == "":
		return defaultWindowK
	case strings.Contains(m, "minimax"):
		return 1000 // M3.1 네이티브 1M, 압축 임계값 ~930K는 사용자가 명시적으로 요구한 것
	case strings.Contains(m, "deepseek"):
		if strings.Contains(m, "v4") {
			// Flash 등급은 명목상 1M이지만 agentic 긴 컨텍스트에서 주의력/지시 준수가 뚜렷하게
			// 저하되고 업스트림도 120s 시간 초과(524)가 더 잘 난다. 압축 윈도를 256K로 제한해
			// AutoCompact가 ~23만 token에서 개입하게 한다. flash가 아닌 V4는 그대로 1M로 한다.
			if strings.Contains(m, "flash") {
				return 256
			}
			return 1000 // DeepSeek V4 비 flash 프리셋은 1M로 표기
		}
		return 128
	case strings.Contains(m, "claude"):
		return 200
	case strings.Contains(m, "gemini"):
		return 1000 // Gemini 1.5/2.x는 대체로 1M
	case strings.Contains(m, "gpt-4o"), strings.Contains(m, "gpt-4-turbo"), strings.Contains(m, "gpt-4-"):
		return 128
	case strings.Contains(m, "gpt-4.1"), strings.Contains(m, "gpt-5"):
		return 400
	case strings.Contains(m, "gpt"), strings.Contains(m, "o1"), strings.Contains(m, "o3"), strings.Contains(m, "o4"):
		return 200
	default:
		return defaultWindowK
	}
}

// isDeepSeekV4Flash는 DeepSeek V4 Flash 프리셋(agentic 긴 컨텍스트에서 저하되는 등급)을 식별한다.
func isDeepSeekV4Flash(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	return strings.Contains(m, "deepseek") && strings.Contains(m, "v4") && strings.Contains(m, "flash")
}

// CompactionWindow returns the model context window in TOKENS for compaction
// thresholds, resolved from the user-configured size (ContextWindowK). 0/unset →
// a conservative per-model default (see defaultWindowKForModel); otherwise
// clamped to [32K, 1M] so compaction stays effective.
func (c Config) CompactionWindow() int {
	k := c.ContextWindowK
	if k <= 0 {
		k = defaultWindowKForModel(c.Model)
	}
	// DeepSeek V4 Flash: 설정에 1M가 명시되어 있어도(프리셋이 자동으로 채우는 흔한 경로)
	// agent 측에서는 256K로 제한한다. 모델의 하드 상한 때문이 아니라, 1M 윈도에서는 AutoCompact가
	// ~93만 token에 이르러야 발동해 실측상 단일 인텐트가 수십만 token까지 가고 업스트림 120s
	// 시간 초과(524)가 빈발하며 추론 품질은 오히려 떨어지기 때문이다. 더 긴 컨텍스트가 필요하면 flash가 아닌 모델로 바꾼다.
	if k > 256 && isDeepSeekV4Flash(c.Model) {
		k = 256
	}
	if k < minWindowK {
		k = minWindowK
	}
	if k > maxWindowK {
		k = maxWindowK
	}
	return k * 1000
}

// compactionConfig builds the agent-core compaction config for a context window
// in tokens. agentcore.NewSession wires the summarizer (same provider) when this
// is set on Options.Compaction.
func compactionConfig(windowTokens int) *compaction.Config {
	if windowTokens <= 0 {
		windowTokens = defaultWindowK * 1000
	}
	return &compaction.Config{ContextWindow: windowTokens}
}

// FromEnv resolves the LLM provider config:
//
//	POJUN_LLM_PROVIDER = anthropic|openai (default: inferred from keys)
//	POJUN_LLM_MODEL    = model id        (default: per provider)
//	POJUN_LLM_BASE_URL = endpoint        (optional)
//	POJUN_LLM_PROXY    = proxy URL        (optional; http/https/socks5)
//	ANTHROPIC_API_KEY / OPENAI_API_KEY         = credentials
func FromEnv() (Config, bool) {
	prov := os.Getenv("POJUN_LLM_PROVIDER")
	anthKey := os.Getenv("ANTHROPIC_API_KEY")
	oaiKey := os.Getenv("OPENAI_API_KEY")

	if prov == "" {
		switch {
		case anthKey != "":
			prov = "anthropic"
		case oaiKey != "":
			prov = "openai"
		default:
			return Config{}, false
		}
	}

	c := Config{
		BaseURL: os.Getenv("POJUN_LLM_BASE_URL"),
		Model:   os.Getenv("POJUN_LLM_MODEL"),
		Proxy:   strings.TrimSpace(os.Getenv("POJUN_LLM_PROXY")),
		// 기본은 스트리밍이다. POJUN_LLM_STREAM=false/0/off로 명시적으로 끄면 비스트리밍을 쓴다.
		Stream: !isFalsy(os.Getenv("POJUN_LLM_STREAM")),
	}
	switch prov {
	case "openai":
		c.Format = llm.FormatOpenAI
		c.APIKey = oaiKey
		if c.Model == "" {
			c.Model = "gpt-4o"
		}
	case "openai-responses":
		c.Format = llm.FormatOpenAIResponses
		c.APIKey = oaiKey
		if c.Model == "" {
			c.Model = "gpt-5"
		}
	default:
		c.Format = llm.FormatAnthropic
		c.APIKey = anthKey
		if c.Model == "" {
			c.Model = "claude-opus-4-8"
		}
	}
	if c.APIKey == "" {
		return Config{}, false
	}
	return c, true
}

// ConfigFrom builds a Config from UI-provided strings (provider defaults to
// anthropic; model defaults per provider). Inputs are trimmed and the base URL
// is normalized to the API base the provider expects (the provider appends the
// endpoint path itself), so a full endpoint URL is tolerated.
func ConfigFrom(provider, model, baseURL, apiKey, proxy string) Config {
	c := Config{
		Model:   strings.TrimSpace(model),
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		APIKey:  strings.TrimSpace(apiKey),
		Proxy:   strings.TrimSpace(proxy),
		Stream:  true, // 기본은 스트리밍, 호출 측이 profile별로 재정의
	}
	switch strings.TrimSpace(provider) {
	case "openai":
		c.Format = llm.FormatOpenAI
		// provider appends "/chat/completions"; tolerate a full endpoint URL.
		c.BaseURL = strings.TrimRight(strings.TrimSuffix(c.BaseURL, "/chat/completions"), "/")
		if c.Model == "" {
			c.Model = "gpt-4o"
		}
	case "openai-responses":
		c.Format = llm.FormatOpenAIResponses
		// provider appends "/responses"; tolerate a full endpoint URL.
		c.BaseURL = strings.TrimRight(strings.TrimSuffix(c.BaseURL, "/responses"), "/")
		if c.Model == "" {
			c.Model = "gpt-5"
		}
	default:
		c.Format = llm.FormatAnthropic
		// provider appends "/v1/messages".
		c.BaseURL = strings.TrimRight(strings.TrimSuffix(c.BaseURL, "/v1/messages"), "/")
		if c.Model == "" {
			c.Model = "claude-opus-4-8"
		}
	}
	return c
}

// isFalsy reports whether an env-var string explicitly requests "off". Empty or
// unrecognized → false (so an unset var keeps the streaming default).
func isFalsy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "0", "false", "off", "no":
		return true
	}
	return false
}

// Provider returns the short provider name ("anthropic"/"openai").
func (c Config) Provider() string {
	switch c.Format {
	case llm.FormatOpenAI:
		return "openai"
	case llm.FormatOpenAIResponses:
		return "openai-responses"
	}
	return "anthropic"
}

// NewProvider builds an llm.Provider from the config. When a rate is set, the
// limiter lives on the single provider instance — so planner + all workers +
// main agent (which share this provider) are bounded by one shared rate limit.
func (c Config) NewProvider() (llm.Provider, error) {
	client, err := quotaAwareHTTPClient(c.Proxy, c.SessionHeaderKey, c.UserAgent,
		c.Format == llm.FormatAnthropic && c.StripHistoryThinking)
	if err != nil {
		return nil, err
	}
	lc := llm.Config{
		Format:     c.Format,
		BaseURL:    c.BaseURL,
		APIKey:     c.APIKey,
		Model:      c.Model,
		HTTPClient: client,
	}
	// 사고 스위치와 강도 두 필드를 각각 그대로 전달한다(비어 있음 = 해당 필드를 보내지 않음). 둘은 분리되어 있다:
	// thinking.type만, effort만, 둘 다, 또는 둘 다 안 보내는 것이 모두 가능하다.
	//
	// SuppressThinking이면 thinking.type을 보내지 않는다(강등 재시도용, 해당 필드 주석 참고).
	if !c.SuppressThinking {
		lc.ThinkingType = c.ThinkingType
	}
	lc.ReasoningEffort = c.ReasoningEffort
	// 출력 상한의 필드 이름 선택(비어 있음 = max_tokens 사용). 상한의 「값」은 여기 없다. 값은 매 라운드
	// agentcore.Options.MaxTokens로 전달되고, provider는 어느 키에 넣을지만 결정한다.
	lc.MaxTokensField = c.MaxTokensField
	// 재시도 파라미터는 SDK와 의미가 같으며(횟수 0=기본/음수=끔, 간격 0=지수 백오프/>0=고정) 그대로 전달한다.
	lc.MaxRetries = c.Retry.ConnectAttempts
	lc.RetryInterval = c.Retry.ConnectInterval
	lc.EmptyResponseRetries = c.Retry.EmptyAttempts
	lc.EmptyResponseInterval = c.Retry.EmptyInterval
	if c.RatePerSecond > 0 || c.RatePerMinute > 0 {
		lc.RateLimit = &llm.RateLimit{PerSecond: c.RatePerSecond, PerMinute: c.RatePerMinute}
	}
	prov, err := llm.NewProvider(lc)
	if err != nil {
		return nil, err
	}
	// 잘못된 거부 자가 치유: 감싼 뒤 「재시도 요청의 권한 부여 설명」만 바꾸고 인텐트와 도구 권한은 바꾸지 않는다.
	prov = GuardRefusal(prov)
	// 시각 가드는 가장 바깥에 둔다. 지원하지 않는 모델은 이미지를 절대 받지 않고, 지원하는 모델은 라운드당 양을 제한한다.
	// server가 llmrec 바깥에서 한 번 더 감싸(멱등) 감사 기록이 제거 후의 요청을 보게 한다.
	prov = VisionGuard(prov, c.Vision)
	// 스트림 유휴 워치독(v0.4.96, 내부 버전 v0.9.50): LLM 게이트웨이가 가끔 스트림을 끊긴 채로 둔다. 180s 동안 이벤트가 없으면
	// 능동적으로 연결을 끊고, 오류를 재시도 가능한 일시적 장애로 올려 task_llm 재시도 계층이 재실행을 맡는다.
	prov = WithStreamIdleWatchdog(prov, defaultStreamIdleTimeout)
	return prov, nil
}

// IsQuotaExhaustedMessage deliberately recognizes only explicit balance,
// billing, credit, or quota-exhaustion signals. Generic 429/rate-limit text,
// authentication failures, network errors, and server failures are excluded.
var nonFailoverHTTPStatus = regexp.MustCompile(`(?:status(?:\s+code)?|http(?:\s+status)?)\s*[=:]?\s*(?:401|403|5\d\d)\b`)
var transientQuotaLimit = regexp.MustCompile(`(?i)(?:\b(?:rpm|tpm|rpd|qps)\b|quota[_\s-]*metric|rate[_\s-]*limit|too many requests|(?:requests?|tokens?)\s+(?:per|/)\s*(?:second|minute)|(?:per|/)\s*(?:second|minute)\s+(?:requests?|tokens?)|generate[_\s-]*requests[_\s-]*per[_\s-]*(?:minute|second)|tokens?[_\s-]*per[_\s-]*(?:minute|second))`)

func IsQuotaExhaustedMessage(message string) bool {
	message = strings.ToLower(message)
	// Authentication/authorization and provider-side 5xx failures never rotate,
	// even when a gateway happens to echo a quota-looking phrase in the body.
	if nonFailoverHTTPStatus.MatchString(message) {
		return false
	}
	// Provider APIs frequently describe an ordinary rate limit as "quota
	// exceeded", especially Google-style responses containing a quota metric.
	// These limits recover with time and must stay on the current provider.
	if transientQuotaLimit.MatchString(message) {
		return false
	}
	markers := []string{
		"insufficient_quota", "quota_exceeded", "quota exceeded", "quota exhausted",
		"exceeded your current quota", "billing_hard_limit_reached",
		"billing hard limit", "billing_not_active", "credit balance", "insufficient credit",
		"insufficient balance", "balance is too low", "payment required", "status 402",
		"余额不足", "额度不足", "额度已用尽", "欠费",
	}
	for _, marker := range markers {
		if strings.Contains(message, marker) {
			return true
		}
	}
	// gRPC RESOURCE_EXHAUSTED is overloaded for both account quota and ordinary
	// request-rate limiting. Preserve it as an explicit exhaustion signal only
	// when the same error does not identify a transient rate limit.
	return strings.Contains(message, "resource_exhausted") &&
		!strings.Contains(message, "rate limit") &&
		!strings.Contains(message, "too many requests")
}

// quotaAwareTransport preserves Norma's normal retry behavior except for a 429
// whose body explicitly says the account quota/balance is exhausted. Norma's
// retry loop treats every 429 as transient; normalizing only that response to
// 402 lets a task router fail over immediately while retaining the original
// response body for provider-specific classification and audit logs.
type quotaAwareTransport struct {
	base http.RoundTripper
	// sessionHeaderKey, when non-empty, is the HTTP header name each request
	// carries; its value is the session id read from the request context. Empty
	// disables it. See Config.SessionHeaderKey.
	sessionHeaderKey string
	// userAgent, when non-empty, replaces the request's User-Agent header. Empty
	// keeps the SDK/Go default. See Config.UserAgent.
	userAgent string
	// stripHistoryThinking, when true, rewrites the anthropic request body to
	// drop replayed thinking blocks from message history. Only wired for
	// anthropic-format providers — OpenAI-family formats carry reasoning
	// differently and are left untouched. See Config.StripHistoryThinking.
	stripHistoryThinking bool
	// headerTimeout overrides llmResponseHeaderTimeout for tests (0 = setting).
	headerTimeout time.Duration
}

// responseHeaderTimeoutFor는 이번 요청에 응답 헤더 워치독을 켤지와 그 시간을 결정한다.
// 비스트리밍 요청(stream:false, Provider.Complete 경로)은 생성이 전부 끝나야 응답 헤더가
// 돌아온다. 여기에 첫 패킷 워치독을 걸면 느린 로컬 모델의 총 생성 시간에 상한을 거는 셈이며, 「모델이 아직
// 응답 중인데 중단됨」의 직접적인 근본 원인 중 하나였다. 이런 요청은 상위 ctx(작업 deadline/agent 벽시계)가
// 보호한다. 스트리밍 요청은 첫 패킷 보호를 유지한다. headerTimeout>0은 테스트 주입값이며 스트리밍 판단을 하지 않는다.
func (t quotaAwareTransport) responseHeaderTimeoutFor(req *http.Request) time.Duration {
	if t.headerTimeout > 0 {
		return t.headerTimeout
	}
	if !requestIsStreaming(req) {
		return 0
	}
	return llmResponseHeaderTimeout()
}

func (t quotaAwareTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// User-Agent override: net/http has already filled in Go-http-client/1.1 by
	// the time RoundTrip runs, so a plain Set is enough to replace it. Applying it
	// here (not at request construction) also covers the SDK's connect/empty
	// retries, which build their own requests.
	if t.userAgent != "" {
		req.Header.Set("User-Agent", t.userAgent)
	}
	// Custom session-id header: name is user-configured, value is THIS run's
	// session id (norma stashes it on the context via transcript.WithSessionID).
	// Stable across a session's turns and distinct across sessions — exactly what
	// a session-keyed prompt cache wants. Skipped when no session id is present.
	if t.sessionHeaderKey != "" {
		if sid := transcript.SessionIDFrom(req.Context()); sid != "" {
			req.Header.Set(t.sessionHeaderKey, sid)
		}
	}
	// History-thinking strip: rewrite the request body so replayed thinking
	// blocks never leave the process. Applied before the capture snapshot, so
	// the recorder shows exactly what the gateway receives. See
	// Config.StripHistoryThinking for why this is opt-in.
	if t.stripHistoryThinking {
		if stripped, ok := stripHistoryThinkingBody(req); ok {
			req = stripped
		}
	}
	// When LLM recording is on, the Recorder puts a Capture on the context so the
	// raw wire bodies can be persisted. This is the only layer that still sees
	// them: norma builds the request body internally and decodes the SSE response
	// before either reaches the recorder.
	// When LLM recording is on, the Recorder puts a Capture on the context so the
	// raw wire bodies can be persisted. This is the only layer that still sees
	// them: norma builds the request body internally and decodes the SSE response
	// before either reaches the recorder.
	// 응답 헤더 시간 초과(내부 버전 v0.12.70의 장점 도입, 7차 배치 A6): 게이트웨이가 연결만 받고 헤더를 돌려주지 않으면 run
	// deadline(수 시간)까지 매달린다. CAS 타이머로 「시간 초과」와 「응답 도착」을 상호 배타로 만들고, 응답 헤더가 돌아오면
	// 즉시 해제한다. 시간 초과는 failover-eligible 전송 오류로 반환한다.
	var (
		headerCancel  context.CancelFunc
		headerTimer   *time.Timer
		headerTimeout time.Duration
		headerFired   atomic.Bool
	)
	if d := t.responseHeaderTimeoutFor(req); d > 0 {
		headerTimeout = d
		var ctx context.Context
		ctx, headerCancel = context.WithCancel(req.Context())
		req = req.WithContext(ctx)
		headerTimer = time.AfterFunc(d, func() {
			if headerFired.CompareAndSwap(false, true) {
				headerCancel()
			}
		})
	}
	capt := llmrec.CaptureFrom(req.Context())
	capt.SetRequest(requestBodySnapshot(req))

	resp, err := t.base.RoundTrip(req)
	timedOut := false
	if headerTimer != nil {
		headerTimer.Stop()
		timedOut = !headerFired.CompareAndSwap(false, true)
	}
	if err != nil || resp == nil {
		if headerCancel != nil {
			headerCancel()
		}
		if headerTimeout > 0 && timedOut {
			return nil, fmt.Errorf("%w after %s: %v", errLLMResponseHeaderTimeout, headerTimeout, err)
		}
		return resp, err
	}
	if headerTimeout > 0 && timedOut {
		_ = resp.Body.Close()
		if headerCancel != nil {
			headerCancel()
		}
		return nil, fmt.Errorf("%w after %s", errLLMResponseHeaderTimeout, headerTimeout)
	}
	// 응답 헤더가 돌아옴: 워치독 ctx를 해제하고(앞당겨 취소하면 스트림 읽기가 끊김) body Close 때 반환하도록 바꾼다.
	if headerCancel != nil {
		resp.Body = &cancelOnCloseBody{ReadCloser: resp.Body, cancel: headerCancel}
	}
	// Tee rather than read: a 200 is an SSE stream that must keep streaming. The
	// 429 branch below reads through this wrapper, so its body lands in the
	// capture before being replaced.
	resp.Body = capt.TeeResponse(resp.StatusCode, resp.Body)

	if resp.StatusCode != http.StatusTooManyRequests {
		return resp, nil
	}
	body, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	if readErr != nil {
		return resp, nil
	}
	if IsQuotaExhaustedMessage(string(body)) {
		resp.StatusCode = http.StatusPaymentRequired
		resp.Status = "402 Payment Required"
	}
	return resp, nil
}

// stripHistoryThinkingBody rewrites the request so replayed thinking blocks are
// dropped from message history. Returns the rewritten request (ok=true) or the
// original (ok=false) when the body isn't a rewrite candidate — missing/unreadable
// body, non-block content, or nothing stripped. norma builds bodies from a
// *bytes.Reader, so replacing Body+GetBody+Content-Length is safe for the SDK's
// retry paths (they rebuild via GetBody).
func stripHistoryThinkingBody(req *http.Request) (*http.Request, bool) {
	if req.GetBody == nil {
		return req, false
	}
	rc, err := req.GetBody()
	if err != nil {
		return req, false
	}
	raw, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || len(raw) == 0 {
		return req, false
	}
	stripped, changed, err := stripThinkingFromAnthropicBody(raw)
	if err != nil || !changed {
		return req, false
	}
	body := bytes.NewReader(stripped)
	req.Body = io.NopCloser(body)
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(stripped)), nil
	}
	req.ContentLength = int64(len(stripped))
	return req, true
}

// stripThinkingFromAnthropicBody removes type=="thinking" blocks from every
// message in an anthropic /v1/messages body, then drops messages whose content
// collapses to empty (a thinking-only assistant turn). tool_result pairing is
// untouched: only assistant turns are ever removed, and a thinking-only turn by
// definition carries no tool_use. Blocks are handled as raw JSON so text/
// tool_use/tool_result fields survive byte-for-byte. Returns changed=false when
// no thinking block existed, so untouched requests keep their original body.
func stripThinkingFromAnthropicBody(raw []byte) ([]byte, bool, error) {
	var probe struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, false, err
	}
	changed := false
	kept := make([]json.RawMessage, 0, len(probe.Messages))
	for _, mraw := range probe.Messages {
		var m struct {
			Content json.RawMessage `json:"content"`
		}
		if err := json.Unmarshal(mraw, &m); err != nil {
			return nil, false, err
		}
		var blocks []json.RawMessage
		if err := json.Unmarshal(m.Content, &blocks); err != nil {
			kept = append(kept, mraw) // string content or unexpected shape — leave as-is
			continue
		}
		inner := make([]json.RawMessage, 0, len(blocks))
		for _, braw := range blocks {
			var b struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(braw, &b); err != nil {
				return nil, false, err
			}
			if b.Type == "thinking" {
				changed = true
				continue
			}
			inner = append(inner, braw)
		}
		if len(inner) == 0 {
			changed = true
			continue // thinking-only turn collapses away
		}
		if len(inner) == len(blocks) {
			kept = append(kept, mraw) // untouched message keeps its exact bytes
			continue
		}
		content, err := json.Marshal(inner)
		if err != nil {
			return nil, false, err
		}
		var generic map[string]json.RawMessage
		if err := json.Unmarshal(mraw, &generic); err != nil {
			return nil, false, err
		}
		generic["content"] = content
		mout, err := json.Marshal(generic)
		if err != nil {
			return nil, false, err
		}
		kept = append(kept, mout)
	}
	if !changed {
		return nil, false, nil
	}
	var generic map[string]json.RawMessage
	if err := json.Unmarshal(raw, &generic); err != nil {
		return nil, false, err
	}
	msgs, err := json.Marshal(kept)
	if err != nil {
		return nil, false, err
	}
	generic["messages"] = msgs
	out, err := json.Marshal(generic)
	if err != nil {
		return nil, false, err
	}
	return out, true, nil
}

// requestBodySnapshot copies an outgoing request body without consuming it.
// norma builds every model request from a *bytes.Reader, so net/http populates
// GetBody and the copy has no effect on what gets sent.
func requestBodySnapshot(req *http.Request) string {
	if req.GetBody == nil {
		return ""
	}
	rc, err := req.GetBody()
	if err != nil {
		return ""
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		return ""
	}
	return string(b)
}

func quotaAwareHTTPClient(proxy, sessionHeaderKey, userAgent string, stripHistoryThinking bool) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	proxy = strings.TrimSpace(proxy)
	if proxy == "" {
		transport.Proxy = nil // 비워 둠=직접 연결, HTTP_PROXY/HTTPS_PROXY 환경 변수로 폴백하지 않음
	} else {
		proxyURL, err := url.Parse(proxy)
		if err != nil {
			return nil, fmt.Errorf("llm: invalid proxy %q: %w", proxy, err)
		}
		switch proxyURL.Scheme {
		case "http", "https", "socks5":
		case "":
			return nil, fmt.Errorf("llm: proxy %q missing scheme (use http://, https:// or socks5://)", proxy)
		default:
			return nil, fmt.Errorf("llm: unsupported proxy scheme %q (use http, https or socks5)", proxyURL.Scheme)
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	return &http.Client{Transport: quotaAwareTransport{base: transport, sessionHeaderKey: strings.TrimSpace(sessionHeaderKey), userAgent: sanitizeUserAgent(userAgent), stripHistoryThinking: stripHistoryThinking, headerTimeout: llmResponseHeaderTimeout()}}, nil
}

// sanitizeUserAgent makes any user-supplied UA safe to send as a single HTTP
// header value: trim the ends and turn control characters (CR/LF above all)
// into spaces. The save path already rejects CR/LF, but a profile edited
// directly in the DB must not be able to break every model request.
func sanitizeUserAgent(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if r == '\t' || r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

// errLLMResponseHeaderTimeout covers the window BEFORE HTTP response headers
// arrive. idleTimeoutBody only starts reading after RoundTrip returns; a gateway
// that accepts the connection then never sends headers used to hang until the
// run deadline (hours). Treated as a failover-eligible transport error.
// (내부 버전 v0.12.70의 장점 도입, 7차 배치 A6.)
var errLLMResponseHeaderTimeout = errors.New("llm response header timeout")

// v0.12.93에서 가져옴(엔지니어링 검토 P1-3) 타임아웃 단계 분리, 대응 환경 변수
// POJUN_LLM_RESPONSE_HEADER_SECONDS: 응답 헤더 대기와 스트림 유휴는 서로 다른 단계다.
// 로컬의 느린 모델(vLLM/Ollama 콜드 로드, 대기열, 긴 사고)은 첫 바이트가 스트림 유휴 임계값을 넘을 수 있지만
// 바이트가 흐르기 시작하면 완전히 정상이다. 두 잣대를 하나로 합치면(옛 구현
// llmResponseHeaderTimeout==defaultStreamIdleTimeout) 「모델이 아직 정상 생성 중」인 것을
// 타임아웃으로 오판한다. 스트리밍 요청: SSE가 먼저 200을 돌려주고 token 단위로 보내므로 첫 패킷 보호는 이 키가 맡는다.
// 비스트리밍 요청(stream:false): 응답 헤더는 생성이 전부 끝나야 돌아오므로 이 워치독을 걸면
// 느린 모델의 총 생성 시간에 상한을 거는 셈이다. 비스트리밍은 응답 헤더 워치독을 켜지 않고 상위 ctx(작업
// deadline / agent run 벽시계)가 보호한다.
const (
	defaultResponseHeaderTimeoutSec = 300
	minResponseHeaderTimeoutSec     = 10
	maxResponseHeaderTimeoutSec     = 7200
)

// responseHeaderOverride는 「첫 패킷 응답 헤더 타임아웃」의 런타임 값이다(설정 화면 연결용으로 예약):
// 0=미설정(환경 변수/기본값 사용), -1=첫 패킷 워치독 끄기(비권장, 업스트림이 무한정 멈출 수 있음), >0=초.
var responseHeaderOverride atomic.Int64

// SetResponseHeaderSeconds는 server가 시작할 때와 설정을 저장할 때 호출한다. 환경 변수
// POJUN_LLM_RESPONSE_HEADER_SECONDS가 여전히 우선한다(운영 비상 스위치).
func SetResponseHeaderSeconds(v int) {
	if v < 0 {
		v = -1
	} else if v > 0 && v < minResponseHeaderTimeoutSec {
		v = minResponseHeaderTimeoutSec
	}
	responseHeaderOverride.Store(int64(v))
}

// llmResponseHeaderTimeout은 「HTTP 응답 헤더 도착 전」의 대기 상한을 반환한다(v0.12.93부터
// 스트림 유휴와 분리). 스트리밍 기본값 300s: 추론 모델은 오래 생각하고 로컬 모델은 콜드 로드 대기가 있지만, SSE
// 게이트웨이는 헤더를 먼저 보낸 뒤 스트림을 밀어 준다. 비스트리밍 요청에는 적용하지 않는다(requestIsStreaming 참고). -1/<=0이면 이 계층을 끈다.
func llmResponseHeaderTimeout() time.Duration {
	if v := strings.TrimSpace(os.Getenv("POJUN_LLM_RESPONSE_HEADER_SECONDS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			if n <= 0 {
				return 0
			}
			if n >= minResponseHeaderTimeoutSec && n <= maxResponseHeaderTimeoutSec {
				return time.Duration(n) * time.Second
			}
		}
	}
	if n := responseHeaderOverride.Load(); n != 0 {
		if n < 0 {
			return 0
		}
		return time.Duration(n) * time.Second
	}
	return defaultResponseHeaderTimeoutSec * time.Second
}

// requestIsStreaming은 나가는 LLM 요청이 스트리밍(SSE)인지 판단한다. norma의 세 형식은
// 모두 요청 JSON에 "stream": true/false를 명시적으로 넣는다. SDK의 연결/빈 응답 재시도는
// req.GetBody로 요청을 다시 만들며, 이 함수는 매번 GetBody에서 새로 읽고 요청을 바꾸지 않는다.
// 읽기/해석에 실패하면 스트리밍으로 처리한다(보수적: 워치독 보호를 유지).
func requestIsStreaming(req *http.Request) bool {
	if req == nil || req.GetBody == nil {
		return true
	}
	rc, err := req.GetBody()
	if err != nil {
		return true
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, 1<<20))
	if err != nil || len(raw) == 0 {
		return true
	}
	var probe struct {
		Stream *bool `json:"stream"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return true
	}
	if probe.Stream == nil {
		return true
	}
	return *probe.Stream
}

// cancelOnCloseBody releases the per-request header-watchdog context when the
// response body is closed (canceling it earlier would abort stream reads).
type cancelOnCloseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelOnCloseBody) Close() error {
	err := b.ReadCloser.Close()
	if b.cancel != nil {
		b.cancel()
	}
	return err
}

// logTestConnection prints the raw HTTP status code(s) and response body of a
// connection test to the server log, so "테스트 클릭" leaves a diagnosable trail of
// exactly what the gateway returned — 401 bodies, quota text, empty frames — not
// just the collapsed ok/err the UI shows. Bodies are clipped to keep a chatty
// SSE stream from flooding the log.
func logTestConnection(c Config, capt *llmrec.Capture) {
	attempts := capt.Attempts()
	if len(attempts) == 0 {
		log.Printf("[llm-test] %s / %s @ %s — HTTP 요청을 하나도 보내지 못했습니다(설정 파싱 또는 연결 수립 단계에서 실패)",
			c.Provider(), c.Model, c.BaseURL)
		return
	}
	for i, a := range attempts {
		// 성공 응답 본문은 SSE 스트림이며 모델 사고/정식 답변을 포함한다(사용자 목표 내용이 있을 수도 있음).
		// 연결 테스트가 통과하면 상태 코드와 크기만 필요하므로 본문은 서버 로그에 남기지 않는다.
		// (내부 버전 v0.12.68의 장점 도입, 4차 배치 #9.)
		if a.Status >= 200 && a.Status < 300 {
			log.Printf("[llm-test] %s / %s @ %s — 시도 %d/%d HTTP %d(성공, 응답 %d바이트, 본문은 로그에 남기지 않음)",
				c.Provider(), c.Model, c.BaseURL, i+1, len(attempts), a.Status, len(a.Body))
			continue
		}
		log.Printf("[llm-test] %s / %s @ %s — 시도 %d/%d HTTP %d\n응답 본문: %s",
			c.Provider(), c.Model, c.BaseURL, i+1, len(attempts), a.Status, clipBody(a.Body))
	}
}

// clipBody trims a wire body for logging. 4K is plenty to show an error JSON or
// the head of an SSE stream while bounding a runaway response.
func clipBody(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "(비어 있음)"
	}
	const max = 4096
	if len(s) > max {
		return s[:max] + fmt.Sprintf("…(잘림, 총 %d바이트)", len(s))
	}
	return s
}

// TestConnection makes a minimal real completion to verify the provider/model/
// endpoint/key actually work. Returns the round-trip latency and the model's
// reply text.
func TestConnection(ctx context.Context, c Config) (time.Duration, string, error) {
	prov, err := c.NewProvider()
	if err != nil {
		return 0, "", err
	}
	// 연결 테스트의 벽시계 시간은 설정으로 정한다(Config.TestTimeoutSeconds, 엔지니어링 검토 P1-3,
	// 기본 60s. 로컬의 느린 모델이 콜드 로드/대기열로 예전의 고정값 30s를 넘으면 「모델은 아직 생성 중」인데
	// 끊겨 저장 화면에 빨간 「테스트 실패」가 떠서 런타임 동작과 어긋났다).
	timeout := time.Duration(c.TestTimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < timeout {
		timeout = time.Until(deadline) // 호출자가 이미 더 빠듯한 예산을 주었으면 그것을 따른다
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// 원본 wire 메시지 캡처: 연결 테스트에서 가장 봐야 할 것은 게이트웨이가 도대체 무엇을 돌려줬는가(상태 코드+응답 본문)인데,
	// norma가 응답을 StreamEvent로 디코딩하면 이것이 사라진다. quotaAwareTransport는
	// context에서 이 Capture를 찾아 HTTP 시도마다 상태 코드와 body를 채운다.
	ctx, capt := llmrec.NewCapture(ctx)
	defer logTestConnection(c, capt)
	// 연결 테스트는 단발 전송 경로라 agentcore의 세션 루프를 거치지 않으므로 context에
	// session id를 거는 주체가 없다. SessionHeaderKey가 설정된 엔드포인트(예: opencode zen은
	// x-opencode-session 헤더를 강제하며 없으면 바로 400 MissingSessionID)에서는 이 때문에 "대화는 정상인데
	// 테스트를 클릭하면 400"이라는 차이가 생긴다. 여기서 일회성 무작위 session id를 걸어 테스트와 실제 대화가 같은
	// 헤더 전송 로직을 쓰게 한다. SessionHeaderKey가 없는 엔드포인트는 이를 읽지 않으므로 부작용이 없다.
	ctx = transcript.WithSessionID(ctx, "conntest-"+transcript.NewSessionID())
	start := time.Now()
	// MaxTokens는 넉넉히 준다. 추론 모델(예: deepseek-v4-pro)은 답을 내기 전에 긴
	// 사고를 먼저 만든다(실측상 "ping" 한 마디에도 ~2900 token 소모). 32만 주면 모델이 계속 "사고 단계"에 머물다가
	// 출력 상한에 부딪혀(finish=length) 잘리고, 연결 테스트는 통과로 치더라도(err=nil)
	// "중단됨/length/resume"으로 엉망으로 표시된다. 예산을 충분히 주어 OK를 깨끗하게 내보내게 한다(finish=stop).
	// EscalateMaxTokens는 false로 유지한다. 잘렸다고 한도를 올려 재시도하지 않아 resume 루프가 헛되이 소모하는 것을 막는다.
	reply, err := agentcore.Run(ctx, agentcore.Options{
		Provider:       prov,
		SystemPrompt:   []string{"연결 테스트입니다. 두 글자 OK만 바로 출력하세요. 생각하거나 설명하거나 다른 것을 출력하지 마세요."},
		PermissionMode: acperm.ModeBypass,
		MaxTurns:       1,
		MaxTokens:      8192,
		NonStreaming:   !c.Stream, // 이 profile의 실제 송수신 모드로 연결 테스트를 한다
	}, "ping")
	lat := time.Since(start)
	if err != nil {
		return lat, "", err
	}
	// err==nil만으로는 부족하다. 요청은 통했지만 모델이 한 글자도 내보내지 않는 경우가 실제로 있다(사고가 예산을 다 태움,
	// 본문이 안전 정책에 삼켜짐, 호환 계층이 content를 버림). 이런 설정은 세션에서는 "대답 없음"인데
	// 테스트는 성공으로 보고한다. 바로 이 항목이 없애려는 차이다. 보이는 본문이 없으면 모두 실패로 판정한다.
	reply = strings.TrimSpace(reply)
	if reply == "" {
		return lat, "", fmt.Errorf("모델 응답 내용이 없습니다(요청은 통했지만 텍스트가 반환되지 않음)")
	}
	return lat, reply, nil
}
