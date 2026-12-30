package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/llmpresets"
)

// LLM 설정의 업체 지식 계층 엔드포인트(v0.4.91 설정 재구성): 모두 읽기 전용, 순수 추가이며
// 기존 9개 LLM 엔드포인트의 동작을 안 바꿈.

// GET /api/llm/presets — 내장 업체 프리셋 목록(새 마법사 1단계의 카드 데이터).
func (s *Server) llmPresets(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"presets": llmpresets.All()})
}

// GET /api/llm/model-meta?model=xxx&format=openai — 모델 이름으로 메타데이터 추론(context window /
// 출력 상한 / 추론 지원 여부 / 어떤 출력 상한 필드를 쓸지).
// 출처 meta(메타데이터 표) > preset(업체 프리셋 항목) > none(프런트엔드가 사용자에게 직접 입력).
// 저장 때 추론값은 **빈 값**에만 채우며 사용자가 손본 필드는 덮지 않음.
func (s *Server) llmModelMeta(w http.ResponseWriter, r *http.Request) {
	model := strings.TrimSpace(r.URL.Query().Get("model"))
	format := strings.TrimSpace(r.URL.Query().Get("format"))
	d := llmpresets.LookupModelDefaults(model, format)
	resp := map[string]any{
		"model":         model,
		"context_k":     d.ContextK,
		"reasoning":     d.Reasoning,
		"source":        d.Source,
		"vision":        d.Vision,
		"vision_source": d.VisionSource,
	}
	if d.MaxOutputK > 0 {
		resp["max_output_k"] = d.MaxOutputK
	}
	if d.MaxTokens > 0 {
		resp["max_tokens"] = d.MaxTokens
	}
	if d.MaxTokensField != "" {
		resp["max_tokens_field"] = d.MaxTokensField
	}
	if d.ThinkingType != "" {
		resp["thinking_type"] = d.ThinkingType
	}
	if d.ReasoningEffort != "" {
		resp["reasoning_effort"] = d.ReasoningEffort
	}
	writeJSON(w, 200, resp)
}

