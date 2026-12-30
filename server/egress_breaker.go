package server

// 「대상 연속 도달 불가」 차단기(v0.12.18).
//
// 배경: 실제 작업 #73(hlrencai.com)에서 대상이 테스트 장비의 출구 IP를 차단한 뒤 모든 요청이
// TCP 연결 단계에서 실패했는데, 엔진은 계속 디스패치/재시도해 40분에 입력 token 1850만을 태우고
// 새 산출이 전혀 없었다. worker의 「실행 중 교정」은 권고만 할 뿐 손실을 못 막는다.
//
// 이 차단기는 결정론 관측: 작업의 도구 활동에서 「네트워크 의미가 있는 도구 호출」의 실패/성공을 센다.
// 최근 15분에 연결 실패 ≥10회, 간격 ≥5분, 성공 요청이 하나도 없으면 → 작업 자동 일시 중지
// (산출은 모두 보존, 언제든 재개). 실패 ≥5회면 먼저 error 활동 안내를 씀.
// 「연결 단계 실패」만 센다. 대상의 4xx/5xx는 안 침 — 출구가 통한다는 뜻이기 때문.

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/chu0119/pojun/db"
)

const (
	egressFailWindow     = 15 * time.Minute
	egressWarnAt         = 5
	egressPauseAt        = 10
	egressPauseMinSpan   = 5 * time.Minute
	egressWarnThrottle   = 15 * time.Minute
	egressToolInputCap   = 256
	egressTaskStateCap   = 512
	egressInputDetailCap = 4 << 10
)

// egressNetTools는 이름 자체가 대상을 건드리는 도구(호출 성공=출구 사용 가능).
var egressNetTools = map[string]bool{
	"http_request": true, "http_probe": true, "scan_with_nuclei": true,
	"api_contract": true, "diff_responses": true, "session_login": true,
	"js_audit": true, "api_fuzz": true, "validate_finding": true,
	"validate_oob": true, "authz_matrix": true, "jwt_probe": true,
	"cors_probe": true, "graphql_probe": true, "upload_probe": true,
	"webshell_exec": true, "webshell_deploy": true, "lateral_move": true,
	"oob_poll": true, "oob_register": true,
}

// egressShellTools의 명령 텍스트에 이 token이 나타나면 네트워크 시도로 본다.
var egressShellMarkers = []string{
	"curl", "wget", "http://", "https://", "nmap", "masscan", "nuclei", "ffuf",
	"gobuster", "dirsearch", "httpx", "sqlmap", "hydra", "netcat", "nc ",
	"telnet", "ssh ", "dig ", "nslookup", "ping ", "openssl s_client",
}

var connectFailMarkers = []string{
	"connection timed out", "connect: connection refused", "connection refused",
	"dial tcp", "i/o timeout", "no route to host", "network is unreachable",
	"failed to connect", "couldn't connect", "connection reset by peer",
	"tls handshake timeout", "operation timed out", "timeout was reached",
	"curl: (28)", "curl: (7)", "curl: (35)",
}

var (
	reDialHost = regexp.MustCompile(`(?i)dial tcp (\[[^\]]+\]|[a-z0-9._-]+):`)
	reConnHost = regexp.MustCompile(`(?i)connect to ([a-z0-9._-]+)(?::|\s+port)`)
	reURLHost  = regexp.MustCompile(`(?i)https?://([^/:?#\s]+)`)
	reIPv4     = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
)

type egressState struct {
	toolInputs  map[string]string
	fails       []time.Time
	hosts       map[string]int
	firstFail   time.Time
	lastSuccess time.Time
	warnedAt    time.Time
	paused      bool
}

type egressBreaker struct {
	mu    sync.Mutex
	tasks map[string]*egressState
	now   func() time.Time
}

func newEgressBreaker() *egressBreaker {
	return &egressBreaker{tasks: map[string]*egressState{}, now: time.Now}
}

