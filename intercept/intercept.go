// Package intercept implements the user-configurable tool-call interception layer.
// Rules are loaded from the database, cached in memory, and evaluated in priority
// order (highest first) on every PreToolUse event. Three actions are supported:
//
//   - allow: immediately permits the call, skipping lower-priority rules.
//   - deny:  blocks the call and returns a message to the model.
//   - ask:   blocks the call, creates an intercept_pending record, writes an
//     activity to the active conversation, then waits for the user to approve or
//     deny via the /api/intercept/pending/{id}/decide endpoint.
//
// The timeout behaviour is configurable at runtime via SetTimeoutConfig.
package intercept

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JaewonB37/Artex-Strike/db"
)

// ctxKey is the unexported context key type to avoid collisions.
type ctxKey int

// ConvIDKey stores the active conversation ID in a context.Context so the
// interceptor can associate "ask" pending records with the right conversation.
const ConvIDKey ctxKey = 0

// WithConvID returns a child context carrying convID.
func WithConvID(ctx context.Context, convID int64) context.Context {
	return context.WithValue(ctx, ConvIDKey, convID)
}

// ConvIDFromContext extracts the conversation ID (0 if absent).
func ConvIDFromContext(ctx context.Context) int64 {
	v, _ := ctx.Value(ConvIDKey).(int64)
	return v
}

// taskCtxKey is a separate unexported key type for task context values.
type taskCtxKey int

const (
	taskInfoCtxKey taskCtxKey = 1
	taskEmitCtxKey taskCtxKey = 2
	// autopilotCtxKey는 자율 진행 스위치의 읽기 함수다(호출마다 현재 값을 조회해 중간에 끄면
	// 다음 계획/실행부터 일반 작업 의미로 돌아간다).
	autopilotCtxKey taskCtxKey = 3
)

// WithAutopilot은 자율 진행 스위치 읽기 함수를 주입한다(nil/false = 일반 작업).
// 시스템 프롬프트 끝에 자율 진행 꼬리를 붙일지만 정하며 승인과 차단 의미는 바꾸지 않는다.
func WithAutopilot(ctx context.Context, enabled func() bool) context.Context {
	return context.WithValue(ctx, autopilotCtxKey, enabled)
}

// AutopilotFromContext는 자율 진행 스위치 읽기 함수를 가져온다. 주입이 없으면 nil.
func AutopilotFromContext(ctx context.Context) func() bool {
	f, _ := ctx.Value(autopilotCtxKey).(func() bool)
	return f
}

type taskCtxInfo struct{ taskID, agentName string }

// WithTaskContext injects task metadata and an emit function into ctx so that
// HandleAsk can tag pending records and write intercept_request activities to
// the task's exploration stream (making them appear inline in session transcripts).
func WithTaskContext(ctx context.Context, taskID, agentName string, emit func(db.Activity)) context.Context {
	ctx = context.WithValue(ctx, taskInfoCtxKey, taskCtxInfo{taskID, agentName})
	if emit != nil {
		ctx = context.WithValue(ctx, taskEmitCtxKey, emit)
	}
	return ctx
}

func taskInfoFromCtx(ctx context.Context) (taskID, agentName string) {
	if v, ok := ctx.Value(taskInfoCtxKey).(taskCtxInfo); ok {
		return v.taskID, v.agentName
	}
	return "", ""
}

func taskEmitFromCtx(ctx context.Context) func(db.Activity) {
	f, _ := ctx.Value(taskEmitCtxKey).(func(db.Activity))
	return f
}

// compiledRule is an InterceptRule with the regex pre-compiled (nil for string rules).
type compiledRule struct {
	db.InterceptRule
	re *regexp.Regexp
}

// pendingManager tracks in-flight "ask" requests via per-request channels.
type pendingManager struct {
	mu sync.Mutex
	ch map[int64]chan bool
}

func newPendingManager() *pendingManager { return &pendingManager{ch: map[int64]chan bool{}} }

func (p *pendingManager) add(id int64) chan bool {
	ch := make(chan bool, 1)
	p.mu.Lock()
	p.ch[id] = ch
	p.mu.Unlock()
	return ch
}

func (p *pendingManager) resolve(id int64, allowed bool) {
	p.mu.Lock()
	ch, ok := p.ch[id]
	delete(p.ch, id)
	p.mu.Unlock()
	if ok {
		ch <- allowed
	}
}

func (p *pendingManager) remove(id int64) {
	p.mu.Lock()
	delete(p.ch, id)
	p.mu.Unlock()
}

// Reviewer runs the LLM fallback judge for one tool call and returns its verdict
// as a Decision (Action ∈ allow|ask|deny; empty Action means the reply could not
// be parsed). It is injected by the server layer so the intercept package stays
// free of any llm dependency. profileID == 0 means "use the active/default profile".
type Reviewer func(ctx context.Context, profileID int64, prompt string, input ReviewInput) (Decision, error)

