package hostd

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chu0119/pojun/hosttools"
	"github.com/chu0119/pojun/proxyprobe"
	"github.com/chu0119/pojun/selfupdate"
)

// State 작업 상태.
// scriptInstallTimeout은 script류 설치의 벽시계 상한이다. 느린 네트워크 여유(다운로드 + 압축 해제 +
// 컴파일)는 주되 무한 대기는 허용하지 않는다: 타임아웃이면 실패로 기록하고 큐는 다음으로 넘어간다.
const scriptInstallTimeout = "900"

const (
	// execWaitDelay는 프로세스 종료/취소 후 cmd.Wait이 I/O 파이프 닫힘을 기다리는 상한이다.
	//
	// 설치 명령의 stdout/stderr는 메모리 logWriter(*os.File 아님)에 연결되어 Go가 os.Pipe를 만들고
	// goroutine이 복사한다. 손자 프로세스가 쓰기 끝을 물려받으면 이 상한이 없을 때 Wait은 파이프 EOF를
	// 계속 기다려 작업과 용량 1의 설치 큐가 함께 멈춘다(2026-11-28 감사에서 확인).
	execWaitDelay = 10 * time.Second

	// cancelWaitTimeout은 취소 후 프로세스 그룹이 실제로 사라질 때까지 기다리는 상한이며 주 서비스
	// jobWaitGone의 2s 기준과 같다: SIGKILL은 큐에 넣을 뿐이라 종료를 기다리지 않고 다음 설치를 시작하면
	// 남은 apt/dpkg 잠금에 부딪힌다.
	cancelWaitTimeout = 2 * time.Second
)

type State string

const (
	StateQueued    State = "queued"
	StateRunning   State = "running"
	StateDone      State = "done"
	StateFailed    State = "failed"
	StateCancelled State = "cancelled"
)

const (
	maxLogBytes = 256 << 10 // 작업 하나가 보관하는 최대 로그(넘으면 뒤를 남김)
	binDir      = "/usr/local/bin"
)

// Job 설치 작업 한 건.
type Job struct {
	ID        string    `json:"id"`
	ToolID    string    `json:"tool_id"`
	ToolName  string    `json:"tool_name"`
	State     State     `json:"state"`
	ExitCode  int       `json:"exit_code"`
	Err       string    `json:"error,omitempty"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at,omitempty"`
	Log       string    `json:"log"`

	mu     sync.Mutex
	buf    bytes.Buffer
	cancel context.CancelFunc
}

func (j *Job) append(line string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.buf.WriteString(line)
	if j.buf.Len() > maxLogBytes {
		// 앞부분을 잘라내고 끝을 남긴다(설치 실패 원인은 보통 마지막에 있다)
		b := j.buf.Bytes()
		keep := b[len(b)-maxLogBytes:]
		j.buf.Reset()
		j.buf.WriteString("…(앞부분 로그 잘림)…\n")
		j.buf.Write(keep)
	}
	j.Log = j.buf.String()
}

func (j *Job) setState(s State) {
	j.mu.Lock()
	j.State = s
	j.mu.Unlock()
}

func (j *Job) setErr(err error) {
	if err == nil {
		return
	}
	j.mu.Lock()
	j.Err = err.Error()
	j.mu.Unlock()
}

// Server 작업 관리자 + HTTP API.
type Server struct {
	mu     sync.Mutex
	jobs   map[string]*Job
	sem    chan struct{} // 직렬 실행: apt/dpkg는 동시 실행을 허용하지 않는다
	pkgMgr PkgMgr
	logger *log.Logger
	// base는 작업의 부모 ctx다. HTTP 요청의 ctx를 **절대** 쓰지 않는다: handler가 반환하면 바로 취소되어
	// 대기 중인 작업이 즉시 cancelled가 된다(실제로 겪음).
	base context.Context

	// Version은 도우미의 빌드 버전, SelfPath는 자신의 실행 파일(main이 주입).
	// 도우미는 root 소유의 /usr/local/bin에 있고 주 서비스는 ProtectSystem=strict로 잠겨 쓸 수 없으므로
	// 「도우미 자체 업그레이드」는 도우미만 할 수 있다.
	Version  string
	SelfPath string

	upgrading atomic.Bool

	// fw는 ACME용 임시 방화벽 허용을 관리한다(80/443만, 쓰고 철회).
	fw *firewallManager
}

