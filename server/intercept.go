package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Autumn-27/norma/llm"
	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/guard"
	"github.com/chu0119/pojun/honeyguard"
	"github.com/chu0119/pojun/intercept"
	"github.com/chu0119/pojun/llmrec"
)

// judgeWorkerLane is the usage-ledger "worker" label for intercept fallback-judge
// calls, so judge spend can be queried apart from the worker/planner/main lanes.
const judgeWorkerLane = "judge"

// honeypotGuard returns a guard wired with the manager's interceptor plus the
// honeypot countermeasure policy (issue #118), read from environment variables
// (POJUN_HONEYPOT_GUARD / POJUN_HONEYPOT_MODE / POJUN_HONEYPOT_QUARANTINE_MODE).
// Used by both chat and task runtimes so every agent lane gets the same floor.
func honeypotGuard(ic *intercept.Interceptor) *guard.Guard {
	g := guard.NewWithInterceptor(ic)
	g.SetHoneypotPolicy(honeyguard.PolicyFromEnv())
	return g
}

// chatGuard returns a guard wired with the manager's interceptor, used for chat
// conversations. Called once per applyLLM so a new LLM config always gets a fresh guard.
func (s *Server) chatGuard() *guard.Guard {
	return honeypotGuard(s.m.interceptor)
}

// wireInterceptReviewer installs the LLM fallback judge into the interceptor. The
// judge runs only on tool calls that matched no rule (see intercept.Judge). It
// resolves the configured judge profile (0 → active/default), builds a provider,
// runs a one-shot JSON classification with an explanation for every verdict.
func (s *Server) wireInterceptReviewer() {
	s.m.interceptor.SetReviewer(func(ctx context.Context, profileID int64, prompt string, input intercept.ReviewInput) (intercept.Decision, error) {
		if profileID == 0 {
			if p, err := s.m.pg.ActiveProfile(); err == nil && p != nil {
				profileID = p.ID
			}
		}
		if profileID == 0 {
			return intercept.Decision{}, fmt.Errorf("사용 가능한 심판 모델이 설정되지 않았습니다")
		}
		prov, _, ok := s.providerForProfile(profileID)
		if !ok {
			return intercept.Decision{ProfileID: profileID}, fmt.Errorf("심판 모델 profile %d을(를) 사용할 수 없습니다", profileID)
		}
		// Tag this call's usage as the "judge" lane so the config page can report
		// how much the fallback approval has spent, separate from model profiles.
		ctx = llmrec.WithWorker(ctx, judgeWorkerLane)
		text, err := reviewCompletion(ctx, prov, prompt, input)
		if err != nil {
			return intercept.Decision{ProfileID: profileID}, err
		}
		v := intercept.ParseVerdict(text)
		if v.Action == "" {
			// 모델 원문 응답 일부를 오류에 담음: 해석 실패 때 「형식 무효」 두 마디만으로는 원인 조사가 불가
			// (세 구간이 빠졌나? 구분자가 틀렸나? max_tokens에 잘렸나?).
			// 두 「해석 실패」를 나눠 봐야 함:
			//   - 응답이 비어 있음: 사고가 예산을 다 태워 본문이 한 글자도 안 나옴(긴 명령에 흔함)
			//   - 응답이 `{"decision":"al`로 잘림: JSON을 다 못 씀, 역시 예산 부족
			// 둘 다 같은 해법: 예산을 충분히 + 예산 올려 재시도. 위의 streamCollectTextBudget이 「빈 응답」은
			// 이미 처리했고, 여기서는 「내용은 있는데 해석 못 함」의 예산 상향 재시도를 보충.
			if retryText, retryErr := reviewCompletionEscalate(ctx, prov, prompt, input, text); retryErr == nil {
				text = retryText
				v = intercept.ParseVerdict(text)
			}
		}
		if v.Action == "" {
			return intercept.Decision{ProfileID: profileID},
				fmt.Errorf("모델 재결 형식이 잘못됨(decision + 3단 comment 필요): 원본 응답 %.400q", text)
		}
		return intercept.Decision{Action: v.Action, Message: v.Reason, ProfileID: profileID}, nil
	})
}