// Interceptor loads intercept rules from the database and evaluates them on
// tool calls. It is safe for concurrent use.
type Interceptor struct {
	db           *db.DB
	mu           sync.RWMutex
	cached       []compiledRule  // sorted by priority DESC; nil means not loaded yet
	enabledTools map[string]bool // nil means not loaded yet
	pending      *pendingManager
	reviewer     Reviewer // nil = LLM fallback judge not wired
}

// SetReviewer installs the LLM fallback judge callback. Passing nil disables it.
func (i *Interceptor) SetReviewer(r Reviewer) {
	i.mu.Lock()
	i.reviewer = r
	i.mu.Unlock()
}

// defaultEnabledTools is the hard-coded set of tools that enter the intercept
// rule system when no intercept_enabled_tools setting has been saved.
// goal_met은 한 문장으로 작업 전체를 끝내며 prove_goal 증거 사슬을 타지 않는다(v0.3.88 점검 S3) —
// 집합에 넣으면 규칙에 걸릴 수 있다(내장 judge 규칙 「goal_met 마무리 판단」이 V5 seed로 저장).
var defaultEnabledTools = []string{
	"Bash", "WebFetch", "web_search",
	"shell_open", "shell_send",
	"listener_start", "listener_stop",
	"goal_met",
	"Write", "Edit", "MultiEdit",
	// 네이티브 C2 / Payload Lab(스크립트 임플란트): 포트 열기 / 페이로드 생성 / 승인 / 명령 하달.
	// 집합에 넣으면 내장 ask 규칙 「[内置] 原生 C2 监听/载荷/任务」에 걸려 사람 확인으로 넘어간다.
	// 읽기 전용 조회 도구(c2_sessions 등)는 집합에 넣지 않으며 승인도 거치지 않는다.
	"c2_listener_create", "c2_listener_start", "c2_listener_stop",
	"c2_payload", "c2_session_approve",
	"c2_task", "c2_task_approve", "c2_task_cancel",
	"payload_generate",
}

// New creates an Interceptor backed by d. The rule cache is lazy-loaded on
// first use.
func New(d *db.DB) *Interceptor {
	return &Interceptor{db: d, pending: newPendingManager()}
}

// Invalidate clears the in-memory rule cache and the enabled-tools cache.
// The next call to Match or IsToolEnabled will reload from the database.
// Call this after any CRUD operation on rules or tool config.
func (i *Interceptor) Invalidate() {
	i.mu.Lock()
	i.cached = nil
	i.enabledTools = nil
	i.mu.Unlock()
}

// SetRulesInMemory replaces the in-memory rule cache with the given rules.
//
// 용도: 「규칙 → 판정 → allow/deny/ask」 경로를 DB 없이 끝까지 검증한다(Match의 규칙 원천은
// db.ListInterceptRules인데 단위 테스트는 PG를 못 얻는다). 운영 경로는 쓰지 않는다 — 규칙은 여전히 DB에서 로드.
//
// 넘긴 규칙은 priority DESC, id ASC로 정렬(DB 로드 순서와 동일)하고 정규식은 미리 컴파일한다.
// 컴파일에 실패한 규칙은 건너뛴다(loadLocked와 같은 동작).
func (i *Interceptor) SetRulesInMemory(rules []db.InterceptRule) {
	out := make([]compiledRule, 0, len(rules))
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		cr := compiledRule{InterceptRule: r}
		if r.MatchType == "regex" {
			re, err := regexp.Compile(r.Pattern)
			if err != nil {
				continue
			}
			cr.re = re
		}
		out = append(out, cr)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority > out[j].Priority
		}
		return out[i].ID < out[j].ID
	})
	i.mu.Lock()
	i.cached = out
	i.mu.Unlock()
}

func (i *Interceptor) loadLocked() error {
	// nil db(server가 아직 DB에 연결 안 됨): 로드할 규칙은 없지만 **panic해서는 안 된다** —
	// 차단은 도구 호출의 동기 경로에 있어 죽으면 agent 프로세스 전체가 죽는다.
	// judgeConfig는 nil db 보호가 이미 있고, 여기서 규칙 쪽을 보충한다.
	if i == nil || i.db == nil {
		// SetRulesInMemory로 이미 주입한 규칙이 있으면 **덮어쓰지 않는다** — DB 없이 「규칙 → 판정」 경로를
		// 검증하려고 주입한 것이다.
		if i.cached == nil {
			i.cached = []compiledRule{}
		}
		m := make(map[string]bool, len(defaultEnabledTools))
		for _, n := range defaultEnabledTools {
			m[n] = true
		}
		i.enabledTools = m
		return nil
	}
	rules, err := i.db.ListInterceptRules()
	if err != nil {
		return err
	}
	var out []compiledRule
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		cr := compiledRule{InterceptRule: r}
		if r.MatchType == "regex" {
			re, err := regexp.Compile(r.Pattern)
			if err != nil {
				continue // skip rules with bad regex rather than crashing
			}
			cr.re = re
		}
		out = append(out, cr)
	}
	i.cached = out

	// Load enabled-tools set from settings, falling back to hard-coded defaults.
	val, ok, _ := i.db.GetSetting("intercept_enabled_tools")
	if !ok {
		m := make(map[string]bool, len(defaultEnabledTools))
		for _, n := range defaultEnabledTools {
			m[n] = true
		}
		i.enabledTools = m
	} else {
		var names []string
		if json.Unmarshal([]byte(val), &names) != nil {
			i.enabledTools = map[string]bool{}
		} else {
			m := make(map[string]bool, len(names))
			for _, n := range names {
				m[n] = true
			}
			i.enabledTools = m
		}
	}
	return nil
}

