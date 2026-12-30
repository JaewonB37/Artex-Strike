package server

// 작업 출구 영수증(issue #39): 작업의 Agent bundle을 만들 때 worker/planner/mainagent에
// 실제 주입한 출구 설정을 읽기 전용 스냅샷으로 만들어 tasks.egress_snapshot에 영속화하고
// GET /api/tasks/{id}/egress로 노출.
//
// 설계 경계(하드 제약):
//   - 순수 읽기: 수집은 agentsForTask가 이미 계산한 ProxyAddr()/ProxyCACert() 반환 값 세 번을 재사용하며
//     ProxyAddr를 추가 호출하지 않음(round_robin/random 풀 커서를 진행시켜 세 역할의 출구 배분이 바뀜).
//     추가 부작용은 UPDATE 한 번뿐.
//   - 자격 증명 평문 0: 주소를 DB에 쓰기 전 구조화 마스킹(scheme/host/port만 유지,
//     userinfo는 버리고 has_auth 불리언만). 해석 실패 시 원문을 되돌리지 않음.
//   - 거짓 없음: 캡처가 켜지면 Agent 출구는 로컬 MITM 주소뿐이고 실제 상위는 MITM이 요청마다
//     대상 host로 선택하므로 구성 시점에는 실제 출구 IP를 알 수 없음 — 영수증은 상위 정책만 선언.
//   - UA는 단일 값이 아님: 실행면별로 「플랫폼 고정 / 런타임 기본 / 도구 자체」 세 기본과
//     덮어쓰기 입구를 나열하며 대상 쪽이 실제 받는 User-Agent를 대표하지 않음을 명시.

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/agent"
)

// 출구 유형 열거. Manager.ProxyAddr()의 분기와 1:1 대응.
const (
	egressKindRecordingProxy   = "recording_proxy"   // 트래픽 캡처 켬: 로컬 기록 프록시(MITM)
	egressKindProxyPool        = "proxy_pool"        // 캡처 끔: 프록시 풀이 고른 상위 주입
	egressKindGlobalProxy      = "global_proxy"      // 캡처 끔: 전역 출구 프록시 주입
	egressKindTransparentProxy = "transparent_proxy" // 캡처 끔: 투명 프록시가 전달하는 로컬 SOCKS5 주입(맨 socket은 iptables로 강제 가로챔)
	egressKindDirect           = "direct"            // 프록시 없음: 실제 IP 직접 연결
	egressKindStrictBlock      = "strict_block"      // 엄격 출구 보초: 요청은 반드시 실패하며 직접 연결로 절대 폴백 안 함
)

const taskEgressSchemaVersion = 1

// TaskEgressSnapshot은 tasks.egress_snapshot의 JSON 형태. 필드는 추가만 하고 변경 안 함.
// 읽는 쪽은 schema_version으로 관대하게 읽음. 주소 필드는 모두 마스킹됨.
type TaskEgressSnapshot struct {
	SchemaVersion int                 `json:"schema_version"`
	Source        string              `json:"source"` // task_agent_build
	CapturedAt    string              `json:"captured_at"`
	BuildVersion  string              `json:"build_version,omitempty"`
	Capture       TaskEgressCapture   `json:"capture"`
	StrictEgress  bool                `json:"strict_egress"`
	Pool          TaskEgressPool      `json:"pool"`
	Upstream      *TaskEgressUpstream `json:"upstream,omitempty"` // 캡처 켬일 때만: MITM 상위 정책
	Egress        TaskEgressRoute     `json:"egress"`             // worker의 실제 출구(주 표시 값)
	Roles         []TaskEgressRole    `json:"roles"`              // 세 Agent 각각의 주입 값
	RolesUniform  bool                `json:"roles_uniform"`
	Observed      TaskEgressObserved  `json:"observed"` // 실제 출구 IP는 구성 시점에 얻을 수 없음
	Platform      TaskEgressPlatform  `json:"platform_surfaces"`
	UA            TaskEgressUA        `json:"ua"`
}

