package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/llmpool"
	"github.com/chu0119/pojun/llmrec"
)

type taskAgentBundle struct {
	runtime        *taskLLMRuntime // goal decomposition runtime
	plannerRuntime *taskLLMRuntime
	workerRuntime  *taskLLMRuntime
	mainRuntime    *taskLLMRuntime
	pl             *agent.Planner
	wk             *agent.Worker
	main           *agent.MainAgent
}

type llmAuditProfile struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Format string `json:"format"`
	Model  string `json:"model"`
	// Effort/EffortSource are the EFFECTIVE values for the role that hit the
	// transition, resolved at emit time. Empty/absent means "not recorded" (e.g. a
	// manual task-level switch with no single role context) — readers must not
	// backfill from the current override.
	Effort       string `json:"effort,omitempty"`
	EffortSource string `json:"effort_source,omitempty"`
}

type llmTransitionAudit struct {
	AgentKey string           `json:"agent_key,omitempty"` // role that hit the transition
	Mode     string           `json:"mode"`                // automatic | manual | exhausted
	Reason   string           `json:"reason"`
	Previous *llmAuditProfile `json:"previous,omitempty"`
	Next     *llmAuditProfile `json:"next,omitempty"`
}

type llmActivityMetadata struct {
	LLMTransition llmTransitionAudit `json:"llm_transition"`
}

type taskLLMRuntime struct {
	s        *Server
	taskID   string
	agentKey string
	// pin > 0이면 이 runtime은 항상 그 profile에서 실행(B10: 압축기 등 고정 용도)되며
	// agent 바인딩과 작업 사슬을 덮음. profile이 무효(삭제/key 없음)면 원래 사슬로 떨어져 계속 실행.
	// 작업 사슬의 장애 전환 상태를 진행시키지 않고(바인딩 의미) 사슬 순환에도 불참.
	pin int64
}

type taskLLMError struct {
	taskID         string
	chainExhausted bool
	// quotaExhausted는 「명시 작업 사슬이 정말 한도/인증으로 전부 소진」과 「이번 라운드의 전송/스트림 타임아웃 등
	// 순간 장애만으로 사슬 소진」을 구분(7차 A5, 내부판 v0.12.71 장점). engine은
	// quotaExhausted일 때만 blocked_reason=llm_quota_exhausted를 씀. 순간 장애는 실제
	// 원인 코드를 유지 — 아니면 스트림 타임아웃이 한도 소진으로 오표시되고 manager의 자동 재개 명단에 들어감.
	quotaExhausted bool
	cause          error
}

func (e *taskLLMError) Error() string {
	if e.chainExhausted {
		return fmt.Sprintf("task %s LLM profile chain exhausted: %v", e.taskID, e.cause)
	}
	return e.cause.Error()
}

func (e *taskLLMError) Unwrap() error { return e.cause }

func isTaskLLMRuntimeError(err error) bool {
	var target *taskLLMError
	return errors.As(err, &target)
}

func isTaskLLMChainExhausted(err error) bool {
	var target *taskLLMError
	return errors.As(err, &target) && target.chainExhausted
}

// isTaskLLMQuotaExhausted는 사슬 소진이 실제 한도/인증류 소진인지 보고(한 라운드의
// 전송/스트림 타임아웃이 마침 사슬을 다 돈 순간 소진과 대비)(7차 A5).
func isTaskLLMQuotaExhausted(err error) bool {
	var target *taskLLMError
	return errors.As(err, &target) && target.chainExhausted && target.quotaExhausted
}

// taskChainStatusRe는 정규화한 오류 텍스트에서 HTTP 상태 코드를 뽑음(provider 계층 형식
// "status 429: ...").
var taskChainStatusRe = regexp.MustCompile(`status (\d{3})`)

// shouldPermanentlyExhaustProfile은 실패가 「설정을 안 바꾸면 안 낫는」 확정 장애인지
// 판단: 한도/잔액 소진, 인증 실패(401/403), 모델/엔드포인트 없음(404),
// 결제 필요(402). 이들은 quota_exhausted로 표시 후 사슬에 안 돌아와 호출마다
// 나쁜 설정을 먼저 치지 않게. 사용자가 사슬을 바꾸면(ReplaceTaskLLMProfiles) 상태 초기화.
func shouldPermanentlyExhaustProfile(err error) bool {
	if err == nil {
		return false
	}
	if isQuotaExhaustedError(err) {
		return true
	}
	code := 0
	if m := taskChainStatusRe.FindStringSubmatch(err.Error()); m != nil {
		code, _ = strconv.Atoi(m[1])
	}
	switch code {
	case 401, 402, 403, 404:
		return true
	}
	return false
}

// isQuotaExhaustedError is intentionally strict. A generic 429, auth error,
// network failure, or 5xx does not rotate providers; the response must explicitly
// identify quota, credits, billing balance, or payment exhaustion.
func isQuotaExhaustedError(err error) bool {
	return err != nil && agent.IsQuotaExhaustedMessage(err.Error())
}

type taskLLMSelection struct {
	task      *Task
	profileID int64
	revision  int64
	provider  llm.Provider
	// retry는 이번에 고른 설정에서 해석한 재시도 인자(profile 덮어쓰기 → 전역 정책 → 내장 기본).
	// 같은 provider 안전 창 재시도는 이것을 따르며 profile이 바뀌면 재시도 박자도 바뀜.
	retry agent.RetryConfig
}

type taskLLMStreamHooks struct {
	current    func() (taskLLMSelection, error)
	exhaust    func(taskLLMSelection, error) (db.TaskLLMTransition, error)
	transition func(taskLLMSelection, db.TaskLLMTransition, error)
	// withoutThinking은 **thinking.type 필드를 안 보내는** 동등 provider를 해석하며
	// 「모델이 thinking 인자를 거부」할 때 낮춰 재시도용(thinking_fallback.go 참조).
	//
	// 필요 이유: thinking 인자는 **provider 설정 계층**에서 주입(llm.Config
	// .ThinkingType)되며 llm.CompletionRequest에 없음 — 그래서 요청을 고쳐 낮출 수 없고
	// provider를 바꿔야 함.
	//
	// nil = 낮추기 미지원(이때 2013이 그대로 올라옴).
	withoutThinking func() (llm.Provider, error)
}