// NewServer를 만든다. base는 프로세스 수준 생명주기 ctx(데몬 종료 때 취소). nil이면 Background.
func NewServer(base context.Context, logger *log.Logger) *Server {
	if logger == nil {
		logger = log.Default()
	}
	if base == nil {
		base = context.Background()
	}
	return &Server{
		jobs:   map[string]*Job{},
		sem:    make(chan struct{}, 1),
		pkgMgr: DetectPkgMgr(),
		logger: logger,
		base:   base,
		fw:     newFirewallManager(),
	}
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Start는 설치를 한 번 시작한다. toolID는 hosttools 화이트리스트에 있어야 하며 아니면 거부.
// parent는 프로세스 수준 ctx여야 하며 HTTP 요청의 ctx를 넘기면 안 된다(Server.base 주석 참조).
func (s *Server) Start(parent context.Context, toolID, proxy string) (*Job, error) {
	return s.start(parent, toolID, proxy, InstallSources{})
}

func (s *Server) start(parent context.Context, toolID, proxy string, sources InstallSources) (*Job, error) {
	if err := sources.Validate(); err != nil {
		return nil, err
	}
	tool, ok := hosttools.Lookup(toolID)
	if !ok {
		return nil, fmt.Errorf("알 수 없는 도구 id: %q(화이트리스트에 없음)", toolID)
	}
	if tool.Kind == hosttools.KindManual {
		return nil, fmt.Errorf("%s은(는) 공식적으로 대화형 설치 프로그램만 제공, 원클릭 설치 미지원", tool.Name)
	}
	cleanProxy, err := ValidateProxy(proxy)
	if err != nil {
		return nil, err
	}
	if tool.AvailableInPath() {
		return nil, fmt.Errorf("%s 이미 설치됨", tool.Name)
	}

	ctx, cancel := context.WithCancel(parent)
	j := &Job{
		ID: newID(), ToolID: tool.ID, ToolName: tool.Name,
		State: StateQueued, StartedAt: time.Now(), cancel: cancel,
	}
	s.mu.Lock()
	s.jobs[j.ID] = j
	s.mu.Unlock()

	s.logger.Printf("[audit] install start job=%s tool=%s proxy=%q", j.ID, tool.ID, cleanProxy)
	go func() {
		defer cancel()
		// 토큰을 기다리며 대기할 때도 취소할 수 있어야 한다: 예전에는 무조건 블로킹 전송이라 취소된 작업이
		// 앞 작업이 토큰을 놓은 뒤에야 검사점에 이르렀고 사용자에게는 「취소가 안 먹는다」로 보였다.
		select {
		case s.sem <- struct{}{}:
		case <-ctx.Done():
			j.setState(StateCancelled)
			j.append("[cancel] 작업이 대기 중에 취소됨\n")
			return
		}
		defer func() { <-s.sem }()
		if ctx.Err() != nil {
			j.setState(StateCancelled)
			j.append("[cancel] 작업이 대기 중에 취소됨\n")
			return
		}
		j.setState(StateRunning)
		code, err := s.run(ctx, j, tool, cleanProxy, sources)
		j.mu.Lock()
		j.ExitCode = code
		j.EndedAt = time.Now()
		j.mu.Unlock()
		switch {
		case ctx.Err() != nil:
			j.setState(StateCancelled)
			j.append("[cancel] 취소됨\n")
		case err != nil:
			j.setErr(err)
			j.setState(StateFailed)
			j.append(fmt.Sprintf("[fail] %v\n", err))
		default:
			// 명령이 0으로 끝났다고 도구를 쓸 수 있는 것은 아니다: 스크립트가 조용히 실패하거나 PATH 밖에 설치되거나
			// 설치 후에도 옛 버전일 수 있다. 재검사하지 않으면 작업은 「설치 완료」인데 점검 페이지는 계속 누락으로
			// 보여 사용자가 반복해 설치를 누른다(2026-11-28 감사에서 발견한 무한 고리).
			if !tool.AvailableInPath() {
				err = fmt.Errorf("%s 설치 명령은 끝났으나 도구를 여전히 사용할 수 없음", tool.Name)
				j.setErr(err)
				j.setState(StateFailed)
				j.append(fmt.Sprintf("[fail] %v\n", err))
			} else {
				j.setState(StateDone)
				j.append("[ok] 설치 완료\n")
			}
		}
		s.logger.Printf("[audit] install end job=%s tool=%s state=%s exit=%d err=%v",
			j.ID, tool.ID, j.State, code, err)
	}()
	return j, nil
}

// Get은 작업 스냅샷을 가져온다.
func (s *Server) Get(id string) (*Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	return j, ok
}

// List 모든 작업(최신→과거).
func (s *Server) List() []*Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		out = append(out, j)
	}
	return out
}