// TaskEgressPlatform은 세 역할 bundle 밖의 우회 실행면을 선언: 이들의 출구는
// **호출할 때마다** Manager.ProxyAddr()를 다시 해석하므로(구성 때 굽지 않음)
// roles의 값과 다를 수 있음(구성 후 운영자가 풀/전역 프록시/캡처 스위치를 바꾼 경우 등). 영수증은
// 이를 덮는다고 거짓말하지 않고 「같은 판정 트리, 실시간 값」만 설명.
type TaskEgressPlatform struct {
	Surfaces []TaskEgressPlatformSurface `json:"surfaces"`
	Note     string                      `json:"note"`
}

type TaskEgressPlatformSurface struct {
	ID       string   `json:"id"`
	Scope    string   `json:"scope"`  // platform / external
	Egress   string   `json:"egress"` // live_proxy_addr: 호출마다 실시간 해석. 고정 기록 프록시 등
	Override []string `json:"override,omitempty"`
	Note     string   `json:"note,omitempty"`
}

type TaskEgressCapture struct {
	Enabled   bool   `json:"enabled"`   // settings.traffic_capture(구성 시점)
	Injected  bool   `json:"injected"`  // 세 Agent에 실제로 기록 프록시 주소가 주입됨(traffic 하위 시스템 존재)
	Effective bool   `json:"effective"` // 기록 프록시가 정말 리슨 중(traffic.Running())
	CAPresent bool   `json:"ca_present"`
	Note      string `json:"note,omitempty"`
}

type TaskEgressPool struct {
	Configured bool   `json:"configured"`
	Available  int    `json:"available"` // 구성 때 차단되지 않은 항목 수
	Strategy   string `json:"strategy,omitempty"`
}

// TaskEgressEndpoint는 마스킹한 프록시 엔드포인트: scheme/host/port만 유지, userinfo는
// 해석 후 즉시 버림. ParseOK=false면 주소 해석 불가(나쁜 프록시는 반드시 실패하며
// 「직접 연결」과 혼동하면 안 됨). Address는 표시 전용이며 마스킹한 필드로 다시 합성.
type TaskEgressEndpoint struct {
	Scheme  string `json:"scheme,omitempty"`
	Host    string `json:"host,omitempty"`
	Port    string `json:"port,omitempty"`
	Address string `json:"address,omitempty"`
	HasAuth bool   `json:"has_auth"`
	ParseOK bool   `json:"parse_ok"`
}

type TaskEgressUpstream struct {
	Kind string `json:"kind"`
	TaskEgressEndpoint
	Note string `json:"note,omitempty"`
}

type TaskEgressRoute struct {
	Kind string `json:"kind"`
	TaskEgressEndpoint
}

// TaskEgressObserved는 「구성 시점에는 얻을 수 없음」이라는 사실을 조용히 생략하지 않고 명시:
// 캡처 켬이면 Agent는 로컬 MITM에만 연결하고 실제 출구 IP는 MITM이 요청마다 선택해 구성 때
// 관측 불가. 실제 IP 수준 대조는 exchanges.task_id(#25)를 기다려야 함.
type TaskEgressObserved struct {
	Known  bool   `json:"known"`
	Reason string `json:"reason,omitempty"`
}

type TaskEgressRole struct {
	Role string `json:"role"` // worker / planner / mainagent
	TaskEgressRoute
}

type TaskEgressUA struct {
	TaskLevelOverride string                `json:"task_level_override"` // none: 작업 수준/전역 모두 대상 UA 설정 없음
	Observation       string                `json:"observation"`         // declaration_only: 실측이 아닌 선언
	Surfaces          []TaskEgressUASurface `json:"surfaces"`
	Note              string                `json:"note"`
}

type TaskEgressUASurface struct {
	ID       string   `json:"id"`
	Scope    string   `json:"scope"` // native / shell / platform / external
	Class    string   `json:"class"` // platform_fixed / runtime_default / tool_own
	Value    string   `json:"value,omitempty"`
	Note     string   `json:"note,omitempty"`
	Override []string `json:"override,omitempty"`
}

