package vulnintel

// nuclei-templates 템플릿 트리 관리와 스캔 도구 지원:
// - EnsureTemplates: 템플릿 트리가 없으면 git clone --depth 1, 있으면 git pull(fast-forward)
// - 템플릿 트리 디렉터리는 기본 <data>/nuclei-templates, server가 전달
// - FindNucleiTemplates(poc.go 참조)가 CVE별 템플릿 상대 경로를 찾음
//
// 일부러 go-git을 안 들임: 실행 이미지에 git 명령줄이 있음이 보장되고(Dockerfile이 git 설치)
// --depth 1 얕은 클론은 명령줄이 가장 직접적.

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/honeyguard"
)

// TemplatesDir는 템플릿 트리 위치(기본 실행 파일 옆 nuclei-templates/).
func TemplatesDir(dataDir string) string {
	return filepath.Join(dataDir, "nuclei-templates")
}

// EnsureTemplates clones or updates the template tree. Best-effort: returns
// error but callers log it — scan_with_nuclei degrades to "templates
// unavailable" messaging rather than failing the sync.
//
// proxy는 선택 외부 프록시(http/https/socks5, 빈 값=직접 연결). 템플릿 트리는 github.com이라
// 국내/캠퍼스망에서는 직접 연결이 반드시 타임아웃 — 프록시를 안 주면 여기서는 clone failed만 나오므로
// 호출 측이 플랫폼 설정의 「설치 프록시/전역 프록시」를 넘겨 업데이트 가져오기와 같은 출구를 써야 함.
//
// 자가 치유 의미(v0.3.96): clone/pull 실패 시 반쪽 디렉터리를 정리 — git 중단이 남긴 .git
// 빈 껍데기는 디렉터리를 「있지만 템플릿 없음」으로 만들어 상태 페이지가 영원히 템플릿 0개이며 자가 치유 불가(Kali 실측).
// 성공 후 yaml 템플릿 수 >0을 검증하고 빈 트리도 실패처럼 정리해 다음 라운드가 다시 clone.
func EnsureTemplates(ctx context.Context, dir, proxy string) error {
	// git 소독(issue #118, ArtexPot Class 1): 저장소 config는 filter/ext/
	// fsmonitor/hooks 등 checkout 때 실행되는 외부 프로그램을 선언할 수 있음. 템플릿 트리는 고정 공식 원본이지만
	// 완전 소독은 함 — repo config 실행 면을 꺼 공급망 오염과 설정 주입을 방어.
	env := append(os.Environ(), honeyguard.GitSafeEnv(false)...)
	env = append(env, "GIT_HTTP_LOW_SPEED_LIMIT=1000", "GIT_HTTP_LOW_SPEED_TIME=30")
	cfg := honeyguard.GitSafeConfigFlags()
	if proxy != "" {
		// git이 인식하는 것은 http_proxy/https_proxy(대소문자 모두 설정, 버전마다 읽는 것이 다름)이며
		// socks5 프록시는 ALL_PROXY만 통함.
		env = append(env,
			"http_proxy="+proxy, "https_proxy="+proxy, "HTTP_PROXY="+proxy, "HTTPS_PROXY="+proxy,
			"ALL_PROXY="+proxy, "all_proxy="+proxy)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		// update: fetch + fast-forward only, ignore local drift
		args := append([]string{}, cfg...)
		args = append(args, "-C", dir, "pull", "--ff-only", "--quiet")
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			// 가져오기 실패는 두 종류: 네트워크/타임아웃(디렉터리를 남겨 다음에 pull). 저장소 자체 손상
			// （pull을 반복 실패해 영영 못 고치므로 지우고 다시 clone해야 자가 치유). 여기서는 보수적으로:
			// 디렉터리에 yaml이 하나도 없을 때만 손상으로 보고 정리.
			if CountTemplates(dir) == 0 {
				os.RemoveAll(dir)
				return fmt.Errorf("nuclei templates pull 실패이고 디렉터리에 템플릿 없음(잔류 정리됨, 다음 라운드에 재clone): %v: %s",
					err, strings.TrimSpace(string(out)))
			}
			return fmt.Errorf("nuclei templates pull: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return verifyTemplates(dir)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	args := append([]string{}, cfg...)
	args = append(args, "clone", "--depth", "1", "--single-branch", "--quiet",
		"https://github.com/projectdiscovery/nuclei-templates.git", dir)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		// clone 실패는 반드시 반쪽을 남김(.git 또는 부분 작업 트리) — 정리 안 하면 다음 라운드가 .git을 보고
		// pull 분기를 타 망가진 저장소에 pull해 영영 못 고침(Kali 실측 14시간 걸림).
		os.RemoveAll(dir)
		return fmt.Errorf("nuclei templates clone(잔류 정리됨, 다음 라운드에 재시도): %v: %s", err, strings.TrimSpace(string(out)))
	}
	return verifyTemplates(dir)
}

// verifyTemplates는 클론/가져오기 성공 후의 내용 검증: 템플릿 트리에 yaml이 하나도 없으면 무효
// （네트워크 프록시가 오류 페이지를 주거나 디스크가 가득 찬 상황이 빈 작업 트리를 만든 적 있음)이며 실패처럼 정리.
func verifyTemplates(dir string) error {
	if n := CountTemplates(dir); n == 0 {
		os.RemoveAll(dir)
		return fmt.Errorf("nuclei templates 검증 실패: 디렉터리에 yaml 템플릿 없음(잔류 정리됨, 다음 라운드에 재시도)")
	}
	return nil
}

// CountTemplates는 디렉터리 아래 .yaml 템플릿 파일 수를 재귀 집계(.yaml만, .yml 미포함 —
// nuclei-templates 저장소는 모두 .yaml).
func CountTemplates(dir string) int {
	n := 0
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // 못 읽는 하위 트리는 건너뛰고 통계를 안 끊음
		}
		if !d.IsDir() && strings.EqualFold(filepath.Ext(path), ".yaml") {
			n++
		}
		return nil
	})
	return n
}