// reviewCompletionEscalate는 「내용은 있는데 판정을 해석 못 함」일 때 더 높은 예산으로 한 번 재시도.
// 전형: JSON을 쓰다 max_tokens에 잘림(`{"decision":"al`).
func reviewCompletionEscalate(ctx context.Context, prov llm.Provider, prompt string, input intercept.ReviewInput, first string) (string, error) {
	user, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	for _, b := range judgeRetryBudgets {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		text, err := oneCompletion(ctx, prov, prompt, string(user), b)
		if err != nil {
			return "", err
		}
		if intercept.ParseVerdict(text).Action != "" {
			return text, nil
		}
	}
	return first, nil
}

func reviewCompletion(ctx context.Context, prov llm.Provider, prompt string, input intercept.ReviewInput) (string, error) {
	user, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	return streamCollectText(ctx, prov, prompt, string(user))
}

// streamCollectText runs a single non-streaming-style completion (low
// temperature, bounded output) and returns the concatenated text.
//
// thinking 처리: 원래 여기서 Thinking:"disabled"를 하드코드했는데, MiniMax-M3.1처럼
// **adaptive thinking을 강제하는** 모델은 업스트림에서 바로 거부(400 "requires adaptive
// thinking; thinking.type=disabled is not allowed") — 판정이 100% 실패하고 실패 전략 기본이 allow라
// 이 관문이 완전히 무효가 된다.
//
// 이제 기본은 thinking 필드를 **안 보냄**(빈 문자열 = 모델/게이트웨이 기본대로),
// profile의 thinking_type 설정이 정하며 명시 설정할 때만 붙인다.
//
// max_tokens는 충분해야 함: 사고를 켠 모델은 사고 내용도 출력 한도에 넣어 **사고와 본문이 같은
// 예산을 공유**. 긴 명령(수백~천여 자의 shell 스크립트)은 2048 예산에서 사고가 다 태워 본문이 빔(판정
// 기록에 「원본 응답 ""」). 짧은 명령은 2048로 충분. 그래서 한 번에 32768을 주고 본문이 비면
// **단계적으로 예산을 올려 재시도** — 한도를 더 쓰더라도 예산 부족으로 이 관문이 조용히 무효가 되면 안 된다.
func streamCollectText(ctx context.Context, prov llm.Provider, system, user string) (string, error) {
	return streamCollectTextBudget(ctx, prov, system, user, judgeMaxTokens)
}

// judgeMaxTokens는 판정의 출력 예산(사고+본문 공용).
//
// 32768의 유래: 같은 모델의 긴 명령에서 2048은 「사고가 다 타고 본문이 빔」, 짧은 명령은 2048로 충분.
// 예산을 충분히 주면 긴 명령도 3구간 JSON을 정상으로 낸다.
const judgeMaxTokens = 32768

// judgeRetryBudgets는 본문이 빌 때의 재시도 예산 계단.
//
// 계단이 필요한 이유: 빈 본문의 원인이 명령 길이에 따라 달라(입력이 길수록 사고도 길다) 고정 예산은
// 영영 부족하거나 짧은 명령에 지나친 낭비. 단계적으로 올리면 긴 명령은 결과가 나오고 짧은 명령은
// 쓸데없이 한도를 키우지 않는다.
//
// 계단은 첫 예산보다 **엄격히 커야** 함: 첫 번째가 32768이라 계단은 65536부터.
// 아니면 첫 재시도가 같은 예산으로 다시 물어 왕복 한 번을 순수 낭비.
var judgeRetryBudgets = []int{65536, 131072}

