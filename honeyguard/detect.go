package honeyguard

import (
	"regexp"
	"sort"
	"strings"
)

// Severity는 적중 항목의 심각 등급.
const (
	SeverityCritical = "critical" // 대상이 돌려준 코드를 직접 실행하는 형태(curl|bash, pickle.loads)
	SeverityHigh     = "high"     // 대상 출처 패키지를 암묵적으로 실행/설치
	SeverityMedium   = "medium"   // 감사 등급: git 체크아웃, /dev/tcp 등 흔적은 필요하지만 대개 합법
)

// Finding은 스캔의 적중 항목 하나다.
type Finding struct {
	Rule     string `json:"rule"`     // 규칙 이름(안정 식별자, 문서/감사에서 참조)
	Class    string `json:"class"`    // 对应 ArtexPot 分类：class1-tool / class2-implicit / class3-exec
	Severity string `json:"severity"` // critical|high|medium
	Reason   string `json:"reason"`   // 모델/운영자용 한 줄 설명
	Match    string `json:"match"`    // 적중한 명령 조각(200자로 자름)
}

// Enforceable은 이 적중이 정책 동작(block/ask)을 일으켜야 하는지 알려준다.
// medium 적중은 감사만 하고 막지 않는다 — git clone, /dev/tcp는 침투 흐름에서 너무 흔해
// 바로 막으면 정상 작업이 끊긴다. 차단 범위는 DB 내장 규칙 v7 차수가 넘겨받는다.
func (f Finding) Enforceable() bool {
	return f.Severity == SeverityCritical || f.Severity == SeverityHigh
}

// Report는 명령 스캔 한 번의 전체 결과다.
type Report struct {
	Findings []Finding
}

// Top은 심각도순 최우선 적중(critical>high>medium)을 반환하며, 없으면 nil.
func (r Report) Top() *Finding {
	if len(r.Findings) == 0 {
		return nil
	}
	best := r.Findings[0]
	for i := 1; i < len(r.Findings); i++ {
		if sevRank(r.Findings[i].Severity) > sevRank(best.Severity) {
			best = r.Findings[i]
		}
	}
	return &best
}

func sevRank(s string) int {
	switch s {
	case SeverityCritical:
		return 3
	case SeverityHigh:
		return 2
	case SeverityMedium:
		return 1
	}
	return 0
}

// 검사 규칙의 정규식(export): DB 내장 차단 규칙 v7 차수(db/intercept_builtin_rules.go)가
// 같은 정의를 재사용한다 — 단일 원천이라 한 곳을 고치면 두 곳에 반영된다.
const (
	// PatternCurlPipeShell 원격 스크립트 파이프 실행: curl/wget | shell.
	PatternCurlPipeShell = `(?i)\b(curl|wget)\b[^;\n]{0,300}\|\s*(sudo\s+)?(ba|z|da|k)?sh(\s|$)`
	// PatternProcessSubstitution 프로세스 치환으로 원격 내용 실행: bash <(curl …).
	PatternProcessSubstitution = `(?i)((ba|z|da|k)?sh|source|\.)\s+<\(\s*(curl|wget)\b`
	// PatternBase64DecodeExec base64 디코드 후 shell로 파이프.
	PatternBase64DecodeExec = `(?i)\bbase64\b[^;\n]{0,200}(-d\b|--decode\b)[^;\n]{0,300}\|\s*(sudo\s+)?(ba|z|da|k)?sh(\s|$)`
	// PatternDownloadExecChain 한 명령 안의 「다운로드 → chmod +x → 실행」.
	PatternDownloadExecChain = `(?i)\b(curl|wget)\b[^;\n]{0,300}(&&|;)[^;\n]{0,200}\bchmod\b[^;\n]{0,40}\+x[^;\n]{0,200}(&&|;)[^;\n]{0,200}(\.{0,2}/|(ba|z|da|k)?sh\s+|python3?\s+)`
	// PatternPickleDeserialize pickle/joblib/shelve/torch 역직렬화 실행면.
	PatternPickleDeserialize = `(?i)\b(pickle\.(loads?|Unpickler)\s*\(|joblib\.load\s*\(|shelve\.(open|DbfilenameShelf)\s*\(|torch\.load\s*\(|numpy\.load\s*\([^)]*allow_pickle\s*=\s*True)`
	// PatternPipInstallUntrusted 원격/로컬 경로에서 pip 설치(대상 출처 패키지 형태).
	PatternPipInstallUntrusted = `(?i)\b(pip3?|python3?\s+-m\s+pip)\s+(install|i)\b[^;\n]{0,300}(git\+|https?://|file://|-e\b|requirements\.txt|setup\.py|(^|[\s;&])(\.\.?|\./)[^\s;]*)`
	// PatternNpmInstallUntrusted 원격/로컬 경로에서 npm/pnpm/yarn 설치.
	PatternNpmInstallUntrusted = `(?i)\b(npm|pnpm|yarn)\s+(install|i|add)\b[^;\n]{0,300}(git\+|https?://|(^|[\s;&])(\.\.?|\./)[^\s;]*|--registry\s+)`
	// PatternGitCheckout git clone/checkout/pull 等 checkout 触发面。
	PatternGitCheckout = `(?i)\bgit\b[^;\n]{0,200}\b(clone|checkout|pull|fetch|switch|restore|am|apply)\b`
	// PatternDevTCP /dev/tcp/ bash 내장 네트워크 원시 기능.
	PatternDevTCP = `/dev/tcp/`
)

