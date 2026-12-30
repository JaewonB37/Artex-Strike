package agent

import (
	"strings"

	"github.com/chu0119/pojun/db"
)

// goalModule describes one vuln class explicitly named in a task goal, with the
// keywords that signal both "the goal asks for it" and "some intent/finding
// already covers it". The task goal is the operator's acceptance list; planner
// rounds must not silently slim it down to the classes the model happens to
// remember. This is a deterministic check over the goal text + graph payloads.
type goalModule struct {
	Label   string
	Aliases []string
}

var goalModules = []goalModule{
	{Label: "블라인드 인젝션/Boolean/시간 기반", Aliases: []string{"盲注", "blind sqli", "blind sql", "boolean-based", "boolean blind", "time-based", "time blind", "时间盲注", "布尔盲注", "sleep(", "블라인드 인젝션", "블라인드", "시간 기반", "불리언 기반"}},
	{Label: "SQL 인젝션", Aliases: []string{"sql注入", "sql 注入", "sqli", "sql-injection", "union select", "union注入", "sql 인젝션", "sql인젝션", "sql 주입"}},
	{Label: "파일 포함/LFI", Aliases: []string{"文件包含", "lfi", "local file inclusion", "远程文件包含", "rfi", "任意文件读取", "任意文件读", "路径穿越", "directory traversal", "path traversal", "파일 포함", "임의 파일 읽기", "경로 순회", "경로 탐색"}},
	{Label: "파일 업로드", Aliases: []string{"文件上传", "upload", "uploads", "上传漏洞", "上传绕过", "파일 업로드", "업로드 취약점", "업로드 우회"}},
	{Label: "XSS", Aliases: []string{"xss", "跨站脚本", "跨站脚本攻击", "反射型", "存储型", "stored xss", "reflected xss", "크로스 사이트 스크립팅", "반사형", "저장형"}},
	{Label: "명령 인젝션/RCE", Aliases: []string{"命令注入", "命令执行", "rce", "代码执行", "os命令", "command injection", "远程代码执行", "명령 인젝션", "명령 실행", "코드 실행", "원격 코드 실행"}},
	{Label: "CSRF", Aliases: []string{"csrf", "跨站请求伪造", "xsrf", "anti-csrf", "크로스 사이트 요청 위조"}},
	{Label: "약한 세션 ID/세션 보안", Aliases: []string{"弱会话", "会话 id", "会话id", "session id", "session_id", "会话固定", "session fixation", "会话令牌", "session cookie", "weak session", "predictable session", "session prediction", "약한 세션", "세션 id", "세션 고정", "세션 토큰"}},
	{Label: "CSP 우회", Aliases: []string{"csp", "content-security-policy", "内容安全策略", "csp 绕过", "csp绕过", "콘텐츠 보안 정책", "csp 우회"}},
	{Label: "SSRF", Aliases: []string{"ssrf", "服务端请求伪造", "server-side request forgery", "서버 측 요청 위조"}},
	{Label: "권한 우회/IDOR", Aliases: []string{"越权", "idor", "未授权访问", "未授权", "权限绕过", "权限提升", "privilege escalation", "권한 우회", "미인증 접근", "미인증", "권한 상승"}},
	{Label: "약한 비밀번호/인증 비밀번호", Aliases: []string{"弱口令", "默认口令", "弱密码", "口令爆破", "password spraying", "默认密码", "약한 비밀번호", "기본 비밀번호", "비밀번호 무차별", "비밀번호 스프레이"}},
	{Label: "민감 정보 노출", Aliases: []string{"信息泄露", "敏感信息", "源码泄露", "源码泄露", "备份文件", "git 泄露", "git泄露", ".env", "정보 노출", "민감 정보", "소스 코드 노출", "백업 파일", "git 노출"}},
}

func isASCIIWord(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' {
			continue
		}
		return false
	}
	return true
}

// aliasMatch avoids false positives from short ASCII keywords embedded inside
// unrelated words (rce in "resource"/"source", lfi in ...). ASCII-word aliases
// require non-alphanumeric boundaries; CJK/punctuation aliases use substring.
func aliasMatch(lowText, alias string) bool {
	a := strings.ToLower(strings.TrimSpace(alias))
	if a == "" {
		return false
	}
	if !isASCIIWord(a) {
		return strings.Contains(lowText, a)
	}
	isAlnum := func(c byte) bool {
		return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
	}
	for from := 0; ; {
		i := strings.Index(lowText[from:], a)
		if i < 0 {
			return false
		}
		i += from
		var prev, next byte
		if i > 0 {
			prev = lowText[i-1]
		}
		if j := i + len(a); j < len(lowText) {
			next = lowText[j]
		}
		// Only ASCII letters/digits count as word chars; Chinese UTF-8 bytes and
		// punctuation are boundaries ("是rce漏洞" must match, "resource" must not).
		if !isAlnum(prev) && !isAlnum(next) {
			return true
		}
		from = i + 1
	}
}
func containsAnyFold(text string, aliases []string) bool {
	for _, a := range aliases {
		if aliasMatch(text, a) {
			return true
		}
	}
	return false
}

// GoalModuleCoverage reports which modules the goal explicitly mentions and
// which of them are not referenced by any covered text (intent or finding).
func GoalModuleCoverage(goal string, covered []string) (mentioned, missing []string) {
	lowGoal := strings.ToLower(goal)
	if strings.TrimSpace(lowGoal) == "" {
		return nil, nil
	}
	lowCovered := strings.ToLower(strings.Join(covered, "\n"))
	for _, m := range goalModules {
		if !containsAnyFold(lowGoal, m.Aliases) {
			continue
		}
		mentioned = append(mentioned, m.Label)
		if !containsAnyFold(lowCovered, m.Aliases) {
			missing = append(missing, m.Label)
		}
	}
	return mentioned, missing
}

// GoalCoverageHint builds the planner-facing reminder for goal modules that no
// intent or finding has touched yet. Empty when the goal names no known module
// or all are already covered.
func GoalCoverageHint(goal string, covered []string) string {
	mentioned, missing := GoalModuleCoverage(goal, covered)
	if len(missing) == 0 {
		return ""
	}
	return "【작업 목표 모듈 커버리지 점검(시스템이 목표 텍스트에서 자동 추출, 무시하지 마세요)】목표에 언급된 모듈: " +
		strings.Join(mentioned, "、") + ". 아직 의도/발견으로 다뤄지지 않은 것: " + strings.Join(missing, "、") +
		". 이번 라운드에서는 이 중 1–2개에 대해 실행 가능한 최소 검증 의도를 우선 배정하세요(대상 endpoint, 최소 payload/명령, 성공/실패 판단 기준을 명시). 누락이 채워지기 전에는 심층 재검토/순차 verify_finding을 먼저 하지 마세요. 어떤 유형이 객관적으로 해당 없음이 확인되면, 아주 작은 확인 의도를 배정하거나 worker가 근거를 담은 fact를 쓰게 하고 조용히 건너뛰지 마세요."
}

// goalCoverageHintForTask gathers intent + finding payloads and returns the hint.
func goalCoverageHintForTask(ts *db.ExplorationStore, goal string) string {
	if ts == nil || strings.TrimSpace(goal) == "" {
		return ""
	}
	var covered []string
	if intents, err := ts.ListByKind(db.KindIntent, 500); err == nil {
		for _, n := range intents {
			covered = append(covered, string(n.Payload))
		}
	}
	if findings, err := ts.ListByKind(db.KindFinding, 500); err == nil {
		for _, n := range findings {
			covered = append(covered, string(n.Payload))
		}
	}
	return GoalCoverageHint(goal, covered)
}