// Cancel은 작업을 취소한다.
//
// 취소는 「사용자 의도 + 즉시 보임」이어야 한다: 여기서 상태도 cancelled로 둬 프런트엔드가 다음 폴링에
// 보게 하며, 프로세스 트리 정리는 execLogged의 프로세스 그룹 kill + WaitDelay가 보장한다.
// 이미 종료 상태인 작업은 멱등(true 반환, 상태 불변)이며 호출 측은 스냅샷으로 실제 상태를 판단해야 한다.
func (s *Server) Cancel(id string) bool {
	s.mu.Lock()
	j, ok := s.jobs[id]
	s.mu.Unlock()
	if !ok || j.cancel == nil {
		return false
	}
	j.mu.Lock()
	st := j.State
	j.mu.Unlock()
	if st == StateDone || st == StateFailed || st == StateCancelled {
		return true
	}
	j.cancel()
	j.setState(StateCancelled)
	return true
}

// ── 실행 ─────────────────────────────────────────

// run은 레시피대로 실행하고 종료 코드와 오류를 반환한다.
func (s *Server) run(ctx context.Context, j *Job, tool hosttools.Tool, proxy string, sources InstallSources) (int, error) {
	switch tool.Kind {
	case hosttools.KindApt:
		return s.runApt(ctx, j, tool, proxy, sources.APT)
	case hosttools.KindGitHub:
		return s.runGitHub(ctx, j, tool, proxy)
	case hosttools.KindPip:
		return s.runPip(ctx, j, tool, proxy, sources.PyPI)
	case hosttools.KindScript:
		// 모든 script류 설치에 wall-clock 타임아웃을 적용: catalog 스크립트에는 GitHub/미러 다운로드가 있고,
		// 네트워크가 나쁠 때 내장 타임아웃 없는 curl은 무한 대기해 직렬 설치 큐가 멈춘다
		// (실측 jadx의 release 다운로드가 install-all을 15분 이상 막음).
		// timeout 명령은 coreutils의 것이며 Debian/Kali에 기본 포함. 없으면 타임아웃 없이 진행.
		limit := scriptInstallTimeout
		if _, err := exec.LookPath("timeout"); err == nil {
			return s.execLogged(ctx, j, "timeout", []string{limit, "/bin/sh", "-c", tool.Script}, proxyEnv(proxy))
		}
		return s.execLogged(ctx, j, "/bin/sh", []string{"-c", tool.Script}, proxyEnv(proxy))
	}
	return 1, fmt.Errorf("지원되지 않는 설치 방식: %s", tool.Kind)
}

// execLogged는 명령 하나를 실행하고 출력을 작업 로그에 실시간 추가한다.
//
// 취소 의미(2026-11-28 수정):
//   - 명령이 자체 프로세스 그룹을 이루며 취소 때 그룹 전체를 죽인다 — 아니면 직접 자식(script류는
//     timeout)만 죽고 sh/curl/npm 같은 손자가 고아가 되어 root로 시스템에 계속 쓴다.
//   - WaitDelay를 명시: 손자가 stdout/stderr 쓰기 끝을 물려받아 쥐고 있어도 Wait은 파이프 EOF를
//     무한 대기하지 않아 작업과 직렬 설치 큐가 영구히 멈추지 않는다.
//   - 취소 후 프로세스 그룹 종료를 (상한 있게) 기다려 다음 설치가 남은 apt/dpkg 잠금에 부딪히지 않게 한다.
func (s *Server) execLogged(ctx context.Context, j *Job, name string, argv []string, env []string) (int, error) {
	j.append(fmt.Sprintf("$ %s %s\n", name, strings.Join(argv, " ")))
	cmd := exec.CommandContext(ctx, name, argv...)
	cmd.SysProcAttr = processGroupAttr()
	cmd.Cancel = func() error { return killProcessGroup(cmd.Process) }
	cmd.WaitDelay = execWaitDelay
	cmd.Env = append(os.Environ(), env...)
	w := &logWriter{j: j}
	cmd.Stdout, cmd.Stderr = w, w
	err := cmd.Run()
	if ctx.Err() != nil {
		waitProcessGone(cmd.Process, cancelWaitTimeout)
		return -1, ctx.Err()
	}
	if err == nil {
		return 0, nil
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), fmt.Errorf("%s 종료 코드 %d", name, ee.ExitCode())
	}
	return 1, err
}

type logWriter struct{ j *Job }

func (w *logWriter) Write(p []byte) (int, error) {
	w.j.append(string(p))
	return len(p), nil
}