func (i *Interceptor) rules() ([]compiledRule, error) {
	i.mu.RLock()
	if i.cached != nil {
		out := i.cached
		i.mu.RUnlock()
		return out, nil
	}
	i.mu.RUnlock()

	i.mu.Lock()
	defer i.mu.Unlock()
	if i.cached != nil {
		return i.cached, nil
	}
	if err := i.loadLocked(); err != nil {
		return nil, err
	}
	return i.cached, nil
}

// IsToolEnabled returns true if the named tool is in the intercept-enabled set
// (i.e. it should enter the rule-matching path). Uses the same double-check lock
// pattern as rules().
func (i *Interceptor) IsToolEnabled(name string) bool {
	i.mu.RLock()
	if i.enabledTools != nil {
		v := i.enabledTools[name]
		i.mu.RUnlock()
		return v
	}
	i.mu.RUnlock()

	i.mu.Lock()
	defer i.mu.Unlock()
	if i.enabledTools == nil {
		_ = i.loadLocked()
	}
	return i.enabledTools[name]
}

// GetEnabledTools returns the ordered list of tool names that are currently
// configured to enter the intercept rule system. When the setting has never been
// saved the hard-coded default list is returned.
func (i *Interceptor) GetEnabledTools() ([]string, error) {
	val, ok, err := i.db.GetSetting("intercept_enabled_tools")
	if err != nil {
		return nil, err
	}
	if !ok {
		out := make([]string, len(defaultEnabledTools))
		copy(out, defaultEnabledTools)
		return out, nil
	}
	var names []string
	if err := json.Unmarshal([]byte(val), &names); err != nil {
		return []string{}, nil
	}
	return names, nil
}

// SetEnabledTools persists the list of tool names that should enter the intercept
// rule system, then invalidates the cache so the next call picks up the new list.
func (i *Interceptor) SetEnabledTools(tools []string) error {
	b, err := json.Marshal(tools)
	if err != nil {
		return err
	}
	if err := i.db.SetSetting("intercept_enabled_tools", string(b)); err != nil {
		return err
	}
	i.Invalidate()
	return nil
}

// Decision is the outcome of a successful rule match.
type Decision struct {
	ModelInput       json.RawMessage
	ModelInputDigest string
	ModelFallback    bool
	RuleName         string
	ConfigDigest     string
	ProfileID        int64
	Action           string // "allow" | "deny" | "ask"
	Message          string
	RuleID           int64
	TimeoutEnabled   bool
	TimeoutSeconds   int
	TimeoutAction    string // "deny" | "allow"
}

// --- LLM fallback judge ---

// Judge settings keys (stored in the settings KV table). See docs §3.
const (
	settingJudgeEnabled          = "llm_judge_enabled"
	settingJudgeProfileID        = "llm_judge_profile_id"
	settingJudgePrompt           = "llm_judge_prompt"
	settingJudgeTimeoutSecs      = "llm_judge_timeout_seconds"
	settingJudgeFailAction       = "llm_judge_fail_action"
	settingJudgeAskTimeoutSecs   = "llm_judge_ask_timeout_seconds"
	settingJudgeAskTimeoutAction = "llm_judge_ask_timeout_action"

	// ask 승인(규칙이 timeout을 선언하지 않았을 때)의 전역 최후 상한. 규칙 수준 TimeoutEnabled 밖의
	// 마지막 벽이다: 승인자가 자리를 비워도 worker가 무한정 멈춰서는 안 된다(v0.3.88 점검 S2).
	settingAskDefaultTimeoutSecs = "intercept_ask_default_timeout_seconds"
)

// defaultAskTimeoutSecs: 6시간. 의미가 judge 쪽 180s와 다르다 — 여기는 「규칙은 사람의 결정을
// 요구했지만 얼마나 기다릴지 아무도 선언 안 함」이며, **운영자가 출근하기를** 기다리는 것이라 근무일
// 안의 규모를 넉넉히 준다. 시간이 되면 deny로 마무리(거부가 항상 ask류 규칙의 안전 쪽)하며,
// 결과는 승인 이력(status=timeout)에 남아 추적할 수 있다.

