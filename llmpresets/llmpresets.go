// Package llmpresets는 LLM 설정의 「벤더 지식 계층」이다: 내장 벤더 프리셋 + 모델 메타데이터
// (context window / 추론 지원 여부)의 추론 원천. 프리셋은 코드와 분리(JSON을 내장 컴파일,
// 실행 중 data 캐시로 덮을 수 있음)하며 모델 목록은 가져오기 실패 때의 대체 후보일 뿐 강한 의존이 아니다.
package llmpresets

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed presets.json
var presetsJSON []byte

//go:embed meta.json
var metaJSON []byte

// ModelEntry는 프리셋의 권장 모델 항목.
type ModelEntry struct {
	ID        string `json:"id"`
	ContextK  int    `json:"context_k"`
	Reasoning bool   `json:"reasoning,omitempty"`
	// 모델 수준 파라미터 덮어쓰기(v0.4.96, 내부판 v0.9.64 대조): 모델 선택 시 프리셋 수준보다 우선.
	MaxTokens       int    `json:"max_tokens,omitempty"`
	MaxTokensField  string `json:"max_tokens_field,omitempty"`
	ThinkingType    string `json:"thinking_type,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	UserAgent       string `json:"user_agent,omitempty"`
	// Vision 이 모델이 이미지 입력을 받는지: nil=모름(모델 이름 휴리스틱), true/false=
	// 명시 결론(이름 휴리스틱을 누름. 명시 false는 이름이 같고 모달리티가 다른 모델용).
	Vision *bool `json:"vision,omitempty"`
}

// Preset은 벤더 프리셋 하나: 새로 만들기 마법사 첫 단계에서 고르는 카드.
type Preset struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Category string       `json:"category"` // official | aggregate | relay | local | custom
	Format   string       `json:"format"`   // openai | anthropic | openai-responses
	BaseURL  string       `json:"base_url"` // 비면 사용자가 직접 입력(맞춤 중계)
	AuthNote string       `json:"auth_note"`
	Note     string       `json:"note"`
	Models   []ModelEntry `json:"models"`
	// 차별화한 profile 파라미터 프리셋(v0.4.93): 프리셋을 고르면 함께 들어와 사용자가 「Key만 넣으면 사용」
	// 고급 설정에 들어갈 필요가 없다. 빈 문자열=프리셋 없음(사용자 입력).
	SessionHeaderKey string `json:"session_header_key,omitempty"` // 如 opencode-go 的 x-opencode-session
	StripHistoryThinking bool `json:"strip_history_thinking,omitempty"` // anthropic 형식: 과거 thinking 제거(서드파티 호환 엔드포인트에서 입력 40%+ 절약)
	ContextWindowK       int  `json:"context_window_k,omitempty"` // 압축 창 미리 채움(실측 DeepSeek flash agentic은 96K가 256K보다 낫고 token 절약·주의력 안정)
	UserAgent        string `json:"user_agent,omitempty"`         // 클라이언트별로 허용하는 게이트웨이용
	MaxTokensField   string `json:"max_tokens_field,omitempty"`   // openai 형식의 상한 필드 이름 프리셋
	MaxTokens        int    `json:"max_tokens,omitempty"`         // 출력 상한 미리 채움(Anthropic 프로토콜 필수)
	ThinkingType     string `json:"thinking_type,omitempty"`      // 사고 스위치 미리 채움(GLM 등 사고 강제 모델)
	ReasoningEffort  string `json:"reasoning_effort,omitempty"`   // 사고 강도 미리 채움
	// QuotaTemplate은 할당량 카드의 내장 템플릿 ID(llmquota 패키지). 비면 base_url로 자동 식별.
	// 같은 host에 요금제 할당량과 잔액이 모두 있을 수 있어(智谱) 여기서는 기본 추천만 주며 사용자가 바꿀 수 있다.
	QuotaTemplate string `json:"quota_template,omitempty"`
}

// 비전 능력의 출처(UI가 "이 결론이 어떻게 나왔는지" 보여줌).
const (
	VisionSourceProfile = "profile" // 사용자가 LLM 설정에서 지원/미지원을 명시 선택
	VisionSourceProbe   = "probe"   // 현재 설정 지문으로 실측한 결론
	VisionSourcePreset  = "preset"  // 프리셋 모델 항목의 명시 표시
	VisionSourceName    = "name"    // 모델 이름 휴리스틱
	VisionSourceDefault = "default" // 알 수 없음 → 미지원(보수적)
)

// visionNameRules는 보수적인 모델 이름 휴리스틱: "멀티모달로 널리 인정된" 계열만. 놓칠지언정(사용자가
// 설정에서 강제로 켜거나 「비전 테스트」로 확인) 순수 텍스트 모델을 비전 모델로 보지 않는다 —
// 그러면 이미지 요청마다 400을 먹는다.
var visionNameRules = []string{
	"-vl", "vl-", "vision", "multimodal",
	"claude-3", "claude-4", "claude-5",
	"claude-opus", "claude-sonnet", "claude-haiku",
	"gpt-4o", "gpt-4.1", "gpt-5", "gpt-4-turbo", "gpt-4-vision",
	"gemini-", "grok-4",
	"llama-4", "gemma-3", "pixtral", "llava", "internvl", "minicpm-v",
	"qwen-vl", "qwen2-vl", "qwen2.5-vl", "qwen3-vl",
	"glm-4v", "glm-4.1v", "glm-4.5v",
	"deepseek-vl", "kimi-vl", "yi-vl", "phi-3.5-vision", "phi-4-multimodal",
	"nova-pro", "nova-lite",
}

// visionNameExclusions는 위 규칙에 이름이 걸리지만 순수 텍스트로 알려진 모델.
var visionNameExclusions = []string{"o1-mini", "o3-mini"}

// VisionFromName reports whether the model name implies image input.
// known=false means the name says nothing; callers then default to off.
func VisionFromName(model string) (supported, known bool) {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return false, false
	}
	for _, ex := range visionNameExclusions {
		if strings.Contains(m, ex) {
			return false, true
		}
	}
	for _, rule := range visionNameRules {
		if strings.Contains(m, rule) {
			return true, true
		}
	}
	// o1/o3/o4 전체 모델은 이미지 지원(mini는 제외 표에 있음).
	for _, p := range []string{"o1", "o3", "o4"} {
		if m == p || strings.HasPrefix(m, p+"-") {
			return true, true
		}
	}
	return false, false
}

// ResolveVision turns the profile's tri-state mode + preset/name knowledge into
// the effective capability. mode: "" auto, "on"/"off" forced (the DB stores the
// canonical three values; legacy true/false spellings are tolerated).
func ResolveVision(model, mode string) (supported bool, source string) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "on", "true", "yes", "1":
		return true, VisionSourceProfile
	case "off", "false", "no", "0":
		return false, VisionSourceProfile
	}
	id := strings.ToLower(strings.TrimSpace(model))
	if id != "" {
		for _, p := range All() {
			for _, m := range p.Models {
				if strings.ToLower(m.ID) == id && m.Vision != nil {
					return *m.Vision, VisionSourcePreset
				}
			}
		}
	}
	if v, known := VisionFromName(model); known {
		return v, VisionSourceName
	}
	return false, VisionSourceDefault
}

// VisionSignature fingerprints the settings that determine image capability.
// Stored probe results carry this value; a save that changes format, base URL
// or model invalidates them so the next save re-probes once, while an unchanged
// save never spends another image request. The API key is deliberately not part
// of it (rotating a key does not change what the endpoint can do).
func VisionSignature(format, baseURL, model string) string {
	raw := strings.ToLower(strings.TrimSpace(format)) + "|" +
		strings.ToLower(strings.TrimSuffix(strings.TrimSpace(baseURL), "/")) + "|" +
		strings.ToLower(strings.TrimSpace(model))
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:12])
}

// ResolveVisionStored resolves vision capability with a persisted probe result.
// Precedence: user override → probe result whose signature matches the current
// config → preset/model-name inference (ResolveVision). Callers pass the
// profile's current signature from VisionSignature.
func ResolveVisionStored(model, mode, probe, probeSig, sig string) (supported bool, source string) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "on", "true", "yes", "1":
		return true, VisionSourceProfile
	case "off", "false", "no", "0":
		return false, VisionSourceProfile
	}
	if sig != "" && probeSig == sig {
		switch strings.ToLower(strings.TrimSpace(probe)) {
		case "on":
			return true, VisionSourceProbe
		case "off":
			return false, VisionSourceProbe
		}
	}
	return ResolveVision(model, mode)
}

// MetaEntry는 모델 하나의 추론 메타데이터.
type MetaEntry struct {
	ContextK  int  `json:"context_k"`
	MaxOutput int  `json:"max_output,omitempty"` // 단위 K, 0=모름
	Reasoning bool `json:"reasoning,omitempty"`
}

// MetaSource는 추론 결과의 출처: meta=메타데이터 표 적중, preset=벤더 프리셋 모델 항목 적중,
// none=미적중(프런트엔드가 context를 직접 입력하게 해야 함).
const (
	SourceMeta   = "meta"
	SourcePreset = "preset"
	SourceNone   = "none"
)

func All() []Preset {
	var out []Preset
	if err := json.Unmarshal(presetsJSON, &out); err != nil {
		log.Printf("[llmpresets] 내장 프리셋 파싱 실패(컴파일 산출물 이상): %v", err)
		return nil
	}
	return out
}

func Get(id string) (Preset, bool) {
	for _, p := range All() {
		if p.ID == id {
			return p, true
		}
	}
	return Preset{}, false
}

// runtimeMeta는 온라인 갱신 캐시의 메모리 뷰: model id(소문자) → 항목.
// 갱신 실패는 조용히 내장 스냅샷을 계속 쓴다 — 메타데이터는 context 추론 정확도에만 영향, 기능에는 없음.
var (
	metaMu       sync.RWMutex
	runtimeMeta  map[string]MetaEntry
	metaCacheTTL = 7 * 24 * time.Hour
)

// InitCache는 서비스 시작 때 호출: data 캐시를 읽고(만료 전이면 사용), 만료됐으면 백그라운드에서
// models.dev/api.json을 받아 갱신해 저장한다. dataDir이 비면 캐시 건너뜀(내장 스냅샷만).
func InitCache(dataDir string) {
	if dataDir == "" {
		return
	}
	path := filepath.Join(dataDir, "llm-meta-cache.json")
	if b, err := os.ReadFile(path); err == nil {
		var snap struct {
			UpdatedAt time.Time            `json:"updated_at"`
			Models    map[string]MetaEntry `json:"models"`
		}
		if json.Unmarshal(b, &snap) == nil && len(snap.Models) > 0 &&
			time.Since(snap.UpdatedAt) < metaCacheTTL {
			metaMu.Lock()
			runtimeMeta = snap.Models
			metaMu.Unlock()
			return // 캐시가 아직 신선해 갱신하지 않음
		}
	}
	go refreshCache(dataDir, path)
}

// refreshCache는 models.dev 전체 모델 데이터를 받아 id→항목으로 평탄화해 저장한다.
// 어떤 실패든 조용히 반환(내장 스냅샷이 대비)해 서비스를 방해하지 않는다.
func refreshCache(dataDir, path string) {
	body, err := fetchModelsDev()
	if err != nil {
		return
	}
	models := parseModelsDev(body)
	if len(models) == 0 {
		return
	}
	metaMu.Lock()
	runtimeMeta = models
	metaMu.Unlock()
	snap := struct {
		UpdatedAt time.Time            `json:"updated_at"`
		Models    map[string]MetaEntry `json:"models"`
	}{UpdatedAt: time.Now().UTC(), Models: models}
	if b, err := json.Marshal(snap); err == nil {
		_ = os.WriteFile(path, b, 0o600)
	}
}

// LookupMeta는 모델 메타데이터를 추론한다: 정확 일치(대소문자 무시) → 최장 접두 일치
// ("claude-opus-4-8-20261101"이 "claude-opus-4-8"에 적중, 벤더 접두 "anthropic/claude-opus-4-5"는
// 맨 id에 적중) → 프리셋 모델 항목 → 미적중.
func LookupMeta(model string) (MetaEntry, string) {
	id := strings.ToLower(strings.TrimSpace(model))
	if id == "" {
		return MetaEntry{}, SourceNone
	}
	metaMu.RLock()
	if runtimeMeta != nil {
		if e, ok := lookupIn(runtimeMeta, id); ok {
			metaMu.RUnlock()
			return e, SourceMeta
		}
	}
	metaMu.RUnlock()
	if e, ok := lookupIn(embeddedMeta(), id); ok {
		return e, SourceMeta
	}
	// 프리셋 모델 항목 대비(최장 접두 우선, lookupIn과 같은 판정)
	bestID, bestLen := "", 0
	for _, p := range All() {
		for _, m := range p.Models {
			mid := strings.ToLower(m.ID)
			if id == mid || (strings.HasPrefix(id, mid) && boundaryOK(id, len(mid)) && len(mid) > bestLen) {
				bestID, bestLen = mid, len(mid)
			}
		}
	}
	if bestID != "" {
		for _, p := range All() {
			for _, m := range p.Models {
				if strings.ToLower(m.ID) == bestID {
					return MetaEntry{ContextK: m.ContextK, Reasoning: m.Reasoning}, SourcePreset
				}
			}
		}
	}
	return MetaEntry{}, SourceNone
}

// lookupIn은 메타데이터 표 하나에서 id를 찾는다: 정확 → 벤더 접두 벗기고 재조회 → 최장 접두 적중.
func lookupIn(m map[string]MetaEntry, id string) (MetaEntry, bool) {
	if m == nil {
		return MetaEntry{}, false
	}
	if e, ok := m[id]; ok {
		return e, true
	}
	// id에 벤더 접두가 있고 표는 맨 id: "/" 뒷부분으로 다시 조회
	if i := strings.LastIndex(id, "/"); i >= 0 && i+1 < len(id) {
		if e, ok := m[id[i+1:]]; ok {
			return e, true
		}
		if e, ok := lookupPrefix(m, id[i+1:]); ok {
			return e, true
		}
	}
	return lookupPrefix(m, id)
}

// lookupPrefix 최장 접두 적중: 사용자가 날짜 접미/버전 꼬리가 붙은 전체 id를 넣으면 짧은 키에 적중.
// 경계 조건: 접두 다음 첫 문자가 - : / 또는 숫자("gpt-4o"가 "gpt-4omni"를 삼키지 않게).
// 길이가 같으면 map 적중 기준(최장 우선으로 의미상 가장 구체적인 항목이 이긴다).
func lookupPrefix(m map[string]MetaEntry, id string) (MetaEntry, bool) {
	bestKey := ""
	for k := range m {
		if len(k) <= len(bestKey) || !strings.HasPrefix(id, k) || !boundaryOK(id, len(k)) {
			continue
		}
		bestKey = k
	}
	if bestKey == "" {
		return MetaEntry{}, false
	}
	return m[bestKey], true
}

func boundaryOK(id string, at int) bool {
	if at >= len(id) {
		return false // 접두와 완전히 같으면 정확 분기를 타므로 여기에 와서는 안 된다
	}
	switch c := id[at]; {
	case c == '-' || c == ':' || c == '/':
		return true
	case c >= '0' && c <= '9':
		return true
	}
	return false
}

func embeddedMeta() map[string]MetaEntry {
	var snap struct {
		Models map[string]MetaEntry `json:"models"`
	}
	if err := json.Unmarshal(metaJSON, &snap); err != nil {
		log.Printf("[llmpresets] 내장 메타데이터 파싱 실패(컴파일 산출물 이상): %v", err)
		return nil
	}
	return snap.Models
}