// taskEgressInput은 스냅샷 구성에 필요한 모든 읽기 전용 입력. 모든 값은 agentsForTask
// 조립 때 읽음. CapturedAt은 호출 측이 주입해 테스트가 시간을 고정하기 쉽게.
type taskEgressInput struct {
	CapturedAt           time.Time
	BuildVersion         string
	CaptureEnabled       bool
	CaptureInjected      bool // ProxyAddr가 기록 프록시 주소를 반환(traffic 존재하고 스위치 켬)
	CaptureEffective     bool // 기록 프록시가 리슨 중(traffic.Running())
	CAPresent            bool
	StrictEgress         bool
	DirectRecordFallback bool
	PoolConfigured       bool
	PoolAvailable        int
	PoolStrategy         string
	GlobalProxy          string            // 영속 설정 값(캡처 끔이면 Agent가 바로 주입)
	TransparentProxy     string            // 투명 프록시 전달이 켜져 준비됐을 때 Agent가 주입하는 로컬 SOCKS5 주소
	MITMUpstream         string            // 캡처 켬일 때 MITM이 실제 가진 상위(Traffic.UpstreamProxy)
	Roles                map[string]string // role → 실제 주입한 프록시 원본 값(이 함수 스택 안에서만 사용)
}

// buildTaskEgressSnapshot은 순수 함수: 설정 스냅샷 → 영수증 필드. 주소는 route를 만들 때
// 즉시 마스킹하며 원본 값은 반환 값에 안 들어감.
func buildTaskEgressSnapshot(in taskEgressInput) TaskEgressSnapshot {
	snap := TaskEgressSnapshot{
		SchemaVersion: taskEgressSchemaVersion,
		Source:        "task_agent_build",
		CapturedAt:    in.CapturedAt.UTC().Format(time.RFC3339),
		BuildVersion:  in.BuildVersion,
		Capture: TaskEgressCapture{
			Enabled:   in.CaptureEnabled,
			Injected:  in.CaptureInjected,
			Effective: in.CaptureEffective,
			CAPresent: in.CAPresent,
			Note:      egressCaptureNote(in),
		},
		StrictEgress: in.StrictEgress,
		Pool: TaskEgressPool{
			Configured: in.PoolConfigured,
			Available:  in.PoolAvailable,
			Strategy:   in.PoolStrategy,
		},
		UA:       taskEgressUA(),
		Platform: taskEgressPlatform(),
		Observed: TaskEgressObserved{
			Known:  false,
			Reason: "not_observable_at_capture",
		},
	}
	for _, role := range []string{"worker", "planner", "mainagent"} {
		snap.Roles = append(snap.Roles, TaskEgressRole{
			Role:            role,
			TaskEgressRoute: classifyEgressRoute(in.Roles[role], in),
		})
	}
	snap.Egress = snap.Roles[0].TaskEgressRoute // worker가 대상 트래픽의 주 실행면
	snap.RolesUniform = egressRolesUniform(snap.Roles)
	snap.Upstream = buildTaskEgressUpstream(in)
	return snap
}

func classifyEgressRoute(raw string, in taskEgressInput) TaskEgressRoute {
	// 주입된 것은 기록 프록시 주소(Manager.ProxyAddr의 캡처 켬 분기). 여기서는 「리슨 중인지」가 아니라
	// 「주입했는지」를 봄: 리슨 실패 때도 Agent는 이 주소를 가지며
	// 영수증은 recording_proxy를 사실대로 보여주고 capture.effective가 녹화 안 됨을 설명.
	if in.CaptureInjected {
		return newEgressRoute(egressKindRecordingProxy, raw)
	}
	if strings.TrimSpace(raw) == "" {
		return TaskEgressRoute{Kind: egressKindDirect, TaskEgressEndpoint: TaskEgressEndpoint{ParseOK: true}}
	}
	if raw == strictEgressBlockProxy {
		return TaskEgressRoute{Kind: egressKindStrictBlock, TaskEgressEndpoint: TaskEgressEndpoint{ParseOK: true}}
	}
	// 투명 프록시 전달 켬(그리고 캡처 끔)이면 ProxyAddr는 로컬 SOCKS5 주소를 반환: Manager.ProxyAddr의
	// 투명 분기와 일치하도록 풀/전역 판정보다 먼저(아니면 proxy_pool로 오표시).
	if in.TransparentProxy != "" && raw == in.TransparentProxy {
		return newEgressRoute(egressKindTransparentProxy, raw)
	}
	// Manager.ProxyAddr(server/manager.go)의 분기 순서와 일치 유지: 캡처 끔이면
	// 먼저 풀(traffic 사용 가능하고 풀에 차단 안 된 항목), 다음 엄격 보초/전역 프록시, 마지막 직접 연결.
	// 풀 사용 가능 수 >0이면 이번 호출은 풀 분기를 탄 것.
	if in.PoolConfigured && in.PoolAvailable > 0 {
		return newEgressRoute(egressKindProxyPool, raw)
	}
	if strings.TrimSpace(in.GlobalProxy) != "" {
		return newEgressRoute(egressKindGlobalProxy, raw)
	}
	// 대비: 주소가 있는데 보초도 전역 프록시도 아님 — 그래도 풀 출구로 기록(사실을 삼키지 않음).
	return newEgressRoute(egressKindProxyPool, raw)
}