// NucleiInstalled reports whether the nuclei binary is on PATH.
func NucleiInstalled() bool {
	_, err := exec.LookPath("nuclei")
	return err == nil
}

// ScanArgs is scan_with_nuclei's validated input.
type ScanArgs struct {
	Target       string        // URL/host to scan
	CVEID        string        // optional: restrict to templates mentioning this CVE
	Severity     string        // optional: comma list critical,high,medium,low
	TimeoutTotal time.Duration // whole-run ceiling (default 10m, cap 30m)
	// Proxy는 출구 프록시 URL(빈 값 가능). 빈 값=직접 연결이며 명령에 -proxy가 안 나타남 —
	// nuclei의 -proxy는 string[]라 빈 항목은 프록시 해석 실패.
	Proxy string
	// RateLimit은 초당 요청 상한(nuclei -rate-limit). 0 = 이 인자를 안 더함,
	// 명령이 업그레이드 전과 완전히 같음. 자원 자동 조절이 켜지고 용량이 작으면 agent 계층이 축소해 넘김.
	RateLimit int
}

// EffectiveTimeout은 라운드 전체 타임아웃을 정규화: <=0은 10m, >30m은 30m으로 자름.
// BuildNucleiCmd와 agent 쪽 GNU timeout 감싸기가 이 규칙을 공유해 두 곳의 자르기가 어긋나지 않게.
func EffectiveTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return 10 * time.Minute
	}
	if d > 30*time.Minute {
		return 30 * time.Minute
	}
	return d
}