// current resolves the provider this role runs on, by precedence:
// pinned profile (B10) → Agent 바인딩 → 작업 LLM 설정 사슬 → 전역/환경 설정.
// pin은 바인딩과 같은 의미: 한도 오류가 작업 사슬을 진행시키지 않음. 바인딩은 작업 사슬보다 우선: 어떤 역할에
// 모델을 명시 지정했으면 계속 그 모델에서 실행. 바인딩이 없거나 구성 실패일 때만 작업 사슬로 낮추고, 사슬이 비면 전역 설정.
// 반환하는 profile id는 작업 사슬을 탈 때만 0이 아님 — streamTaskLLM이 이로써 한도 오류가
// 작업의 장애 전환 상태를 진행시킬지 판단(바인딩/전역 경로는 작업 사슬 상태를 안 바꾸는 기존 의미).
func (r *taskLLMRuntime) current() (taskLLMSelection, error) {
	// pin 쪽(B10 압축기 등 고정 용도): 지정 profile이 유효하면 바로 반환해 작업 상태의
	// DB 읽기를 생략. profile 무효(삭제/key 없음) → 아래 원래 사슬로 떨어져 계속 실행, 하드 실패 안 함.
	if r.pin > 0 {
		if prov, cfg, ok := r.s.providerForProfile(r.pin); ok {
			return taskLLMSelection{provider: prov, retry: cfg.Retry}, nil
		}
	}
	taskNum, err := parseTaskID(r.taskID)
	if err != nil {
		return taskLLMSelection{}, err
	}
	pt, err := r.s.m.pg.GetTask(taskNum)
	if err != nil {
		return taskLLMSelection{}, err
	}
	if pt == nil {
		return taskLLMSelection{}, fmt.Errorf("task %s not found", r.taskID)
	}
	r.s.syncTaskLLMState(pt)
	t, _ := r.s.m.Task(r.taskID)
	sel := taskLLMSelection{task: t, revision: pt.LLMChainRevision}
	if prov, cfg, ok := r.s.agentBindingProvider(r.agentKey); ok {
		sel.provider, sel.retry = prov, cfg.Retry
		return sel, nil
	}
	if len(pt.LLMProfileIDs) > 0 {
		if pt.ActiveLLMProfileID == nil {
			return sel, &taskLLMError{taskID: r.taskID, chainExhausted: true, quotaExhausted: true, cause: errors.New("all selected profiles are quota exhausted")}
		}
		sel.profileID = *pt.ActiveLLMProfileID
		// Resolve this role's effort for the active profile: a failover to another
		// profile goes through this same branch and therefore re-resolves, never
		// carrying the previous profile's override over.
		prov, cfg, ok := r.s.providerForAgentProfile(r.agentKey, sel.profileID)
		if !ok {
			return sel, fmt.Errorf("LLM profile #%d is missing or invalid", sel.profileID)
		}
		sel.provider, sel.retry = prov, cfg.Retry
		return sel, nil
	}
	prov, cfg, ok := r.s.globalProviderForAgent(r.agentKey)
	if !ok {
		return sel, fmt.Errorf("task %s has no available fallback LLM provider", r.taskID)
	}
	sel.provider, sel.retry = prov, cfg.Retry
	return sel, nil
}

// activeCfg resolves the task's currently-active LLM config, mirroring current()'s
// source precedence (pin → agent binding → active chain profile → global). Read-only and
// best-effort: ok=false when nothing resolves, leaving the per-setting fallback to
// the caller. If failover switches profiles, the change takes effect on the next
// agent run (a fresh Session is built per run in captureRun).
func (r *taskLLMRuntime) activeCfg() (agent.Config, bool) {
	// pin 쪽(B10): current()의 pin 분기와 일치, 고정 설정을 우선 사용.
	if r.pin > 0 {
		if _, cfg, ok := r.s.providerForProfile(r.pin); ok {
			return cfg, true
		}
	}
	taskNum, err := parseTaskID(r.taskID)
	if err != nil {
		return agent.Config{}, false
	}
	pt, err := r.s.m.pg.GetTask(taskNum)
	if err != nil || pt == nil {
		return agent.Config{}, false
	}
	if _, cfg, ok := r.s.agentBindingProvider(r.agentKey); ok {
		return cfg, true
	}
	if len(pt.LLMProfileIDs) > 0 && pt.ActiveLLMProfileID != nil {
		if _, cfg, ok := r.s.providerForAgentProfile(r.agentKey, *pt.ActiveLLMProfileID); ok {
			return cfg, true
		}
	}
	if _, cfg, ok := r.s.globalProviderForAgent(r.agentKey); ok {
		return cfg, true
	}
	return agent.Config{}, false
}

// nonStreaming reports whether the task's currently-active LLM source is set to
// non-streaming. Unresolvable → streaming (false), the safe default.
func (r *taskLLMRuntime) nonStreaming() bool {
	cfg, ok := r.activeCfg()
	return ok && !cfg.Stream
}

// vision reports whether the currently-active source accepts images. Unresolvable
// → false: view_image stays unavailable and no image is sent.
func (r *taskLLMRuntime) vision() bool {
	cfg, ok := r.activeCfg()
	return ok && cfg.Vision
}

// maxTokens returns the currently-active source's per-reply output cap.
// Unresolvable → 0, i.e. send no cap, matching the pre-setting behaviour.
func (r *taskLLMRuntime) maxTokens() int {
	cfg, _ := r.activeCfg() // 설정을 해석 못 했으면 영값 0
	return cfg.MaxTokens
}

func parseTaskID(id string) (int64, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid task id %q", id)
	}
	return n, nil
}

// streamHooks builds the failover/exhaustion callbacks shared by Stream and
// Complete: how to read the current profile selection, how to mark it quota
// exhausted, and how to emit a failover transition.
func (r *taskLLMRuntime) streamHooks() taskLLMStreamHooks {
	return taskLLMStreamHooks{
		current: r.current,
		exhaust: func(selection taskLLMSelection, cause error) (db.TaskLLMTransition, error) {
			taskNum, _ := parseTaskID(r.taskID)
			transition, err := r.s.m.pg.MarkTaskLLMProfileQuotaExhaustedAtRevision(taskNum, selection.profileID, selection.revision, cause.Error())
			if err != nil {
				return transition, err
			}
			if pt, getErr := r.s.m.pg.GetTask(taskNum); getErr == nil && pt != nil {
				r.s.syncTaskLLMState(pt)
			}
			return transition, nil
		},
		transition: func(selection taskLLMSelection, transition db.TaskLLMTransition, cause error) {
			r.s.emitTaskLLMTransition(selection.task, r.agentKey, transition, cause)
		},
		withoutThinking: r.withoutThinking,
	}
}