func newEgressRoute(kind, raw string) TaskEgressRoute {
	return TaskEgressRoute{Kind: kind, TaskEgressEndpoint: redactEgressProxy(raw)}
}

func egressRolesUniform(roles []TaskEgressRole) bool {
	if len(roles) < 2 {
		return true
	}
	first := roles[0].TaskEgressRoute
	for _, r := range roles[1:] {
		if r.Kind != first.Kind || r.Scheme != first.Scheme || r.Host != first.Host ||
			r.Port != first.Port || r.HasAuth != first.HasAuth || r.ParseOK != first.ParseOK {
			return false
		}
	}
	return true
}

// egressCaptureNote는 capture의 경계를 설명: 유효하다고 「모든 트래픽이 녹화됨」은 아님.
// MITM은 가로채기 실패한 host를 투명 터널로 통과(fail-open, traffic/traffic.go의
// pass 주석 참조)하며 이 host는 녹화되지 않음.
func egressCaptureNote(in taskEgressInput) string {
	switch {
	case !in.CaptureEnabled:
		return ""
	case in.CaptureInjected && !in.CaptureEffective:
		return "기록 프록시 주소가 Agent에 주입되었으나 리스닝이 준비되지 않음(포트 점유 또는 시작 실패), 대상 트래픽이 실제로는 기록되지 않습니다."
	case in.CaptureEffective:
		return "기록 프록시 리스닝 정상. MITM 가로채기가 실패한 host는 투명 터널(fail-open)로 통과되며 기록되지 않으므로, 모든 대상 트래픽이 기록되는 것은 아닙니다."
	default:
		return "설정은 켜졌으나 기록 프록시를 쓸 수 없어 실제로는 기록되지 않습니다."
	}
}

// buildTaskEgressUpstream은 「MITM이 어떤 정책으로 상위를 고를지」만 설명하며 실제 출구 IP가 아님.
// 판정 순서는 traffic의 상위 훅과 일치: 풀 → 엄격 출구 대비 → 전역 프록시 → 직접 연결
// （traffic/traffic.go의 SetUpstreamProxy 콜백).
func buildTaskEgressUpstream(in taskEgressInput) *TaskEgressUpstream {
	if !in.CaptureInjected {
		return nil
	}
	up := &TaskEgressUpstream{Kind: egressKindDirect, TaskEgressEndpoint: TaskEgressEndpoint{ParseOK: true}}
	switch {
	case in.PoolConfigured && in.PoolAvailable > 0:
		up.Kind = egressKindProxyPool
		up.Note = "기록 프록시의 상류: 프록시 풀(대상 host별로 요청마다 선택; 구축 시점에는 실제 출구 IP를 알 수 없음)"
	case in.PoolConfigured:
		if in.DirectRecordFallback {
			up.Kind = egressKindDirect
			up.Note = "기록 프록시의 상류: 직접 연결이지만 여전히 기록(운영이 명시적으로 켬; 기록 여부는 여전히 MITM이 그 host를 성공적으로 가로챘는지에 달림)"
		} else {
			up.Kind = egressKindStrictBlock
			up.Note = "기록 프록시의 상류: 프록시 풀 전부 차단(엄격 출구 여부와 무관), 대상 요청이 빠르게 실패함(직접 연결로 되돌리지 않음, 실제 IP 비노출)"
		}
	case strings.TrimSpace(in.MITMUpstream) != "":
		up.Kind = egressKindGlobalProxy
		up.TaskEgressEndpoint = redactEgressProxy(in.MITMUpstream)
		up.Note = "기록 프록시의 상류: 전역 출구 프록시"
	default:
		up.Note = "기록 프록시의 상류: 직접 연결(플랫폼 실제 IP; MITM 가로채기가 실패한 host는 투명 터널로 통과되어 기록 안 됨)"
	}
	return up
}

