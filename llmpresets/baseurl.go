package llmpresets

import (
	"net/url"
	"regexp"
	"strings"
)

// LLM 주소와 모델 파라미터의 결정적 지식.
//
// 사용자 정의 중계소에서 가장 흔한 설정 오류는 둘이다:
//  1. Base URL에 버전 접미를 덜/더 씀(DashScope 호환 모드의 /v1 누락, Anthropic 게이트웨이의 /v1 중복);
//  2. 프로토콜(OpenAI/Anthropic)과 주소 불일치.
// 여기서는 「확정할 수 있으면 고치고, 아니면 제안」만 하며 임의 게이트웨이의 경로를 추측하지 않는다 —
// 불확실한 것은 /api/llm/probe 실측에 맡기고 주소 모양만으로 억지로 고치지 않는다.

const (
	FormatOpenAI          = "openai"
	FormatAnthropic       = "anthropic"
	FormatOpenAIResponses = "openai-responses"
)

var versionSegmentRE = regexp.MustCompile(`(?i)^v\d+[a-z0-9.]*$`)

// URLNormalization은 Base URL 정규화 한 번의 결론이다.
// Confident=false면 호출 측은 제안만 보여주고 사용자 입력을 직접 고치지 않는다.
type URLNormalization struct {
	Normalized string
	Changed    bool
	Confident  bool
	Note       string
}

// endpointSuffixes는 「SDK가 스스로 붙이는」 완전한 엔드포인트 접미다. 사용자가 벤더 문서에서 그대로
// 복사한 것은 흔히 전체 URL(.../chat/completions)이라 SDK 경로를 붙이면 404.
var endpointSuffixes = []string{
	"/chat/completions",
	"/responses",
	"/v1/messages",
	"/messages",
	"/models",
}

// NormalizeBaseURL은 프로토콜에 따라 사용자 Base URL을 「SDK가 엔드포인트를 붙이기 전」 형태로 모은다.
func NormalizeBaseURL(format, raw string) URLNormalization {
	in := strings.TrimSpace(raw)
	out := URLNormalization{Normalized: in}
	if in == "" {
		return out
	}
	format = normalizeFormat(format)
	u, err := url.Parse(in)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		out.Note = "주소가 올바른 http(s) URL이 아님"
		return out
	}
	var notes []string
	// query/fragment는 SDK 경로 조립에 의미가 없다(웹에서 ?가 붙은 주소를 복사한 경우가 흔함).
	if u.RawQuery != "" || u.Fragment != "" {
		u.RawQuery, u.Fragment = "", ""
		notes = append(notes, "쿼리 파라미터/프래그먼트를 제거함")
	}
	path := strings.TrimRight(u.Path, "/")
	originalPath := path
	for {
		trimmed := false
		for _, suffix := range endpointSuffixes {
			if strings.HasSuffix(path, suffix) {
				path = strings.TrimSuffix(path, suffix)
				path = strings.TrimRight(path, "/")
				trimmed = true
				break
			}
		}
		if !trimmed {
			break
		}
	}
	if path != originalPath {
		notes = append(notes, "전체 엔드포인트 접미사를 제거함")
		out.Confident = true // 전체 엔드포인트 URL의 접미 제거는 모호함이 없다
	}

	switch format {
	case FormatOpenAI, FormatOpenAIResponses:
		lower := strings.ToLower(path)
		switch {
		case path == "":
			if known := knownOpenAIPath(u.Hostname()); known != "" {
				path = known
				notes = append(notes, "흔한 게이트웨이에 맞춰 보완함 "+known)
			} else {
				path = "/v1"
				notes = append(notes, "/v1을 보완함")
			}
			out.Confident = true
		case strings.HasSuffix(lower, "/compatible-mode"):
			path += "/v1"
			notes = append(notes, "/v1을 보완함")
			out.Confident = true
		case strings.HasSuffix(lower, "/openai") && !versionedPath(path):
			path += "/v1"
			notes = append(notes, "/v1을 보완함")
			out.Confident = true
		case versionedPath(path):
			// /v1, /v1beta, /api/v1, /api/paas/v4 형태: 유지
		default:
			// 비표준 경로는 추측하지 않는다: 흔한 표기만 안내하고 탐지 API로 검증.
			out.Note = "이 주소에 버전 접미사가 없을 수 있음(흔히 <base>/v1); 「연결 테스트」를 누르면 자동 탐지함"
			return out
		}
	default: // anthropic
		if strings.HasSuffix(strings.ToLower(path), "/v1") {
			path = strings.TrimSuffix(path, "/v1")
			path = strings.TrimRight(path, "/")
			notes = append(notes, "불필요한 /v1을 제거함(Anthropic 클라이언트가 스스로 /v1/messages를 붙임)")
			out.Confident = true
		}
	}

	u.Path = path
	out.Normalized = strings.TrimRight(u.String(), "/")
	out.Changed = out.Normalized != in
	if out.Note == "" && len(notes) > 0 {
		out.Note = strings.Join(notes, "；")
	}
	return out
}