// configForSelection은 selection에 대응하는 LLM 설정을 해석(current()의 우선순위와 일치).
//
// current()는 provider만 내주므로 낮춤 재시도에는 thinking 없는 provider를 다시 만들 **설정 자체**가
// 필요해 여기서 같은 순서로 한 번 더 해석.
//
// agentKey가 빈 값이면 agent 바인딩 단계를 안 탐(호출 측이 바인딩 결과를 이미 앎).
func (s *Server) configForSelection(agentKey string, sel taskLLMSelection) (agent.Config, bool) {
	// 1) agent 바인딩
	if agentKey != "" {
		if prov, cfg, ok := s.agentBindingProvider(agentKey); ok && prov != nil {
			return cfg, true
		}
	}
	// 2) 작업 사슬의 현재 profile
	if sel.profileID > 0 {
		if _, cfg, ok := s.providerForAgentProfile(agentKey, sel.profileID); ok {
			return cfg, true
		}
	}
	// 3) 전역
	if _, cfg, ok := s.globalProviderForAgent(agentKey); ok {
		return cfg, true
	}
	return agent.Config{}, false
}

// withoutThinking은 thinking.type 필드를 안 보내는 동등 provider를 해석.
//
// current()의 해석 경로(바인딩 → 작업 사슬 → 전역)를 재사용하고 해석한 설정의
// ThinkingType만 지워 provider를 다시 만든다. 새로 만든 provider는 **provider 캐시에 안 넣음**
// ——이번 낮춤 재시도만 위한 것이며 캐시에 넣으면 이후 모든 호출이 thinking 인자를 잃어
// 사용자 설정을 조용히 바꾼 것과 같다.
//
// 동등 설정을 못 얻으면(해석 가능한 profile 없음) 오류를 반환하고 호출 측은 원래 오류를 올림.
func (r *taskLLMRuntime) withoutThinking() (llm.Provider, error) {
	sel, err := r.current()
	if err != nil {
		return nil, err
	}
	// current()가 설정을 이미 해석했지만 provider만 내줌. 여기는 cfg 자체가
	// 있어야 다시 만들 수 있어 같은 우선순위로 설정을 한 번 더 해석.
	cfg, ok := r.s.configForSelection(r.agentKey, sel)
	if !ok {
		return nil, fmt.Errorf("LLM 설정을 해석할 수 없어 강등 재시도 불가(profile %d)", sel.profileID)
	}
	if cfg.ThinkingType == "" {
		// 원래 thinking.type을 안 보냄 — 낮추기가 무의미하니 호출 측이 원래 오류를 올리게.
		return nil, fmt.Errorf("현재 설정은 thinking 파라미터를 보내지 않아 강등할 수 없음")
	}
	cfg.SuppressThinking = true
	prov, err := cfg.NewProvider()
	if err != nil {
		return nil, err
	}
	return prov, nil
}

func (r *taskLLMRuntime) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	ctx = llmrec.WithTaskID(ctx, r.taskID)
	return streamTaskLLM(ctx, r.taskID, req, r.streamHooks())
}

// Complete is the non-streaming counterpart of Stream. A non-streaming call is
// atomic — it never delivers partial output — so every failure is safe to retry
// on the same provider or fail over to the next profile without risking
// duplicated model output or tool execution (the "committed" bookkeeping the
// streaming path needs is unnecessary here).
func (r *taskLLMRuntime) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	ctx = llmrec.WithTaskID(ctx, r.taskID)
	return completeTaskLLM(ctx, r.taskID, req, r.streamHooks())
}

func completeTaskLLM(ctx context.Context, taskID string, req llm.CompletionRequest, hooks taskLLMStreamHooks) (llm.Message, string, llm.Usage, error) {
	// thinking 낮춤은 한 번만(streamTaskLLM과 동일, thinking_fallback.go 참조).
	// 낮춤은 요청 수정이 아니라 【provider 교체】 — thinking 인자는 provider 설정 계층.
	// downgradedFor는 낮춤이 어느 profile 것인지 기억: failover로 profile이 바뀌면 반드시 버려야 하며
	// 아니면 옛 profile의 cfg(옛 effort 포함)를 대상 profile로 들고 가 「대상 설정대로 다시 해석」
	// 규칙에 어긋난다.
	downgradedProv, thinkingDowngraded, downgradedFor := llm.Provider(nil), false, int64(0)
	for {
		selection, err := hooks.current()
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
		if downgradedProv != nil && downgradedFor != selection.profileID {
			downgradedProv, thinkingDowngraded = nil, false
		}
		var (
			msg     llm.Message
			sr      string
			usage   llm.Usage
			callErr error
		)
		// 같은 provider 안전 창 재시도: 비스트리밍 호출은 전체 성공 아니면 전체 실패라
		// 중간에 이미 전달한 출력 문제가 없으므로 어떤 순간 실패든 그대로 재시도 가능.
		retries, backoffOf := sameProviderRetryPolicy(selection.retry)
		for attempt := 0; ; attempt++ {
			prov := selection.provider
			if downgradedProv != nil {
				prov = downgradedProv
			}
			msg, sr, usage, callErr = prov.Complete(ctx, req)
			// 모델이 thinking 인자를 거부 → thinking을 안 보내는 provider로 바꿔 한 번 재시도.
			if callErr != nil && !thinkingDowngraded && ctx.Err() == nil &&
				hooks.withoutThinking != nil && isThinkingRejected(callErr) {
				alt, altErr := hooks.withoutThinking()
				if altErr == nil {
					thinkingDowngraded = true
					downgradedProv = alt
					downgradedFor = selection.profileID
					log.Printf("[task-llm] task %s 모델이 thinking 파라미터를 거부, thinking 없는 provider로 재시도: %v", taskID, callErr)
					continue
				}
				log.Printf("[task-llm] task %s 모델이 thinking 파라미터를 거부했으나 강등할 수 없음(%v), 원래 오류로 처리", taskID, altErr)
			}
			if callErr != nil && ctx.Err() == nil &&
				attempt < retries && isRetryableStreamError(callErr) {
				backoff := retryBackoffFor(callErr, attempt, backoffOf)
				log.Printf("[task-llm] task %s 비스트리밍 호출 실패, %v 후 동일 provider로 재시도 (%d/%d): %v",
					taskID, backoff, attempt+1, retries, callErr)
				if sleepCtx(ctx, backoff) {
					break // 백오프 중 ctx 취소 → 재시도 중단
				}
				continue
			}
			break
		}
		if callErr == nil {
			return msg, sr, usage, nil
		}
		// profileID=0: 명시 사슬이 이미 비워짐. 한도 오류 아님: 그대로 전달. 둘 다 작업 failover 상태를 안 바꿈.
		if selection.profileID == 0 || !isQuotaExhaustedError(callErr) {
			return llm.Message{}, "", llm.Usage{}, callErr
		}
		transition, markErr := hooks.exhaust(selection, callErr)
		if markErr != nil {
			return llm.Message{}, "", llm.Usage{}, fmt.Errorf("mark profile quota exhausted after %v: %w", callErr, markErr)
		}
		if transition.Advanced && !transition.Stale && hooks.transition != nil {
			hooks.transition(selection, transition, callErr)
		}
		if !transition.Stale && transition.NextProfileID == nil {
			return llm.Message{}, "", llm.Usage{}, &taskLLMError{taskID: taskID, chainExhausted: transition.ChainExhausted, quotaExhausted: shouldPermanentlyExhaustProfile(callErr), cause: callErr}
		}
		// 호출 측에 전달한 출력이 없으므로 다음 profile로 같은 논리 요청을 재생해도 안전.
	}
}