// redactEgressProxy는 프록시 주소를 scheme/host/port + has_auth로 구조화.
// 사용자 이름/비밀번호/경로/쿼리/프래그먼트는 모두 버리고 표시 문자열은 마스킹한 필드로 다시 합성.
// 해석 실패면 ParseOK=false인 빈 엔드포인트를 반환하며 원문을 절대 되돌리지 않음.
// maskProxy/maskProxyURL을 재사용하면 안 됨: 해석 실패 때 원본 문자열을 반환하고 후자는 사용자 이름을 남겨
// issue #39의 「사용자 이름과 비밀번호는 반드시 가림」을 못 맞춤.
func redactEgressProxy(raw string) TaskEgressEndpoint {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return TaskEgressEndpoint{ParseOK: true}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return TaskEgressEndpoint{}
	}
	ep := TaskEgressEndpoint{
		Scheme:  u.Scheme,
		Host:    u.Hostname(),
		Port:    u.Port(),
		HasAuth: u.User != nil && u.User.String() != "",
		ParseOK: true,
	}
	// 구조화 필드로만 표시 문자열을 재구성. raw의 path/query/fragment는 관여하지 않음.
	host := ep.Host
	if strings.Contains(host, ":") { // IPv6 literal
		host = "[" + host + "]"
	}
	ep.Address = ep.Scheme + "://" + host
	if ep.Port != "" {
		ep.Address += ":" + ep.Port
	}
	return ep
}

// taskEgressPlatform은 세 역할 bundle 밖의 우회 실행면을 나열. 구성 때 주입한 프록시를 안 타고
// 호출마다 Manager.ProxyAddr()를 다시 해석하므로 영수증의
// roles가 이를 대표하지 않음. 여기서는 「실시간 값」을 사실대로 선언하고 구성 시점 스냅샷 값은 안 줌.
func taskEgressPlatform() TaskEgressPlatform {
	return TaskEgressPlatform{
		Note: "다음 실행 면은 Agent bundle 안에 없으며, 출구는 호출할 때마다 Manager.ProxyAddr()로 실시간 해석됩니다(같은 판정 트리). 따라서 이 회신에 기록된 구축 시점 값과 다를 수 있으며, 단일 도구 파라미터로 덮일 수도 있습니다.",
		Surfaces: []TaskEgressPlatformSurface{
			{ID: "custom_http_tool", Scope: "platform", Egress: "live_proxy_addr", Override: []string{"proxy", "use_recording_proxy"},
				Note: "사용자 정의 HTTP 도구: 기본적으로 플랫폼 출구를 거침(실시간 ProxyAddr), proxy로 상류를 지정하거나 use_recording_proxy로 기록 프록시를 강제할 수 있음"},
			{ID: "auth_check", Scope: "platform", Egress: "live_proxy_addr",
				Note: "작업 로그인 자체 점검: 호출할 때마다 실시간으로 ProxyAddr + CA를 가져옴"},
			{ID: "enrich", Scope: "platform", Egress: "live_proxy_addr",
				Note: "자산 자동 완성: 클라이언트가 proxy() 콜백으로 요청마다 실시간 값을 가져옴"},
			{ID: "chat_agent", Scope: "external", Egress: "live_proxy_addr",
				Note: "대화 Agent: 구축 시 ProxyAddr을 한 번 가져오고, 설정 변경 후 재구축"},
		},
	}
}