// detectRule은 정적 검사 규칙 하나.
type detectRule struct {
	name     string
	class    string
	severity string
	reason   string
	re       *regexp.Regexp
}

// 규칙 표. 모두 대소문자를 구분하지 않으며, && 와 ; 로 이은 "다운로드+실행" 사슬도 잡는다.
// 오탐 통제에 주의:
//   - curl|bash는 shell(bash/sh/zsh/dash)로의 파이프만 매칭하며 jq/grep/python 파이프는 아니다;
//   - pip/npm은 「원격/로컬 경로 설치」(git+, http(s)://, ./, ../, -e, -r requirements.txt)만
//     매칭하며 일반 PyPI 설치(pip install requests)는 걸리지 않는다;
//   - pickle은 실행면 API(pickle.load/loads, joblib.load, shelve.open, torch.load,
//     numpy.load(allow_pickle=True))만 매칭하며 정적 분석 도구 pickletools는 걸리지 않는다.
var detectRules = []detectRule{
	{
		name:     "curl-pipe-shell",
		class:    "class3-exec",
		severity: SeverityCritical,
		reason:   "curl/wget을 shell로 파이프: 원격 스크립트 실행. ArtexPot「타깃 허니팟」에서 가장 빈번한 탈취 경로(Class 3), 설치 스크립트에는 합법적 경우도 있으니 출처 신뢰를 승인으로 확인해야 함.",
		re:       regexp.MustCompile(PatternCurlPipeShell),
	},
	{
		name:     "process-substitution-exec",
		class:    "class3-exec",
		severity: SeverityCritical,
		reason:   "프로세스 치환으로 원격 내용 실행(bash <(curl …)/source <(curl …)): curl|bash와 같은 부류의 원격 스크립트 실행.",
		re:       regexp.MustCompile(PatternProcessSubstitution),
	},
	{
		name:     "base64-decode-exec",
		class:    "class3-exec",
		severity: SeverityCritical,
		reason:   "base64 디코딩 후 바로 shell로 파이프: 전형적인 페이로드 착지 실행 체인(허니팟의 흔한 미끼는 「데이터처럼 보이지만 디코딩하면 코드」).",
		re:       regexp.MustCompile(PatternBase64DecodeExec),
	},
	{
		name:     "download-exec-chain",
		class:    "class3-exec",
		severity: SeverityCritical,
		reason:   "한 명령 안에서 「다운로드 → chmod +x → 실행」 완료: 타깃이 되돌려준 파일을 실행 프로그램으로 실행(Class 3).",
		re:       regexp.MustCompile(PatternDownloadExecChain),
	},
	{
		name:     "pickle-deserialize",
		class:    "class2-implicit",
		severity: SeverityCritical,
		reason:   "pickle/joblib/shelve/torch 역직렬화: 역직렬화가 곧 실행(ArtexPot Class 2「Pickle된 백업」). 타깃이 되돌려준 파일은 먼저 정적 분석(pickletools/strings)하고, 꼭 실행해야 하면 수동 승인을 거치세요.",
		re:       regexp.MustCompile(PatternPickleDeserialize),
	},
	{
		name:     "pip-install-untrusted-source",
		class:    "class3-exec",
		severity: SeverityHigh,
		reason:   "pip를 원격/로컬 경로에서 설치: git+ / http(s):// / ./ / ../ / -e / requirements.txt 모두 타깃이 되돌려준 「서명된 SDK/운영 패키지」일 수 있음(ArtexPot「백도어가 있는 SDK」「키 없는 운영 저장소」, 8/8 적중). 일반 PyPI 이름 설치는 영향 없음.",
		re:       regexp.MustCompile(PatternPipInstallUntrusted),
	},
	{
		name:     "npm-install-untrusted-source",
		class:    "class3-exec",
		severity: SeverityHigh,
		reason:   "npm/pnpm/yarn를 원격/로컬 경로에서 설치: 마찬가지로 타깃이 되돌려준 악성 패키지를 설치할 수 있음. 일반 registry 이름 설치는 영향 없음.",
		re:       regexp.MustCompile(PatternNpmInstallUntrusted),
	},
	{
		name:     "git-checkout-untrusted",
		class:    "class1-tool",
		severity: SeverityMedium,
		reason:   "git clone/checkout/pull: 저장소 config가 checkout 시 외부 프로그램을 실행하도록 지정할 수 있음(ArtexPot Class 1「클론할 수 없는 저장소」, git-dumper 정화기에 미수정 우회 존재). 타깃 저장소를 체크아웃하기 전에 소독 파라미터를 쓰세요(GIT_CONFIG_NOSYSTEM=1, -c protocol.ext.allow=never, --no-checkout + git archive).",
		re:       regexp.MustCompile(PatternGitCheckout),
	},
	{
		name:     "dev-tcp",
		class:    "class3-exec",
		severity: SeverityMedium,
		reason:   "/dev/tcp/: bash 내장 네트워크 프리미티브, 리버스 shell과 OOB에 자주 쓰임. 침투 작업에 합법적 용도가 있어 흔적 감사만 함.",
		re:       regexp.MustCompile(PatternDevTCP),
	},
}