func streamTaskLLM(ctx context.Context, taskID string, req llm.CompletionRequest, hooks taskLLMStreamHooks) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		// thinking 낮춤은 한 번만: 모델이 thinking 인자를 거부하면 provider를 바꿔 재시도.
		// 낮춘 provider는 **같은 profile**에만 유효. failover로 profile이 바뀌면 반드시 버림(downgradedFor).
		// 아니면 옛 profile의 cfg/effort가 넘어감.
		cur := req
		downgradedProv, thinkingDowngraded, downgradedFor := llm.Provider(nil), false, int64(0)
		for {
			selection, err := hooks.current()
			if err != nil {
				yield(llm.StreamEvent{}, err)
				return
			}
			if downgradedProv != nil && downgradedFor != selection.profileID {
				downgradedProv, thinkingDowngraded = nil, false
			}
			committed := false
			var pending []llm.StreamEvent
			var streamErr error
			retries, backoffOf := sameProviderRetryPolicy(selection.retry)
			// 같은 provider 안전 창 재시도: committed 이전(아직 호출 측에 출력을 전달 안 함)의
			// 순간 실패는 그대로 재생할 수 있으며 모델 출력이나 도구 실행이 중복되지 않음. committed 이후,
			// ctx 취소, 확정/한도 오류면 빠져나가 아래의 기존 전달/장애 전환 로직에 맡김.
			for attempt := 0; ; attempt++ {
				committed = false
				pending = nil
				streamErr = nil
				prov := selection.provider
				if downgradedProv != nil {
					prov = downgradedProv
				}
				for event, err := range prov.Stream(ctx, cur) {
					if err != nil {
						streamErr = err
						break
					}
					if !committed && !llmpool.StreamEventCommitsOutput(event) {
						pending = append(pending, event)
						continue
					}
					if !committed {
						for _, buffered := range pending {
							if !yield(buffered, nil) {
								return
							}
						}
						pending = nil
						committed = true
					}
					if !yield(event, nil) {
						return
					}
				}
				// 모델이 thinking 인자를 거부(adaptive thinking 모델은
				// thinking.type=disabled 불수용) → thinking을 안 보내는 provider로 바꿔 한 번 재시도.
				//
				// 호출자마다 스스로 조심시키지 않고 여기서 대비하는 이유: 이 400은
				// POJUN에서 이미 세 번 밟았다(판정/압축/우회 요약). 매번 어떤
				// 새 호출자가 thinking을 하드코드했다. 통일 입구에 두면 한 곳을 고쳐 전역 적용.
				//
				// 낮춤은 반드시 【provider 교체】이며 요청 수정이 아니다: thinking 인자는 provider
				// 설정 계층(llm.Config.ThinkingType)에 있고 llm.CompletionRequest에 없다
				// ——첫 구현은 요청을 고쳐 조건이 항상 거짓이라 한 번도 발동하지 않음(실측 2013이 23번
				// 나오고 낮춤은 0번).
				//
				// 낮춤은 한 번만: provider를 바꾼 뒤 같은 오류가 또 나면 원인이 이게 아니므로
				// 계속 재시도는 낭비.
				if streamErr != nil && !committed && !thinkingDowngraded &&
					ctx.Err() == nil && hooks.withoutThinking != nil && isThinkingRejected(streamErr) {
					alt, altErr := hooks.withoutThinking()
					if altErr == nil {
						thinkingDowngraded = true
						downgradedProv = alt
						downgradedFor = selection.profileID
						log.Printf("[task-llm] task %s 모델이 thinking 파라미터를 거부, thinking 없는 provider로 재시도: %v", taskID, streamErr)
						continue
					}
					log.Printf("[task-llm] task %s 모델이 thinking 파라미터를 거부했으나 강등할 수 없음(%v), 원래 오류로 처리", taskID, altErr)
				}
				if streamErr != nil && !committed && ctx.Err() == nil &&
					attempt < retries && isRetryableStreamError(streamErr) {
					backoff := retryBackoffFor(streamErr, attempt, backoffOf)
					log.Printf("[task-llm] task %s 제출 전 스트림 실패, %v 후 동일 provider로 재시도 (%d/%d): %v",
						taskID, backoff, attempt+1, retries, streamErr)
					if sleepCtx(ctx, backoff) {
						break // 백오프 중 ctx 취소 → 재시도 중단
					}
					continue
				}
				break
			}
			if streamErr == nil {
				for _, buffered := range pending {
					if !yield(buffered, nil) {
						return
					}
				}
				return
			}
			// profileID=0 means the explicit chain was cleared while this stable task
			// bundle was still in use. Agent/global fallback errors follow the legacy
			// behavior and never mutate task failover state.
			if selection.profileID == 0 || !isQuotaExhaustedError(streamErr) {
				for _, buffered := range pending {
					if !yield(buffered, nil) {
						return
					}
				}
				yield(llm.StreamEvent{}, streamErr)
				return
			}
			transition, markErr := hooks.exhaust(selection, streamErr)
			if markErr != nil {
				cause := fmt.Errorf("mark profile quota exhausted after %v: %w", streamErr, markErr)
				if committed {
					// Output may already have driven tool execution. Report the persistence
					// failure, but classify it as router-handled so the worker does not
					// replay the entire intent and duplicate those side effects.
					yield(llm.StreamEvent{}, &taskLLMError{taskID: taskID, cause: cause})
				} else {
					yield(llm.StreamEvent{}, cause)
				}
				return
			}
			if transition.Advanced && !transition.Stale && hooks.transition != nil {
				hooks.transition(selection, transition, streamErr)
			}
			if committed || (!transition.Stale && transition.NextProfileID == nil) {
				yield(llm.StreamEvent{}, &taskLLMError{taskID: taskID, chainExhausted: transition.ChainExhausted, quotaExhausted: shouldPermanentlyExhaustProfile(streamErr), cause: streamErr})
				return
			}
			// No event reached the caller, so replaying the same logical request on
			// the next profile cannot duplicate model output or tool execution.
		}
	}
}