// Judge default values.
//
// 이 기본값은 「사람이 컴퓨터 앞에 없는」 상황 기준이다:
//
//   - 판정 타임아웃 90s(15s 아님): 사고를 켠 모델(MiniMax-M3.1 / Claude extended thinking)은
//     사고만 십수 초라 15s면 「모델이 생각 중」을 실패로 오판해 판정마다 대체 정책에 빠진다 —
//     사고를 켠 상황에서는 판정을 안 켠 것과 같다.
//   - 판정 실패 → 사람에게(allow 아님): allow는 「모델이 죽으면 → 관문이 자동 개방」인데,
//     모델이 죽는 원인은 흔히 설정 문제(thinking 비호환, 할당량 소진, 상위 5xx)이며 이때 자동 허용은
//     통제 전체를 조용히 무력화한다.
//   - 사람 승인 타임아웃 → 허용(deny 아님): ask는 worker를 **동기 블로킹**해 사람을 기다린다.
//     운영자가 없을 때 deny는 작업을 여기 묶어 침투 체인 전체를 멈추는 것과 같고, 허용은 이번 호출만
//     계속하게 할 뿐이며 사후에 「차단 승인」 페이지에서 기록을 보고 추인할 수 있다.
//     정말 파괴를 막으려면 방어선은 「사람이 제때 확인 안 함」이 아니라 「규칙 적중 → 모델 판정」 계층에 둬야 한다.
//   - 사람 승인 타임아웃 180s: 3분이면 운영자가 돌아와 한 번 볼 만하다.
const (
	// defaultJudgeTimeoutSecs는 모델 판정의 벽시계 상한이다.
	//
	// 더 짧지 않고 180인 이유: 사고형 모델의 판정 시간은 명령 길이에 따라 다르고(실측 짧은 명령 4~26초,
	// 긴 명령 — 수백~천 자의 shell 스크립트 — 은 훨씬 오래), 본문이 비면 예산을 올려 재시도
	// (32768 → 65536)하며 재시도도 같은 타임아웃 창 안에 들어야 한다. 시간이 짧으면
	// 「모델이 실제로 판정할 수 있는」 경우를 타임아웃 실패로 오판한다.
	defaultJudgeTimeoutSecs = 180
	defaultJudgeFailAction       = "ask"
	defaultJudgeAskTimeoutSecs   = 180
	defaultJudgeAskTimeoutAction = "allow"

	// ask 전역 최후 상한: 6h(settingAskDefaultTimeoutSecs 주석 참조).
	defaultAskTimeoutSecs = 6 * 60 * 60
)

// JudgeConfig is the resolved LLM-fallback-judge configuration. Prompt is always
// non-empty (falls back to DefaultJudgePrompt).
type JudgeConfig struct {
	Enabled           bool   `json:"enabled"`
	ProfileID         int64  `json:"profile_id"` // 0 = follow active/default
	Prompt            string `json:"prompt"`
	TimeoutSeconds    int    `json:"timeout_seconds"`
	FailAction        string `json:"fail_action"` // allow|ask|deny
	AskTimeoutSeconds int    `json:"ask_timeout_seconds"`
	AskTimeoutAction  string `json:"ask_timeout_action"` // allow|deny
}

// judgeConfig reads the judge configuration from settings, applying defaults for
// missing/invalid keys. Read fresh on each fallback judgement — the LLM call that
// follows dwarfs a few KV reads, and freshness avoids a cache-invalidation path.
func (i *Interceptor) judgeConfig() JudgeConfig {
	// nil db(server가 아직 DB에 연결 안 됨): 모두 기본값. 여기서 panic하지 말 것 —
	// 판정은 도구 호출의 동기 경로에 있어 죽으면 agent 프로세스 전체가 죽는다.
	if i == nil || i.db == nil {
		return JudgeConfig{
			Enabled:           false,
			ProfileID:         0,
			Prompt:            DefaultJudgePrompt,
			TimeoutSeconds:    defaultJudgeTimeoutSecs,
			FailAction:        defaultJudgeFailAction,
			AskTimeoutSeconds: defaultJudgeAskTimeoutSecs,
			AskTimeoutAction:  defaultJudgeAskTimeoutAction,
		}
	}
	c := JudgeConfig{
		Enabled:           i.db.GetBool(settingJudgeEnabled, false),
		ProfileID:         int64(i.getSettingInt(settingJudgeProfileID, 0)),
		TimeoutSeconds:    i.getSettingInt(settingJudgeTimeoutSecs, defaultJudgeTimeoutSecs),
		FailAction:        i.getSettingChoice(settingJudgeFailAction, defaultJudgeFailAction, "allow", "ask", "deny"),
		AskTimeoutSeconds: i.getSettingInt(settingJudgeAskTimeoutSecs, defaultJudgeAskTimeoutSecs),
		AskTimeoutAction:  i.getSettingChoice(settingJudgeAskTimeoutAction, defaultJudgeAskTimeoutAction, "allow", "deny"),
	}
	// Prompt: stored value if non-empty, else the built-in template.
	if v, ok, _ := i.db.GetSetting(settingJudgePrompt); ok && strings.TrimSpace(v) != "" {
		c.Prompt = v
	} else {
		c.Prompt = DefaultJudgePrompt
	}
	if c.TimeoutSeconds <= 0 {
		c.TimeoutSeconds = defaultJudgeTimeoutSecs
	}
	if c.AskTimeoutSeconds <= 0 {
		c.AskTimeoutSeconds = defaultJudgeAskTimeoutSecs
	}
	return c
}