func (s *Server) runApt(ctx context.Context, j *Job, tool hosttools.Tool, proxy, preset string) (int, error) {
	if s.pkgMgr == PkgNone {
		return 1, fmt.Errorf("이 머신에서 apt/dnf가 감지되지 않음")
	}
	var sourceArgs []string
	if s.pkgMgr == PkgApt && preset != "" {
		args, cleanup, err := aptSourceArgs("/etc/apt", preset)
		if err != nil {
			return 1, fmt.Errorf("APT 미러 준비: %w", err)
		}
		defer cleanup()
		sourceArgs = args
		j.append(fmt.Sprintf("[*] APT 미러: %s\n", preset))
	}
	// 먼저 색인을 갱신. 실패는 치명적이지 않다(어떤 소스만 안 닿는 것일 수 있음). 설치를 계속 시도
	update := aptUpdateArgv(s.pkgMgr, proxy)
	updateArgs := update[1:]
	if len(sourceArgs) > 0 {
		// Keep the host's default index files available after this job.
		updateArgs = append(updateArgs, "-o", "APT::Get::List-Cleanup=false")
		updateArgs = append(updateArgs, sourceArgs...)
	}
	env := []string{"DEBIAN_FRONTEND=noninteractive"}
	if code, err := s.execLogged(ctx, j, update[0], updateArgs, env); err != nil {
		j.append(fmt.Sprintf("[warn] 인덱스 새로고침 실패(종료 코드 %d), 설치를 계속 시도\n", code))
	}
	argv, err := aptArgv(tool, s.pkgMgr, proxy)
	if err != nil {
		return 1, err
	}
	return s.execLogged(ctx, j, argv[0], append(sourceArgs, argv[1:]...), env)
}

func (s *Server) runPip(ctx context.Context, j *Job, tool hosttools.Tool, proxy, preset string) (int, error) {
	argv := pipArgv(tool, proxy)
	env := proxyEnv(proxy)
	if index := pypiIndex(preset); index != "" {
		env = append(env, "PIP_INDEX_URL="+index)
		j.append(fmt.Sprintf("[*] PyPI 미러: %s\n", preset))
	}
	code, err := s.execLogged(ctx, j, argv[0], argv[1:], env)
	if err == nil {
		return code, nil
	}
	// 네트워크 흔들림 재시도는 두 층:
	// 1) 그대로 1회 재시도(PyPI 연결 리셋은 흔하다 — 실측 kube-hunter는 수동 두 번째에 성공했는데,
	//    옛 구현은 --ignore-installed로 한 번만 재시도해 마침 흔들림 창에 걸려 설치를 놓쳤다);
	// 2) 여전히 실패하면 --ignore-installed로 바꾼다(Debian/Ubuntu의 dist-packages에는 RECORD 파일이
	//    없어 pip 제거가 uninstall-no-record-file을 낸다).
	for attempt := 1; attempt <= 2; attempt++ {
		j.append(fmt.Sprintf("[warn] pip 설치 실패, %ds 후 재시도(%d/2번째)\n", attempt*5, attempt))
		select {
		case <-ctx.Done():
			return code, err
		case <-time.After(time.Duration(attempt*5) * time.Second):
		}
		code, err = s.execLogged(ctx, j, argv[0], argv[1:], env)
		if err == nil {
			return code, nil
		}
	}
	j.append("[warn] pip가 여전히 실패, --ignore-installed로 재시도\n")
	argv = appendIgnoreInstalled(argv)
	return s.execLogged(ctx, j, argv[0], argv[1:], env)
}

// appendIgnoreInstalled는 pip의 install 하위 명령 뒤에 --ignore-installed를 넣는다.
func appendIgnoreInstalled(argv []string) []string {
	out := make([]string, 0, len(argv)+1)
	for _, a := range argv {
		out = append(out, a)
		if a == "install" {
			out = append(out, "--ignore-installed")
		}
	}
	return out
}

// proxyEnv는 검사된 프록시를 자식 환경에 주입해 curl/git/pip/gem 등 스크립트가 쓰게 한다.
func proxyEnv(proxy string) []string {
	env := []string{
		"PIP_DISABLE_PIP_VERSION_CHECK=1",
		"DEBIAN_FRONTEND=noninteractive",
		// hostd의 ProtectHome=true 때문에 /root에 쓸 수 없는데 pip/gem은 기본으로 캐시를 HOME에 쓴다.
		"HOME=/var/lib/pojun-hostd",
		"XDG_CACHE_HOME=/var/cache/pojun-hostd",
		"PIP_CACHE_DIR=/var/cache/pojun-hostd/pip",
	}
	if proxy == "" {
		return env
	}
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		env = append(env, k+"="+proxy)
	}
	return append(env, "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost")
}