// 제출 전 안전 창 안에서 같은 provider에 대한 【기본】 재시도 횟수. SDK의 doStream은 연결
// 단계(200을 받기 전)만 재시도. 스트림이 시작되면 중간 끊김 / overloaded / 스트림 내 429 같은 순간 장애가 바로
// model_error로 올라와 재시도 0. 호출 측에 token을 하나도 안 넘겼으면(!committed) 완전히
// 같은 요청을 재생해도 모델 출력이나 도구 부작용이 중복되지 않아, 여기서 같은 provider 백오프 재시도를 한 층 더해
// 이런 흔들림을 의도 전체 재실행 전에 막음. LLM 설정의 재시도 덮어쓰기/전역 재시도 정책으로 바꿀 수 있음.
const sameProviderStreamRetries = 2

// sameProviderRetryBackoff는 attempt번째 재시도 전의 【기본】 백오프(0.5s, 1s…, 상한 4s).
// SDK의 지수 경사와 같은 스타일이지만 상한이 작아 worker의 마무리/취소 응답을 안 늦춤.
// 테스트가 백오프를 0으로 두기 쉽게 변수 형태로 노출.
var sameProviderRetryBackoff = func(attempt int) time.Duration {
	return min(500*time.Millisecond*(1<<attempt), 4*time.Second)
}

// sameProviderRetryPolicy는 이번 호출이 어떤 같은 provider 재시도 인자를 쓸지 해석: 설정에 횟수가 있으면
// 설정 값(음수 = 이 층 재시도 끔), 간격이 있으면 지수 백오프를 고정 간격으로 교체. 둘 다 없으면
// 설정 가능해지기 전과 바이트 단위로 일치.
func sameProviderRetryPolicy(r agent.RetryConfig) (retries int, backoff func(int) time.Duration) {
	retries, backoff = sameProviderStreamRetries, sameProviderRetryBackoff
	if r.StreamAttempts != 0 {
		retries = max(r.StreamAttempts, 0)
	}
	if r.StreamInterval > 0 {
		d := r.StreamInterval
		backoff = func(int) time.Duration { return d }
	}
	return retries, backoff
}

// retryBackoffFor는 일반 백오프 위에 429/속도 제한에 하한을 둠.
//
// 공급사의 429는 대부분 「순간 흔들림」이 아니라 동시 슬롯이 찼거나 창 단위 과금 할당량 때문이라
// 수백 ms 뒤에도 여전히 찬다 — 로컬 사격장 작업 10개 실측: 같은 순간 30개 스트림이 deepseek을 때려
// 작업 공간 동시성 상한 20, 같은 provider 재시도 0.3~1s 안에 100% 다시 429로 할당량만 낭비.
// 여기서는 속도 제한 오류에 2s/4s/8s… 백오프(상한 30s)를 줘 슬롯이 풀릴 시간을 줌.
func retryBackoffFor(err error, attempt int, base func(int) time.Duration) time.Duration {
	d := base(attempt)
	if err == nil || !isRateLimitedError(err) {
		return d
	}
	if attempt > 3 {
		attempt = 3
	}
	floor := 2 * time.Second << attempt
	if floor > 30*time.Second {
		floor = 30 * time.Second
	}
	if floor > d {
		return floor
	}
	return d
}

// isRateLimitedError는 속도 제한류 오류 식별: HTTP 429, rate_limit, 동시 슬롯 가득.
func isRateLimitedError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "status 429") ||
		strings.Contains(s, "rate_limit") || strings.Contains(s, "rate limit") ||
		strings.Contains(s, "too many requests") || strings.Contains(s, "concurrency limit")
}

// isRetryableStreamError는 「제출 전 스트림 실패」가 같은 provider에서 재생할 가치가 있는지 판단.
// 순간 전송 중단 / 공급사 과부하 / 속도 제한은 스스로 회복해 안전하게 재시도 가능. 아래 셋은 재시도 안 함:
//   - 한도 소진: profile 장애 전환에 맡김, 여기서 재시도를 낭비 안 함
//   - 컨텍스트 초과: 같은 요청을 재생해도 소용없음, harness의 reactive 압축 대비에 맡김
//   - 4xx 확정 거부(400/401/403/404/422): 어느 provider로 가도 똑같이 실패
func isRetryableStreamError(err error) bool {
	if err == nil {
		return false
	}
	if isQuotaExhaustedError(err) {
		return false
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "too long") || strings.Contains(s, "context length") ||
		strings.Contains(s, "context_length") || strings.Contains(s, "maximum context") ||
		strings.Contains(s, "status 413") {
		return false
	}
	for _, code := range []string{"status 400", "status 401", "status 403", "status 404", "status 422"} {
		if strings.Contains(s, code) {
			return false
		}
	}
	// 나머지(전송 reset/EOF/timeout, 408/429/5xx, 스트림 내 error 이벤트(anthropic
	// overloaded_error 등))는 모두 순간 장애로 보고 재시도 허용.
	return true
}

// CompactionWindow mirrors current()'s precedence so the context window always
// matches the provider the role will actually stream on.
func (r *taskLLMRuntime) CompactionWindow() int {
	if _, cfg, ok := r.s.agentBindingProvider(r.agentKey); ok {
		return cfg.CompactionWindow()
	}
	taskNum, err := parseTaskID(r.taskID)
	if err != nil {
		return (agent.Config{}).CompactionWindow()
	}
	chain, err := r.s.m.pg.TaskLLMProfiles(taskNum)
	if err != nil {
		return (agent.Config{}).CompactionWindow()
	}
	if len(chain) == 0 {
		if _, cfg, ok := r.s.globalProvider(); ok {
			return cfg.CompactionWindow()
		}
		return (agent.Config{}).CompactionWindow()
	}
	minimum := 0
	for _, entry := range chain {
		if cfg, ok := r.s.loadProfileConfig(entry.ProfileID); ok {
			window := cfg.CompactionWindow()
			if minimum == 0 || window < minimum {
				minimum = window
			}
		}
	}
	if minimum == 0 {
		return (agent.Config{}).CompactionWindow()
	}
	return minimum
}