// taskEgressUA는 「기본 UA와 덮어쓰기 입구」의 선언 표. 값이 비면 런타임이 정하며
// 정적으로 확정 불가(curl/<version> 등). 어느 항목도 대상 쪽이 실제 받는 헤더를 대표하지 않음.
func taskEgressUA() TaskEgressUA {
	chrome := agent.DefaultTargetUserAgent
	return TaskEgressUA{
		TaskLevelOverride: "none",
		Observation:       "declaration_only",
		Note:              "플랫폼 기본값과 덮어쓰기 진입점만 선언; 단일 도구 호출로 덮을 수 있으며, 대상 측이 실제로 받는 User-Agent는 트래픽 기록을 기준으로 함. 작업 단위와 전역 모두 대상 UA 설정 항목이 없음.",
		Surfaces: []TaskEgressUASurface{
			{ID: "http_request", Scope: "native", Class: "platform_fixed", Value: chrome, Override: []string{"user_agent", "headers"}},
			{ID: "session_login", Scope: "native", Class: "platform_fixed", Value: chrome, Override: []string{"header"}},
			{ID: "js_audit", Scope: "native", Class: "platform_fixed", Value: chrome, Override: []string{"user_agent"}},
			{ID: "poc_scaffold", Scope: "native", Class: "platform_fixed", Value: chrome, Note: "스크립트 내부에 고정, 덮어쓰기 진입점 없음"},
			{ID: "http_probe", Scope: "native", Class: "runtime_default", Note: "curl/<실행 이미지 버전>", Override: []string{"user_agent"}},
			{ID: "api_contract", Scope: "native", Class: "runtime_default", Note: "curl/<실행 이미지 버전>", Override: []string{"user_agent"}},
			{ID: "diff_responses", Scope: "native", Class: "runtime_default", Note: "curl/<실행 이미지 버전>", Override: []string{"user_agent", "header_a", "header_b"}},
			{ID: "scan_with_nuclei", Scope: "native", Class: "tool_own", Note: "nuclei 자체 기본 UA, 플랫폼이 덮지 않음"},
			{ID: "web_fetch", Scope: "native", Class: "tool_own", Value: "norma/0.4", Note: "SDK 고정값, 플랫폼에서 설정 불가"},
			{ID: "bash_curl", Scope: "shell", Class: "runtime_default", Note: "curl/<실행 이미지 버전>"},
			{ID: "custom_http_tool", Scope: "platform", Class: "runtime_default", Note: "Go-http-client/1.1(HTTP/2일 때 2.0)", Override: []string{"headers"}},
			{ID: "auth_check", Scope: "platform", Class: "runtime_default", Note: "Go-http-client/1.1", Override: []string{"headers"}},
			{ID: "enrich", Scope: "platform", Class: "platform_fixed", Value: chrome, Note: "자산 자동 완성(백그라운드)"},
			{ID: "browser_mcp", Scope: "external", Class: "tool_own", Note: "Playwright가 결정; 기본 비활성"},
		},
	}
}

// captureTaskEgress는 Agent bundle 조립 완료 때 스냅샷을 구성. 조립 중 이미 일어난 사실
// （실제 주입 값 세 번 + 현재 출구 정책)만 읽고 추가 네트워크나 풀 작업을 하지 않음.
func (s *Server) captureTaskEgress(workerProxy, workerCA, plannerProxy, plannerCA, mainProxy, mainCA string) *TaskEgressSnapshot {
	if s == nil || s.m == nil {
		return nil
	}
	captureEnabled := s.m.TrafficEnabled()
	in := taskEgressInput{
		CapturedAt:     time.Now(),
		BuildVersion:   BuildVersion,
		CaptureEnabled: captureEnabled,
		CAPresent:      workerCA != "" || plannerCA != "" || mainCA != "",
		GlobalProxy:    s.m.GlobalProxy(),
		Roles: map[string]string{
			"worker":    workerProxy,
			"planner":   plannerProxy,
			"mainagent": mainProxy,
		},
	}
	if s.m.traffic != nil {
		in.CaptureInjected = captureEnabled
		// Start가 반환하지 않았을(리슨 서비스 중) 때만 「녹화 적용」으로 침. 포트 점유 등
		// 시작 실패는 Start가 즉시 반환할 뿐이며 UI가 「녹화 중」이라 거짓말하면 안 됨.
		in.CaptureEffective = captureEnabled && s.m.traffic.Running()
		in.StrictEgress = s.m.traffic.StrictEgress()
		in.DirectRecordFallback = s.m.traffic.DirectRecordFallback()
		in.PoolConfigured = s.m.traffic.ProxyPoolConfigured()
		in.PoolAvailable = s.m.traffic.ProxyPoolAvailable()
		in.PoolStrategy = s.m.traffic.ProxyPoolStrategy()
		// MITM이 실제 가진 상위를 기준으로: 시작 때 검증에서 거부된 전역 프록시는
		// traffic.upstream에 저장된 적이 없어 영속 설정을 읽으면 「직접 연결」을 「전역 프록시」로 잘못 알림.
		in.MITMUpstream = s.m.traffic.UpstreamProxy()
	}
	if s.m.transparent != nil && s.m.transparent.Running() {
		in.TransparentProxy = s.m.transparent.Socks5URL()
	}
	snap := buildTaskEgressSnapshot(in)
	return &snap
}