// DefaultJudgeTimeoutSeconds는 판정의 기본 벽시계 상한(초)을 반환한다.
//
// server 계층 테스트 단언용으로 export: 사고형 모델의 판정 시간은 명령 길이에 따라 다르고
// 긴 명령은 훨씬 오래 걸리며 본문이 비면 예산을 올려 재시도해야 한다 — 타임아웃이 짧으면
// 「모델이 실제로 판정할 수 있는」 경우를 타임아웃 실패로 오판한다.
func DefaultJudgeTimeoutSeconds() int { return defaultJudgeTimeoutSecs }

func (i *Interceptor) getSettingInt(key string, def int) int {
	v, ok, err := i.db.GetSetting(key)
	if err != nil || !ok {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return def
	}
	return n
}

func (i *Interceptor) getSettingChoice(key, def string, allowed ...string) string {
	v, ok, err := i.db.GetSetting(key)
	if err != nil || !ok {
		return def
	}
	v = strings.TrimSpace(v)
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	return def
}

// GetJudgeConfig returns the resolved judge configuration for the API/UI. Prompt
// is the effective prompt (built-in template when unset), so the UI can prefill.
func (i *Interceptor) GetJudgeConfig() JudgeConfig { return i.judgeConfig() }

// SetJudgeConfig persists the judge configuration. An empty Prompt clears the
// override (the built-in template is used again).
func (i *Interceptor) SetJudgeConfig(c JudgeConfig) error {
	if err := i.db.SetBool(settingJudgeEnabled, c.Enabled); err != nil {
		return err
	}
	if err := i.db.SetSetting(settingJudgeProfileID, strconv.FormatInt(c.ProfileID, 10)); err != nil {
		return err
	}
	// Store the prompt only when it differs from the built-in template, so version
	// updates to DefaultJudgePrompt flow through for users who never customized it.
	promptToStore := ""
	if strings.TrimSpace(c.Prompt) != "" && strings.TrimSpace(c.Prompt) != strings.TrimSpace(DefaultJudgePrompt) {
		promptToStore = c.Prompt
	}
	if err := i.db.SetSetting(settingJudgePrompt, promptToStore); err != nil {
		return err
	}
	if err := i.db.SetSetting(settingJudgeTimeoutSecs, strconv.Itoa(c.TimeoutSeconds)); err != nil {
		return err
	}
	if err := i.db.SetSetting(settingJudgeFailAction, c.FailAction); err != nil {
		return err
	}
	if err := i.db.SetSetting(settingJudgeAskTimeoutSecs, strconv.Itoa(c.AskTimeoutSeconds)); err != nil {
		return err
	}
	if err := i.db.SetSetting(settingJudgeAskTimeoutAction, c.AskTimeoutAction); err != nil {
		return err
	}
	return nil
}

// Judge runs the LLM fallback judge for a tool call that matched no rule. It
// returns (Decision, true) when the judge produced a terminal verdict, or
// (Decision{}, false) when the fallback is disabled or not wired (caller then
// keeps the current behavior: allow). On model error or an unparseable reply it
// falls back to the configured FailAction. Ask verdicts carry the human-approval
// timeout so the existing HandleAsk consumes them unchanged.
func (i *Interceptor) Judge(ctx context.Context, tool string, arguments json.RawMessage) (Decision, bool) {
	return i.judge(ctx, tool, arguments, false, RuleTimeout{})
}

// RuleTimeout is a rule's explicit timeout declaration.
//
// 규칙은 「타임아웃/실패 때 어떻게 할지」를 스스로 선언할 수 있다 — 규칙 작성자의 명시 선언이며
// 전역 judge 설정보다 우선한다. 영값(Enabled=false)은 「규칙이 말 안 함, 전역을 따름」.
//
// 필요한 이유: 규칙과 판정은 두 층이다. 전역 설정은 「모델 판정이 대비할 때 이런 호출의 타임아웃을
// 어떻게 할지」에 답하고, 「디스크 파괴 금지」 규칙이 원하는 것은 「모델이 답하기 전에 바로 deny」다 —
// 전자는 대비 정책, 후자는 보안 정책이다. 설정 하나로 합치면 둘을 동시에 표현할 수 없어, P0 이전에는
// 규칙의 이 세 필드가 죽은 필드였고 화면과 실제가 달랐다.
type RuleTimeout struct {
	// Enabled가 true면 이 선언이 유효해 전역 timeout + fail_action을 대체한다.
	Enabled bool
	// Seconds는 판정의 벽시계 상한(초).
	Seconds int
	// Action은 판정 실패/타임아웃 후 동작: "deny" | "allow".
	Action string
}

// JudgeRule is Judge for a rule whose action is "judge": the rule itself asks
// for a model verdict, so the global llm_judge_enabled switch is ignored (a rule
// that silently did nothing would be worse than either fixed action). The
// configured fail action / timeout still apply.
func (i *Interceptor) JudgeRule(ctx context.Context, tool string, arguments json.RawMessage) (Decision, bool) {
	return i.judge(ctx, tool, arguments, true, RuleTimeout{})
}