// agentBindingProvider resolves the profile a role is explicitly bound to
// (agents.llm_profile_id) — the highest-precedence level for task agents. ok=false
// when the role has no binding or the bound profile no longer builds, so callers
// fall through to the task chain. A bound profile stays exclusive unless
// llm_pool_bind_fallback is on, which is what poolForBinding encodes.
func (s *Server) agentBindingProvider(agentKey string) (llm.Provider, agent.Config, bool) {
	id := s.effectiveProfileForAgent(agentKey, nil)
	if id == nil {
		return nil, agent.Config{}, false
	}
	prov, cfg, ok := s.providerForAgentProfile(agentKey, *id)
	if !ok {
		return nil, agent.Config{}, false
	}
	return s.poolForBinding(agentKey, *id, prov, cfg), cfg, true
}

// globalProvider returns the process-wide provider (persisted active profile or
// environment config) — the last resort once a role has neither a binding nor a
// task chain.
func (s *Server) globalProvider() (llm.Provider, agent.Config, bool) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	if !s.llmOn || s.llmProv == nil {
		return nil, agent.Config{}, false
	}
	return s.llmProv, s.llmCfg, true
}

// globalProviderForAgent is the global fallback with a per-(agent, profile)
// effort override applied. With no override it returns the shared global pair
// unchanged, so the default path keeps one provider and one rate limiter. With an
// override it builds (and pools) a provider for exactly this agent.
func (s *Server) globalProviderForAgent(agentKey string) (llm.Provider, agent.Config, bool) {
	if agentKey == "" || s == nil || s.m == nil || s.m.pg == nil {
		return s.globalProvider()
	}
	// Any override — including one on a fallback member — means the shared global
	// pool cannot serve this agent: its members must be built per (agent, profile).
	overrides, err := s.m.pg.EffortOverrides(agentKey)
	if err != nil || len(overrides) == 0 {
		return s.globalProvider()
	}
	act, err := s.m.pg.ActiveProfile()
	if err != nil || act == nil {
		return s.globalProvider()
	}
	prov, cfg, ok := s.providerForAgentProfile(agentKey, act.ID)
	if !ok {
		return s.globalProvider()
	}
	return s.poolForAgent(agentKey, act.ID, prov, cfg), cfg, true
}

// taskRuntimeAvailable reports whether every listed role can resolve a provider
// under the runtime precedence in current(): the role's own binding first, then
// the task chain, then global. An exhausted chain is a hard stop for unbound
// roles rather than a silent fall through to global — same as current().
func (s *Server) taskRuntimeAvailable(t *Task, agentKeys ...string) bool {
	if t == nil || len(agentKeys) == 0 {
		return false
	}
	state := t.llmStateSnapshot()
	unboundReady := false
	if len(state.ProfileIDs) > 0 {
		if state.ActiveID != nil {
			_, _, unboundReady = s.providerForProfile(*state.ActiveID)
		}
	} else {
		_, _, unboundReady = s.globalProvider()
	}
	for _, key := range agentKeys {
		if _, _, ok := s.agentBindingProvider(key); ok {
			continue
		}
		if !unboundReady {
			return false
		}
	}
	return true
}

func (s *Server) invalidateTaskAgents() {
	s.taskAgentMu.Lock()
	s.taskAgents = map[string]*taskAgentBundle{}
	s.taskAgentMu.Unlock()
}