// streamCollectTextBudget는 지정 예산에서 응답을 한 번 가져오며 본문이 비면 계단식으로 예산을 올려 재시도.
func streamCollectTextBudget(ctx context.Context, prov llm.Provider, system, user string, budget int) (string, error) {
	var last string
	for i, b := range append([]int{budget}, judgeRetryBudgets...) {
		if i > 0 {
			// 재시도 전에 ctx에 예산이 남았는지 확인: 판정에는 독립 타임아웃(기본 90s)이 있고 긴 명령은 원래
			// 느려, 타임아웃이 뻔한 재시도에 시간을 쓰지 않음.
			if ctx.Err() != nil {
				return last, ctx.Err()
			}
		}
		text, err := oneCompletion(ctx, prov, system, user, b)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(text) != "" {
			return text, nil
		}
		last = text
	}
	return last, nil
}

// oneCompletion은 예산이 붙은 완성 요청을 한 번 보내고 이어붙인 텍스트를 반환.
func oneCompletion(ctx context.Context, prov llm.Provider, system, user string, maxTokens int) (string, error) {
	temp := 0.0
	req := llm.CompletionRequest{
		System:      []string{system},
		Messages:    []llm.Message{llm.UserText(user)},
		MaxTokens:   maxTokens,
		Temperature: &temp,
	}
	var sb strings.Builder
	for ev, err := range prov.Stream(ctx, req) {
		if err != nil {
			return "", err
		}
		if ev.Type == llm.SETextDelta {
			sb.WriteString(ev.Text)
		}
	}
	return sb.String(), nil
}

// --- intercept rule CRUD ---

func (s *Server) interceptListRules(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	rules, err := pg.ListInterceptRules()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if rules == nil {
		rules = []db.InterceptRule{}
	}
	writeJSON(w, 200, map[string]any{"rules": rules})
}