// runGitHub는 GitHub Release에서 단일 파일 바이너리를 받아 /usr/local/bin에 설치한다.
func (s *Server) runGitHub(ctx context.Context, j *Job, tool hosttools.Tool, proxy string) (int, error) {
	client := httpClient(proxy)

	j.append(fmt.Sprintf("[*] %s 최신 버전 해석 중…\n", tool.Repo))
	tag, err := latestTag(ctx, client, GitHubAPITagURL(tool))
	if err != nil {
		return 1, fmt.Errorf("최신 버전 해석 실패(설치 프록시 설정 후 재시도 가능): %w", err)
	}
	// 자산 이름은 "후보1||후보2" 다중 후보를 지원: 상위 프로젝트의 자산 이름이 버전/아키텍처에 따라
	// 바뀌므로(feroxbuster v2.14부터 arm64는 .zip만) 404면 후보를 차례로 시도한다.
	var urls []string
	for _, tmpl := range strings.Split(tool.AssetTmpl, "||") {
		if tmpl = strings.TrimSpace(tmpl); tmpl != "" {
			urls = append(urls, GitHubAssetURL(tool, tmpl, tag))
		}
	}
	if len(urls) == 0 {
		urls = []string{GitHubAssetURL(tool, tool.AssetTmpl, tag)}
	}

	var blob []byte
	var lastErr error
	for _, u := range urls {
		j.append(fmt.Sprintf("[*] %s 다운로드\n", u))

		for attempt := 1; attempt <= 3; attempt++ {
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			req.Header.Set("User-Agent", "pojun-hostd")
			resp, err := client.Do(req)
			if err == nil && resp.StatusCode == http.StatusOK {
				blob, err = io.ReadAll(io.LimitReader(resp.Body, 128<<20))
				resp.Body.Close()
				if err == nil && len(blob) > 0 {
					lastErr = nil
					break
				}
			} else if err == nil {
				err = fmt.Errorf("HTTP %d", resp.StatusCode)
				resp.Body.Close()
			}
			lastErr = err
			if attempt < 3 {
				j.append(fmt.Sprintf("[warn] 다운로드 실패(%v), %d초 후 재시도…\n", err, attempt*2))
				select {
				case <-ctx.Done():
					return 1, ctx.Err()
				case <-time.After(time.Duration(attempt*2) * time.Second):
				}
			}
		}
		if len(blob) > 0 {
			break // 이 후보 다운로드 성공
		}
		// 모든 재시도 실패 → 다음 후보 자산(404가 아니면 URL을 바꿔도 의미 없어 바로 끝냄)
	}
	if lastErr != nil {
		return 1, fmt.Errorf("다운로드 실패: %w", lastErr)
	}
	j.append(fmt.Sprintf("[*] %.1f MB 다운로드함, 압축 해제 중…\n", float64(len(blob))/(1<<20)))

	// 압축 형식은 제각각: ProjectDiscovery 계열은 .zip, gitleaks/chisel/amass는 .tar.gz 또는 .gz,
	// feroxbuster는 .tar.gz. 자산 이름 접미로 추측하지 않고 내용을 탐지해 압축 해제 경로를 정한다
	// (접미가 틀리면 바로 설치 실패).
	return installFromArchive(j, blob, tool)
}

// installFromArchive는 압축 파일에서 대상 바이너리를 꺼내 /usr/local/bin에 설치한다.
// zip / tar(.gz) / 단일 파일 gz 세 형태를 지원.
func installFromArchive(j *Job, blob []byte, tool hosttools.Tool) (int, error) {
	if tool.Raw {
		return installBinary(j, tool, blob)
	}
	want := tool.BinInZip
	if want == "" {
		want = tool.Bin
	}
	// zip: PK\x03\x04
	if len(blob) > 4 && blob[0] == 'P' && blob[1] == 'K' {
		zr, err := zip.NewReader(bytes.NewReader(blob), int64(len(blob)))
		if err != nil {
			return 1, fmt.Errorf("압축 파일을 해석할 수 없음: %w", err)
		}
		return installFromZip(j, zr, tool)
	}
	// gzip: \x1f\x8b
	if len(blob) > 2 && blob[0] == 0x1f && blob[1] == 0x8b {
		gr, err := gzip.NewReader(bytes.NewReader(blob))
		if err != nil {
			return 1, fmt.Errorf("gzip을 해석할 수 없음: %w", err)
		}
		defer gr.Close()
		// 단일 파일 gz(안이 바로 그 바이너리) 또는 tar.gz
		raw, err := io.ReadAll(io.LimitReader(gr, 256<<20))
		if err != nil {
			return 1, err
		}
		// tar.gz(항목 여럿)일 수도, 단일 파일 gz(안이 바로 그 바이너리)일 수도 있다.
		// 「tar 스트림에서 대상 파일을 찾는가」로 구분: 찾으면 tar 안의 것을, 못 찾으면 압축 해제 결과
		// 전체를 그 바이너리로 본다.
		if data, ok := findInTar(raw, tool); ok {
			return installBinary(j, tool, data)
		}
		return installBinary(j, tool, raw)
	}
	// 순수 tar
	if data, ok := findInTar(blob, tool); ok {
		return installBinary(j, tool, data)
	}
	return 1, fmt.Errorf("인식할 수 없는 아카이브 형식")
}