func (s *Server) agentsForTask(t *Task) *taskAgentBundle {
	s.taskAgentMu.Lock()
	var egressSnap *TaskEgressSnapshot
	// defer 순서(LIFO): 저장을 먼저 등록하고 잠금 해제를 나중에 등록해 잠금 해제가 먼저 실행되고 저장은 잠금 밖.
	// 스냅샷은 구성 산출물의 부속 기록일 뿐이라 DB 쓰기 실패는 조립이나 작업 실행에 영향 없음.
	defer func() {
		if egressSnap != nil {
			s.persistTaskEgress(t, egressSnap)
		}
	}()
	defer s.taskAgentMu.Unlock()
	if bundle := s.taskAgents[t.ID]; bundle != nil {
		return bundle
	}
	goalRuntime := &taskLLMRuntime{s: s, taskID: t.ID, agentKey: "goals"}
	plannerRuntime := &taskLLMRuntime{s: s, taskID: t.ID, agentKey: "planner"}
	workerRuntime := &taskLLMRuntime{s: s, taskID: t.ID, agentKey: "worker"}
	mainRuntime := &taskLLMRuntime{s: s, taskID: t.ID, agentKey: "mainagent"}
	tx := transcript.NewStore(filepath.Join(s.m.dir, "transcripts"))
	window := workerRuntime.CompactionWindow()
	// 승인 경계 가드 스위치(v0.4.63): agent bundle을 조립할 때마다 설정을 한 번 읽음.
	var scopeGuard, scopeInherit, notifyDedup bool
	if s.m.PG() != nil {
		scopeGuard = s.m.PG().GetBool("scope_write_guard", true)
		scopeInherit = s.m.PG().GetBool("scope_inherit_writes", false)
		notifyDedup = s.m.PG().GetBool("notify_cross_task_dedup", true)
	} else {
		scopeGuard, notifyDedup = true, true
	}
	// SRC/크라우드 테스트 program profile(v0.4.112): nil=미설정, 안내/속도 제한/신원 헤더 모두
	// 기준선 유지. 읽기 실패는 로그만 남기며 Agent 조립에 영향 없음.
	var programProfile *db.ProgramProfile
	if s.m.pg != nil {
		if p, found, err := s.m.pg.GetTaskProgramProfile(t.ID); err != nil {
			log.Printf("[program] task %s profile 읽기 실패: %v", t.ID, err)
		} else if found {
			programProfile = p
		}
	}
	wk := agent.NewWorker(workerRuntime, "task-router", s.m.dir, tx, window, s.agentMaxTurns("worker"))
	wk.SetProfilePromptResolver(func() agent.ProfilePrompt { return s.profilePromptForTaskRole(t, "worker") })
	wk.SetScopeFlags(scopeGuard, scopeInherit, notifyDedup)
	wk.SetProgramProfile(programProfile)
	wk.SetFindingRecorder(s.evidenceStore())
	wk.SetArtifactRecorder(s) // v0.5.0 증거 첨부: save_evidence 디스크 저장 등록
	wk.SetCompactionWindowResolver(workerRuntime.CompactionWindow)
	wk.SetNonStreaming(workerRuntime.nonStreaming) // 작업의 현재 활성 profile의 스트리밍 스위치(라운드마다 읽음)
	wk.SetVision(workerRuntime.vision)             // 비전 능력은 현재 활성 profile을 따름(라운드마다 읽음)
	wk.SetMaxTokens(workerRuntime.maxTokens)       // 위와 동일, 출력 상한도 현재 활성 profile을 따름
	wk.SetNoaEnabled(s.m.NoaCompactionEnabled)     // 실험 기능: noa 컨텍스트 압축(플랫폼 수준 스위치, run마다 읽음)
	wk.SetRunTimeout(time.Duration(s.agentRunSeconds("worker")) * time.Second)
	// 출구 영수증(#39): 이번에 실제 주입한 값을 저장. 호출 횟수/순서는 기존과 완전히 같음.
	wkProxy, wkCA := s.m.ProxyAddr(), s.m.ProxyCACert()
	wk.SetProxy(wkProxy, wkCA)
	wk.SetWebSearch(s.webSearchFor("worker"))
	wk.SetConstraintInject(s.constraintInjectWorker) // 작업 제약을 worker에 주입(설정 가능, 기본 켬)
	// 작업 수준 로그인 자격 증명(v0.4.8 / #24): 조립 때 한 번 읽고 다음 라운드에 다시 조립.
	// 다역할 풀이 있으면 ID/역할/건강 상태 요약만 주입(비밀은 prompt에 안 넣음).
	// 옛 단일 계정 설정은 원래 PromptBlock대로 주입해 호환 유지.
	authBlock := ""
	if s.m.PG() != nil {
		if id64, err := strconv.ParseInt(t.ID, 10, 64); err == nil {
			creds, cerr := s.m.PG().ListTaskCredentials(context.Background(), id64)
			if cerr != nil {
				log.Printf("[credentials] task %s 다중 역할 자격 증명 읽기 실패: %v", t.ID, cerr)
			} else if len(creds) > 0 {
				authBlock = taskCredentialsPromptBlock(creds)
			}
			if authBlock == "" {
				if pgTask, err2 := s.m.PG().GetTask(id64); err2 == nil && pgTask != nil && pgTask.AuthConfig != nil && pgTask.AuthConfig.Enabled {
					authBlock = pgTask.AuthConfig.PromptBlock()
				}
			}
		}
	}
	wk.SetTaskAuthBlock(authBlock)
	wk.SetTaskCredentialResolver(s)
	pl := agent.NewPlanner(plannerRuntime, "task-router", s.m.dir, tx, plannerRuntime.CompactionWindow(), s.agentMaxTurns("planner"))
	pl.SetProfilePromptResolver(func() agent.ProfilePrompt { return s.profilePromptForTaskRole(t, "planner") })
	pl.SetScopeFlags(scopeGuard, scopeInherit, notifyDedup)
	pl.SetProgramProfile(programProfile)
	pl.SetTaskAuthBlock(authBlock)              // #24: 자격 증명 ID/역할/건강 상태만 담고 비밀은 없음
	pl.SetIntentQueueLimit(s.intentQueueBudget) // 디스패치 절제(v0.4.68): 이번 라운드 신규 상한
	pl.SetFindingRecorder(s.evidenceStore())
	pl.SetCompactionWindowResolver(plannerRuntime.CompactionWindow)
	pl.SetNonStreaming(plannerRuntime.nonStreaming)
	pl.SetVision(plannerRuntime.vision) // planner는 view_image를 안 부르지만 도구 집합/프롬프트는 같은 출처
	pl.SetMaxTokens(plannerRuntime.maxTokens)
	pl.SetNoaEnabled(s.m.NoaCompactionEnabled) // 실험 기능: noa 컨텍스트 압축(플랫폼 수준 스위치, run마다 읽음)
	pl.SetKillWork(s.engine.KillWork)
	pl.SetSteerWork(s.engine.SteerWork)
	// Guard 귀속 → graph_overview의 guard_attributions 블록(카운트 + B6 최근 샘플,
	// planner가 blocked/error 카운트와 막힌 명령을 본 뒤 전법을 바꿀 수 있음, v0.3.88 점검 N5).
	// t.Guard는 manager.go가 작업을 만들 때 반드시 생성.
	pl.SetAttributions(t.Guard.AttributionStats)
	plProxy, plCA := s.m.ProxyAddr(), s.m.ProxyCACert()
	pl.SetProxy(plProxy, plCA)
	pl.SetWebSearch(s.webSearchFor("planner"))
	pl.SetConstraintInject(s.constraintInjectPlanner) // 작업 제약을 planner에 주입(설정 가능, 기본 켬)
	// cold-digest §7: 콜드 노드 백그라운드 압축. 엔진이 권위 해석기로 실제 구동하는 것이 바로 이 per-task planner 묶음
	// （agentsForTask)이라 Compactor는 여기에 연결해야 함. 압축은 Complete로 body를 한 번에 생성.
	// B10: 압축기는 기본으로 planner와 runtime 공유(같은 작업 사슬, 기존 동작).
	// compactor_profile_id가 설정되면 압축기에 그 profile에 고정한 독립 runtime을 줌 — 기계적 압축은
	// 한 번씩 보내므로 저가 고속 모델이 체감상 적합하며 planner의 긴 세션 모델로 한도를 태울 필요 없음.
	// pin이 무효면 runtime 내부에서 원래 사슬로 떨어져 하드 실패 없음. 설정 갱신은 새 작업의
	// bundle에만 적용(putSettings의 invalidateTaskAgents로 실행 중 작업의 다음 라운드도 받음).
	compactorRuntime := &taskLLMRuntime{s: s, taskID: t.ID, agentKey: "planner", pin: s.m.CompactorProfileID()}
	if compactorRuntime.pin > 0 {
		log.Printf("[compactor] task %s: 압축기가 profile #%d에 고정됨", t.ID, compactorRuntime.pin)
	}
	compactor := agent.NewCompactor(compactorRuntime, "task-router")
	// 압축의 출력 예산과 벽시계 상한은 설정에서 읽음(0=패키지 내장 기본). 두 값은 넉넉히 줘야 함:
	// 사고형 모델의 사고 길이는 max_tokens 예산에 선형으로 늘어나 예산이 작으면 모델이 계속 생각만 하고
	// 본문을 한 글자도 못 낸다(실측 1500/2048/4096/8192 모두 본문 비어 있음).
	compactor.SetOutputTokens(s.m.CompactionTokens())
	if secs := s.m.CompactionTimeout(); secs > 0 {
		compactor.SetMaxDuration(time.Duration(secs) * time.Second)
	}
	compactor.SetMaxBlockMembers(s.m.CompactionMaxMembers())
	pl.SetCompactor(compactor)
	main := agent.NewMainAgent(mainRuntime, "task-router", s.m.dir, tx, mainRuntime.CompactionWindow(), s.agentMaxTurns("mainagent"))
	main.SetProfilePromptResolver(func() agent.ProfilePrompt { return s.profilePromptForTaskRole(t, "mainagent") })
	main.SetScopeFlags(scopeGuard, scopeInherit, notifyDedup)
	main.SetProgramProfile(programProfile)
	main.SetFindingRecorder(s.evidenceStore())
	main.SetCompactionWindowResolver(mainRuntime.CompactionWindow)
	main.SetNonStreaming(mainRuntime.nonStreaming)
	main.SetVision(mainRuntime.vision) // 주 Agent는 스크린샷을 모델에 보여줄 수 있음
	main.SetMaxTokens(mainRuntime.maxTokens)
	main.SetNoaEnabled(s.m.NoaCompactionEnabled) // 실험 기능: noa 컨텍스트 압축(플랫폼 수준 스위치, run마다 읽음)
	maProxy, maCA := s.m.ProxyAddr(), s.m.ProxyCACert()
	main.SetProxy(maProxy, maCA)
	main.SetWebSearch(s.webSearchFor("mainagent"))
	main.SetSteerWork(s.engine.SteerWork)       // steer_work: 사람이 실행 중 work를 실시간 교정
	main.SetSteerTaskWorkers(func(msg string) { // set_constraints 변경 → 작업의 모든 실행 중 worker에 동기화(4차 A4)
		s.engine.SteerTaskWorkers(t.ID, msg)
	})
	main.SetAttributions(t.Guard.AttributionStats) // Guard 귀속 샘플(B6) → 개요(사람 개입 루프도 되돌림 카운트와 실물을 공유)
	bundle := &taskAgentBundle{
		runtime: goalRuntime, plannerRuntime: plannerRuntime, workerRuntime: workerRuntime,
		mainRuntime: mainRuntime, pl: pl, wk: wk, main: main,
	}
	s.taskAgents[t.ID] = bundle
	// 세 역할이 실제 받은 출구를 수집(순수 메모리 구성. 저장은 위 defer가 잠금 해제 후 실행).
	egressSnap = s.captureTaskEgress(wkProxy, wkCA, plProxy, plCA, maProxy, maCA)
	return bundle
}