// llmURLHint는 Base URL 입력란의 즉시 안내: 순수 로컬 계산, 네트워크 요청 없음.
// 정규화 결과, 수정 필요 여부, 확실한지(confident), 프로토콜 제안(사용자 확인 필요)을 반환.
func (s *Server) llmURLHint(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Format  string `json:"format"`
		BaseURL string `json:"base_url"`
		Model   string `json:"model"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	norm := llmpresets.NormalizeBaseURL(req.Format, req.BaseURL)
	suggested, reason := llmpresets.ProtocolHint(req.Format, req.BaseURL, req.Model)
	resp := map[string]any{
		"normalized":       norm.Normalized,
		"changed":          norm.Changed,
		"confident":        norm.Confident,
		"note":             norm.Note,
		"suggested_format": suggested,
		"protocol_reason":  reason,
	}
	if suggested != "" && suggested != req.Format {
		alt := llmpresets.NormalizeBaseURL(suggested, req.BaseURL)
		resp["suggested_base_url"] = alt.Normalized
	}
	writeJSON(w, 200, resp)
}

// llmProbeReq는 /api/llm/probe의 요청 body(/llm/models, /llm/test와 같은 형태).
type llmProbeReq struct {
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	BaseURL          string `json:"base_url"`
	Proxy            string `json:"proxy"`
	APIKey           string `json:"api_key"`
	ThinkingType     string `json:"thinking_type"`
	ReasoningEffort  string `json:"reasoning_effort"`
	ProfileID        *int64 `json:"profile_id"`
	Streaming        *bool  `json:"streaming"`
	SessionHeaderKey string `json:"session_header_key"`
	UserAgent        string `json:"user_agent"`
	StripHistoryThinking bool `json:"strip_history_thinking"`
}

type probeCombo struct {
	Provider string
	BaseURL  string
}

// llmProbeChat은 「실제 추론」 단계의 데이터 가져오기 함수. 단위 테스트가 이것을 바꾸면 로컬에서
// 예산/순서/제안 되쓰기를 외부망 없이 검증.
var llmProbeChat = agent.TestConnection

// llmProbe 사용 가능한 조합 자동 탐지: 현재 프로토콜×주소 후보 + 대체 프로토콜, 먼저 모델 목록을 가져오고
// 가장 유력한 두 조합에 실제 추론을 돌림. 전 과정 읽기 전용, 총 예산 있음, DB에 안 씀.
//
// 예산: 총 25s. 모델 목록 조합당 8s. 실제 추론 최대 2조합, 각 12s(총 예산 제약).
// 조합은 최대 4개로 「탐지」 자체가 느린 요청이 되지 않게.
func (s *Server) llmProbe(w http.ResponseWriter, r *http.Request) {
	var req llmProbeReq
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	apiKey := strings.TrimSpace(req.APIKey)
	if req.ProfileID != nil {
		if p, err := s.m.pg.ProfileByID(*req.ProfileID); err == nil && p != nil {
			if apiKey == "" {
				apiKey = p.APIKey
			}
			if strings.TrimSpace(req.SessionHeaderKey) == "" {
				req.SessionHeaderKey = p.SessionHeaderKey
			}
			if strings.TrimSpace(req.UserAgent) == "" {
				req.UserAgent = p.UserAgent
			if p.StripHistoryThinking {
				req.StripHistoryThinking = true
			}
			}
		}
	}
	if apiKey == "" {
		s.cfgMu.Lock()
		apiKey = s.llmCfg.APIKey
		s.cfgMu.Unlock()
	}
	primary := probeFormat(req.Provider)
	base := defaultModelBase(primary, req.BaseURL)
	norm := llmpresets.NormalizeBaseURL(primary, base)

	var combos []probeCombo
	seen := map[string]bool{}
	add := func(provider, b string) {
		b = strings.TrimRight(strings.TrimSpace(b), "/")
		key := provider + "|" + b
		if b == "" || seen[key] || len(combos) >= 4 {
			return
		}
		seen[key] = true
		combos = append(combos, probeCombo{Provider: provider, BaseURL: b})
	}
	for i, b := range llmpresets.BaseCandidates(primary, base) {
		if i >= 2 {
			break
		}
		add(primary, b)
	}
	if suggested, _ := llmpresets.ProtocolHint(primary, base, req.Model); suggested != "" && suggested != primary {
		for _, b := range llmpresets.BaseCandidates(suggested, base) {
			add(suggested, b)
			break
		}
	}

	parent, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	type attempt struct {
		Provider    string `json:"provider"`
		BaseURL     string `json:"base_url"`
		Stage       string `json:"stage"` // models | chat
		OK          bool   `json:"ok"`
		Reachable   bool   `json:"reachable,omitempty"`
		StatusCode  int    `json:"status_code,omitempty"`
		ErrorClass  string `json:"error_class,omitempty"`
		Error       string `json:"error,omitempty"`
		ModelsCount int    `json:"models_count,omitempty"`
	}
	var attempts []attempt
	var modelsOK []probeCombo
	for _, c := range combos {
		if parent.Err() != nil {
			break
		}
		ctx, cancel := context.WithTimeout(parent, 8*time.Second)
		models, code, errMsg, reachable := fetchModelsAt(ctx, c.Provider, c.BaseURL, apiKey, req.Proxy, req.UserAgent)
		cancel()
		a := attempt{Provider: c.Provider, BaseURL: c.BaseURL, Stage: "models", OK: len(models) > 0,
			Reachable: reachable, StatusCode: code, ModelsCount: len(models)}
		if len(models) == 0 {
			class, human := classifyModelListFailure(code, errMsg)
			a.ErrorClass, a.Error = class, human
			if human == "" {
				a.Error = sanitizeProbeError(errMsg, apiKey)
			}
		} else {
			modelsOK = append(modelsOK, c)
		}
		attempts = append(attempts, a)
	}

	best := struct {
		Provider  string `json:"provider"`
		BaseURL   string `json:"base_url"`
		LatencyMS int64  `json:"latency_ms"`
		Reply     string `json:"reply,omitempty"`
	}{}
	// 모델 목록이 닿는 조합 우선. 나머지는 대비(일부 게이트웨이는 /models를 안 열지만 채팅은 가능).
	testOrder := combos
	if len(modelsOK) > 0 {
		testOrder = append(append([]probeCombo{}, modelsOK...), combos...)
	}
	tested := 0
	model := strings.TrimSpace(req.Model)
	if model != "" && apiKey != "" {
		for _, c := range testOrder {
			if tested >= 2 || parent.Err() != nil {
				break
			}
			dup := false
			for _, a := range attempts {
				if a.Stage == "chat" && a.Provider == c.Provider && a.BaseURL == c.BaseURL {
					dup = true
				}
			}
			if dup {
				continue
			}
			tested++
			cfg := agent.ConfigFrom(c.Provider, model, c.BaseURL, apiKey, req.Proxy)
			cfg.ThinkingType = req.ThinkingType
			cfg.ReasoningEffort = req.ReasoningEffort
			if req.Streaming != nil {
				cfg.Stream = *req.Streaming
			}
			cfg.SessionHeaderKey = req.SessionHeaderKey
			cfg.UserAgent = req.UserAgent
		cfg.StripHistoryThinking = req.StripHistoryThinking
			ctx, cancel := context.WithTimeout(parent, 12*time.Second)
			lat, reply, err := llmProbeChat(ctx, cfg)
			cancel()
			a := attempt{Provider: c.Provider, BaseURL: c.BaseURL, Stage: "chat", OK: err == nil}
			if err != nil {
				a.ErrorClass = "chat_failed"
				a.Error = sanitizeProbeError(err.Error(), apiKey)
			} else {
				best.Provider, best.BaseURL = c.Provider, c.BaseURL
				best.LatencyMS, best.Reply = lat.Milliseconds(), truncateReply(reply)
			}
			attempts = append(attempts, a)
			if err == nil {
				break
			}
		}
	}
	// 모델 이름 없이 모델만 가져오기: 모델 목록이 닿으면 성공(stage=models).
	if model == "" && len(modelsOK) > 0 {
		best.Provider, best.BaseURL = modelsOK[0].Provider, modelsOK[0].BaseURL
	}
	ok := best.BaseURL != ""
	resp := map[string]any{
		"ok": ok, "best": best, "attempts": attempts,
		"normalized": norm.Normalized,
	}
	if ok && (best.Provider != primary || best.BaseURL != norm.Normalized) {
		resp["suggestion"] = map[string]any{
			"provider": best.Provider, "base_url": best.BaseURL, "reason": "사용 가능한 조합을 탐지함",
		}
	}
	writeJSON(w, 200, resp)
}

// sanitizeProbeError는 탐지 오류에 API Key가 절대 안 나오게 보장(응답 body가 자격 증명을 되비추면).
func sanitizeProbeError(s, apiKey string) string {
	s = strings.TrimSpace(s)
	if key := strings.TrimSpace(apiKey); key != "" {
		s = strings.ReplaceAll(s, key, "***")
	}
	const max = 300
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}

func probeFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "openai", "openai-responses":
		return strings.ToLower(strings.TrimSpace(format))
	}
	return "anthropic"
}

// defaultModelBase는 빈 주소에 업체 기본값을 채움(fetchProviderModels의 기존 동작과 일치).
func defaultModelBase(provider, base string) string {
	base = strings.TrimSpace(base)
	if base != "" {
		return base
	}
	if provider == "openai" || provider == "openai-responses" {
		return "https://api.openai.com/v1"
	}
	return "https://api.anthropic.com"
}

// fetchModelsAt은 **지정한** Base URL에서 모델 목록을 한 번 가져옴(탐지 전용).
//
// fetchProviderModels와 차이: 후자는 후보를 스스로 조립해 「처음 비어 있지 않은 것에서 멈추지만」, 탐지는
// 조합마다의 실제 결과(실패 원인 포함)가 필요해 여기서는 한 조합만 탐지. reachable은 임의의 HTTP 응답을
// 받았음을 뜻함 — 네트워크 불통과 404는 완전히 다른 수정 동작.
func fetchModelsAt(ctx context.Context, provider, baseURL, apiKey, proxy, userAgent string) (models []string, lastCode int, lastErr string, reachable bool) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	bearerHdr := func() http.Header {
		h := http.Header{}
		h.Set("Authorization", "Bearer "+apiKey)
		return h
	}
	anthropicHdr := func() http.Header {
		h := http.Header{}
		h.Set("x-api-key", apiKey)
		h.Set("anthropic-version", "2023-06-01")
		return h
	}
	type candidate struct {
		url string
		hdr http.Header
	}
	var candidates []candidate
	switch provider {
	case "openai", "openai-responses":
		candidates = append(candidates, candidate{baseURL + "/models", bearerHdr()})
	default:
		candidates = append(candidates, candidate{baseURL + "/v1/models", anthropicHdr()})
		// Anthropic 호환 게이트웨이는 모델 목록을 OpenAI 경로에 두는 경우가 많음(fetchProviderModels와 같은 이치).
		if root := strings.TrimRight(strings.TrimSuffix(baseURL, "/anthropic"), "/"); root != baseURL {
			candidates = append(candidates,
				candidate{root + "/models", bearerHdr()},
				candidate{root + "/v1/models", bearerHdr()},
			)
		}
	}

	transport := &http.Transport{}
	if p := strings.TrimSpace(proxy); p != "" {
		if pu, err := url.Parse(p); err == nil {
			transport.Proxy = http.ProxyURL(pu)
		}
	}
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second}

	emptyOK := false
	for _, c := range candidates {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
		if err != nil {
			lastErr = "요청 구성 실패: " + err.Error()
			continue
		}
		httpReq.Header = c.hdr
		if userAgent != "" {
			httpReq.Header.Set("User-Agent", userAgent)
		}
		resp, err := client.Do(httpReq)
		if err != nil {
			lastErr = "요청 실패: " + err.Error()
			continue
		}
		reachable = true
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		lastCode = resp.StatusCode
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Sprintf("API가 %d 반환: %s", resp.StatusCode, string(body[:min(len(body), 512)]))
			continue
		}
		var parsed struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			lastErr = "응답 파싱 실패: " + err.Error()
			continue
		}
		models = models[:0]
		for _, m := range parsed.Data {
			if m.ID != "" {
				models = append(models, m.ID)
			}
		}
		if len(models) > 0 {
			return models, lastCode, "", reachable
		}
		emptyOK = true
	}
	if emptyOK {
		return nil, lastCode, errAllEmpty, reachable
	}
	return nil, lastCode, lastErr, reachable
}

// POST /api/llm/check — 연결 테스트 1단계(빠른 분류): 프로토콜 형식으로 모델 목록을 가져와 실패를
// 사람 말로 분류. 2단계 검수는 기존 POST /api/llm/test(1-token 실제 추론).
// 요청 body는 /api/llm/models와 같음(key/UA는 profile_id 대비 지원).
func (s *Server) llmCheck(w http.ResponseWriter, r *http.Request) {
	req, apiKey, userAgent, ok := s.decodeModelsReq(w, r)
	if !ok {
		return
	}
	if apiKey == "" {
		writeJSON(w, 200, map[string]any{
			"ok": false, "status_class": "missing_key",
			"error_human": "아직 API Key를 입력하지 않았습니다: 2단계에서 벤더가 준 Key를 붙여 넣은 뒤 다시 시도하세요.",
		})
		return
	}
	start := time.Now()
	models, lastCode, lastErr := fetchProviderModels(r.Context(), req.Provider, req.BaseURL, apiKey, req.Proxy, userAgent)
	latency := time.Since(start).Milliseconds()
	if len(models) > 0 {
		writeJSON(w, 200, map[string]any{
			"ok": true, "status_class": "ok", "models": models, "latency_ms": latency,
		})
		return
	}
	class, human := classifyModelListFailure(lastCode, lastErr)
	resp := map[string]any{
		"ok": false, "status_class": class, "error_human": human, "latency_ms": latency,
	}
	if lastErr != "" && lastErr != errAllEmpty {
		resp["error"] = lastErr // 원본 오류는 문제 해결용으로 보존하고 UI는 error_human을 주로 표시
	}
	writeJSON(w, 200, resp)
}

// classifyModelListFailure는 모델 목록 가져오기 실패를 분류 + 사람 말 + 수정 안내로 번역.
func classifyModelListFailure(lastCode int, lastErr string) (class, human string) {
	switch {
	case lastCode == 401 || lastCode == 403:
		return "key_invalid", "Key가 무효이거나 권한이 부족함(HTTP " + strconv.Itoa(lastCode) + "): Key가 완전히 복사되었는지, 이 플랫폼의 것인지, 계정에 할당량이 남아 있는지 확인하세요."
	case lastCode == 404 || lastCode == 405:
		return "path_or_format", "엔드포인트 경로나 프로토콜이 맞지 않음(HTTP " + strconv.Itoa(lastCode) + "): Base URL이 올바른지(보통 /v1로 끝남), 벤더가 OpenAI 프로토콜을 쓰는지 확인하세요 — Anthropic 프로토콜 게이트웨이(예: DeepSeek 공식 Anthropic 엔드포인트, OpenCode Zen)는 해당 프리셋을 선택해야 합니다."
	case lastCode == 402:
		return "key_invalid", "계정 잔액 부족(HTTP 402): 먼저 벤더 콘솔에서 충전하거나 무료 채널로 바꾸세요."
	case lastCode == 429:
		return "server_error", "속도 제한됨(HTTP 429): Key는 유효하나 현재 요청이 너무 빠르거나 할당량이 제한됨, 잠시 후 다시 시도하세요."
	case lastCode >= 500:
		return "server_error", "벤더 서버 오류(HTTP " + strconv.Itoa(lastCode) + "): 서비스를 일시적으로 사용할 수 없음, 잠시 후 다시 시도하세요."
	case lastCode == 200:
		return "empty_list", "엔드포인트는 연결되지만 모델을 전혀 반환하지 않음(HTTP 200 빈 목록): 이 게이트웨이가 모델 목록 인터페이스를 열지 않았을 수 있음 — 모델 이름을 직접 입력하면 됩니다."
	case lastErr != "":
		return "network", "네트워크 불통: " + netHint(lastErr) + "(프록시를 설정했으면 프록시 주소를 확인하고; 대상이 외부 벤더이면 이 머신의 외부 연결을 확인하세요.)"
	}
	return "unknown", "알 수 없는 오류: 서버 로그를 확인하세요."
}

func netHint(lastErr string) string {
	if strings.Contains(lastErr, "timeout") || strings.Contains(lastErr, "deadline") {
		return "연결 타임아웃"
	}
	if strings.Contains(lastErr, "connection refused") || strings.Contains(lastErr, "connectex") {
		return "연결이 거부됨(주소나 포트가 틀림)"
	}
	if strings.Contains(lastErr, "no such host") || strings.Contains(lastErr, "DNS") {
		return "도메인을 해석할 수 없음"
	}
	if strings.Contains(lastErr, "certificate") || strings.Contains(lastErr, "x509") {
		return "TLS 인증서 검증 실패"
	}
	return "하위 계층 네트워크 오류"
}
