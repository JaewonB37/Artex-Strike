package llmquota

import (
	"net/url"
	"strings"
)

// presetTemplate은 내장 프리셋을 기본 할당량 템플릿에 매핑한다. host로 식별 못 해도(중계소가 도메인을
// 바꾼 경우 등) 사용자가 직접 고를 수 있다. 여기는 "Key만 넣으면 사용"의 기본값일 뿐.
func presetTemplate(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "opencode-go":
		return "opencode_go"
	case "zhipu":
		return "zhipu"
	case "minimax":
		return "minimax"
	case "deepseek":
		return "deepseek"
	case "siliconflow":
		return "siliconflow"
	case "openrouter":
		return "openrouter"
	case "stepfun":
		return "stepfun"
	}
	return ""
}

// hostOf는 소문자 host를 뽑는다. 해석 실패면 빈 문자열.
func hostOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// hostIn은 도메인 경계로 매칭해 api.z.ai.example.com 같은 위조 접미 적중을 피한다.
func hostIn(host string, domains ...string) bool {
	for _, d := range domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

func pathHas(raw string, parts ...string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	path := strings.ToLower(u.Path)
	for _, p := range parts {
		if strings.Contains(path, p) {
			return true
		}
	}
	return false
}

func detectOpenCodeGo(p Profile) bool {
	h := hostOf(p.BaseURL)
	return hostIn(h, "opencode.ai") && pathHas(p.BaseURL, "/zen/go", "/inference/go")
}

func detectKimi(p Profile) bool {
	return hostIn(hostOf(p.BaseURL), "api.kimi.com", "api.kimi.ai")
}

func detectZhipu(p Profile) bool {
	return hostIn(hostOf(p.BaseURL), "bigmodel.cn", "z.ai")
}

func detectMiniMax(p Profile) bool {
	return hostIn(hostOf(p.BaseURL), "api.minimaxi.com", "api.minimax.io", "api.minimax.cn")
}

func detectOllamaCloud(p Profile) bool {
	return hostIn(hostOf(p.BaseURL), "ollama.com")
}

func detectDeepSeek(p Profile) bool {
	return hostIn(hostOf(p.BaseURL), "api.deepseek.com", "deepseek.com")
}

func detectSiliconFlow(p Profile) bool {
	return hostIn(hostOf(p.BaseURL), "api.siliconflow.cn", "api.siliconflow.com", "siliconflow.cn", "siliconflow.com")
}

func detectOpenRouter(p Profile) bool {
	return hostIn(hostOf(p.BaseURL), "openrouter.ai")
}

func detectStepFun(p Profile) bool {
	return hostIn(hostOf(p.BaseURL), "api.stepfun.com", "stepfun.com")
}