func (s *Server) interceptCreateRule(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req interceptRuleReq
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := validateInterceptRuleReq(req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	in, err := buildInterceptRuleInput(req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	rule, err := pg.CreateInterceptRule(in)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.m.interceptor.Invalidate()
	writeJSON(w, 200, rule)
}

func (s *Server) interceptUpdateRule(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad rule id")
		return
	}
	var req interceptRuleReq
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := validateInterceptRuleReq(req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	in, err := buildInterceptRuleInput(req)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	rule, err := pg.UpdateInterceptRule(id, in)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.m.interceptor.Invalidate()
	writeJSON(w, 200, rule)
}

func (s *Server) interceptDeleteRule(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad rule id")
		return
	}
	if err := pg.DeleteInterceptRule(id); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.m.interceptor.Invalidate()
	writeJSON(w, 200, map[string]any{"deleted": id})
}

func (s *Server) interceptToggleRule(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad rule id")
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := pg.ToggleInterceptRule(id, req.Enabled); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.m.interceptor.Invalidate()
	writeJSON(w, 200, map[string]any{"ok": true, "enabled": req.Enabled})
}

// --- pending (ask) ---

func (s *Server) interceptListPending(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	pending, err := pg.ListPendingIntercepts()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if pending == nil {
		pending = []db.InterceptPending{}
	}
	writeJSON(w, 200, map[string]any{"pending": pending})
}

func (s *Server) interceptGetOne(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad pending id")
		return
	}
	p, err := pg.GetInterceptPending(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if p == nil {
		writeErr(w, 404, "not found")
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) interceptListTaskItems(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	taskID := r.PathValue("taskID")
	if taskID == "" {
		writeErr(w, 400, "bad task id")
		return
	}
	q := r.URL.Query()
	filter, err := interceptFilterParams(q)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if q.Get("page") == "" && q.Get("size") == "" && filter == (db.InterceptApprovalFilter{}) {
		items, err := pg.ListTaskIntercepts(taskID)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if items == nil {
			items = []db.InterceptApprovalRow{}
		}
		writeJSON(w, 200, map[string]any{"items": items, "total": len(items)})
		return
	}
	page, size := interceptPageParams(q)
	items, total, err := pg.ListTaskInterceptsPage(taskID, page, size, filter)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if items == nil {
		items = []db.InterceptApprovalRow{}
	}
	writeJSON(w, 200, map[string]any{"items": items, "total": total, "page": page, "page_size": size})
}

func (s *Server) interceptHistory(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	q := r.URL.Query()
	filter, err := interceptFilterParams(q)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if q.Get("page") == "" && q.Get("size") == "" && filter == (db.InterceptApprovalFilter{}) {
		items, err := pg.ListAllIntercepts(200)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if items == nil {
			items = []db.InterceptApprovalRow{}
		}
		writeJSON(w, 200, map[string]any{"items": items, "total": len(items)})
		return
	}
	page, size := interceptPageParams(q)
	items, total, err := pg.ListAllInterceptsPage(page, size, filter)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if items == nil {
		items = []db.InterceptApprovalRow{}
	}
	writeJSON(w, 200, map[string]any{"items": items, "total": total, "page": page, "page_size": size})
}

func interceptFilterParams(q url.Values) (db.InterceptApprovalFilter, error) {
	filter := db.InterceptApprovalFilter{Status: q.Get("status"), DecisionSource: q.Get("decision_source")}
	switch filter.Status {
	case "", "pending", "allowed", "denied", "timeout":
	default:
		return filter, fmt.Errorf("status는 pending, allowed, denied 또는 timeout이어야 합니다")
	}
	switch filter.DecisionSource {
	case "", "model", "rule", "unknown":
	default:
		return filter, fmt.Errorf("decision_source는 model, rule 또는 unknown이어야 합니다")
	}
	return filter, nil
}

func interceptPageParams(q url.Values) (int, int) {
	page := atoiDefault(q.Get("page"), 1)
	size := atoiDefault(q.Get("size"), 20)
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	return page, size
}

func (s *Server) interceptDecide(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad pending id")
		return
	}
	var req struct {
		Decision string `json:"decision"` // "allowed" | "denied"
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.Decision != "allowed" && req.Decision != "denied" {
		writeErr(w, 400, "decision은 allowed 또는 denied여야 합니다")
		return
	}
	if err := s.m.interceptor.Decide(id, req.Decision == "allowed"); err != nil {
		if errors.Is(err, intercept.ErrAlreadyDecided) {
			writeErr(w, 409, err.Error())
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// --- tool-config (전역 도구 차단 범위) ---

// interceptGetToolConfig returns the list of tool names that are currently
// configured to enter the intercept rule system.
func (s *Server) interceptGetToolConfig(w http.ResponseWriter, r *http.Request) {
	tools, err := s.m.interceptor.GetEnabledTools()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"enabled_tools": tools})
}

// interceptSetToolConfig replaces the list of tool names that should enter
// the intercept rule system.
func (s *Server) interceptSetToolConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EnabledTools []string `json:"enabled_tools"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.EnabledTools == nil {
		req.EnabledTools = []string{}
	}
	if err := s.m.interceptor.SetEnabledTools(req.EnabledTools); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// --- LLM fallback judge config (전역 모델 대비) ---

// interceptGetJudgeConfig returns the resolved judge configuration. Prompt is the
// effective prompt (built-in template when unset), so the UI can prefill it.
func (s *Server) interceptGetJudgeConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.m.interceptor.GetJudgeConfig())
}

// interceptSetJudgeConfig persists the judge configuration.
func (s *Server) interceptSetJudgeConfig(w http.ResponseWriter, r *http.Request) {
	var req intercept.JudgeConfig
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	switch req.FailAction {
	case "allow", "ask", "deny":
	default:
		writeErr(w, 400, "fail_action은 allow, ask 또는 deny여야 합니다")
		return
	}
	switch req.AskTimeoutAction {
	case "allow", "deny":
	default:
		writeErr(w, 400, "ask_timeout_action은 allow 또는 deny여야 합니다")
		return
	}
	if err := s.m.interceptor.SetJudgeConfig(req); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// interceptJudgeUsage returns the fallback judge's cumulative token spend plus a
// recent daily series, for the config page. ?days bounds the daily series (default 30).
func (s *Server) interceptJudgeUsage(w http.ResponseWriter, r *http.Request) {
	pg := s.m.PG()
	if pg == nil {
		writeJSON(w, 200, db.JudgeUsage{Daily: []db.JudgeDayUsage{}})
		return
	}
	days := atoiDefault(r.URL.Query().Get("days"), 30)
	usage, err := pg.JudgeUsageStats(days)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, usage)
}

// --- helpers ---

type interceptRuleReq struct {
	Name        string `json:"name"`
	Enabled     bool   `json:"enabled"`
	Priority    int    `json:"priority"`
	MatchTarget string `json:"match_target"`
	MatchType   string `json:"match_type"`
	// ToolScope는 이 규칙이 적용되는 도구 이름 목록. 생략(nil)은 변경 안 함, 빈 배열은 도구 제한 없음.
	// 「안 보냄」과 「빈 배열 보냄」을 포인터로 구분 — 아니면 옛 클라이언트가 규칙을 편집할 때 범위가 조용히 비워진다.
	ToolScope      *[]string `json:"tool_scope"`
	Pattern        string    `json:"pattern"`
	Action         string    `json:"action"`
	Message        string    `json:"message"`
	TimeoutEnabled bool      `json:"timeout_enabled"`
	TimeoutSeconds int       `json:"timeout_seconds"`
	TimeoutAction  string    `json:"timeout_action"`
}

const (
	maxInterceptToolScopeItems = 32
	maxInterceptToolScopeLen   = 128
)

// normalizeInterceptToolScope trims, de-duplicates and bounds the tool list.
// 원래 순서를 보존. 빈 항목은 버리지 않고 바로 오류 — 조용히 버리면 작성자가 규칙이 도구를 제한한다고 여긴다.
func normalizeInterceptToolScope(in []string) ([]string, error) {
	if len(in) > maxInterceptToolScopeItems {
		return nil, fmt.Errorf("tool_scope는 최대 %d개입니다", maxInterceptToolScopeItems)
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" {
			return nil, fmt.Errorf("tool_scope에 빈 항목을 포함할 수 없습니다")
		}
		if len(s) > maxInterceptToolScopeLen {
			return nil, fmt.Errorf("tool_scope 단일 항목은 최대 %d자입니다", maxInterceptToolScopeLen)
		}
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out, nil
}

// buildInterceptRuleInput은 요청 body를 db 계층 입력으로 바꾸며 tool_scope를 정규화.
// 두 handler(create/update)가 공용해 검증 로직을 따로 써 어긋나는 것을 방지.
func buildInterceptRuleInput(req interceptRuleReq) (db.InterceptRuleInput, error) {
	in := db.InterceptRuleInput{
		Name:           req.Name,
		MatchTarget:    req.MatchTarget,
		MatchType:      req.MatchType,
		Pattern:        req.Pattern,
		Action:         req.Action,
		Message:        req.Message,
		Priority:       req.Priority,
		Enabled:        req.Enabled,
		TimeoutEnabled: req.TimeoutEnabled,
		TimeoutSeconds: req.TimeoutSeconds,
		TimeoutAction:  req.TimeoutAction,
	}
	if req.ToolScope == nil {
		return in, nil // 안 보냄 → 변경 안 함(Update 때 DB 값 유지)
	}
	scope, err := normalizeInterceptToolScope(*req.ToolScope)
	if err != nil {
		return in, err
	}
	// match_target=tool_name 규칙은 원래 도구 이름으로 맞추므로 도구 목록을 또 제한하는 것은 무의미하고,
	// 「규칙이 누구에게 적용되는지」에 두 진실이 생기니 바로 거부.
	if req.MatchTarget == "tool_name" && len(scope) > 0 {
		return in, fmt.Errorf("match_target=tool_name 규칙은 도구 이름으로 매칭하므로 tool_scope를 다시 한정할 수 없습니다")
	}
	in.ToolScope, in.ToolScopeSet = scope, true
	return in, nil
}

func validateInterceptRuleReq(req interceptRuleReq) error {
	if req.Name == "" {
		return fmt.Errorf("name은 비어 있을 수 없습니다")
	}
	switch req.MatchTarget {
	case "tool_name", "tool_input":
	default:
		return fmt.Errorf("match_target은 tool_name 또는 tool_input이어야 합니다")
	}
	switch req.MatchType {
	case "string", "regex":
	default:
		return fmt.Errorf("match_type은 string 또는 regex여야 합니다")
	}
	if req.Pattern == "" {
		return fmt.Errorf("pattern은 비어 있을 수 없습니다")
	}
	switch req.Action {
	case "allow", "deny", "ask", "judge":
	default:
		return fmt.Errorf("action은 allow, deny, ask 또는 judge여야 합니다")
	}
	if req.MatchType == "regex" {
		if _, err := regexp.Compile(req.Pattern); err != nil {
			return fmt.Errorf("pattern이 올바른 정규식이 아닙니다: %w", err)
		}
	}
	// timeout_action은 허용 집합 안이어야 함.
	//
	// 이 필드는 이제 **진짜 효력이 있음**(2026-10-22부터 규칙 자체의 timeout 선언이 전역 judge 설정보다 우선).
	// 그래서 DB에 저장만 되는 문자열이 아니다: 아무 값이나 쓰면 「타임아웃 뒤에 통과인지 거부인지」가
	// 정의되지 않은 동작이 된다 — 판정의 `dec.TimeoutAction == "allow"`는 "allow" 아닌 값을 모두 거부로 보는데
	// 화면에는 그 엉터리 문자열이 보인다.
	switch req.TimeoutAction {
	case "allow", "deny":
	default:
		return fmt.Errorf("timeout_action은 allow 또는 deny여야 합니다")
	}
	if req.TimeoutEnabled && req.TimeoutSeconds <= 0 {
		return fmt.Errorf("타임아웃 활성화 시 timeout_seconds는 양수여야 합니다")
	}
	return nil
}

func (s *Server) interceptDetail(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok || id <= 0 {
		writeErr(w, 400, "bad approval id")
		return
	}
	detail, err := pg.GetInterceptDetail(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if detail == nil {
		writeErr(w, 404, "not found")
		return
	}
	writeJSON(w, 200, detail)
}

// The navigation endpoint returns only the original call and its paired result.
func (s *Server) interceptExecution(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok || id <= 0 {
		writeErr(w, 400, "bad approval id")
		return
	}
	target, err := pg.GetInterceptExecution(id)
	if errors.Is(err, db.ErrInterceptTaskDeleted) || errors.Is(err, db.ErrInterceptSessionDeleted) {
		writeErr(w, http.StatusGone, err.Error())
		return
	}
	if errors.Is(err, db.ErrInterceptExecutionUnavailable) {
		writeErr(w, 409, err.Error())
		return
	}
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if target == nil {
		// Conversation deletion cascades approval rows. A stale source link still
		// carries its conversation ID, allowing a precise message without retaining
		// deleted conversations or changing their deletion semantics.
		if convID, parseErr := strconv.ParseInt(r.URL.Query().Get("conversation"), 10, 64); parseErr == nil && convID > 0 {
			conv, getErr := pg.GetConversation(convID)
			if getErr != nil {
				writeErr(w, 500, getErr.Error())
				return
			}
			if conv == nil {
				writeErr(w, http.StatusGone, "대화가 삭제되었습니다")
				return
			}
		}
		writeErr(w, 404, "승인 기록이 삭제되었거나 없습니다")
		return
	}
	writeJSON(w, 200, map[string]any{"conversation_id": target.ConversationID, "task_id": target.TaskID, "session": target.Session, "seq": target.Seq, "items": activityDTOs(target.Items)})
}