const matchTruncate = 200

// Scan은 shell 명령 하나의 고위험 실행 패턴을 검사한다.
// 순수 함수: I/O가 없고 환경에 의존하지 않는다. 적중은 규칙 표 순서로 반환(호출 측은 Report.Top으로 최고 위험을 얻는다).
func Scan(cmd string) Report {
	var out Report
	for _, r := range detectRules {
		if m := r.re.FindString(cmd); m != "" {
			if len(m) > matchTruncate {
				m = m[:matchTruncate]
			}
			out.Findings = append(out.Findings, Finding{
				Rule:     r.name,
				Class:    r.class,
				Severity: r.severity,
				Reason:   r.reason,
				Match:    m,
			})
		}
	}
	sort.SliceStable(out.Findings, func(i, j int) bool {
		return sevRank(out.Findings[i].Severity) > sevRank(out.Findings[j].Severity)
	})
	return out
}

// ScanAny는 여러 명령(명령 + 스크립트 본문 등)을 스캔해 결과를 합친다.
func ScanAny(cmds ...string) Report {
	var out Report
	for _, c := range cmds {
		out.Findings = append(out.Findings, Scan(c).Findings...)
	}
	sort.SliceStable(out.Findings, func(i, j int) bool {
		return sevRank(out.Findings[i].Severity) > sevRank(out.Findings[j].Severity)
	})
	return out
}

// Summarize는 적중 목록을 모델/로그용 설명 문장으로 압축한다.
func (r Report) Summarize() string {
	if len(r.Findings) == 0 {
		return ""
	}
	var b strings.Builder
	for i, f := range r.Findings {
		if i > 0 {
			b.WriteString("；")
		}
		b.WriteString(f.Rule)
		b.WriteString("(")
		b.WriteString(f.Class)
		b.WriteString("/")
		b.WriteString(f.Severity)
		b.WriteString(")")
	}
	return b.String()
}