// JudgeRuleWithTimeout is JudgeRule with the triggering rule's own timeout
// declaration applied. The rule's timeout_enabled/seconds/action override the
// global judge configuration when enabled; otherwise the global values apply.
//
// 의미(회귀 기준은 intercept/rule_timeout_test.go 참조):
//   - Enabled=false → 전역 llm_judge_timeout_seconds + 전역 llm_judge_fail_action
//   - Enabled=true  → 규칙 자체의 Seconds + Action
//
// Action은 「모델 판정 실패 또는 타임아웃」(판정 결과가 없을 때)에만 작동하며, 판정이 성공하면
// 모델의 동작(allow/ask/deny)이 기준이다.
func (i *Interceptor) JudgeRuleWithTimeout(ctx context.Context, tool string, arguments json.RawMessage, rt RuleTimeout) (Decision, bool) {
	return i.judge(ctx, tool, arguments, true, rt)
}

func (i *Interceptor) judge(ctx context.Context, tool string, arguments json.RawMessage, forced bool, rt RuleTimeout) (Decision, bool) {
	cfg := i.judgeConfig()
	// 규칙 수준 timeout이 전역을 덮는다: 규칙 작성자가 「타임아웃 때 어떻게 할지」를 명시했으면
	// 그것이 이 규칙의 정책이며 전역 대비 설정의 영향을 받지 않는다.
	if rt.Enabled {
		if rt.Seconds > 0 {
			cfg.TimeoutSeconds = rt.Seconds
		}
		switch rt.Action {
		case "allow", "deny", "ask":
			cfg.FailAction = rt.Action
		}
	}
	i.mu.RLock()
	rv := i.reviewer
	i.mu.RUnlock()
	if !forced && (!cfg.Enabled || rv == nil) {
		return Decision{}, false
	}
	if rv == nil {
		// 규칙이 판단을 명시 요구하지만 server가 reviewer를 연결하지 않은 경우(테스트/초기화 초기 등):
		// 규칙을 무동작으로 만들지 않고 설정한 실패 정책대로 처리한다.
		return Decision{Action: cfg.FailAction, ModelFallback: true, Message: "[모델] 판정기가 연결되지 않아 실패 정책에 따라 처리합니다"}, true
	}

	cctx := ctx
	if cfg.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		cctx, cancel = context.WithTimeout(ctx, time.Duration(cfg.TimeoutSeconds)*time.Second)
		defer cancel()
	}

	input, contextErr := BuildReviewInput(cctx, tool, arguments)
	cfg.Prompt = EffectiveJudgePrompt(cfg.Prompt)
	var out Decision
	var err error
	var modelInput []byte
	if contextErr != nil {
		// Invalid current arguments cannot be reviewed faithfully, regardless of
		// the configured model-failure strategy. A human must resolve the input.
		out = Decision{Action: "ask", ModelFallback: true, Message: "심사 컨텍스트가 완전하지 않아 수동 확인이 필요함: " + contextErr.Error()}
	} else {
		modelInput, _ = json.Marshal(input)
		out, err = rv(cctx, cfg.ProfileID, cfg.Prompt, input)
	}
	if err != nil {
		out = Decision{ProfileID: out.ProfileID, ModelFallback: true, Action: cfg.FailAction, Message: "모델 승인 실패, 실패 정책에 따라 처리: " + err.Error()}
	}
	switch out.Action {
	case "allow", "ask", "deny":
		// valid verdict
	default:
		out = Decision{ProfileID: out.ProfileID, ModelFallback: true, Action: cfg.FailAction, Message: "모델 출력을 파싱할 수 없음, 실패 정책에 따라 처리"}
	}
	// A model verdict never carries a rule; keep RuleID 0 (→ NULL) for history.
	out.RuleID = 0
	if len(modelInput) > 0 {
		out.ModelInput = modelInput
		out.ModelInputDigest = digestInput(modelInput)
	}
	if out.ProfileID != 0 {
		cfg.ProfileID = out.ProfileID
	}
	out.ProfileID = cfg.ProfileID
	configJSON, _ := json.Marshal(cfg)
	out.ConfigDigest = digestInput(configJSON)
	if out.Message == "" {
		out.Message = "[모델] " + judgeActionLabel(out.Action)
	} else if !strings.HasPrefix(out.Message, "[모델]") {
		out.Message = "[모델] " + out.Message
	}
	if out.Action == "ask" {
		out.TimeoutEnabled = true
		out.TimeoutSeconds = cfg.AskTimeoutSeconds
		out.TimeoutAction = cfg.AskTimeoutAction
	}
	return out, true
}

func judgeActionLabel(action string) string {
	switch action {
	case "allow":
		return "허용"
	case "deny":
		return "차단"
	case "ask":
		return "수동 승인으로 전환"
	default:
		return action
	}
}