// observe는 활동 하나를 소비. kind=tool_use는 입력만 기록(tool_result가 명령을 연관시키도록).
// kind=tool_result에서야 성공/실패 판정. 추가로 써야 할 활동과 작업 일시 중지 여부를 반환.
func (b *egressBreaker) observe(taskID string, a db.Activity) (warn *db.Activity, pause bool) {
	if b == nil || taskID == "" {
		return nil, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.now == nil {
		b.now = time.Now
	}
	st := b.tasks[taskID]
	if st == nil {
		if len(b.tasks) >= egressTaskStateCap {
			for k := range b.tasks {
				delete(b.tasks, k)
				break
			}
		}
		st = &egressState{toolInputs: map[string]string{}, hosts: map[string]int{}}
		b.tasks[taskID] = st
	}
	switch a.Kind {
	case "tool_use":
		if a.ToolUseID == "" {
			return nil, false
		}
		in := a.Detail
		if len(in) > egressInputDetailCap {
			in = in[:egressInputDetailCap]
		}
		if len(st.toolInputs) >= egressToolInputCap {
			for k := range st.toolInputs {
				delete(st.toolInputs, k)
				break
			}
		}
		st.toolInputs[a.ToolUseID] = in
		return nil, false
	case "tool_result":
	default:
		return nil, false
	}
	input := st.toolInputs[a.ToolUseID]
	delete(st.toolInputs, a.ToolUseID)
	if !isEgressTool(a.Tool, input) {
		return nil, false
	}
	now := b.now()
	if !a.IsError {
		st.lastSuccess = now
		st.fails = st.fails[:0]
		st.hosts = map[string]int{}
		st.firstFail = time.Time{}
		st.paused = false // 성공 요청은 차단 일시 중지를 해제(내부판 v0.12.69 장점, 6차 A10): 안 지우면 이 프로세스에서 이 작업은 다시는 차단되지 않음
		return nil, false
	}
	if !looksLikeConnectFailure(a.Detail) {
		return nil, false
	}
	// 실패: 창 안의 샘플만 유지. 도구 결과 하나에 반복/작업 로그 전체가 있을 수 있어 줄 단위로
	// 연결 실패 횟수를 센다(아니면 「Bash 하나에서 curl 15번 반복」이 1번으로만 센다).
	units := connectFailureUnits(a.Detail)
	cut := now.Add(-egressFailWindow)
	kept := st.fails[:0]
	for _, ts := range st.fails {
		if ts.After(cut) {
			kept = append(kept, ts)
		}
	}
	st.fails = kept
	for i := 0; i < units; i++ {
		st.fails = append(st.fails, now)
	}
	if st.firstFail.IsZero() {
		st.firstFail = now
	}
	if host := extractHost(a.Detail, input); host != "" {
		st.hosts[host]++
	} else {
		st.hosts["알 수 없는 호스트"]++
	}
	n := len(st.fails)
	if n >= egressWarnAt && (st.warnedAt.IsZero() || now.Sub(st.warnedAt) >= egressWarnThrottle) {
		st.warnedAt = now
		w := db.Activity{Worker: "system", Kind: "error", IsError: true,
			Summary: fmt.Sprintf("대상이 연속으로 도달 불가: 최근 %d분간 연결 실패 %d회(%s), 성공한 요청이 전혀 없음. 범위 내 다른 자산을 먼저 처리할 수 있음; 성공 요청이 계속 없어 %d회에 도달하면 작업을 일시 중지하고 5/15/30/60/120분 백오프로 자동 재시도.",
				int(egressFailWindow.Minutes()), n, topHosts(st.hosts, 3), egressPauseAt)}
		warn = &w
	}
	span := now.Sub(st.firstFail)
	noRecentSuccess := st.lastSuccess.IsZero() || now.Sub(st.lastSuccess) >= egressFailWindow
	// 결과 하나에 문턱 이상의 연결 실패가 있으면(전형: Bash 하나가 curl 15번 반복이 모두 타임아웃)
	// 간격을 기다리지 않는다 — 이미 우연한 흔들림이 아니다.
	bulk := units >= egressPauseAt
	if !st.paused && n >= egressPauseAt && (span >= egressPauseMinSpan || bulk) && noRecentSuccess {
		st.paused = true
		pause = true
	}
	return warn, pause
}

// isEgressTool은 이번 호출이 대상을 치는지 판단: 이름이 네트워크 도구이거나 shell 명령 텍스트에 네트워크 의미.
func isEgressTool(tool, input string) bool {
	if egressNetTools[strings.TrimSpace(tool)] {
		return true
	}
	switch tool {
	case "Bash", "job_start", "shell_send", "shell_open":
		s := strings.ToLower(input)
		for _, m := range egressShellMarkers {
			if strings.Contains(s, m) {
				return true
			}
		}
	}
	return false
}

func looksLikeConnectFailure(detail string) bool {
	s := strings.ToLower(detail)
	for _, m := range connectFailMarkers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// connectFailureUnits는 도구 출력에서 연결 실패가 나타난 줄 수를 센다(상한 32).
// 도구 결과는 스크립트/작업의 로그 전체일 수 있어 호출 하나에 실패 시도가 여러 번 있을 수 있다.
func connectFailureUnits(detail string) int {
	n := 0
	for _, line := range strings.Split(detail, "\n") {
		if looksLikeConnectFailure(line) {
			n++
			if n >= 32 {
				return n
			}
		}
	}
	if n == 0 {
		return 1
	}
	return n
}

func extractHost(detail, input string) string {
	for _, re := range []*regexp.Regexp{reDialHost, reConnHost, reURLHost} {
		if m := re.FindStringSubmatch(detail); len(m) > 1 {
			return strings.Trim(m[1], "[]")
		}
	}
	for _, re := range []*regexp.Regexp{reURLHost, reDialHost, reConnHost} {
		if m := re.FindStringSubmatch(input); len(m) > 1 {
			return strings.Trim(m[1], "[]")
		}
	}
	if m := reIPv4.FindString(input); m != "" {
		return m
	}
	return ""
}

func topHosts(hosts map[string]int, n int) string {
	type kv struct {
		h string
		c int
	}
	all := make([]kv, 0, len(hosts))
	for h, c := range hosts {
		all = append(all, kv{h, c})
	}
	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			if all[j].c > all[i].c {
				all[i], all[j] = all[j], all[i]
			}
		}
	}
	if len(all) > n {
		all = all[:n]
	}
	parts := make([]string, 0, len(all))
	for _, x := range all {
		parts = append(parts, fmt.Sprintf("%s×%d", x.h, x.c))
	}
	return strings.Join(parts, "、")
}

// forget은 작업 종료/삭제 때 메모리 상태를 지움.
func (b *egressBreaker) forget(taskID string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	delete(b.tasks, taskID)
	b.mu.Unlock()
}