// BaseCandidates는 프로토콜에 맞는 주소 후보(첫 번째가 정규화 결과)를 반환하며 연결 탐지에 쓴다.
func BaseCandidates(format, raw string) []string {
	format = normalizeFormat(format)
	norm := NormalizeBaseURL(format, raw)
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = strings.TrimRight(strings.TrimSpace(s), "/")
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	add(norm.Normalized)
	if norm.Normalized == "" {
		return out
	}
	switch format {
	case FormatOpenAI, FormatOpenAIResponses:
		if !versionedPath(pathOf(norm.Normalized)) {
			add(norm.Normalized + "/v1")
		}
	default:
		if !strings.HasSuffix(strings.ToLower(pathOf(norm.Normalized)), "/v1") {
			add(norm.Normalized + "/v1")
		}
	}
	return out
}

// ProtocolHint는 주소/모델 이름으로 프로토콜을 제안한다. 빈 문자열은 강한 신호 없음.
//
// 제안만 하고 **자동 전환하지 않는다**: 게이트웨이의 경로 접미와 실제로 받는 프로토콜은 항상 일치하지
// 않으며(맞춤 리버스 프록시에서 흔함), 프로토콜을 바꾸면 요청 헤더와 본문 형태도 바뀌므로 사용자가 확인해야 한다.
func ProtocolHint(format, baseURL, model string) (suggested, reason string) {
	format = normalizeFormat(format)
	u, err := url.Parse(strings.TrimSpace(baseURL))
	path := ""
	host := ""
	if err == nil {
		path = strings.ToLower(strings.TrimRight(u.Path, "/"))
		host = strings.ToLower(u.Hostname())
	}
	switch {
	case strings.Contains(path, "/compatible-mode") && format != FormatOpenAI:
		return FormatOpenAI, "이 주소는 OpenAI 호환 모드 엔드포인트임"
	case strings.HasSuffix(path, "/anthropic") && format != FormatAnthropic:
		return FormatAnthropic, "이 주소는 /anthropic로 끝남, 보통 Anthropic 프로토콜을 씀"
	case host == "api.anthropic.com" && format != FormatAnthropic:
		return FormatAnthropic, "이것은 Anthropic 공식 주소임"
	case (strings.Contains(host, "dashscope.aliyuncs.com") || strings.Contains(host, "dashscope-us.aliyuncs.com")) && format != FormatOpenAI:
		return FormatOpenAI, "Bailian 호환 모드는 OpenAI 프로토콜을 씀"
	}
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.HasPrefix(m, "claude") && format != FormatAnthropic:
		return FormatAnthropic, "모델 이름이 claude로 시작함"
	case (strings.HasPrefix(m, "gpt-") || strings.HasPrefix(m, "o1") ||
		strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4")) && format == FormatAnthropic:
		return FormatOpenAI, "이 모델은 보통 OpenAI 프로토콜을 씀"
	}
	return "", ""
}

// ModelDefaults는 모델 파라미터의 결정적 기본값. 확정 가능한 필드만 반환.
type ModelDefaults struct {
	ContextK        int
	MaxOutputK      int
	Reasoning       bool
	MaxTokens       int
	MaxTokensField  string
	ThinkingType    string
	ReasoningEffort string
	// Vision은 이미지 입력 지원 여부, VisionSource는 결론의 출처
	// (profile/preset/name/default, ResolveVision 참조).
	Vision       bool
	VisionSource string
	Source       string // preset | meta | none
}