// Match evaluates the rule list (priority DESC) against a tool call.
// Returns (Decision, true) for the first matching enabled rule, or
// (Decision{}, false) if no rule matches.
func (i *Interceptor) Match(toolName string, input []byte) (Decision, bool) {
	rules, err := i.rules()
	if err != nil || len(rules) == 0 {
		return Decision{}, false
	}
	for _, r := range rules {
		if ruleMatches(r, toolName, input) {
			msg := r.Message
			if msg == "" {
				msg = defaultMessage(r.Action, r.Name)
			}
			configJSON, _ := json.Marshal(r.InterceptRule)
			return Decision{
				RuleName: r.Name, ConfigDigest: digestInput(configJSON),
				Action:         r.Action,
				Message:        msg,
				RuleID:         r.ID,
				TimeoutEnabled: r.TimeoutEnabled,
				TimeoutSeconds: r.TimeoutSeconds,
				TimeoutAction:  r.TimeoutAction,
			}, true
		}
	}
	return Decision{}, false
}

// toolScopeAllows reports whether a rule carrying the given scope should be
// evaluated for toolName. 빈 scope는 도구 무제한 — 열을 추가하기 전 모든 규칙이 이 상태라
// 동작은 그대로다.
func toolScopeAllows(scope []string, toolName string) bool {
	if len(scope) == 0 {
		return true
	}
	for _, s := range scope {
		if s == toolName {
			return true
		}
	}
	return false
}

func ruleMatches(r compiledRule, toolName string, input []byte) bool {
	// 규칙 수준 적용 도구: 먼저 도구로 거르고 매칭 대상을 고른다. 제외된 규칙은 매칭에도 allow 단락에도
	// 참여하지 않는다 — 아니면 shell 전용 allow 규칙이 다른 도구까지 면제해 버린다.
	if !toolScopeAllows(r.ToolScope, toolName) {
		return false
	}
	var subject string
	switch r.MatchTarget {
	case "tool_name":
		subject = toolName
	case "tool_input":
		subject = string(input)
	default:
		return false
	}
	if r.MatchType == "regex" {
		return r.re != nil && r.re.MatchString(subject)
	}
	return strings.Contains(subject, r.Pattern)
}

func defaultMessage(action, name string) string {
	switch action {
	case "deny":
		return "인터셉트 규칙 [" + name + "]이(가) 이 도구 실행을 금지함"
	case "ask":
		return "인터셉트 규칙 [" + name + "]이(가) 사용자 승인을 요구함, 기다리세요"
	default:
		return ""
	}
}

// Log records an allow/deny rule or model decision into intercept_pending as an ALREADY-decided
// row (status = "allowed" | "denied"), for observability. Unlike HandleAsk it does NOT
// block and needs no user action — it makes explicit review decisions visible on the history
// page (GET /api/intercept/history) and the task's intercept list. Best-effort: a DB
// error is swallowed so logging never changes the tool call's outcome. The pending list
// (status='pending') is unaffected, so it still shows only asks awaiting a decision.
func (i *Interceptor) Log(ctx context.Context, convID int64, dec Decision, toolName string, input []byte, status string) {
	// nil db(server가 아직 DB에 연결 안 됨): 기록할 곳이 없지만 **panic해서는 안 된다** —
	// Log는 도구 호출의 동기 경로에 있어 죽으면 agent 프로세스 전체가 죽는다.
	if i == nil || i.db == nil {
		return
	}
	taskID, agentName := taskInfoFromCtx(ctx)
	audit := auditFor(ctx, dec, input, status)
	id, err := i.db.CreateDecidedIntercept(dec.RuleID, convID, taskID, agentName, toolName, input, status, dec.Message, audit)
	if err == nil {
		i.bindResult(ctx, id, audit)
	}
}