// normalizeNucleiProxy는 ToolSet의 출구 프록시를 nuclei -proxy가 받는 형태로 정규화.
// 규칙은 agent 쪽 buildHTTPClient와 같음: scheme이 없을 때만 http://를 붙이며 무조건 잇지 않음
// （운영 값은 traffic.ProxyAddr를 거쳐 항상 http://를 가져 무조건 이으면 http://http://…).
// 빈 값/공백뿐=직접 연결이며 호출 측은 -proxy를 안 냄. 쉼표는 일괄 거부: -proxy는 string[]라 쉼표가
// 다중 프록시 구분자로 취급돼 쉼표 든 비밀번호 URL이 조용히 쪼개짐(-silent에서는 "적중 없음"과 같음). 여기서는
// 퍼센트 인코딩 안 함 — 인코딩한 userinfo를 프록시 쪽이 꼭 인정하는 것은 아니니 명시 오류가 낫다.
// 포트 필수: nuclei v3.11.1은 시작 때 Hostname():Port()로 TCP 생존 확인을 하며 포트가 없으면 바로
// Logger.Fatal. 도구 계층에서 먼저 오류를 내야 읽을 수 있는 원인을 줌.
func normalizeNucleiProxy(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", nil
	}
	if strings.Contains(p, ",") {
		return "", fmt.Errorf("프록시 주소에 쉼표 포함(%q): nuclei가 -proxy를 다중 프록시 목록으로 분할함, 쉼표 없는 주소를 쓰세요", p)
	}
	if !strings.Contains(p, "://") {
		p = "http://" + p
	}
	u, err := url.Parse(p)
	if err != nil {
		return "", fmt.Errorf("프록시 주소를 해석할 수 없음(%q): %v", p, err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5":
	default:
		return "", fmt.Errorf("지원되지 않는 프록시 프로토콜(%q): http/https/socks5만 허용", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("프록시 주소에 호스트가 없음(%q)", p)
	}
	if u.Port() == "" {
		return "", fmt.Errorf("프록시 주소에 포트가 없음(%q): nuclei는 시작 시 host:port로 활성 확인하며, 포트가 없으면 바로 종료됨", p)
	}
	return p, nil
}

// BuildNucleiCmd assembles the nuclei invocation. Templates restricted to the
// local tree (-t <dir>) so we never trigger nuclei's own template download
// (offline-friendly, version-pinned); -silent keeps output parseable; JSONL
// output goes to stdout for the agent to read. The returned cancel MUST be
// called by the caller after the run (it bounds the whole-run ceiling).
func BuildNucleiCmd(ctx context.Context, templatesDir string, a ScanArgs) (*exec.Cmd, context.CancelFunc, error) {
	if strings.TrimSpace(a.Target) == "" {
		return nil, nil, fmt.Errorf("target은 비어 있을 수 없습니다")
	}
	if _, err := os.Stat(filepath.Join(templatesDir, ".git")); err != nil {
		return nil, nil, fmt.Errorf("템플릿 트리를 사용할 수 없음(%s): 먼저 동기화기 초기화가 끝나기를 기다리세요", templatesDir)
	}
	timeout := EffectiveTimeout(a.TimeoutTotal)
	runCtx, cancel := context.WithTimeout(ctx, timeout)

	args := []string{
		"-target", a.Target,
		"-t", templatesDir,
		"-jsonl",
		"-silent",
		"-no-color",
		"-disable-update-check",
	}
	// 출구 프록시: Traffic 캡처 / 전역 프록시 / 엄격 출구 보초가 모두 ToolSet.egressProxy로 흘러 들어옴.
	// 반드시 여기서 내야 함: scan_with_nuclei는 명령만 조립하고 nuclei는 Bash가 실행하며
	// "nuclei의 env 지원이 불안정"이라는 제약은 프롬프트만으로 강제할 수 없음.
	if prox, perr := normalizeNucleiProxy(a.Proxy); perr != nil {
		cancel()
		return nil, nil, perr
	} else if prox != "" {
		args = append(args, "-proxy", prox)
	}
	if cve := strings.TrimSpace(a.CVEID); cve != "" {
		templates := FindNucleiTemplates(templatesDir, cve)
		if len(templates) == 0 {
			cancel()
			return nil, nil, fmt.Errorf("템플릿 트리에 %s에 맞는 템플릿이 없음(트리가 오래되었을 수 있음, 다음 라운드 동기화 대기)", cve)
		}
		for _, rel := range templates {
			args = append(args, "-t", filepath.Join(templatesDir, filepath.FromSlash(rel)))
		}
	}
	if sev := strings.TrimSpace(a.Severity); sev != "" {
		args = append(args, "-severity", sev)
	}
	// 자원 자동 조절: 용량이 작은 머신/컨테이너는 비례해 속도를 낮춰 스캐너가 CPU/대역폭을 가득 채우지 않게.
	// 0 = 이 인자를 안 씀(업그레이드 전의 기본 명령).
	if a.RateLimit > 0 {
		args = append(args, "-rate-limit", strconv.Itoa(a.RateLimit))
	}
	return exec.CommandContext(runCtx, "nuclei", args...), cancel, nil
}