// findInTar는 tar(tar.gz 해제 후)에서 대상 바이너리의 내용을 찾는다.
// 못 찾으면 ok=false — 호출 측은 「파일 전체가 그 바이너리」로 물러난다.
func findInTar(blob []byte, tool hosttools.Tool) ([]byte, bool) {
	want := tool.BinInZip
	if want == "" {
		want = tool.Bin
	}
	tr := tar.NewReader(bytes.NewReader(blob))
	for {
		hdr, err := tr.Next()
		if err != nil {
			return nil, false
		}
		if hdr.Typeflag != tar.TypeReg || path.Base(hdr.Name) != want {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, 256<<20))
		if err != nil {
			return nil, false
		}
		return data, true
	}
}

// installBinary는 바이너리 내용을 /usr/local/bin에 원자적으로 설치한다.
func installBinary(j *Job, tool hosttools.Tool, data []byte) (int, error) {
	want := tool.BinInZip
	if want == "" {
		want = tool.Bin
	}
	dst := tool.DestPath
	if dst == "" {
		dst = filepath.Join(binDir, tool.Bin)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return 1, fmt.Errorf("디렉터리 생성 실패: %w", err)
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return 1, fmt.Errorf("%s 쓰기 실패: %w", tmp, err)
	}
	if _, err := out.Write(data); err != nil {
		out.Close()
		os.Remove(tmp)
		return 1, err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return 1, err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		os.Remove(tmp)
		return 1, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return 1, err
	}
	j.append(fmt.Sprintf("[ok] %s → %s\n", want, dst))
	return 0, nil
}

func installFromZip(j *Job, zr *zip.Reader, tool hosttools.Tool) (int, error) {
	want := tool.BinInZip
	if want == "" {
		want = tool.Bin
	}
	for _, f := range zr.File {
		if path.Base(f.Name) != want || f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return 1, err
		}
		defer rc.Close()
		dst := tool.DestPath
		if dst == "" {
			dst = filepath.Join(binDir, tool.Bin)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return 1, fmt.Errorf("디렉터리 생성 실패: %w", err)
		}
		tmp := dst + ".tmp"
		out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return 1, fmt.Errorf("%s 쓰기 실패: %w", tmp, err)
		}
		if _, err := io.Copy(out, io.LimitReader(rc, 256<<20)); err != nil {
			out.Close()
			os.Remove(tmp)
			return 1, err
		}
		if err := out.Close(); err != nil {
			os.Remove(tmp)
			return 1, err
		}
		if err := os.Chmod(tmp, 0o755); err != nil {
			os.Remove(tmp)
			return 1, err
		}
		if err := os.Rename(tmp, dst); err != nil {
			os.Remove(tmp)
			return 1, err
		}
		j.append(fmt.Sprintf("[ok] %s → %s\n", want, dst))
		return 0, nil
	}
	return 1, fmt.Errorf("압축 파일에서 바이너리 %q을(를) 찾을 수 없음", want)
}

// ── 보조 ─────────────────────────────────────────

// httpClient는 프록시가 있는 HTTP 클라이언트를 만든다.
//
// socks5는 golang.org/x/net/proxy의 SOCKS5 dialer를 써야 한다:
// http.ProxyURL은 HTTP CONNECT 프록시만 알아 socks5://를 주면
// "unsupported protocol scheme" —— 「socks 프록시를 적었는데 다운로드가 계속 실패」로 보이며
// 사용자는 프로토콜 불일치를 알 수 없다.
//
// 클라이언트 생성은 proxyprobe 패키지로 통일한다: 실행 중 자가 테스트 API가 같은 로직이라
// 「설치 때는 프록시가 된다는데 실행 때는 안 연결됨」 같은 기준 분열이 없다.
func httpClient(proxy string) *http.Client {
	c, err := proxyprobe.ClientFor(proxy, 10*time.Minute)
	if err != nil {
		// 프록시 문자열이 잘못되면 직접 연결로 물러난다: 설치는 계속하고 오류는 호출 측이 로그에 알리며,
		// 클라이언트 전체가 만들어지지 않게 하지 않는다.
		return &http.Client{Timeout: 10 * time.Minute, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}
	}
	return c
}