// HandleAsk creates a pending approval record and blocks until the user decides
// (via /api/intercept/pending/{id}/decide) or the per-rule timeout elapses.
// Returns true if the user approved.
//
// convID == 0 means no active conversation (background pentest task). The
// pending record is still created (conversation_id = NULL) so the approvals
// page shows it and the sidebar badge lights up. The worker thread blocks just
// like in a chat session — the user must visit the approvals page to unblock it.
func (i *Interceptor) HandleAsk(ctx context.Context, convID int64, dec Decision, toolName string, input []byte) bool {
	// nil db(server가 아직 DB에 연결 안 됨): 승인 기록을 만들 수 없어 사람의 승인을 기다릴 수 없다.
	// 이때는 「거부」로 처리한다 — 승인할 사람이 없다고 기본 허용해서는 안 된다.
	if i == nil || i.db == nil {
		return false
	}
	ruleID := dec.RuleID
	taskID, agentName := taskInfoFromCtx(ctx)
	taskEmit := taskEmitFromCtx(ctx)

	audit := auditFor(ctx, dec, input, "pending")
	pendingID, err := i.db.CreateInterceptPending(ruleID, convID, taskID, agentName, toolName, input, dec.Message, audit)
	if err != nil {
		return false
	}

	i.bindResult(ctx, pendingID, audit)
	ch := i.pending.add(pendingID)
	defer i.pending.remove(pendingID)
	// Polling clients can decide after INSERT commits but before the channel is
	// registered. Re-read after registration so that decision cannot be lost;
	// later decisions will be delivered through ch.
	if saved, err := i.db.GetInterceptDetail(pendingID); err == nil && saved != nil && saved.Status != "pending" {
		return saved.Status == "allowed" || (saved.Audit != nil && saved.Audit.EffectiveAction == "allow")
	}

	detail, _ := json.Marshal(map[string]any{
		"pending_id": pendingID,
		"tool":       toolName,
		"input":      json.RawMessage(input),
	})
	activity := db.Activity{
		Kind:    "intercept_request",
		Summary: fmt.Sprintf("도구 %s 승인 요청 (#%d)", toolName, pendingID),
		Detail:  string(detail),
	}

	if convID != 0 {
		// Chat session: write inline card to the conversation stream.
		_, _ = i.db.AppendConvActivity(convID, activity)
	} else if taskEmit != nil {
		// Task worker: emit to the exploration activity stream so it appears
		// inline in the session transcript (the emit fn stamps NodeID + Worker).
		taskEmit(activity)
	}

	if !dec.TimeoutEnabled {
		// 규칙이 타임아웃을 선언하지 않았다 ≠ 무한 대기: 승인자가 자리를 비우면 worker가 작업 타임아웃까지
		// 멈추고 작업 예산이 함께 탄다(v0.3.88 점검 S2). 전역 최후 상한을 둔다 — 시간이 되면 deny로 마무리
		// (ask는 능력 경계 변경을 지키므로 거부가 항상 안전 쪽)하고, 운영자가 승인 이력에서 「timeout」을 볼 수
		// 있게 로그를 남긴다. 상한은 시스템 설정 intercept_ask_default_timeout_seconds로 덮어쓸 수 있다(초).
		ceiling := i.getSettingInt(settingAskDefaultTimeoutSecs, defaultAskTimeoutSecs)
		if ceiling <= 0 {
			ceiling = defaultAskTimeoutSecs
		}
		timer := time.NewTimer(time.Duration(ceiling) * time.Second)
		defer timer.Stop()
		select {
		case allowed := <-ch:
			return allowed
		case <-timer.C:
			log.Printf("[intercept] ask 승인 #%d이(가) 전역 폴백 상한(%ds)을 넘겨 아무도 처리하지 않아 deny로 마무리", pendingID, ceiling)
			allowed := false
			action := "deny"
			resolved, err := i.db.ResolveIntercept(pendingID, "timeout", action, "승인이 폴백 상한을 넘겨 아무도 처리하지 않아 거부로 처리")
			if err != nil {
				return false
			}
			if !resolved {
				detail, err := i.db.GetInterceptDetail(pendingID)
				return err == nil && detail != nil && (detail.Status == "allowed" || (detail.Audit != nil && detail.Audit.EffectiveAction == "allow"))
			}
			return allowed
		case <-ctx.Done():
			_, _ = i.db.ResolveIntercept(pendingID, "denied", "deny", "작업이 취소되었습니다")
			_ = i.db.CompleteIntercept(pendingID, audit.RunID, audit.ToolUseID, "not_executed", "실행 전 작업이 취소되었습니다", false)
			return false
		}
	}

	secs := dec.TimeoutSeconds
	if secs <= 0 {
		secs = 60
	}
	timer := time.NewTimer(time.Duration(secs) * time.Second)
	defer timer.Stop()
	select {
	case allowed := <-ch:
		return allowed
	case <-timer.C:
		allowed := dec.TimeoutAction == "allow"
		action := "deny"
		if allowed {
			action = "allow"
		}
		resolved, err := i.db.ResolveIntercept(pendingID, "timeout", action, "승인 타임아웃, 타임아웃 정책에 따라 처리")
		if err != nil {
			return false
		}
		if !resolved {
			detail, err := i.db.GetInterceptDetail(pendingID)
			return err == nil && detail != nil && (detail.Status == "allowed" || (detail.Audit != nil && detail.Audit.EffectiveAction == "allow"))
		}
		return allowed
	case <-ctx.Done():
		_, _ = i.db.ResolveIntercept(pendingID, "denied", "deny", "작업이 취소되었습니다")
		_ = i.db.CompleteIntercept(pendingID, audit.RunID, audit.ToolUseID, "not_executed", "실행 전 작업이 취소되었습니다", false)
		return false
	}
}

var ErrAlreadyDecided = errors.New("승인이 이미 처리되었거나 없습니다. 기록을 새로고침하세요")

// Decide resolves a pending request. Called by the HTTP decide endpoint.
func (i *Interceptor) Decide(pendingID int64, allowed bool) error {
	status := "denied"
	if allowed {
		status = "allowed"
	}
	action, reason := "deny", "수동 실행 거부"
	if allowed {
		action, reason = "allow", "수동 실행 허용"
	}
	resolved, err := i.db.ResolveIntercept(pendingID, status, action, reason)
	if err != nil {
		return err
	}
	if !resolved {
		return ErrAlreadyDecided
	}
	i.pending.resolve(pendingID, allowed)
	return nil
}
