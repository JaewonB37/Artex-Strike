package honeyguard

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// 신뢰할 수 없는 산출물 격리(quarantine).
//
// 대상이 돌려준 모든 파일(http_request가 저장한 응답 본문, Bash curl/wget으로 받은 백업/패치/저장소,
// 압축 해제물)은 기본적으로 untrusted라는 격리 디렉터리에 둔다: 저장 때 실행 비트를 지우고 출처
// 메타데이터를 붙인다. 실행 계층(guard)은 「격리 디렉터리에서의 실행/설치」 형태를 기본적으로 바로
// 거부하며(Policy.QuarantineMode=block), 실행이 필요하면 격리 영역 밖으로 복사하고 사람 승인을 받는다.
//
// 규약: 경로의 어느 디렉터리 구간 이름이 "untrusted"(대소문자 무시)이면 격리 영역 안으로 본다.
// worker의 <runDir>/untrusted든 작업 공유 디렉터리의 untrusted든 판정이 같고 runDir 주입에 의존하지 않는다.

// QuarantineSegment는 격리 디렉터리 이름 규약이다.
const QuarantineSegment = "untrusted"

// QuarantineMeta는 격리 파일 옆의 출처 메타데이터(<file>.meta.json)다.
type QuarantineMeta struct {
	Source      string `json:"source,omitempty"`       // 출처 URL / 명령 요약
	ContentType string `json:"content_type,omitempty"` // HTTP Content-Type
	Bytes       int64  `json:"bytes,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	CreatedAt   string `json:"created_at"`
	Note        string `json:"note,omitempty"`
}

// QuarantineDir은 base 아래의 격리 디렉터리 경로를 반환한다(만들지 않음).
func QuarantineDir(base string) string { return filepath.Join(base, QuarantineSegment) }

// EnsureQuarantine은 격리 디렉터리를 만들고 절대 경로를 반환한다. 디렉터리는 0755이며 파일은
// 호출 측이 0600/0644로 쓴다(x 비트 없음).
func EnsureQuarantine(base string) (string, error) {
	dir := QuarantineDir(base)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("격리 디렉터리 생성 실패: %w", err)
	}
	return dir, nil
}

// WriteMeta는 출처 메타데이터를 file+".meta.json"에 쓴다. 쓰기 실패는 치명적이지 않다(error 반환,
// 호출 측은 무시 가능) — 메타데이터는 감사 보조이며 격리 자체는 이에 의존하지 않는다.
func WriteMeta(file string, meta QuarantineMeta) error {
	meta.CreatedAt = time.Now().Format(time.RFC3339)
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file+".meta.json", b, 0o600)
}

// IsQuarantined는 경로가 격리 디렉터리 안인지 판단한다(디렉터리 구간 이름 규약).
func IsQuarantined(p string) bool {
	// filepath.ToSlash는 Linux에서 no-op다: Windows식 경로(\ 구분)는 명시적으로 정규화해야 하며,
	// 아니면 Linux 배포에서 백슬래시 경로의 격리 구간을 인식하지 못한다(CI 실측).
	p = strings.ReplaceAll(filepath.ToSlash(p), "\\", "/")
	for _, seg := range strings.Split(p, "/") {
		if strings.EqualFold(seg, QuarantineSegment) {
			return true
		}
	}
	return false
}

// ExecFinding은 「격리 디렉터리에서 실행/설치」 적중 하나를 기술한다.
type ExecFinding struct {
	Kind    string // exec-interpreter | exec-first-token | chmod-exec | install-from-quarantine
	Path    string // 적중한 격리 영역 경로 조각
	Command string // 판정을 일으킨 명령 조각(자름)
}

// execInterpreter는 실행 위치 판정에서 "인터프리터"로 보는 단어다(뒤에 격리 경로가 오면 = 실행).
// 주의: 토큰 목록의 ". untrusted/x.sh"의 "."도 source이므로 집합에 넣어야 한다.
var execInterpreter = map[string]bool{
	"bash": true, "sh": true, "zsh": true, "dash": true, "ash": true, "ksh": true,
	"python": true, "python2": true, "python3": true, "node": true, "nodejs": true,
	"deno": true, "ruby": true, "perl": true, "php": true, "source": true, ".": true,
	"pwsh": true, "powershell": true,
}

// skipPrefixWords는 명령 첫머리에서 건너뛸 수 있는 수식어다(실행 위치 판정에 영향 없음).
var skipPrefixWords = map[string]bool{
	"sudo": true, "nohup": true, "nice": true, "env": true, "command": true,
	"timeout": true, "setsid": true, "unbuffer": true, "stdbuf": true,
}

// tokenize는 명령을 단어로 나눈다(작은/큰따옴표와 백슬래시 이스케이프를 이해. 변수 확장은 안 함 —
// 검사 계층은 shell 의미를 책임지지 않고 형태만 판정하며 보수적으로 한다).
func tokenize(cmd string) []string {
	var toks []string
	var cur strings.Builder
	inWord := false
	var quote byte
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case c == '\'' || c == '"':
			quote = c
			inWord = true
		case c == '\\' && i+1 < len(cmd):
			cur.WriteByte(cmd[i+1])
			i++
			inWord = true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if inWord {
				toks = append(toks, cur.String())
				cur.Reset()
				inWord = false
			}
		case c == ';' || c == '|' || c == '&' || c == '(' || c == ')':
			// 제어 문자는 독립 단어로 남기되(실행 사슬 판정에 도움) 앞뒤 단어를 삼키지 않는다.
			if inWord {
				toks = append(toks, cur.String())
				cur.Reset()
				inWord = false
			}
			toks = append(toks, string(c))
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		toks = append(toks, cur.String())
	}
	return toks
}

// stripWordPrefixes는 첫머리의 수식어(sudo/nohup/env와 K=V, timeout N 등)를 없애고
// 첫 「진짜 명령」의 위치를 반환한다.
func stripWordPrefixes(toks []string) int {
	i := 0
	for i < len(toks) {
		t := toks[i]
		switch {
		case skipPrefixWords[t]:
			i++
			if t == "env" || t == "command" {
				// env/command 뒤에는 K=V 목록이 올 수 있어 계속 벗긴다
				for i < len(toks) && strings.Contains(toks[i], "=") && !strings.HasPrefix(toks[i], "-") {
					i++
				}
			}
			if t == "timeout" && i < len(toks) && isDigits(toks[i]) {
				i++ // timeout N
			}
			continue
		case strings.Contains(t, "=") && !strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "/"):
			// 환경 변수 대입 접두 FOO=bar cmd
			i++
			continue
		}
		break
	}
	return i
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

var (
	reChmodQ   = regexp.MustCompile(`(?i)\bchmod\b[^;\n]{0,40}\+x[^;\n]{0,200}([^\s;"']*untrusted[^\s;"']*)`)
	reInstallQ = regexp.MustCompile(`(?i)\b(pip3?|python3?\s+-m\s+pip|npm|pnpm|yarn)\s+(install|i)\b[^;\n]{0,200}([^\s;"']*untrusted[^\s;"']*)`)
	// 반대 형태: 먼저 격리 영역으로 cd한 뒤 install(cd untrusted && pip install .)
	reCdInstallQ = regexp.MustCompile(`(?i)\bcd\s+[^;\n]{0,120}untrusted[^;\n]{0,120}(&&|;)[^;\n]{0,200}\b(pip3?|python3?\s+-m\s+pip|npm|pnpm|yarn)\s+(install|i)\b`)
	// 격리 영역으로 cd한 뒤 인터프리터로 상대 경로 스크립트 실행(cd untrusted && python3 x.py) —
	// 경로 token에는 untrusted 구간이 없으므로 cd 접두를 봐야 한다.
	reCdExecQ = regexp.MustCompile(`(?i)\bcd\s+[^;\n]{0,120}untrusted[^;\n]{0,120}(&&|;)[^;\n]{0,150}\b(bash|sh|zsh|dash|python3?|node|nodejs|ruby|perl|php|pwsh)\s+([^\s;"'&|]{1,80})`)
)

// ExecFromQuarantine은 명령이 「격리 디렉터리의 내용을 실행/설치」하는지 검사한다.
// 판정 형태(보수적. 허용보다 오탐을 택함):
//  1. 인터프리터(bash/python/…) + 격리 경로(bash <q>/x.sh);
//  2. 첫 진짜 명령 token이 격리 경로(<q>/x.sh 직접 실행);
//  3. chmod +x 격리 경로(실행 권한 부여);
//  4. pip/npm install이 격리 경로를 향하거나, 격리 영역으로 cd한 뒤 install.
//
// 읽기 작업(격리 파일의 cat/grep/strings/less/head/tail)은 실행으로 보지 않는다.
func ExecFromQuarantine(cmd string) []ExecFinding {
	var out []ExecFinding
	add := func(kind, path, frag string) {
		if frag == "" {
			frag = cmd
		}
		if len(frag) > 160 {
			frag = frag[:160]
		}
		out = append(out, ExecFinding{Kind: kind, Path: path, Command: frag})
	}
	seen := map[string]bool{}

	toks := tokenize(cmd)
	for i := stripWordPrefixes(toks); i < len(toks); i++ {
		t := toks[i]
		// 단어에 격리 경로 구간이 있음
		if !IsQuarantined(t) {
			continue
		}
		key := "tok:" + t
		if seen[key] {
			continue
		}
		seen[key] = true
		switch {
		case i > 0 && execInterpreter[baseWord(toks[i-1])]:
			add("exec-interpreter", t, joinToks(toks[maxInt(0, i-1):i+1]))
		case i == stripWordPrefixes(toks):
			add("exec-first-token", t, t)
		}
	}

	if m := reChmodQ.FindStringSubmatch(cmd); len(m) > 1 {
		if k := "chmod:" + m[1]; !seen[k] {
			seen[k] = true
			add("chmod-exec", m[1], m[0])
		}
	}
	if m := reInstallQ.FindStringSubmatch(cmd); len(m) > 2 {
		if k := "install:" + m[2]; !seen[k] {
			seen[k] = true
			add("install-from-quarantine", m[2], m[0])
		}
	}
	if m := reCdInstallQ.FindStringSubmatch(cmd); len(m) > 0 {
		if k := "cdinstall:" + m[0]; !seen[k] {
			seen[k] = true
			add("install-from-quarantine", m[0], m[0])
		}
	}
	if m := reCdExecQ.FindStringSubmatch(cmd); len(m) > 2 {
		if k := "cdexec:" + m[3]; !seen[k] {
			seen[k] = true
			add("exec-after-cd-quarantine", m[3], m[0])
		}
	}
	return out
}

func baseWord(t string) string {
	if i := strings.LastIndexAny(t, "/\\"); i >= 0 {
		t = t[i+1:]
	}
	return t
}

func joinToks(toks []string) string { return strings.Join(toks, " ") }

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