func latestTag(ctx context.Context, client *http.Client, apiURL string) (string, error) {
	// 통로 1: GitHub API. 공유 출구 IP는 자주 403으로 제한된다(Kali 실측 PD 도구 5개가 모두 여기서 막힘).
	tag, apiErr := latestTagViaAPI(ctx, client, apiURL)
	if apiErr == nil && tag != "" {
		return tag, nil
	}
	// 통로 2: releases/latest의 302 Location — 브라우저와 같은 경로라 API 할당량을 쓰지 않는다.
	// apiURL 형태: https://api.github.com/repos/<owner>/<repo>/releases/latest.
	if repo, ok := strings.CutPrefix(apiURL, "https://api.github.com/repos/"); ok {
		repo, _ = strings.CutSuffix(repo, "/releases/latest")
		if repo != "" {
			if tag, err := latestTagViaRedirect(ctx, client, "https://github.com/"+repo+"/releases/latest"); err == nil && tag != "" {
				return tag, nil
			}
		}
	}
	return "", apiErr
}

func latestTagViaAPI(ctx context.Context, client *http.Client, apiURL string) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "pojun-hostd")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub API HTTP %d", resp.StatusCode)
	}
	var payload struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", err
	}
	if payload.TagName == "" {
		return "", fmt.Errorf("응답에 tag_name이 없음")
	}
	return payload.TagName, nil
}

// latestTagViaRedirect는 리다이렉트를 따라가지 않고 Location 경로 끝에서 tag를 얻는다.
func latestTagViaRedirect(ctx context.Context, client *http.Client, url string) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	req.Header.Set("User-Agent", "pojun-hostd")
	// 따라가지 않음: 302의 Location만 얻으면 된다(따라가면 release 페이지 HTML에 도달).
	noFollow := *client
	noFollow.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noFollow.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", fmt.Errorf("HTTP %d이고 Location 없음", resp.StatusCode)
	}
	if i := strings.LastIndex(loc, "/tag/"); i >= 0 {
		tag := strings.TrimSuffix(loc[i+len("/tag/"):], "/")
		if tag != "" {
			return tag, nil
		}
	}
	return "", fmt.Errorf("Location에 tag가 없음: %s", loc)
}

// ── HTTP ─────────────────────────────────────────