func (s *Server) syncTaskLLMState(pt *db.Task) {
	if pt == nil {
		return
	}
	id := fmt.Sprintf("%d", pt.ID)
	s.m.mu.Lock()
	if task := s.m.tasks[id]; task != nil {
		task.setLLMState(pt.LLMProfileID, pt.ActiveLLMProfileID, pt.LLMProfileIDs, pt.LLMChainRevision, pt.LLMFailoverState, pt.LLMFailoverReason)
	}
	s.m.mu.Unlock()
}

func (s *Server) emitTaskLLMTransition(t *Task, agentKey string, transition db.TaskLLMTransition, cause error) {
	if t == nil {
		return
	}
	previous := s.llmAuditProfileFor(agentKey, transition.PreviousProfileID)
	var next *llmAuditProfile
	if transition.NextProfileID != nil {
		next = s.llmAuditProfileFor(agentKey, *transition.NextProfileID)
	}
	mode := "automatic"
	kind := "llm_switch"
	summary := fmt.Sprintf("%s 할당량 부족", llmAuditProfileLabel(previous))
	if transition.NextProfileID != nil {
		summary += fmt.Sprintf(", 이후 호출은 %s(으)로 전환", llmAuditProfileLabel(next))
	} else {
		mode = "exhausted"
		kind = "llm_failover"
		summary += ", 설정 체인이 소진됨"
	}
	metadata, _ := json.Marshal(llmActivityMetadata{LLMTransition: llmTransitionAudit{
		AgentKey: agentKey, Mode: mode, Reason: cause.Error(), Previous: previous, Next: next,
	}})
	s.engine.emitActivity(t, db.Activity{Worker: "system", Kind: kind, IsError: transition.ChainExhausted, Summary: summary, Detail: cause.Error(), Metadata: metadata})
	log.Printf("[llm-failover] task %s: %s", t.ID, summary)
}

func (s *Server) llmAuditProfile(id int64) *llmAuditProfile {
	return s.llmAuditProfileFor("", id)
}

// llmAuditProfileFor snapshots a profile plus the effective effort this role runs
// it at. agentKey=="" (manual task-level switch) leaves effort unrecorded rather
// than guessing one.
func (s *Server) llmAuditProfileFor(agentKey string, id int64) *llmAuditProfile {
	if id <= 0 || s.m == nil || s.m.pg == nil {
		return nil
	}
	p, err := s.m.pg.ProfileByID(id)
	if err != nil || p == nil {
		return &llmAuditProfile{ID: id, Name: fmt.Sprintf("설정 #%d", id)}
	}
	out := &llmAuditProfile{ID: p.ID, Name: p.Name, Format: p.Format, Model: p.Model}
	if agentKey != "" {
		out.Effort, out.EffortSource = s.resolveEffort(agentKey, p)
	}
	return out
}

func llmAuditProfileLabel(profile *llmAuditProfile) string {
	if profile == nil {
		return "기본 설정"
	}
	name := profile.Name
	if name == "" {
		name = fmt.Sprintf("설정 #%d", profile.ID)
	}
	detail := []string{}
	if profile.Format != "" {
		detail = append(detail, profile.Format)
	}
	if profile.Model != "" {
		detail = append(detail, profile.Model)
	}
	if len(detail) == 0 {
		return name
	}
	return fmt.Sprintf("%s（%s）", name, strings.Join(detail, " / "))
}

func sameOptionalID(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func (s *Server) emitManualTaskLLMSwitch(t *Task, previousID, nextID *int64) db.Activity {
	previous := (*llmAuditProfile)(nil)
	next := (*llmAuditProfile)(nil)
	if previousID != nil {
		previous = s.llmAuditProfile(*previousID)
	}
	if nextID != nil {
		next = s.llmAuditProfile(*nextID)
	}
	summary := fmt.Sprintf("사용자가 작업 LLM을 %s에서 %s(으)로 수동 전환", llmAuditProfileLabel(previous), llmAuditProfileLabel(next))
	metadata, _ := json.Marshal(llmActivityMetadata{LLMTransition: llmTransitionAudit{
		Mode: "manual", Reason: "사용자가 작업 LLM을 수동 전환", Previous: previous, Next: next,
	}})
	return s.engine.emitActivity(t, db.Activity{Worker: "system", Kind: "llm_switch", Summary: summary, Detail: summary, Metadata: metadata})
}