// LookupModelDefaults는 먼저 프리셋 모델 항목을 정확 매칭(벤더 권장 필드 이름/파라미터 포함)하고
// 메타데이터 표의 안전 기본값으로 물러난다. 호출 측은 결과를 **빈 값**에만 채우고 사용자가 손댄 값은 덮지 않는다.
func LookupModelDefaults(model, format string) ModelDefaults {
	id := strings.ToLower(strings.TrimSpace(model))
	format = normalizeFormat(format)
	out := ModelDefaults{}
	if id == "" {
		out.Source = SourceNone
		out.VisionSource = VisionSourceDefault
		return out
	}
	out.Vision, out.VisionSource = ResolveVision(id, "")
	// context/reasoning의 출처는 LookupMeta의 원래 의미를 유지(meta가 preset보다 우선).
	e, source := LookupMeta(id)
	out.ContextK, out.MaxOutputK, out.Reasoning, out.Source = e.ContextK, e.MaxOutput, e.Reasoning, source
	// 프리셋 모델 항목의 「필수/권장 요청 파라미터」를 우선한다(context가 meta에서 와도).
	for _, p := range All() {
		for _, m := range p.Models {
			if strings.ToLower(m.ID) != id {
				continue
			}
			if out.ContextK == 0 {
				out.ContextK = m.ContextK
			}
			out.Reasoning = out.Reasoning || m.Reasoning
			out.MaxTokens = m.MaxTokens
			out.MaxTokensField = m.MaxTokensField
			out.ThinkingType = m.ThinkingType
			out.ReasoningEffort = m.ReasoningEffort
			if out.MaxTokens == 0 && out.MaxOutputK > 0 {
				out.MaxTokens = cappedOutput(out.MaxOutputK)
			}
			return out
		}
	}
	if source == SourceNone {
		return out
	}
	if format == FormatOpenAI && isOpenAIReasoningModel(id) {
		out.MaxTokensField = "max_completion_tokens"
	}
	if format == FormatAnthropic && strings.HasPrefix(id, "claude") {
		out.MaxTokens = 8192
	}
	if out.MaxTokens == 0 && out.MaxOutputK > 0 {
		out.MaxTokens = cappedOutput(out.MaxOutputK)
	}
	return out
}

// cappedOutput은 「메타데이터의 출력 상한(K)」을 보수적인 max_tokens로 압축한다.
//
// 1000을 곱해 전부 주지 않는 이유: 많은 게이트웨이가 max_tokens에 자체 상한을 두어(또는 그만큼 할당량을
// 예약해) 모델의 물리 상한을 다 주면 요청이 바로 400. 8192는 어디서나 받는 흔한 값이다.
func cappedOutput(maxOutputK int) int {
	n := maxOutputK * 1000
	if n > 8192 {
		n = 8192
	}
	if n < 1024 {
		return 0
	}
	return n
}

func normalizeFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case FormatOpenAI, FormatOpenAIResponses:
		return strings.ToLower(strings.TrimSpace(format))
	}
	return FormatAnthropic
}

func versionedPath(path string) bool {
	path = strings.ToLower(strings.TrimRight(path, "/"))
	if strings.Contains(path, "/api/v") || strings.Contains(path, "/compatible-mode/v1") {
		return true
	}
	seg := path
	if i := strings.LastIndex(seg, "/"); i >= 0 {
		seg = seg[i+1:]
	}
	return versionSegmentRE.MatchString(seg)
}

func pathOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimRight(u.Path, "/")
}

func isOpenAIReasoningModel(id string) bool {
	switch {
	case strings.HasPrefix(id, "gpt-5"),
		strings.HasPrefix(id, "o1"),
		strings.HasPrefix(id, "o3"),
		strings.HasPrefix(id, "o4"):
		return true
	}
	return false
}

func knownOpenAIPath(host string) string {
	host = strings.ToLower(host)
	switch {
	case strings.Contains(host, "dashscope.aliyuncs.com"), strings.Contains(host, "dashscope-us.aliyuncs.com"):
		return "/compatible-mode/v1"
	case host == "openrouter.ai":
		return "/api/v1"
	case strings.Contains(host, "siliconflow.cn"), strings.Contains(host, "siliconflow.com"):
		return "/v1"
	case host == "api.moonshot.cn", host == "api.moonshot.ai":
		return "/v1"
	case strings.Contains(host, "bigmodel.cn"):
		return "/api/paas/v4"
	case strings.Contains(host, "localhost") || strings.HasPrefix(host, "127.0.0.1"):
		return "/v1"
	}
	return ""
}