// Handler는 Unix socket에 거는 mux를 반환한다.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{
			"ok": true, "service": "pojun-hostd",
			"version": s.Version,
			"pkg_mgr": string(s.pkgMgr),
			"tools":   len(hosttools.Inventory()),
		})
	})

	// /version은 주 서비스의 버전 맞춤용: 주 프로그램이 자체 업그레이드 뒤 자기 버전 번호를 들고 두드리면
	// 도우미가 뒤처졌을 때 자체 교체한다(UpgradeSelf 주석 참조: 도우미만 할 수 있다).
	mux.HandleFunc("GET /version", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"service": "pojun-hostd", "version": s.Version, "install_sources": true})
	})

	mux.HandleFunc("POST /self-upgrade", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tag     string   `json:"tag"`
			Proxy   string   `json:"proxy"`
			Mirrors []string `json:"mirrors"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&req); err != nil {
			writeJSON(w, 400, map[string]any{"error": "요청 본문이 올바른 JSON이 아님"})
			return
		}
		if !ValidVersionTag(req.Tag) {
			writeJSON(w, 400, map[string]any{"error": "버전 번호 형식이 잘못됨: " + req.Tag})
			return
		}
		// 감사 B9: 다운그레이드 거부. 낮은 버전으로의 교체는 install.sh를 다시 실행해 명시적으로만 가능하다 —
		// 버전 맞춤 요청은 주 프로그램에서 오고, 주 프로그램 자체가 수동 다운그레이드/롤백됐을 수 있어 도우미까지
		// 자동으로 옛 버전으로 끌어내리면 알려진 수정을 조용히 철회하는 것과 같다.
		if cmp, comparable := selfupdate.CompareVersions(s.Version, req.Tag); comparable && cmp > 0 {
			writeJSON(w, 400, map[string]any{"error": fmt.Sprintf("다운그레이드 거부: 도우미 현재 %s이(가) 대상 %s보다 높음; 꼭 다운그레이드하려면 install.sh를 다시 실행하세요", s.Version, req.Tag)})
			return
		}
		cleanProxy, err := ValidateProxy(req.Proxy)
		if err != nil {
			writeJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		// 미러 접두는 zip을 어디서 받는지에만 영향이 있고 내용 판정에는 영향이 없다(SHA256SUMS는 항상 공식
		// 소스이며 검사 실패 시 저장 거부). 주 프로그램이 넘긴 목록은 안심하고 쓰되 형태는 여전히 정리한다:
		// https 접두만, 빈 값 제거, 수 상한(sanitizeMirrors는 selfupgrade.go).
		cleanMirrors := sanitizeMirrors(req.Mirrors)
		if !s.upgrading.CompareAndSwap(false, true) {
			writeJSON(w, 409, map[string]any{"error": "이미 진행 중인 자체 교체가 있음"})
			return
		}
		writeJSON(w, 202, map[string]any{"ok": true, "target": req.Tag})
		// 프로세스 수준 ctx를 쓴다: 요청이 반환되면 취소되어 다운로드가 바로 끊긴다(같은 교훈을 한 번 겪음).
		go func() {
			if err := s.UpgradeSelf(s.base, req.Tag, cleanProxy, cleanMirrors); err != nil {
				log.Printf("[hostd] 자체 교체 실패: %v", err)
				s.upgrading.Store(false)
				return
			}
			log.Printf("[hostd] %s(으)로 교체함, systemd가 재시작하도록 종료", req.Tag)
			// 로그를 내보낼 시간을 조금 두고 종료한다. Restart=always가 새 버전을 띄운다.
			time.Sleep(300 * time.Millisecond)
			os.Exit(0)
		}()
	})

	mux.HandleFunc("GET /tools", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"tools": hosttools.Inventory()})
	})

	startJob := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ToolID  string         `json:"tool_id"`
			Proxy   string         `json:"proxy"`
			Sources InstallSources `json:"sources"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
			writeJSON(w, 400, map[string]any{"error": "요청 본문이 올바른 JSON이 아님"})
			return
		}
		job, err := s.start(s.base, req.ToolID, req.Proxy, req.Sources)
		if err != nil {
			writeJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 201, job)
	}
	mux.HandleFunc("POST /jobs", startJob)
	// With a selected mirror, old helpers must reject the job instead of silently
	// ignoring the preset and downloading from the default source.
	mux.HandleFunc("POST /jobs/with-sources", startJob)

	mux.HandleFunc("GET /jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		job, ok := s.Get(r.PathValue("id"))
		if !ok {
			writeJSON(w, 404, map[string]any{"error": "작업이 없습니다"})
			return
		}
		writeJSON(w, 200, job)
	})

	mux.HandleFunc("POST /jobs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		if !s.Cancel(r.PathValue("id")) {
			writeJSON(w, 404, map[string]any{"error": "작업이 없습니다"})
			return
		}
		// 스냅샷을 함께 보낸다: 200은 취소 요청을 받았다는 뜻일 뿐이며 작업이 이미 종료 상태면 상태는 안 바뀐다.
		// 호출 측은 state로 실제 결과를 판단하며 ok를 「멈춤」으로 보면 안 된다.
		resp := map[string]any{"ok": true}
		if job, ok := s.Get(r.PathValue("id")); ok {
			resp["job"] = job
		}
		writeJSON(w, 200, resp)
	})

	// ── 방화벽 임시 허용(ACME HTTP-01/TLS-ALPN-01용)──
	// 80/443만 허용하며 원래 허용이 없던 경우에만 추가. lease를 반환하고 쓰고 나면 주 프로그램이 철회하며,
	// hostd 재시작/만료 때도 정리한다.
	mux.HandleFunc("GET /firewall/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, s.fw.status())
	})

	mux.HandleFunc("POST /firewall/lease", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Port       int `json:"port"`
			TTLSeconds int `json:"ttl_seconds"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&req); err != nil {
			writeJSON(w, 400, map[string]any{"error": "요청 본문이 올바른 JSON이 아님"})
			return
		}
		ttl := time.Duration(req.TTLSeconds) * time.Second
		if ttl <= 0 {
			ttl = 10 * time.Minute
		}
		id, changed, err := s.fw.open(r.Context(), req.Port, ttl)
		if err != nil {
			writeJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "lease_id": id, "changed": changed})
	})

	mux.HandleFunc("POST /firewall/release", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			LeaseID string `json:"lease_id"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&req); err != nil {
			writeJSON(w, 400, map[string]any{"error": "요청 본문이 올바른 JSON이 아님"})
			return
		}
		if err := s.fw.release(r.Context(), req.LeaseID); err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	})

	return mux
}

// Listen은 Unix socket을 만들고 권한을 설정한다(소유자/그룹만 읽기·쓰기, 로컬의 다른 사용자가 설치를 일으키지 못하게).
func Listen(socketPath string, mode os.FileMode, group string) (net.Listener, error) {
	_ = os.Remove(socketPath)
	if err := os.MkdirAll(filepath.Dir(socketPath), 0o755); err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socketPath, mode); err != nil {
		ln.Close()
		return nil, err
	}
	if group != "" {
		if g, err := lookupGID(group); err == nil {
			if err := os.Chown(socketPath, 0, g); err != nil {
				ln.Close()
				return nil, err
			}
		} else {
			ln.Close()
			return nil, fmt.Errorf("소속 그룹 %q을(를) 찾을 수 없음: %w", group, err)
		}
	}
	return ln, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// lookupGID는 그룹 이름을 gid로 바꾼다.
func lookupGID(name string) (int, error) {
	g, err := user.LookupGroup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(g.Gid)
}