// persistTaskEgress는 구성 시점 스냅샷을 tasks 행에 씀. taskAgentMu를 푼 뒤에 호출해야 함:
// 쓰기 실패는 로그만 남기며 조립을 막지 않고 작업 실행에 영향 없음.
func (s *Server) persistTaskEgress(t *Task, snap *TaskEgressSnapshot) {
	if s == nil || s.m == nil || s.m.pg == nil || t == nil || snap == nil {
		return
	}
	id, err := strconv.ParseInt(t.ID, 10, 64)
	if err != nil {
		return
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		log.Printf("[egress] task %s 스냅샷 직렬화 실패: %v", t.ID, err)
		return
	}
	if err := s.m.pg.SetTaskEgressSnapshot(id, raw); err != nil {
		log.Printf("[egress] task %s 스냅샷 DB 기록 실패: %v", t.ID, err)
	}
}

// taskEgress는 읽기 전용 엔드포인트: GET /api/tasks/{id}/egress.
//
//	404 = 작업 없음 / 삭제됨 / 보관됨(GET /api/tasks/{id}와 같은 의미)
//	200 {built:false, reason:"not_built"} = 작업은 있지만 Agent를 아직 안 만듦
//	200 {built:true, snapshot:{...}}        = 구성 시점 스냅샷(실시간 값 아님)
func (s *Server) taskEgress(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, err := strconv.ParseInt(t.ID, 10, 64)
	if err != nil {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	raw, found, err := pg.GetTaskEgressSnapshot(id)
	if err != nil {
		log.Printf("[egress] task %s 스냅샷 읽기 실패: %v", t.ID, err)
		writeErr(w, http.StatusInternalServerError, "출구 회신 읽기 실패")
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	if len(raw) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"task_id": t.ID,
			"built":   false,
			"reason":  "not_built",
		})
		return
	}
	if !json.Valid(raw) {
		log.Printf("[egress] task %s 스냅샷 JSON이 잘못됨", t.ID)
		writeErr(w, http.StatusInternalServerError, "출구 수신 확인 데이터가 손상되었습니다")
		return
	}
	// 관대한 읽기: schema_version으로만 이해 가능 여부 판정. 구조 필드는 「추가만」이지만 미래에
	// 더 높은 주 버전이 나오면 프런트가 모르는 스냅샷을 렌더하면 안 됨(필드가 없어 터짐).
	var head struct {
		SchemaVersion int    `json:"schema_version"`
		CapturedAt    string `json:"captured_at"`
		Egress        *struct {
			Kind string `json:"kind"`
		} `json:"egress"`
	}
	if err := json.Unmarshal(raw, &head); err != nil || head.Egress == nil || head.Egress.Kind == "" {
		log.Printf("[egress] task %s 스냅샷에 필수 필드가 없음: %v", t.ID, err)
		writeJSON(w, http.StatusOK, map[string]any{
			"task_id":    t.ID,
			"built":      true,
			"compatible": false,
			"reason":     "malformed_snapshot",
		})
		return
	}
	if head.SchemaVersion != taskEgressSchemaVersion {
		log.Printf("[egress] task %s 스냅샷 schema v%d, 이 측은 v%d 지원", t.ID, head.SchemaVersion, taskEgressSchemaVersion)
		writeJSON(w, http.StatusOK, map[string]any{
			"task_id":        t.ID,
			"built":          true,
			"compatible":     false,
			"reason":         "unsupported_schema_version",
			"schema_version": head.SchemaVersion,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"task_id":    t.ID,
		"built":      true,
		"compatible": true,
		"snapshot":   json.RawMessage(raw),
	})
}
