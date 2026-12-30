package server

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
	"github.com/chu0119/pojun/agent"
	c2native "github.com/chu0119/pojun/c2/native"
	"github.com/chu0119/pojun/config"
	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/egress"
	"github.com/chu0119/pojun/hostd"
	"github.com/chu0119/pojun/i18n"
	"github.com/chu0119/pojun/intercept"
	"github.com/chu0119/pojun/listener"
	"github.com/chu0119/pojun/llmpool"
	"github.com/chu0119/pojun/llmpresets"
	"github.com/chu0119/pojun/llmrec"
	"github.com/chu0119/pojun/opsec"
	"github.com/chu0119/pojun/report"
	"github.com/chu0119/pojun/telemetry"
	"github.com/chu0119/pojun/tlsmgr"
	"github.com/chu0119/pojun/traffic"
	"github.com/chu0119/pojun/vault"
)

// BuildVersion is the backend application version, injected from cmd/pojun at
// startup (which in turn gets it from -ldflags "-X main.version=<tag>").
// Defaults to "dev" for local builds. Exposed to the frontend via GET /api/health.
var BuildVersion = "dev"

// Server exposes the POJUN backend over a JSON HTTP API for the shadcn/ui
// frontend.
type Server struct {
	m      *Manager
	engine *Engine
	ctx    context.Context
	// cancel stops the server-owned context derived from the ctx passed to New.
	// Shutdown uses it to quiesce every loop New started.
	cancel context.CancelFunc
	// bg tracks long-lived goroutines started by New. Shutdown joins them before
	// returning, so no server goroutine is still writing under the data dir when
	// tests remove their temp directories.
	bg       sync.WaitGroup
	stopOnce sync.Once

	skillDir string       // root directory for skill subdirectories
	keyDir   string       // directory holding jwt.key (next to the executable)
	dataDir  string       // browsable workspace root
	jwtKey   atomic.Value // HS256 signing key ([]byte); replaceable to revoke sessions
	// revokeCache는 세션 폐기 상태(감사 B1): 센티널 iat + jti 집합의 메모리 캐시,
	// 30s TTL로 settings에서 갱신. 처음 쓸 때 지연 초기화.
	revokeCache     *revocationCache
	revokeCacheOnce sync.Once
	// visionProbing은 같은 설정의 자동 비전 탐지 중복 제거: 저장 연타/여러 탭 동시 저장 때
	// 이미지 요청을 한 번만 보냄. key=profile id, value는 빈 자리표시.
	visionProbing sync.Map

	// adminCfg는 관리면 강화 설정의 런타임 스냅샷(issue #34): Host 화이트리스트/경로 접두를
	// 요청마다 읽고 저장 후 reload로 적용, 라우트 재구축 없음. 영값 = 전부 끔.
	adminCfg atomic.Value // adminPolicy

	// TOTP 2차 요소(issue #34): 상태 파일은 dataDir/mfa, 챌린지 티켓은 프로세스 내.
	totp          *totpStore
	mfaChallenges *mfaChallengeStore

	// 대상이 연속 도달 불가해 차단된 뒤의 백오프 자동 재시도(v0.12.19를 v0.4.137로 하향 이식).
	egressMu     sync.Mutex
	egressResume map[string]*egressResumeState

	// 문서 미리보기(v0.4.21): Office/PDF를 샘플링해 이미지로 변환, worker 하나가 직렬(LibreOffice의
	// UserInstallation은 동시 실행 불가), queue에는 artifact id만 넣음.
	previewOnce    sync.Once
	previewQ       chan int64
	previewStop    chan struct{}
	previewStopped atomic.Bool
	previewWG      sync.WaitGroup
	previewMu      sync.Mutex
	previewIDs     map[int64]bool

	// lm is the process-wide callback listener. It is initialized lazily so an
	// installation that never needs a callback opens no extra socket or goroutine.
	listenOnce sync.Once
	// baseGOMAXPROCS는 프로세스 시작 때 Go 런타임의 P 수(Go 1.25+는 기본 cgroup
	// 할당량으로 계산). 자원 자동 조절을 끄면 이것으로 복원하며 runtime.NumCPU를 박지 않음.
	baseGOMAXPROCS int
	// baseMemLimit은 프로세스 시작 때의 Go 힙 상한(GOMEMLIMIT 환경 변수 포함). 자원 자동 조절을 끄면
	// 이것을 복원하며 일괄 MaxInt64로 쓰면 안 됨 — 사용자의 GOMEMLIMIT을 조용히 삼킨다.
	baseMemLimit int64
	// listeners는 레드팀 역접속 수신기 관리자(listener 패키지): 리버스 shell/OOB 콜백을 받아
	// 증거를 남김. 포트 바인딩에 권한 불필요(1024+), hostd 안 거침.
	listeners *listener.Manager
	// c2native는 네이티브 C2 관리자(c2/native 패키지): HTTP Beacon 리스너 + 스크립트 임플란트.
	// 임플란트 등록은 반드시 사람 승인. 미초기화(PG/vault 없음) 때 모든 C2 API는 503 반환,
	// 기본 동작은 변화 없음.
	c2native *c2native.Manager
	// vault는 자격 증명 보관함(SSH 점프 호스트 비밀번호/개인 키 등 암호화 저장).
	vault *vault.Store
	// egress는 SSH 점프 호스트 관리자: 로컬 SOCKS5 → 점프 호스트로 외부 연결, 출구 주소를 프록시 풀에 바로 넣음.
	egress *egress.Manager

	// concMu serializes concurrency-cap decisions (admission + reconcile) so a
	// scheduler tick and an HTTP settings change / task creation can't both count
	// free slots off the same snapshot and over-promote past the limit.
	concMu sync.Mutex
	// trafficRetentionMu serializes manual/automatic TTL passes. The traffic store
	// has its own write lock, but status→delete is a read-then-write sequence.
	trafficRetentionMu sync.Mutex

	cfgMu     sync.Mutex
	chatAgent *agent.ChatAgent // conversational runner for the chat page; nil w/o LLM
	// llmProv is the fully-decorated global provider (recorder + failover chain)
	// installed by applyLLM. Task routers use it after an explicit chain is cleared.
	llmProv   llm.Provider
	llmDirect llm.Provider // concrete global provider, before any failover pool
	llmCfg    agent.Config // current LLM config (key not exposed)
	llmOn     bool
	llmProf   string // active LLM profile name (for llmrec tagging)

	// chatBusy guards the per-task main-agent run: the chat handler launches the
	// agent on the server's background ctx (not the request ctx) and returns
	// immediately, so a page reload / proxy timeout can't abort a live run. This
	// map serializes turns per task — one main-agent run at a time per task, so
	// concurrent messages don't corrupt the shared exp<id>-main transcript.
	chatMu   sync.Mutex
	chatBusy map[string]bool
	// chatCancel holds the cancel func for each in-flight conversation run (keyed by
	// convBusyKey), so a manual stop can abort JUST that session's agent run. Set/
	// cleared alongside chatBusy under chatMu. Aborting a run does NOT touch the P3
	// trigger queue — the drain goroutine simply proceeds to the next queued fire.
	chatCancel map[string]context.CancelCauseFunc

	// triggerQ buffers P3 trigger fires PER AGENT. A per-agent "pump" launches runs up
	// to a concurrency limit derived from the agent's策略: serial → limit 1 (+ optional
	// merge); parallel → limit = trigger_max_parallel (0=∞), no merge. triggerActive
	// counts in-flight runs per agent (replaces a boolean drain flag); a run's
	// completion decrements it and re-pumps to fill the freed slot. triggerCfg caches
	// the agent's last-read策略 so the pump never queries the DB while holding queueMu.
	// Distinct agents always run concurrently. Queue is in-memory (matches chatBusy); a
	// restart drops pending fires — the scheduler re-fires from watermarks next tick.
	queueMu       sync.Mutex
	triggerQ      map[string][]triggeredRun
	triggerActive map[string]int
	triggerCfg    map[string]triggerBehavior

	// profChatAgents caches a per-(agent, profile) ChatAgent (chat page). The agent
	// key is part of the key because a per-(agent, profile) effort override changes
	// the provider parameters. Built lazily; invalidated when any profile/effort is
	// saved or deleted so edits take effect.
	profMu         sync.Mutex
	profChatAgents map[chatAgentKey]*agent.ChatAgent // per-(agent, profile) ChatAgent cache

	// provByProfile caches ONE provider per (LLM profile id, effective reasoning
	// effort) so every agent resolving to the same pair shares a single provider
	// instance — hence one rate limiter. The effort is part of the key because a
	// per-(agent, profile) effort override changes the request parameters; two
	// agents with different overrides must not share one provider. applyLLM also
	// resolves the persisted global-active profile through this cache, so global
	// fallback and task chains do not accidentally double the configured request rate.
	// Cleared on profile/effort edits, then repopulated by active reapply.
	provCacheMu   sync.Mutex
	provByProfile map[provKey]*provEntry
	provCacheGen  uint64

	// llmHealth is the process-wide circuit-breaker state for LLM failover (轮询).
	// It deliberately lives OUTSIDE the provider caches: rebuilding the chain
	// (saving an unrelated profile, flipping a setting) must not erase what we
	// learned about which backends are out of credit / rate-limited.
	llmHealth *llmpool.Registry

	// Explicit task chains use one task-scoped dynamic provider shared by goals,
	// planner, workers, and the main agent. Bundles are stable; their runtime reads
	// the persisted current profile at every new LLM call.
	taskAgentMu sync.Mutex
	taskAgents  map[string]*taskAgentBundle

	// Cold task archives run through one persistent FIFO worker. The buffered wake
	// channel coalesces enqueue bursts; the database remains the source of truth.
	archiveWake chan struct{}
	archiveWG   sync.WaitGroup
	side        *sideQuestionState

	// 내장 HTTPS와 인증서 관리: 인증서 관리자, 현재 TLS로 리슨 중인지, ACME 취소 핸들.
	tlsMgr         *tlsmgr.Manager
	tlsActive      atomic.Bool
	tlsRuntimeAddr atomic.Value // string: 현재 프로세스가 실제 리슨 중인 주소
	tlsAddrSaved   atomic.Bool  // 설정 테이블에 tls_https_addr가 있는지(있으면 -addr보다 우선)
	tlsMu          sync.Mutex
	tlsCancel      context.CancelFunc
}

// provEntry is a cached provider + its config for one LLM profile id.
type provEntry struct {
	prov llm.Provider
	cfg  agent.Config
}

// provKey identifies a cached provider: the profile plus the reasoning effort it
// was built with. The same profile can serve several agents at different efforts
// when (agent, profile) overrides exist.
type provKey struct {
	profileID int64
	effort    string
}

// chatAgentKey identifies a cached ChatAgent. The agent key participates because
// two agents can share a profile but run different effort overrides.
type chatAgentKey struct {
	agentKey  string
	profileID int64
}

// triggeredRun is one queued P3 trigger fire awaiting its turn for an agent.
// taskID + mergeable let the drainer coalesce several event triggers (finding/goal)
// from the SAME task into one conversation before it starts (interval fires don't merge).
type triggeredRun struct {
	agentKey  string
	title     string
	message   string // 이벤트 본문(트리거 문구 + 도구/인자/반환 등). 작업 설명/대상 헤더는 미포함
	taskID    int64  // source task for finding/goal triggers; 0 for interval/none
	taskDesc  string // 작업 설명(작업 수준, 같은 작업은 동일). 병합할 때 한 번만 렌더
	taskGoal  string // 작업 목표(작업 수준, 같은 작업은 동일). 병합할 때 한 번만 렌더
	mergeable bool   // true for finding/goal event triggers (merge by taskID)
}

func New(ctx context.Context, m *Manager, skillDir string, dataDir string, keyDir string) *Server {
	// Server owns a cancelable child of the caller's context so Shutdown can stop
	// every loop New starts even when the caller passed context.Background().
	ctx, cancel := context.WithCancel(ctx)
	telemetry.Init(ctx) // OTLP는 OTEL_TRACES_EXPORTER=otlp/endpoint가 명시될 때만 활성
	key, err := loadOrCreateJWTKey(keyDir, dataDir)
	if err != nil {
		log.Fatalf("[auth] JWT key: %v", err)
	}
	s := &Server{m: m, engine: NewEngine(m), ctx: ctx, cancel: cancel, skillDir: skillDir, keyDir: keyDir, dataDir: dataDir, chatBusy: map[string]bool{},
		chatCancel: map[string]context.CancelCauseFunc{}, triggerQ: map[string][]triggeredRun{},
		triggerActive: map[string]int{}, triggerCfg: map[string]triggerBehavior{},
		profChatAgents: map[chatAgentKey]*agent.ChatAgent{},
		provByProfile:  map[provKey]*provEntry{}, llmHealth: newLLMHealthRegistry(m.pg),
		taskAgents: map[string]*taskAgentBundle{}, archiveWake: make(chan struct{}, 1)}
	s.jwtKey.Store(key)
	s.totp = newTOTPStore(dataDir)
	s.mfaChallenges = newMFAChallengeStore()
	s.reloadAdminGuard()
	// 인터페이스 언어(v0.4.138): 시작 때 settings 테이블에서 ui_locale을 캐시에 로드.
	// 테이블에 값이 없고 config.json에 ui.locale(첫 설치 --lang)이 있으면 한 번 심음.
	if s.m != nil && s.m.pg != nil {
		if v, ok, _ := s.m.pg.GetSetting("ui_locale"); ok && v != "" {
			s.setUILocale(v)
		} else {
			s.seedUILocaleFromConfig(config.Load().UI.Locale)
		}
	}
	// 자원 자동 조절을 설정 페이지에서 켜면 GOMAXPROCS/GOMEMLIMIT이 바뀔 수 있음. 먼저 프로세스
	// 시작 값(Go 1.25+는 기본 cgroup 할당량 계산)을 기록해야 끌 때 그대로 복원 가능.
	s.captureBaseRuntime()
	// 인증서 관리자는 라우트 등록보다 먼저여야 함: 설정 페이지와 리슨이 모두 의존. 실패는 기록만 하고 시작을 막지 않음.
	s.initTLS()
	llmpresets.InitCache(dataDir) // 업체 모델 메타데이터 캐시(7일 TTL, 실패하면 조용히 내장 스냅샷 사용)
	// OPSEC 신원 환경 디렉터리(.curlrc/_curlrc, CURL_HOME 대비): 실패하면 로그만 남기고
	// 신원 주입의 나머지 두 계층(guard 명령 재작성/HTTP transport)은 이에 의존하지 않음.
	if err := opsec.EnsureIdentityHome(filepath.Join(dataDir, "identity")); err != nil {
		log.Printf("[opsec] 신원 환경 디렉터리 초기화 실패: %v", err)
	}
	s.listeners = listener.NewManager()
	agent.SetListenerManager(s.listeners)
	// 대역 외 콜백 감지(OAST): manager 시작 때 config로 켬(loopback만 바인딩).
	// 여기서 인스턴스를 agent 도구 계층에 주입. nil(미활성/시작 실패)이면 oast_token/
	// oast_poll 호출이 미활성 오류를 반환.
	agent.SetOAST(m.OAST())
	s.egress = egress.NewManager()
	if m.pg != nil {
		if vs, verr := vault.Open(keyDir, dataDir, m.pg); verr != nil {
			log.Printf("[vault] 초기화 실패(자격 증명 보관소 사용 불가): %v", verr)
		} else {
			s.vault = vs
		}
		// 네이티브 C2(스크립트 임플란트): PG(리스너/세션/작업)와 vault(bootstrap
		// secret 암호화 저장)에 의존. 하나라도 없으면 nil 유지 — 모든 C2 API/도구는 「미활성」을 반환하고
		// 미설정 때 포트, goroutine, 동작 변화가 전혀 없음.
		if s.vault != nil {
			s.c2native = c2native.New(m.pg, s.c2SecretResolver)
			agent.SetNativeC2Store(s)
			agent.SetPayloadLabStore(s)
			// 지난 실행의 리스너를 복원(error 상태도 재시도)하고 하트비트 만료 순찰 시작.
			s.goBackground(func() { s.c2native.ResumeRunning(s.ctx) })
		}
	}
	agent.SetConnectBackResolver(func(port int) agent.ConnectBack {
		cb := s.ResolveConnectBack(port)
		return agent.ConnectBack{Mode: cb.Mode, LHOST: cb.LHOST, LPORT: cb.LPORT, Via: cb.Via}
	})
	s.initSideQuestions()
	// 감사 B2: 미초기화 인스턴스는 일회용 setup token(data/setup-token, 0600)을 만들어 시작
	// 로그에 출력 — 공인망 배포 후 관리자가 /setup을 마치기 전에 미인증자가 /api/auth/init을 선점하지 못함.
	if m.pg != nil {
		if hash, _, gerr := m.pg.GetSetting(authPassKey); gerr == nil && hash == "" {
			if tok, tpath, terr := ensureSetupToken(dataDir); terr == nil {
				log.Printf("[auth] 관리자 비밀번호 미초기화: setup token=%s(파일 %s, 0600; 최초 /api/auth/init 시 요청 헤더 X-Setup-Token 필요)", tok, tpath)
			}
		}
	}
	// 차단 문턱/냉각은 실패 경로의 핫 인자이며 시작 때 전역 재시도 정책을 Registry에 한 번 푸시.
	// 이후 정책 저장 때마다 다시 푸시(saveLLMRetryPolicy).
	s.applyRetryPolicy()
	// Every task uses a stable task router. An empty explicit chain is resolved by
	// that router through Agent bindings and then the global provider, so adding a
	// first chain to a running task takes effect on its very next LLM call.
	s.engine.SetAuthoritativeAgentResolver(func(t *Task) (*agent.Planner, *agent.Worker) {
		if !s.taskRuntimeAvailable(t, "planner", "worker") {
			return nil, nil
		}
		b := s.agentsForTask(t)
		return b.pl, b.wk
	})
	// Global readiness (Ready()/llm_configured): a global active LLM provider is
	// installed. Task-level runnability is separate (ReadyFor → the resolver above).
	s.engine.SetReadiness(func() bool {
		s.cfgMu.Lock()
		defer s.cfgMu.Unlock()
		return s.llmOn
	})

	// 대상 연속 도달 불가(v0.4.137이 v0.12.18/19에서 하향 이식): engine이 적중 판정하면 server가
	// 자동 일시 중지를 시행(DB 영속화 + 실행 중 세션 취소 + 보상)하고 백오프 자동 복구를 예약.
	s.engine.SetAutoPause(func(t *Task, cause error) {
		if _, err := s.applyTaskControlWithCause(t, "pause", cause); err != nil {
			log.Printf("[egress] task %s 자동 일시 중지 실패: %v", t.ID, err)
			return
		}
		// 백오프 자동 재시도: 일시 중지는 끝이 아니며 5/15/30/60/120분 뒤 복구해 다시 시도.
		// 여전히 도달 불가면 다시 중지하고 다음 백오프 단계로.
		delay, level := s.scheduleEgressResume(t.ID)
		s.engine.EmitSystemActivity(t, fmt.Sprintf(
			"대상 연속 도달 불가: 일시 중지됨, %s 후 자동 복구·재시도(%d번째 백오프; 계속 실패하면 5/15/30/60/120분으로 증가).",
			delay.Round(time.Second), level))
	}) // Wire DB-stored prompt templates into the agents (新版方案 §3.3 / §5a). With no
	// override row, agents keep their built-in defaults — behavior is unchanged.
	if m.pg != nil {
		agent.PromptOverride = func(key string) (string, bool) {
			a, err := m.pg.GetAgentByKey(key)
			if err != nil || a == nil {
				return "", false
			}
			t, err := m.pg.CurrentPrompt(a.ID)
			if err != nil || t == "" {
				return "", false
			}
			return t, true
		}
		// Wire DB-stored wrap-up (settlement) prompts. Empty column → built-in default.
		agent.WrapupOverride = func(key string) (string, bool) {
			a, err := m.pg.GetAgentByKey(key)
			if err != nil || a == nil || a.WrapupPrompt == "" {
				return "", false
			}
			return a.WrapupPrompt, true
		}
		// Wire DB-stored wrap-up turn budgets. 0 / missing → built-in per-agent default.
		agent.WrapupMaxTurnsOverride = func(key string) (int, bool) {
			a, err := m.pg.GetAgentByKey(key)
			if err != nil || a == nil || a.WrapupMaxTurns <= 0 {
				return 0, false
			}
			return a.WrapupMaxTurns, true
		}
		// Wire DB-stored TASK-TIMEOUT wrap-up prompt/turns (worker/planner). Empty/0 → default.
		agent.WrapupTaskTimeoutOverride = func(key string) (string, bool) {
			a, err := m.pg.GetAgentByKey(key)
			if err != nil || a == nil || a.TaskTimeoutWrapupPrompt == "" {
				return "", false
			}
			return a.TaskTimeoutWrapupPrompt, true
		}
		agent.WrapupTaskTimeoutTurnsOverride = func(key string) (int, bool) {
			a, err := m.pg.GetAgentByKey(key)
			if err != nil || a == nil || a.TaskTimeoutWrapupMaxTurns <= 0 {
				return 0, false
			}
			return a.TaskTimeoutWrapupMaxTurns, true
		}
		// scope_auto_approve 정책 주입(기본 all. POJUN_SCOPE_AUTO_APPROVE/설정 페이지로 덮어쓰기 가능).
		m.pg.SetScopeAutoApprove(func() string { return scopeAutoApproveFromPG(m.pg) })
		wireAgentAugment(m.pg, s.skillDir, s.hostTools)        // 보이는 skills/MCP + 트래픽/편성 host 도구를 agent 도구 집합에 조립
		agent.SetCweSkillIndex(BuildCweSkillIndex(s.skillDir)) // CWE→방법론 skill 연동(취약점 인텔 도구가 related_skills를 출력)
		// 바이너리만 두고 skills/를 빠뜨리는 것은 흔한 배치 오류(내부판 v0.12.50과 같음): 스킬 라이브러리가
		// 조용히 비고 Agent는 내장 방법론을 못 본다. 운영에서 알아채도록 한 번 명확히 안내(시작은 안 막음).
		if ents, rerr := os.ReadDir(s.skillDir); rerr == nil && len(ents) == 0 {
			log.Printf("[skills] 기능 디렉터리가 비어 있음(%s): 배포 패키지에 skills/가 있거나 POJUN_SKILL_DIR로 지정해야 함; 그렇지 않으면 내장 기능이 보이지 않음", s.skillDir)
		}
		// 지식 베이스: 검색/채택 도구가 같은 store 공유. 콘텐츠 팩은 id+version으로 멱등 씨뿌리기.
		// 팩 하나가 깨지면 로그만 남기고 시작을 안 막음(skills 디렉터리는 사용자가 직접 확장 가능).
		agent.SetKBStore(m.pg.KB())
		if seeded, skipped, errs := m.pg.SeedKBPacks(s.skillDir); seeded > 0 || skipped > 0 || len(errs) > 0 {
			log.Printf("[kb] 콘텐츠 팩 시딩: 신규 %d, 기존 건너뜀 %d, 실패 %d", seeded, skipped, len(errs))
			for _, err := range errs {
				log.Printf("[kb] 콘텐츠 팩 실패: %v", err)
			}
		}
		// 기존 행(v2 이전 가져오기/동기화)은 search_text가 비면 검색에서 안 보임. 비동기 백필.
		s.goBackground(func() {
			n, err := m.pg.KB().BackfillDerived(s.ctx)
			if err != nil {
				log.Printf("[kb] search_text 백필 중단(완료 %d건): %v", n, err)
			}
		})
		domainReg := buildDomainReg(s, m.Assets())
		wireTools(m.pg, domainReg) // 내장 도구 표: agent별 필터 + 설명/schema 덮어쓰기 + 기본값 주입
		seedPrompts(m.pg)          // 내장 agent의 기본 프롬프트 본문을 agent_prompts에 씨뿌리기(비어 있을 때만)
		s.seedOrchestrationTools() // P2 작업 간 편성 도구를 tools 테이블에 seed(agent별 바인딩 가능)
		if err := s.seedFindingRetester(); err != nil {
			log.Printf("[retester] seed: %v", err)
		}
		s.goBackground(func() { s.evidenceStore().RunGC(s.ctx) })
		s.goBackground(s.recoverPendingPreviews)              // 문서 미리보기: 지난번에 못 끝낸 대기열 복구(v0.4.23)
		s.goBackground(s.recoverEmptyFindingReports)          // 빈 보고서 순찰: 재시작/붕괴 후 중단된 보고서를 보충 작성(v0.4.63)
		s.goBackground(s.pruneNotificationHistory)            // 알림 이력 90일 보존(v0.12.14를 v0.4.137로 하향 이식)
		s.seedPythonInterpreter()                             // 커스텀 스크립트 도구: 부팅 때 python 인터프리터를 감지해 DB에 저장(비어 있을 때만)
		s.goBackground(func() { newScheduler(s).Run(s.ctx) }) // P3 트리거 스케줄(정시/finding/목표 이벤트), 커스텀 agent만
		// 취약점 IM 알림 전달 엔진. Scheduler와 나란하지만 독립: 알림의 실시간성 요구(3s)가
		// 트리거의 업무 박자와 다르고 서로의 실패가 연루되지 않음 — 알림이 멈춰도 agent 트리거에 영향 없어야 함.
		s.goBackground(func() { newNotifier(s).Run(s.ctx) })
		s.startCleanupWorker(s.ctx)
		s.startTrafficRetentionWorker()
		go s.engine.startIntentStallLoop(s.ctx) // 의도 정체 감시견(3차 B2): running 의도의 시간 차원 헛돌기 대비
		s.startDiagnosticsRollup(s.ctx)         // 진단 롤링 스냅샷 + 비정상 종료 사고 보관(3차 B3)
		s.startVisionProbeBackfill()            // 비전 탐지 캐시: 시작 20s 후 기존 설정을 한 번 보충 검사
		s.goBackground(s.llmQuotaLoop)          // LLM 한도 카드: 만료 설정대로 정시 조회(읽기 전용 표시)
		// Verify every enabled MCP at startup (connection + tools/list), recording
		// last_ok/last_error/latency for the UI. Async so it never blocks startup.
		s.goBackground(s.checkMCPHealthOnStartup)
		logSink.SetDB(ctx, m.pg) // restore last 100 log rows and enable async persistence
	}
	// precedence: persisted DB config > env.
	if cfg, ok := s.loadLLMConfig(); ok {
		if err := s.applyLLM(cfg); err != nil {
			log.Printf("[engine] saved LLM config init failed — engine idle: %v", err)
		} else {
			log.Printf("[engine] LLM configured from DB: %s / %s", cfg.Provider(), cfg.Model)
		}
	} else if cfg, ok := agent.FromEnv(); ok {
		if err := s.applyLLM(cfg); err != nil {
			log.Printf("[engine] env provider init failed — engine idle: %v", err)
		} else {
			log.Printf("[engine] LLM configured from env: %s / %s", cfg.Provider(), cfg.Model)
		}
	} else {
		log.Printf("[engine] no LLM provider configured — engine idle until set via /api/llm or env")
	}
	// 자원 자동 조절: DB를 읽은 뒤 설정대로 계획 생성(기본 끔 = 탐지만 하고 런타임 동작은
	// 전혀 안 바꿈). 작업 런타임 복구 전에 두어 복구된 작업이 최종 plan을 보게 함.
	s.applyResourcePlan()
	s.restoreTaskRuntimes()
	s.startPeakValleyScheduler(ctx)
	s.goBackground(s.reconcileConcurrency)
	s.startTaskArchiveWorker()
	// 권한 설치 도우미가 본 프로그램 버전을 따라가게 함: root 소유 /usr/local/bin에 설치돼 있어
	// 주 서비스는 쓸 수 없고 도우미 자신만 교체 가능 — 여기서는 버전 불일치를 발견해 알리기만.
	s.StartHostdReconcile()
	s.wireInterceptReviewer() // LLM 대비 승인: 차단 규칙에 안 걸린 명령을 모델 판정에 맡김
	// 시간마다 다시 계산해 확장/컨테이너 한도 조정을 따라감. 계획만 다시 계산하고 시스템 설정은 안 씀.
	s.goBackground(func() { s.resourceLoop(ctx) })
	return s
}

// goBackground starts a Server-owned background goroutine tracked by Shutdown.
// Every long-lived loop New starts must go through it (directly or via a helper
// below) so Shutdown can join the loop before the caller removes its data dirs.
func (s *Server) goBackground(fn func()) {
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		fn()
	}()
}

// Shutdown stops every background loop started by New and waits for it to
// return. It is idempotent and safe to call after Close.
//
// Tests must call it (t.Cleanup is the natural place) before t.TempDir's
// RemoveAll cleanup runs: without a joined stop, background loops keep writing
// under the server data dir and race the removal ("TempDir RemoveAll cleanup:
// directory not empty"). A graceful production exit may call it too.
func (s *Server) Shutdown() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		if s.cancel != nil {
			s.cancel()
		}
		if s.engine != nil {
			s.engine.StopAll()
		}
		s.archiveWG.Wait()
		s.stopPreviewWorker()
		s.bg.Wait()
		s.Close()
	})
}

// Close releases process-scoped resources owned by Server. It is safe to call
// repeatedly; listener.Manager.Stop is idempotent.
func (s *Server) Close() {
	s.stopAllEgressResumes()
	s.clearDiagnosticsMarker() // 정상 종료 때 run.marker 삭제(3차 B3: 비정상 종료 감지의 근거)
	if s == nil {
		return
	}
	// 네이티브 C2 리스너: HTTP beacon을 전부 멈추고 세션을 offline으로 둠(멱등).
	if s.c2native != nil {
		s.c2native.StopAll()
	}
}

// Restored deadline and worker loops must inherit the same context as new tasks,
// including the side-question checkpoint publisher installed during startup.
func (s *Server) restoreTaskRuntimes() {
	m := s.m
	// reload tasks persisted on disk so the task list survives a restart, and
	// restore persisted paused state (so a task paused before restart stays paused).
	for _, t := range m.LoadExisting() {
		lifecycle := t.lifecycleSnapshot()
		// clear stale 'running' intents from a prior crash/restart (no live worker
		// owns them) so they re-claim instead of spinning forever in the UI.
		if n, _ := t.Store.ResetRunningIntents(); n > 0 {
			log.Printf("[engine] task %s 잔류 running 의도 %d개를 open으로 재설정", t.ID, n)
		}
		if lifecycle.Paused || lifecycle.PeakHold {
			s.engine.Pause(t.ID, agent.AbortPausedOnReload)
		}
		// 작업 수준 타임아웃: 종료 상태가 아니고 timeout이 있는 작업마다 deadline 조정기를 띄움. planner/worker
		// loop와 독립 — 비활성 작업도 재시작 후 시간이 되면 마무리됨(deadline이 지났으면 바로 마무리 순서 진입).
		if !isTerminalStatus(lifecycle.Status) {
			s.engine.startDeadlineCoordinator(s.ctx, t)
		}
	}
	// #99: 재시작 후 실행 중 작업 자동 복구(auto_resume_on_restart, 기본 true).
	s.autoResumeRunningTasks()
	// Restore every task that had already been admitted before shutdown. Starting
	// only the active UI task left other non-queued tasks counted as concurrency
	// occupants without live loops, which could permanently block the persistent
	// FIFO. Paused loops remain idle; queued tasks are admitted below as slots allow.
	for _, t := range m.List() {
		lifecycle := t.lifecycleSnapshot()
		if !lifecycle.Queued && !isTerminalStatus(lifecycle.Status) {
			s.engine.Run(s.ctx, t)
		}
	}
}

// agentMaxTurns returns the configured max_turns for an agent key (0 = unlimited,
// also the fallback when no DB or no row).
func (s *Server) agentMaxTurns(key string) int {
	if s == nil || s.m == nil || s.m.pg == nil {
		return 0
	}
	a, err := s.m.pg.GetAgentByKey(key)
	if err != nil || a == nil {
		return 0
	}
	return a.MaxTurns
}

// agentRunSeconds returns the configured wall-clock run budget (seconds) for an
// agent key (0 = unlimited; 1200 fallback when no DB or no row, matching the
// seed default and upstream POJUN-upstream).
//
// 대비 값은 3600이 아닌 씨앗 기본(1200)을 따른다: DB를 못 읽을 때 **긴** run으로 폴백하면
// 모든 의도가 함께 느려진다(2026-10-21 실측 3600s 때 의도 4개가 한 시간을 꽉 채우고
// 4.1시간 기계 시간에 산출 0). 짧은 쪽이 낫다.
func (s *Server) agentRunSeconds(key string) int {
	if s == nil || s.m == nil || s.m.pg == nil {
		return 1200
	}
	a, err := s.m.pg.GetAgentByKey(key)
	if err != nil || a == nil {
		return 1200
	}
	return a.RunSecs
}

// loadLLMConfig reads the active LLM profile from PG (llm_profiles).
func (s *Server) loadLLMConfig() (agent.Config, bool) {
	p, err := s.m.pg.ActiveProfile()
	if err != nil || p == nil {
		return agent.Config{}, false
	}
	cfg := agent.ConfigFrom(p.Format, p.Model, p.BaseURL, p.APIKey, p.Proxy)
	cfg.RatePerSecond, cfg.RatePerMinute = p.RatePerSecond, p.RatePerMinute
	cfg.ContextWindowK = p.ContextWindowK
	cfg.ThinkingType = p.ThinkingType
	cfg.ReasoningEffort = p.ReasoningEffort
	cfg.Stream = p.Streaming
	cfg.MaxTokens, cfg.MaxTokensField = p.MaxTokens, p.MaxTokensField
	cfg.SessionHeaderKey = p.SessionHeaderKey
	cfg.UserAgent = p.UserAgent
	cfg.StripHistoryThinking = p.StripHistoryThinking
	cfg.Vision = profileVision(p)
	s.applyProfileRetry(&cfg, p)
	if cfg.APIKey == "" {
		return cfg, false
	}
	s.cfgMu.Lock()
	s.llmProf = p.Name
	s.cfgMu.Unlock()
	return cfg, true
}

// saveLLMConfig persists the LLM config as the active "default" profile in PG.
func (s *Server) saveLLMConfig(cfg agent.Config) error {
	// cfg.Provider() already returns one of the three valid format strings
	// (anthropic / openai / openai-responses), matching the DB CHECK constraint.
	format := cfg.Provider()
	var id int64
	// 이 legacy 엔드포인트의 요청 body에는 라운드로빈/송수신/출력 상한 인자가 없어 DB 기존 값을 그대로 가져온다 —
	// 아니면 저장할 때마다 profile의 priority, pool_exclude, streaming과 출력 상한
	// (max_tokens / max_tokens_field)이 조용히 영값으로 초기화된다.
	var priority int
	var poolExclude bool
	streaming := true // 옛 DB/신규 생성은 기본 스트리밍
	var maxTokens int
	var maxTokensField string
	var sessionHeaderKey string
	var userAgent string
	var stripHistoryThinking bool
	var visionMode string
	var retry db.RetryOverride
	if profs, _ := s.m.pg.ListProfiles(); profs != nil {
		for _, p := range profs {
			if p.Name == "default" {
				id, priority, poolExclude, streaming = p.ID, p.Priority, p.PoolExclude, p.Streaming
				maxTokens, maxTokensField = p.MaxTokens, p.MaxTokensField
				sessionHeaderKey = p.SessionHeaderKey
				userAgent = p.UserAgent
				stripHistoryThinking = p.StripHistoryThinking
				visionMode = p.VisionMode
				retry = p.Retry
				break
			}
		}
	}
	newID, err := s.m.pg.SaveProfile(&db.LLMProfile{
		ID: id, Name: "default", Format: format, Model: cfg.Model, BaseURL: cfg.BaseURL, Proxy: cfg.Proxy,
		APIKey: cfg.APIKey, RatePerSecond: cfg.RatePerSecond, RatePerMinute: cfg.RatePerMinute,
		ContextWindowK: cfg.ContextWindowK, ThinkingType: cfg.ThinkingType, ReasoningEffort: cfg.ReasoningEffort, IsDefault: true,
		Priority: priority, PoolExclude: poolExclude, Streaming: streaming,
		MaxTokens: maxTokens, MaxTokensField: maxTokensField, SessionHeaderKey: sessionHeaderKey,
		UserAgent: userAgent, StripHistoryThinking: stripHistoryThinking, VisionMode: visionMode,
		Retry: retry,
	})
	if err != nil {
		return err
	}
	if err := s.m.pg.SetActiveProfile(newID); err != nil {
		return err
	}
	// legacy 엔드포인트도 자동 비전 탐지를 똑같이 발동(비전이 아직 「자동」일 때만).
	s.scheduleVisionProbe(newID)
	return nil
}

// reapplyActiveProfile hot-reloads the engine from the active DB profile so that
// saving or activating a profile takes effect without a restart. Best-effort:
// logs on failure and leaves the running engine untouched.
func (s *Server) reapplyActiveProfile() {
	cfg, ok := s.loadLLMConfig()
	if !ok {
		return
	}
	if err := s.applyLLM(cfg); err != nil {
		log.Printf("[engine] reapply active profile failed: %v", err)
		return
	}
	log.Printf("[engine] LLM reapplied from active profile: %s / %s", cfg.Provider(), cfg.Model)
}

// webSearchFor gates the global web-search opts (backend/key) by an agent's own
// web_search flag: the backend/key come from the global config, each agent decides on/off.
func (s *Server) webSearchFor(key string) agent.WebSearchOpts {
	o := s.m.WebSearchOpts()
	if a, err := s.m.pg.GetAgentByKey(key); err != nil || a == nil || !a.WebSearch {
		o.Enabled = false
	}
	return o
}

// nonStreamingResolver returns a resolver capturing a profile's streaming choice.
// The agents read it per run; a profile change rebuilds the agents (applyLLM),
// so the captured value is always the one in effect for this build.
func nonStreamingResolver(cfg agent.Config) func() bool {
	nonStreaming := !cfg.Stream
	return func() bool { return nonStreaming }
}

// maxTokensResolver mirrors nonStreamingResolver for the per-reply output cap.
func maxTokensResolver(cfg agent.Config) func() int {
	maxTokens := cfg.MaxTokens
	return func() int { return maxTokens }
}

// applyLLM (re)builds the planner/worker/main-agent from cfg and installs them on
// the running engine as the GLOBAL active pair. Safe to call at runtime (UI configures LLM).
func (s *Server) applyLLM(cfg agent.Config) error {
	var prov llm.Provider
	// A persisted active profile must use the same cached provider as task chains
	// and Agent bindings, otherwise each path owns a separate rate limiter.
	if active, _ := s.m.pg.ActiveProfile(); active != nil {
		if activeCfg, ok := s.loadProfileConfig(active.ID); ok && activeCfg == cfg {
			prov, _, _ = s.providerForProfile(active.ID)
		}
	}
	if prov == nil {
		var err error
		prov, err = cfg.NewProvider()
		if err != nil {
			return err
		}
		// Non-persisted/env configs do not have a profile cache key.
		s.cfgMu.Lock()
		profName := s.llmProf
		s.cfgMu.Unlock()
		prov = llmrec.Wrap(prov, s.m.PG(), cfg.Model, profName, cfg.ThinkingType, cfg.ReasoningEffort, s.m.LLMRecordEnabled, s.m.LLMRecordBodyMode)
		prov = bindSideProvider(prov, cfg, 0, profName, "")
	}
	s.cfgMu.Lock()
	s.llmDirect = prov
	s.cfgMu.Unlock()
	// LLM 라운드로빈(기본 끔): 활성 설정을 장애 전환 사슬에 싸서 현재 설정이 불가하면 다음으로 자동 전환.
	// 「전역 활성 설정」을 타는 경로에만 영향 — agent 바인딩/작업 pin은 providerForProfile을 타고
	// 기본으로 그 설정을 독점(poolForBinding 참조). 끄거나 대안이 없으면 원래 provider를 반환해 동작 불변.
	if act, err := s.m.pg.ActiveProfile(); err == nil && act != nil {
		prov = s.poolForActive(act.ID, prov, cfg)
	}
	// No global planner/worker pair: every task runs on its own task-routed pair
	// (agentsForTask), resolved through the engine's authoritative resolver. Global
	// readiness (Ready()/llm_configured) is reported from s.llmOn, set below.

	tx := transcript.NewStore(filepath.Join(s.m.dir, "transcripts"))
	win := cfg.CompactionWindow()
	// chat stays the GLOBAL fallback since one ChatAgent serves many agent keys — its
	// per-agent binding is resolved at Chat time (runConversationSync →
	// chatAgentForProfile). The main-agent has no global instance: each task builds its
	// own via agentsForTask (task-routed), so nothing is constructed for it here.
	s.cfgMu.Lock()
	// chat agent serves MANY custom agents by key → it holds the GLOBAL opts
	// (backend/key) and gates Enabled per-conversation-agent at Chat time. 对话始终用激活配置。
	s.chatAgent = agent.NewChatAgent(prov, cfg.Model, s.m.dir, tx, win) // chat page runner
	s.chatAgent.SetVision(func() bool { return cfg.Vision })
	s.chatAgent.SetProxy(s.m.ProxyAddr(), s.m.ProxyCACert())
	s.chatAgent.SetWebSearch(s.m.WebSearchOpts())
	s.chatAgent.SetGuard(s.chatGuard())
	s.chatAgent.SetNonStreaming(nonStreamingResolver(cfg))
	s.chatAgent.SetMaxTokens(maxTokensResolver(cfg))
	s.chatAgent.SetNoaEnabled(s.m.NoaCompactionEnabled) // 실험 기능: noa 컨텍스트 압축(run마다 읽음)
	s.llmProv = prov
	s.llmCfg = cfg
	s.llmOn = true
	s.cfgMu.Unlock()
	s.invalidateTaskAgents()

	// wake the active task so a task created while idle starts exploring.
	if t := s.m.ActiveTask(); t != nil {
		t.Notify()
	}
	return nil
}

// loadProfileConfig builds an agent.Config from a specific profile id (with its key).
// ok=false when the profile is missing or has no api key.
func (s *Server) loadProfileConfig(id int64) (agent.Config, bool) {
	p, err := s.m.pg.ProfileByID(id)
	if err != nil || p == nil {
		return agent.Config{}, false
	}
	return s.profileConfig(p)
}

// profileConfig is loadProfileConfig's profile-in-hand form, so a caller that
// already loaded the row (e.g. per-agent effort resolution) does not query twice.
func (s *Server) profileConfig(p *db.LLMProfile) (agent.Config, bool) {
	if p == nil {
		return agent.Config{}, false
	}
	cfg := agent.ConfigFrom(p.Format, p.Model, p.BaseURL, p.APIKey, p.Proxy)
	cfg.RatePerSecond, cfg.RatePerMinute = p.RatePerSecond, p.RatePerMinute
	cfg.ContextWindowK = p.ContextWindowK
	cfg.ThinkingType = p.ThinkingType
	cfg.ReasoningEffort = p.ReasoningEffort
	cfg.Stream = p.Streaming
	cfg.MaxTokens, cfg.MaxTokensField = p.MaxTokens, p.MaxTokensField
	cfg.SessionHeaderKey = p.SessionHeaderKey
	cfg.UserAgent = p.UserAgent
	cfg.StripHistoryThinking = p.StripHistoryThinking
	cfg.Vision = profileVision(p)
	s.applyProfileRetry(&cfg, p)
	if cfg.APIKey == "" {
		return cfg, false
	}
	return cfg, true
}

// effectiveProfileForAgent resolves the LLM profile id an agent should run on, by
// precedence: agent binding (agents.llm_profile_id) → pin (task/conversation) → nil
// (caller falls back to the global active profile). A binding to a deleted profile
// can't happen (FK ON DELETE SET NULL); an otherwise-invalid one is dropped downstream
// by loadProfileConfig, letting the caller fall back.
func (s *Server) effectiveProfileForAgent(agentKey string, pinID *int64) *int64 {
	if s.m.pg != nil && agentKey != "" {
		if a, _ := s.m.pg.GetAgentByKey(agentKey); a != nil && a.LLMProfileID != nil {
			return a.LLMProfileID
		}
	}
	return pinID
}

// resolveChatAgent picks the ChatAgent for one conversation: the agent's own
// binding or this conversation's chosen profile first, the global active config
// only as a fallback. Both the send precheck and the background runner MUST use
// this — resolving differently in the two paths is how a conversation that had
// picked a valid profile still got rejected with "LLM 未配置" when no global
// config was active.
func (s *Server) resolveChatAgent(c *db.Conversation) *agent.ChatAgent {
	ca := s.chatAgentRef()
	if eff := s.effectiveProfileForAgent(c.AgentKey, c.LLMProfileID); eff != nil {
		if pa := s.chatAgentForProfile(c.AgentKey, *eff); pa != nil {
			ca = pa
		}
		return ca
	}
	// Global fallback: when this agent has an effort override on the globally
	// active profile, build a per-(agent, profile) chat agent; otherwise the shared
	// global one is correct.
	if act, err := s.m.pg.ActiveProfile(); err == nil && act != nil {
		if _, ok, err := s.m.pg.EffortOverride(c.AgentKey, act.ID); err == nil && ok {
			if pa := s.chatAgentForProfile(c.AgentKey, act.ID); pa != nil {
				ca = pa
			}
		}
	}
	return ca
}

// chatUnavailableReason explains why no ChatAgent could be resolved, so the user
// knows whether to add a config, activate one, or pick one for this conversation
// — rather than a flat "not configured" that hides which of those it is.
func (s *Server) chatUnavailableReason() string {
	if s.m.pg != nil {
		if profiles, err := s.m.pg.ListProfiles(); err == nil && len(profiles) == 0 {
			return "아직 LLM이 설정되지 않음: 시스템 → LLM 설정에서 설정을 하나 추가하세요"
		}
		if active, err := s.m.pg.ActiveProfile(); err == nil && active == nil {
			return "활성화된 LLM 설정이 없음: 시스템 → LLM 설정에서 하나 활성화하거나, 이 대화에서 이 세션에 설정을 지정하세요"
		}
	}
	return "LLM이 준비되지 않아 대화할 수 없음: 시스템 → LLM 설정에 사용 가능하고 활성화된 설정이 있는지 확인하세요"
}

// providerForProfile returns a cached provider+cfg for a profile id using the
// profile's own reasoning effort. Used by paths with no agent identity (pin,
// interception, side questions, compactor) where a per-agent override must not
// apply. Agent-aware call sites use providerForAgentProfile.
func (s *Server) providerForProfile(id int64) (llm.Provider, agent.Config, bool) {
	if s == nil || s.m == nil || s.m.pg == nil {
		return nil, agent.Config{}, false
	}
	p, err := s.m.pg.ProfileByID(id)
	if err != nil || p == nil {
		return nil, agent.Config{}, false
	}
	return s.providerForProfileEffort(p, p.ReasoningEffort, "")
}

// providerForAgentProfile resolves the effort this agent should use on this
// profile (override → profile → unset) and returns the matching cached provider.
// The override is resolved per call so a failover to another profile re-resolves
// against the target profile instead of carrying the previous one's value.
func (s *Server) providerForAgentProfile(agentKey string, id int64) (llm.Provider, agent.Config, bool) {
	if s == nil || s.m == nil || s.m.pg == nil {
		return nil, agent.Config{}, false
	}
	p, err := s.m.pg.ProfileByID(id)
	if err != nil || p == nil {
		return nil, agent.Config{}, false
	}
	effort, _ := s.resolveEffort(agentKey, p)
	return s.providerForProfileEffort(p, effort, agentKey)
}

// providerForProfileEffort builds (or reuses) one provider for an exact
// (profile, effective effort) pair. Sharing is keyed on the pair, so agents with
// identical effective effort still share one rate limiter.
func (s *Server) providerForProfileEffort(p *db.LLMProfile, effort, agentKey string) (llm.Provider, agent.Config, bool) {
	key := provKey{profileID: p.ID, effort: effort}
	s.provCacheMu.Lock()
	if e := s.provByProfile[key]; e != nil {
		s.provCacheMu.Unlock()
		return e.prov, e.cfg, true
	}
	generation := s.provCacheGen
	s.provCacheMu.Unlock()
	cfg, ok := s.profileConfig(p)
	if !ok {
		return nil, agent.Config{}, false
	}
	cfg = applyEffortToConfig(cfg, effort)
	prov, err := cfg.NewProvider()
	if err != nil {
		log.Printf("[engine] build provider for LLM profile %d failed: %v", p.ID, err)
		return nil, agent.Config{}, false
	}
	// Wrap with recorder, tagged with the effective effort so the LLM record shows
	// what was actually sent (the profile value or an agent override).
	prov = llmrec.Wrap(prov, s.m.PG(), cfg.Model, p.Name, cfg.ThinkingType, cfg.ReasoningEffort, s.m.LLMRecordEnabled, s.m.LLMRecordBodyMode)
	// 비전 가드를 한 겹 더 씌움(멱등): 감사 기록이 base64를 담은 원 요청이 아니라 제거/제한 후의 요청을 보게
	// （NewProvider 안쪽 계층은 직접 호출자를 위한 것).
	prov = agent.VisionGuard(prov, cfg.Vision)
	prov = bindSideProvider(prov, cfg, p.ID, p.Name, agentKey)
	s.provCacheMu.Lock()
	if generation != s.provCacheGen {
		s.provCacheMu.Unlock()
		return s.providerForProfileEffort(p, effort, agentKey)
	}
	if e := s.provByProfile[key]; e != nil { // lost the race → keep the winner
		prov, cfg = e.prov, e.cfg
	} else {
		s.provByProfile[key] = &provEntry{prov: prov, cfg: cfg}
		log.Printf("[engine] built provider for LLM profile %d (%s / %s, effort=%q)", p.ID, cfg.Provider(), cfg.Model, cfg.ReasoningEffort)
	}
	s.provCacheMu.Unlock()
	return prov, cfg, true
}

// chatAgentForProfile returns a ChatAgent built for one (agent, LLM profile)
// pair, cached under that pair. Returns nil if the profile is missing or has no
// API key.
func (s *Server) chatAgentForProfile(agentKey string, id int64) *agent.ChatAgent {
	key := chatAgentKey{agentKey: agentKey, profileID: id}
	s.profMu.Lock()
	cached := s.profChatAgents[key]
	s.profMu.Unlock()
	if cached != nil {
		return cached
	}
	prov, cfg, ok := s.providerForAgentProfile(agentKey, id)
	if !ok {
		return nil
	}
	tx := transcript.NewStore(filepath.Join(s.m.dir, "transcripts"))
	ca := agent.NewChatAgent(s.poolForBinding(agentKey, id, prov, cfg), cfg.Model, s.m.dir, tx, cfg.CompactionWindow())
	ca.SetVision(func() bool { return cfg.Vision })
	ca.SetProxy(s.m.ProxyAddr(), s.m.ProxyCACert())
	ca.SetWebSearch(s.m.WebSearchOpts())
	ca.SetGuard(s.chatGuard())
	ca.SetNonStreaming(nonStreamingResolver(cfg))
	ca.SetMaxTokens(maxTokensResolver(cfg))
	ca.SetNoaEnabled(s.m.NoaCompactionEnabled) // 실험 기능: noa 컨텍스트 압축(run마다 읽음)
	s.profMu.Lock()
	if ex := s.profChatAgents[key]; ex != nil { // lost the race → keep the winner
		ca = ex
	} else {
		s.profChatAgents[key] = ca
	}
	s.profMu.Unlock()
	return ca
}

// invalidateProfileAgents drops the per-profile ChatAgent + provider caches so a profile
// save/activate/delete — or an agent's binding change — rebuilds pinned tasks' agents
// (and re-resolves each agent's bound model) on their next round.
func (s *Server) invalidateProfileAgents() {
	s.profMu.Lock()
	s.profChatAgents = map[chatAgentKey]*agent.ChatAgent{}
	s.profMu.Unlock()
	s.provCacheMu.Lock()
	s.provCacheGen++
	s.provByProfile = map[provKey]*provEntry{}
	s.provCacheMu.Unlock()
	s.invalidateTaskAgents()
}

func (s *Server) chatAgentRef() *agent.ChatAgent {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	return s.chatAgent
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.registerSideRoutes(mux)

	// Auth routes — exempt from JWT check (handled in requireAuth)
	mux.HandleFunc("GET /api/auth/status", s.authStatus)
	mux.HandleFunc("POST /api/auth/init", s.authInit)
	mux.HandleFunc("POST /api/auth/login", s.authLogin)
	mux.HandleFunc("POST /api/auth/mfa/verify", s.authMFAVerify)
	mux.HandleFunc("POST /api/auth/change-password", s.authChangePassword)

	// 세션 관리(감사 B1) — 기본으로 전역 JWT 인증 + 폐기 검사
	mux.HandleFunc("POST /api/sessions/revoke-all", s.sessionRevokeAll)
	mux.HandleFunc("POST /api/sessions/revoke-current", s.sessionRevokeCurrent)

	mux.HandleFunc("GET /api/health", s.health)
	// 상단 상태 표시줄(v0.4.136): CPU/메모리/디스크/가동 시간, JWT 인증(기본 전역 인증).
	mux.HandleFunc("GET /api/system/statusbar", s.systemStatusBar)
	// 읽기 전용 출구 상태(v0.4.136): 프런트엔드 상주 배너가 폴링. Peek 의미라 순환을 진행 안 함.
	mux.HandleFunc("GET /api/egress/status", s.egressStatusPublic)
	mux.HandleFunc("GET /api/stats", s.stats)
	mux.HandleFunc("GET /api/logs", s.getLogs)
	mux.HandleFunc("GET /api/logs/history", s.getLogsHistory)
	mux.HandleFunc("GET /api/logs/stream", s.streamLogs)

	// 페이지 원클릭 업데이트. 기본 JWT 인증을 타므로(auth.go는 /api/auth/*와
	// /api/health만 통과) 프로그램 자신을 바꾸는 이 API들은 자연히 로그인이 필요.
	mux.HandleFunc("GET /api/update/check", s.updateCheck)
	mux.HandleFunc("POST /api/update/apply", s.updateApply)
	mux.HandleFunc("POST /api/update/rollback", s.updateRollback)
	mux.HandleFunc("POST /api/update/proxy-test", s.updateProxyTest)
	mux.HandleFunc("GET /api/update/stream", s.updateStream)

	mux.HandleFunc("GET /api/tasks", s.listTasks)
	mux.HandleFunc("POST /api/tasks", s.createTask)
	mux.HandleFunc("GET /api/task-categories", s.pgListTaskCategories)
	mux.HandleFunc("POST /api/task-categories", s.pgCreateTaskCategory)
	mux.HandleFunc("PATCH /api/task-categories/{id}", s.pgRenameTaskCategory)
	mux.HandleFunc("DELETE /api/task-categories/{id}", s.pgDeleteTaskCategory)
	mux.HandleFunc("POST /api/tasks/category/batch", s.updateTasksCategoryBatch)
	mux.HandleFunc("GET /api/task-templates", s.pgListTaskTemplates)
	mux.HandleFunc("POST /api/task-templates", s.pgCreateTaskTemplate)
	mux.HandleFunc("PATCH /api/task-templates/{id}", s.pgUpdateTaskTemplate)
	mux.HandleFunc("DELETE /api/task-templates/{id}", s.pgDeleteTaskTemplate)
	mux.HandleFunc("GET /api/tasks/{id}", s.getTask)
	mux.HandleFunc("GET /api/tasks/{id}/egress", s.taskEgress)                     // issue #39: 읽기 전용 출구 영수증
	mux.HandleFunc("GET /api/tasks/{id}/program-profile", s.getTaskProgramProfile) // v0.4.112
	mux.HandleFunc("PUT /api/tasks/{id}/program-profile", s.putTaskProgramProfile) // v0.4.112
	mux.HandleFunc("PATCH /api/tasks/{id}", s.updateTaskMetadata)
	mux.HandleFunc("PATCH /api/tasks/{id}/category", s.updateTaskCategory)
	// 작업 수준 자산 차단/허용 규칙
	mux.HandleFunc("GET /api/tasks/{id}/intercept-rules", s.taskInterceptListRules)
	mux.HandleFunc("POST /api/tasks/{id}/intercept-rules", s.taskInterceptCreateRule)
	mux.HandleFunc("PUT /api/tasks/{id}/intercept-rules/{rid}", s.taskInterceptUpdateRule)
	mux.HandleFunc("DELETE /api/tasks/{id}/intercept-rules/{rid}", s.taskInterceptDeleteRule)
	mux.HandleFunc("POST /api/tasks/{id}/intercept-rules/{rid}/toggle", s.taskInterceptToggleRule)
	mux.HandleFunc("POST /api/tasks/control/batch", s.controlTasksBatch)
	mux.HandleFunc("POST /api/tasks/batch", s.createTasksBatch)
	mux.HandleFunc("GET /api/sidebar-status", s.sidebarStatus)
	mux.HandleFunc("GET /api/tasks/{id}/plan-review", s.planReviewGet)
	mux.HandleFunc("POST /api/tasks/{id}/plan-review", s.planReviewCreate)

	// WebShell 원장(S2): 수동 등록/실행/생존 확인/편집/감사. 모두 기본 JWT 인증.
	mux.HandleFunc("GET /api/webshells", s.listWebshells)
	mux.HandleFunc("POST /api/webshells", s.createWebshell)
	mux.HandleFunc("POST /api/webshells/probe-all", s.probeAllWebshells)
	mux.HandleFunc("PUT /api/webshells/{id}", s.updateWebshell)
	mux.HandleFunc("DELETE /api/webshells/{id}", s.deleteWebshell)
	mux.HandleFunc("POST /api/webshells/{id}/exec", s.execWebshell)
	mux.HandleFunc("POST /api/webshells/{id}/probe", s.probeWebshell)
	mux.HandleFunc("POST /api/webshells/{id}/register-asset", s.registerWebshellAsset)
	mux.HandleFunc("GET /api/webshells/{id}/audit", s.webshellAudit)
	mux.HandleFunc("GET /api/task-archives", s.listTaskArchives)
	mux.HandleFunc("GET /api/task-archives/{id}", s.getTaskArchive)
	mux.HandleFunc("POST /api/tasks/{id}/archive", s.queueTaskArchive)
	mux.HandleFunc("POST /api/tasks/archive/batch", s.queueTaskArchivesBatch)
	mux.HandleFunc("POST /api/task-archives/{id}/restore", s.queueTaskArchiveRestore)
	mux.HandleFunc("POST /api/task-archives/restore/batch", s.restoreTaskArchivesBatch)
	mux.HandleFunc("DELETE /api/task-archives/{id}", s.queueTaskArchiveDelete)
	mux.HandleFunc("POST /api/task-archives/delete/batch", s.deleteTaskArchivesBatch)
	mux.HandleFunc("GET /api/tasks/{id}/coverage", s.taskCoverage)
	mux.HandleFunc("GET /api/tasks/{id}/retest-candidates", s.taskRetestCandidates) // 일괄 재시험 후보 + 최신 재시험 상태(v0.4.27)
	mux.HandleFunc("GET /api/tasks/{id}/coverage-graph", s.taskCoverageGraph)
	mux.HandleFunc("GET /api/tasks/{id}/asset-refs", s.taskAssetRefs)
	mux.HandleFunc("POST /api/tasks/{id}/assets", s.attachTaskAssets)
	mux.HandleFunc("DELETE /api/tasks/{id}/assets/{assetID}", s.detachTaskAsset)
	mux.HandleFunc("GET /api/tasks/{id}/intent-assets", s.taskIntentAssets)

	// 작업 공간 파일 관리자(workDir 대상)
	mux.HandleFunc("GET /api/workspace/list", s.wsList)
	mux.HandleFunc("GET /api/workspace/read", s.wsRead)
	mux.HandleFunc("POST /api/workspace/write", s.wsWrite)
	mux.HandleFunc("POST /api/workspace/mkdir", s.wsMkdir)
	mux.HandleFunc("DELETE /api/workspace/delete", s.wsDelete)
	mux.HandleFunc("GET /api/workspace/download", s.wsDownload)
	mux.HandleFunc("POST /api/workspace/upload", s.wsUpload)
	mux.HandleFunc("GET /api/tasks/{id}/scope", s.taskScopeList)
	mux.HandleFunc("POST /api/tasks/{id}/scope", s.taskScopeAdd)
	mux.HandleFunc("DELETE /api/tasks/{id}/scope/{sid}", s.taskScopeDelete)
	mux.HandleFunc("POST /api/tasks/{id}/scope/{sid}/approve", s.taskScopeApprove) // S1: 운영자가 agent의 범위 요청을 승인
	mux.HandleFunc("POST /api/tasks/{id}/scope/{sid}/reject", s.taskScopeReject)   // S1: 요청 거부(같은 값 재신청은 오류)
	mux.HandleFunc("GET /api/tasks/{id}/quarantine", s.taskQuarantineList)         // S1b: 범위 밖 자산 격리 구역
	mux.HandleFunc("DELETE /api/tasks/{id}/quarantine/{qid}", s.taskQuarantineDelete)
	mux.HandleFunc("GET /api/tasks/{id}/scope-violations", s.taskScopeViolations)  // S2: 범위 이탈 기록(최근 기록 + 24h 카운트)
	mux.HandleFunc("GET /api/tasks/{id}/goals", s.listGoals)                       // 목표 관리: 이 작업의 모든 목표 나열
	mux.HandleFunc("POST /api/tasks/{id}/goals", s.addGoal)                        // 목표 관리: 사람이 목표 추가(작업 부활)
	mux.HandleFunc("PATCH /api/tasks/{id}/goals/{gid}", s.editGoal)                // 목표 관리: 목표 수정(작업 부활)
	mux.HandleFunc("DELETE /api/tasks/{id}/goals/{gid}", s.deleteGoal)             // 목표 관리: 목표 하드 삭제(부활 안 함)
	mux.HandleFunc("GET /api/tasks/{id}/constraints", s.listConstraints)           // 제약 관리: 이 작업의 작업 제약 나열
	mux.HandleFunc("POST /api/tasks/{id}/constraints", s.addConstraint)            // 제약 관리: 제약 추가(planner에 안 알림)
	mux.HandleFunc("PATCH /api/tasks/{id}/constraints/{cid}", s.editConstraint)    // 제약 관리: 제약 수정
	mux.HandleFunc("DELETE /api/tasks/{id}/constraints/{cid}", s.deleteConstraint) // 제약 관리: 제약 삭제
	mux.HandleFunc("POST /api/tasks/{id}/control", s.control)
	mux.HandleFunc("POST /api/tasks/{id}/finish", s.finishTaskManual)             // 사람의 작업 종료 마감(autopilot 무한 루프 수정, 4차 P1)
	mux.HandleFunc("POST /api/tasks/{id}/restart", s.restartTask)                 // 타임아웃 작업 재시작(issue #110: timeout → running 이어 실행)
	mux.HandleFunc("POST /api/tasks/{id}/reopen", s.reopenTask)                   // 종료 상태 복구 이어 실행(7차 A11): 진행/취약점/자산 전부 유지, 예산 초기화
	mux.HandleFunc("POST /api/tasks/{id}/autopilot", s.taskAutopilot)             // 원클릭 자율 추진(스위치 + 선택적 복구)
	mux.HandleFunc("GET /api/tasks/{id}/autopilot/events", s.taskAutopilotEvents) // 자율 추진 이벤트 타임라인(v0.4.68 페이지 보충)
	mux.HandleFunc("PUT /api/tasks/{id}/llm", s.updateTaskLLMProfiles)
	mux.HandleFunc("GET /api/tasks/{id}/llm/resolution", s.taskLLMResolutionHandler)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/control", s.controlIntent)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/messages", s.sendWorkerMessage)
	mux.HandleFunc("POST /api/tasks/{id}/intents/{iid}/rerun", s.rerunIntent)    // blocked/exhausted/stopped 의도 하나 다시 실행
	mux.HandleFunc("POST /api/tasks/{id}/intents/rerun-blocked", s.rerunBlocked) // 이 작업의 blocked 의도 전부 일괄 다시 실행
	mux.HandleFunc("POST /api/active", s.setActive)

	mux.HandleFunc("GET /api/version", s.version)
	mux.HandleFunc("GET /api/llm", s.getLLM)
	mux.HandleFunc("POST /api/llm", s.setLLM)
	mux.HandleFunc("POST /api/llm/test", s.testLLM)

	// asset system
	mux.HandleFunc("GET /api/assets", s.listAssets)
	mux.HandleFunc("GET /api/assets/counts", s.assetCounts)
	mux.HandleFunc("POST /api/assets", s.insertAssets)
	mux.HandleFunc("DELETE /api/assets", s.deleteAssets)

	// company system
	mux.HandleFunc("GET /api/companies", s.listCompanies)
	mux.HandleFunc("POST /api/companies", s.createCompany)
	mux.HandleFunc("GET /api/companies/{id}", s.getCompany)
	mux.HandleFunc("DELETE /api/companies/{id}", s.deleteCompany)
	mux.HandleFunc("POST /api/companies/{id}/scope", s.addCompanyScope)
	mux.HandleFunc("POST /api/companies/{id}/scope/{sid}/approve", s.companyScopeApprove) // S1b: 기업 범위 승인
	mux.HandleFunc("POST /api/companies/{id}/scope/{sid}/reject", s.companyScopeReject)
	mux.HandleFunc("POST /api/companies/reattribute", s.reattribute)

	mux.HandleFunc("GET /api/exploration/frontier", s.frontier)
	mux.HandleFunc("GET /api/exploration/findings", s.findings)
	mux.HandleFunc("GET /api/exploration/findings/groups", s.findingGroups)
	mux.HandleFunc("GET /api/exploration/findings/asset-tree", s.findingAssetTree)
	mux.HandleFunc("GET /api/exploration/findings/stats", s.findingStats)
	mux.HandleFunc("GET /api/exploration/findings/export", s.findingsExport)
	s.registerFindingTraffic(mux)
	mux.HandleFunc("GET /api/exploration/findings/{id}", s.getFinding)
	mux.HandleFunc("GET /api/exploration/findings/{id}/lineage", s.findingLineage)
	mux.HandleFunc("POST /api/exploration/findings/{id}/deepen", s.deepenFinding)
	mux.HandleFunc("GET /api/exploration/findings/{id}/retests", s.listFindingRetests)
	mux.HandleFunc("GET /api/exploration/findings/retests/active", s.listActiveFindingRetests)
	mux.HandleFunc("POST /api/exploration/findings/{id}/retests", s.startFindingRetest)
	mux.HandleFunc("PATCH /api/exploration/findings/{id}", s.patchFinding)
	mux.HandleFunc("DELETE /api/exploration/findings/{id}", s.deleteFinding)
	mux.HandleFunc("GET /api/exploration/intents", s.intents)
	mux.HandleFunc("GET /api/exploration/graph", s.explorationGraph)
	mux.HandleFunc("GET /api/exploration/nodes", s.explorationNodes)
	mux.HandleFunc("GET /api/exploration/activity", s.activity)
	mux.HandleFunc("GET /api/exploration/activity/history", s.activityHistory)
	mux.HandleFunc("GET /api/exploration/main-sessions", s.mainSessions)
	mux.HandleFunc("POST /api/exploration/main-session/new", s.newMainSession)
	mux.HandleFunc("GET /api/exploration/activity/stream", s.streamActivity)
	mux.HandleFunc("GET /api/exploration/activity/{seq}", s.activityDetail)
	mux.HandleFunc("GET /api/exploration/tokens", s.tokenStats)
	mux.HandleFunc("GET /api/tokens/daily", s.tokenDailyStats)
	mux.HandleFunc("GET /api/tokens/conversations", s.conversationTokens)
	mux.HandleFunc("GET /api/tokens/usage", s.pgUsageStats)            // 전역 llm_usage 집계(대시보드 새 뷰)
	mux.HandleFunc("GET /api/tokens/cost", s.pgUsageCost)              // 비용 추정(내장 참고 가격, ?task=로 단일 작업)
	mux.HandleFunc("POST /api/tasks/{id}/auth-check", s.taskAuthCheck) // 로그인 자격 증명 자체 점검(실제 로그인 요청을 한 번 보냄)
	// 작업 수준 다역할 자격 증명 풀(#24): 비밀은 DB에만. 목록은 has_* 표시만 반환.
	mux.HandleFunc("GET /api/tasks/{id}/credentials", s.pgTaskCredentials)
	mux.HandleFunc("POST /api/tasks/{id}/credentials", s.pgCreateTaskCredential)
	mux.HandleFunc("PUT /api/tasks/{id}/credentials/{cid}", s.pgUpdateTaskCredential)
	mux.HandleFunc("DELETE /api/tasks/{id}/credentials/{cid}", s.pgDeleteTaskCredential)
	mux.HandleFunc("POST /api/tasks/{id}/credentials/{cid}/check", s.pgCheckTaskCredential)
	// 증거 첨부(v0.5.0): 목록 / 단일 파일 다운로드 / 증거 패키지 zip.
	mux.HandleFunc("GET /api/tasks/{id}/artifacts", s.listTaskArtifacts)
	mux.HandleFunc("PATCH /api/tasks/{id}/artifacts/{aid}", s.patchTaskArtifact)    // 소속 변경(작업 수준 ↔ 취약점)
	mux.HandleFunc("DELETE /api/tasks/{id}/artifacts/{aid}", s.deleteTaskArtifact)  // 첨부 삭제(#50: 할당량 해제)
	mux.HandleFunc("POST /api/tasks/{id}/artifacts/scan", s.scanTaskArtifacts)      // 과거 디렉터리 보충 등록
	mux.HandleFunc("POST /api/tasks/{id}/artifacts/auto-bind", s.autoBindArtifacts) // 지능 연관(v0.4.42)
	mux.HandleFunc("GET /api/tasks/{id}/artifacts/export", s.exportTaskArtifacts)
	mux.HandleFunc("GET /api/tasks/{id}/artifacts/{aid}", s.serveTaskArtifact)
	mux.HandleFunc("GET /api/tasks/{id}/artifacts/{aid}/preview/{page}", s.serveArtifactPreview)
	mux.HandleFunc("GET /api/tasks/{id}/artifacts/{aid}/data-preview", s.serveArtifactDataPreview) // 데이터 파일 온라인 보기(v0.4.41)
	mux.HandleFunc("POST /api/tasks/{id}/artifacts/{aid}/preview", s.regenerateArtifactPreview)

	mux.HandleFunc("GET /api/audit", s.getAudit)
	mux.HandleFunc("POST /api/gc", s.gc)
	mux.HandleFunc("GET /api/traffic", s.getTraffic)
	mux.HandleFunc("GET /api/traffic/hosts", s.getTrafficHosts)
	mux.HandleFunc("DELETE /api/traffic", s.deleteTraffic)
	mux.HandleFunc("DELETE /api/traffic/hosts", s.deleteTrafficHosts)
	mux.HandleFunc("DELETE /api/traffic/all", s.deleteAllTraffic)
	mux.HandleFunc("GET /api/traffic/retention", s.getTrafficRetention)
	mux.HandleFunc("POST /api/traffic/retention", s.runTrafficRetentionHandler)
	mux.HandleFunc("GET /api/cleanup/jobs", s.listCleanupJobs)
	mux.HandleFunc("POST /api/cleanup/jobs/{id}/retry", s.retryCleanupJob)
	mux.HandleFunc("GET /api/traffic/exchange", s.getTrafficExchange)
	mux.HandleFunc("GET /api/traffic/blob", s.getTrafficBlob)
	mux.HandleFunc("GET /api/commands", s.pgListCommands)
	mux.HandleFunc("GET /api/commands/stats", s.pgToolStats) // 도구별 호출 횟수 집계
	mux.HandleFunc("GET /api/llm/records", s.pgListLLMRecords)
	mux.HandleFunc("DELETE /api/llm/records", s.pgDeleteLLMRecords)
	mux.HandleFunc("GET /api/llm/records/tasks", s.pgLLMTasks)
	mux.HandleFunc("GET /api/llm/records/by-model", s.pgTokenByModel) // 모델별로 이 작업의 token 사용량 집계
	mux.HandleFunc("GET /api/llm/records/{id}", s.pgGetLLMRecord)
	// 진단 패키지: GET으로 zip 다운로드(설정/작업/의도/궤적/로그/트래픽/프록시 실행 상태. 트래픽 본문과 자격 증명 미포함)
	mux.HandleFunc("GET /api/diagnostics/export", s.handleDiagnosticsExport)
	mux.HandleFunc("GET /api/settings", s.getSettings)
	mux.HandleFunc("PUT /api/settings", s.putSettings)
	// 자원 자동 조절: 용량/계획/근거, 자동/수동, 문턱과 수동 덮어쓰기.
	mux.HandleFunc("GET /api/resource", s.resourceGet)
	mux.HandleFunc("PUT /api/resource", s.resourcePut)
	mux.HandleFunc("POST /api/resource/retune", s.resourceRetune)
	// 내장 HTTPS와 인증서 관리.
	mux.HandleFunc("GET /api/tls/status", s.tlsStatus)
	mux.HandleFunc("PUT /api/tls/settings", s.tlsSaveSettings)
	// 관리면 강화(issue #34): Host 화이트리스트/경로 접두, 경계 변경은 현재 비밀번호 요구.
	mux.HandleFunc("GET /api/admin/hardening", s.adminHardeningGet)
	mux.HandleFunc("PUT /api/admin/hardening", s.adminHardeningPut)
	// TOTP 2차 요소(issue #34): 관리 엔드포인트는 requireAuth. 로그인 검증은 /api/auth/.
	mux.HandleFunc("GET /api/mfa/status", s.mfaStatus)
	mux.HandleFunc("POST /api/mfa/setup", s.mfaSetup)
	mux.HandleFunc("POST /api/mfa/enable", s.mfaEnable)
	mux.HandleFunc("POST /api/mfa/disable", s.mfaDisable)
	mux.HandleFunc("POST /api/mfa/recovery-codes/regenerate", s.mfaRegenerateRecovery)
	mux.HandleFunc("POST /api/tls/import", s.tlsImport)
	mux.HandleFunc("POST /api/tls/selfsigned", s.tlsSelfSigned)
	mux.HandleFunc("POST /api/tls/acme", s.tlsACMECreate)
	mux.HandleFunc("POST /api/tls/acme/cancel", s.tlsACMECancel)
	mux.HandleFunc("GET /api/tls/ca.pem", s.tlsCA)
	mux.HandleFunc("POST /api/tls/restart", s.tlsRestart)
	// 취약점 IM 알림. 채널은 「다중 인스턴스 + 각자 필터 규칙」 자원이라 평평한
	// /api/settings 키-값에 끼워 넣지 않고 별도 REST API 묶음으로 둠.
	mux.HandleFunc("GET /api/notify/meta", s.notifyMeta)
	mux.HandleFunc("GET /api/notify/channels", s.notifyListChannels)
	mux.HandleFunc("POST /api/notify/channels", s.notifyCreateChannel)
	mux.HandleFunc("PATCH /api/notify/channels/{id}", s.notifyUpdateChannel)
	mux.HandleFunc("DELETE /api/notify/channels/{id}", s.notifyDeleteChannel)
	mux.HandleFunc("POST /api/notify/channels/{id}/test", s.notifyTestChannel)
	mux.HandleFunc("GET /api/notify/deliveries", s.notifyListDeliveries)
	mux.HandleFunc("POST /api/notify/deliveries/{id}/retry", s.notifyRetryDelivery)
	mux.HandleFunc("GET /api/vulnintel/status", s.vulnintelStatus)
	mux.HandleFunc("PUT /api/vulnintel/config", s.vulnintelSaveConfig)
	mux.HandleFunc("POST /api/vulnintel/sync", s.vulnintelSyncNow)
	mux.HandleFunc("POST /api/vulnintel/sync/cancel", s.vulnintelSyncCancel)
	mux.HandleFunc("POST /api/vulnintel/probe", s.vulnintelProbe)
	// 지식 베이스(KB v2): 관리 페이지 목록/통계/facets + 검색 품질 요약.
	mux.HandleFunc("GET /api/knowledge", s.kbList)
	mux.HandleFunc("POST /api/knowledge", s.kbCreate)
	mux.HandleFunc("GET /api/knowledge/stats", s.kbStats)
	mux.HandleFunc("GET /api/knowledge/facets", s.kbFacets)
	mux.HandleFunc("GET /api/knowledge/retrieval-stats", s.kbRetrievalStats)
	mux.HandleFunc("PATCH /api/knowledge/{id}", s.kbUpdate)
	mux.HandleFunc("DELETE /api/knowledge/{id}", s.kbDelete)
	mux.HandleFunc("GET /api/proxypool", s.proxyPoolGet)
	mux.HandleFunc("PUT /api/proxypool", s.proxyPoolPut)
	mux.HandleFunc("POST /api/proxypool/bulk", s.proxyPoolBulk)
	mux.HandleFunc("POST /api/proxypool/check", s.proxyPoolCheck)
	mux.HandleFunc("POST /api/proxypool/detect-local", s.proxyPoolDetectLocal)
	mux.HandleFunc("POST /api/proxypool/subscription/fetch", s.proxyPoolSubscriptionFetch)
	mux.HandleFunc("GET /api/proxypool/singbox", s.proxyPoolSingboxStatus)
	mux.HandleFunc("GET /api/proxypool/singbox/config", s.proxyPoolSingboxConfig)
	mux.HandleFunc("POST /api/proxypool/singbox/install", s.proxyPoolSingboxInstall)
	mux.HandleFunc("POST /api/proxypool/singbox/start", s.proxyPoolSingboxStart)
	mux.HandleFunc("POST /api/proxypool/singbox/delays", s.proxyPoolSingboxDelays)
	mux.HandleFunc("POST /api/proxypool/singbox/stop", s.proxyPoolSingboxStop)
	// SSH 점프 호스트 출구: 점프 호스트 등록 → 로컬 SOCKS5 → 입구 주소를 프록시 풀에 편입.
	mux.HandleFunc("GET /api/egress/ssh", s.listSSHProviders)
	mux.HandleFunc("POST /api/egress/ssh", s.createSSHProvider)
	mux.HandleFunc("DELETE /api/egress/ssh/{id}", s.deleteSSHProvider)
	mux.HandleFunc("POST /api/egress/ssh/{id}/start", s.startSSHProvider)
	mux.HandleFunc("POST /api/egress/ssh/{id}/stop", s.stopSSHProvider)
	mux.HandleFunc("POST /api/egress/ssh/{id}/use", s.useSSHProvider)
	mux.HandleFunc("POST /api/settings/web-search/test", s.testWebSearch)
	mux.HandleFunc("GET /api/report", s.getReport)
	mux.HandleFunc("GET /api/report/export", s.exportTaskDocx)
	mux.HandleFunc("GET /api/findings/{id}/export", s.exportFindingDocx)
	mux.HandleFunc("GET /api/findings/{id}/regression", s.findingRegression)
	mux.HandleFunc("POST /api/findings/{id}/regression/check", s.checkFindingRegression)
	mux.HandleFunc("GET /api/tools/inventory", s.toolsInventory)
	// 호스트 환경: 건강 검진(원클릭 설치 가능 여부 포함) + 원클릭 설치(권한 도우미 pojun-hostd 경유)
	mux.HandleFunc("GET /api/hostenv/status", s.hostenvStatus)
	mux.HandleFunc("PUT /api/hostenv/sources", s.hostenvSaveSources)
	mux.HandleFunc("GET /api/c2/config", s.c2ConfigGet)
	mux.HandleFunc("PUT /api/c2/config", s.c2ConfigPut)
	mux.HandleFunc("GET /api/listeners", s.listenerList)
	mux.HandleFunc("POST /api/listeners", s.listenerStart)
	mux.HandleFunc("GET /api/listeners/{name}", s.listenerSessions)
	mux.HandleFunc("POST /api/listeners/{name}/stop", s.listenerStop)
	// 네이티브 C2(스크립트 임플란트): 리스너/페이로드/세션/작업/승인/이벤트. beacon 엔드포인트는 이
	// 라우트 묶음에 없음(리스너가 스스로 리슨하는 포트). 여기는 전부 관리자 JWT API.
	mux.HandleFunc("GET /api/c2n/listeners", s.c2ListListeners)
	mux.HandleFunc("POST /api/c2n/listeners", s.c2CreateListener)
	mux.HandleFunc("POST /api/c2n/listeners/{id}/start", s.c2StartListener)
	mux.HandleFunc("POST /api/c2n/listeners/{id}/stop", s.c2StopListener)
	mux.HandleFunc("DELETE /api/c2n/listeners/{id}", s.c2DeleteListener)
	mux.HandleFunc("POST /api/c2n/listeners/{id}/payload", s.c2GeneratePayload)
	mux.HandleFunc("GET /api/c2n/sessions", s.c2ListSessions)
	mux.HandleFunc("POST /api/c2n/sessions/{id}/approve", s.c2SessionApprove)
	mux.HandleFunc("GET /api/c2n/sessions/{id}/tasks", s.c2SessionTasks)
	mux.HandleFunc("POST /api/c2n/sessions/{id}/tasks", s.c2SessionTasks)
	mux.HandleFunc("POST /api/c2n/tasks/{id}/approve", s.c2TaskApprove)
	mux.HandleFunc("POST /api/c2n/tasks/{id}/cancel", s.c2TaskCancel)
	mux.HandleFunc("GET /api/c2n/events", s.c2ListEvents)
	// Red/Purple Team 운영 API: MITRE ATT&CK 타임라인/내비게이터, 공격 경로, 자격 증명 매트릭스, RoE 정책
	mux.HandleFunc("GET /api/tasks/{id}/attack-timeline", s.taskAttackTimeline)
	mux.HandleFunc("GET /api/tasks/{id}/attack-navigator", s.taskAttackNavigator)
	mux.HandleFunc("GET /api/tasks/{id}/attack-path", s.taskAttackPath)
	mux.HandleFunc("GET /api/tasks/{id}/credential-matrix", s.taskCredentialMatrix)
	mux.HandleFunc("PUT /api/findings/{id}/redteam-meta", s.findingUpdateRedTeamMeta)
	mux.HandleFunc("GET /api/roe/policy", s.roePolicyGet)
	mux.HandleFunc("PUT /api/roe/policy", s.roePolicyPut)
	// Payload Lab: 템플릿/인코딩/해시/자체 점검. 파일만 생성하고 실행/자동 전달 안 함.
	mux.HandleFunc("GET /api/payload-lab/templates", s.payloadLabTemplates)
	mux.HandleFunc("POST /api/payload-lab/build", s.payloadLabBuild)
	mux.HandleFunc("GET /api/payload-lab/builds", s.payloadLabBuilds)
	mux.HandleFunc("GET /api/payload-lab/builds/{id}/download", s.payloadLabDownload)
	mux.HandleFunc("POST /api/payload-lab/scan", s.payloadLabScan)
	mux.HandleFunc("POST /api/hostenv/install", s.hostenvInstall)
	mux.HandleFunc("POST /api/hostenv/install-batch", s.hostenvInstallBatch)
	mux.HandleFunc("GET /api/hostenv/jobs/{id}", s.hostenvJob)
	mux.HandleFunc("POST /api/hostenv/jobs/{id}/cancel", s.hostenvCancel)
	mux.HandleFunc("POST /api/hostenv/proxy-check", s.hostenvProxyCheck)
	// AI 환경 수리(issue #104): 전역 hostfix 세션의 멱등 입구. 메시지 전송은
	// /api/conversations/{id}/messages 기존 경로 재사용.
	mux.HandleFunc("GET /api/hostenv/fix", s.hostFixGet)
	mux.HandleFunc("POST /api/hostenv/fix", s.hostFixCreate)
	mux.HandleFunc("GET /api/chat/mentions", s.searchChatMentions)
	mux.HandleFunc("POST /api/chat", s.chat)
	mux.HandleFunc("POST /api/chat/upload", s.chatUpload) // 방식 1 파일 업로드: 세션/작업 작업 디렉터리 uploads/에 저장
	mux.HandleFunc("GET /api/tasks/{id}/chat/status", s.taskChatStatus)
	mux.HandleFunc("POST /api/tasks/{id}/chat/stop", s.stopChat)

	// --- 관리 백엔드 API (PostgreSQL 데이터 소스. 새 DB와 관리 백엔드 방안) ---
	mux.HandleFunc("DELETE /api/tasks/{id}", s.pgDeleteTask)
	// Agents
	// conversations (chat page)
	mux.HandleFunc("GET /api/conversations", s.pgListConversations)
	mux.HandleFunc("POST /api/conversations", s.pgCreateConversation)
	mux.HandleFunc("POST /api/conversations/delete/batch", s.pgDeleteConversationsBatch)
	mux.HandleFunc("PATCH /api/conversations/{id}", s.pgRenameConversation)
	mux.HandleFunc("PATCH /api/conversations/{id}/profile", s.pgUpdateConversation)
	mux.HandleFunc("DELETE /api/conversations/{id}", s.pgDeleteConversation)
	mux.HandleFunc("GET /api/conversations/{id}/messages", s.pgConversationMessages)
	mux.HandleFunc("POST /api/conversations/{id}/messages", s.pgSendConversationMessage)
	mux.HandleFunc("POST /api/conversations/{id}/stop", s.pgStopConversation)
	mux.HandleFunc("GET /api/conversations/{id}/messages/{seq}", s.pgConversationMsgDetail)

	mux.HandleFunc("GET /api/agents", s.pgListAgents)
	mux.HandleFunc("POST /api/agents", s.pgCreateAgent)
	mux.HandleFunc("GET /api/agents/{key}", s.pgGetAgent)
	mux.HandleFunc("PATCH /api/agents/{key}", s.pgUpdateAgent)
	mux.HandleFunc("DELETE /api/agents/{key}", s.pgDeleteAgent)
	mux.HandleFunc("PUT /api/agents/{key}/config", s.pgSaveAgentConfig)
	mux.HandleFunc("PUT /api/agents/{key}/prompt", s.pgSavePrompt)
	mux.HandleFunc("POST /api/agents/{key}/prompt/reset", s.pgResetPrompt)
	mux.HandleFunc("PUT /api/agents/{key}/wrapup", s.pgSaveWrapup)
	mux.HandleFunc("POST /api/agents/{key}/wrapup/reset", s.pgResetWrapup)
	mux.HandleFunc("PUT /api/agents/{key}/wrapup/task-timeout", s.pgSaveTaskTimeoutWrapup)
	mux.HandleFunc("POST /api/agents/{key}/wrapup/task-timeout/reset", s.pgResetTaskTimeoutWrapup)
	mux.HandleFunc("GET /api/agents/{key}/triggers", s.pgListTriggers)
	mux.HandleFunc("POST /api/agents/{key}/triggers", s.pgCreateTrigger)
	mux.HandleFunc("PATCH /api/triggers/{id}", s.pgUpdateTrigger)
	mux.HandleFunc("DELETE /api/triggers/{id}", s.pgDeleteTrigger)
	mux.HandleFunc("GET /api/agents/{key}/prompts", s.pgListPromptVersions)
	mux.HandleFunc("GET /api/agents/{key}/variables", s.pgPromptVars)
	mux.HandleFunc("POST /api/agents/{key}/prompt/preview", s.pgPreviewPrompt)
	mux.HandleFunc("GET /api/agents/{key}/prompt/chain", s.pgAgentPromptChain)
	mux.HandleFunc("GET /api/agents/{key}/llm-effort-overrides", s.pgAgentEffortOverrides)
	mux.HandleFunc("PUT /api/agents/{key}/llm-effort-overrides/{profile_id}", s.pgSaveAgentEffortOverride)
	mux.HandleFunc("DELETE /api/agents/{key}/llm-effort-overrides/{profile_id}", s.pgDeleteAgentEffortOverride)
	mux.HandleFunc("GET /api/agents/{key}/llm-prompt-overrides", s.pgAgentPromptOverrides)
	mux.HandleFunc("PUT /api/agents/{key}/llm-prompt-overrides/{profile_id}", s.pgSaveAgentPromptOverride)
	mux.HandleFunc("DELETE /api/agents/{key}/llm-prompt-overrides/{profile_id}", s.pgDeleteAgentPromptOverride)
	mux.HandleFunc("GET /api/agents/{key}/llm-route", s.pgAgentLLMRoute)
	mux.HandleFunc("GET /api/agents/{key}/visibility", s.pgGetAgentVisibility)
	mux.HandleFunc("PUT /api/agents/{key}/visibility", s.pgSetAgentVisibility)
	// 내장 도구 카탈로그(설명/인자 기본값 수정 가능, agent별 바인딩. key와 handler는 코드 계층)
	mux.HandleFunc("GET /api/tools", s.pgListTools)
	mux.HandleFunc("PUT /api/tools/{key}", s.pgUpdateTool)
	mux.HandleFunc("POST /api/tools/custom", s.pgCreateCustomTool)
	mux.HandleFunc("POST /api/tools/custom/test", s.pgTestCustomTool)
	mux.HandleFunc("PUT /api/tools/custom/{key}", s.pgUpdateCustomTool)
	mux.HandleFunc("DELETE /api/tools/custom/{key}", s.pgDeleteCustomTool)
	mux.HandleFunc("POST /api/settings/python/detect", s.pgDetectPython)
	mux.HandleFunc("POST /api/tools/{key}/reset", s.pgResetTool)
	// MCP CRUD
	mux.HandleFunc("GET /api/mcp", s.pgListMCP)
	mux.HandleFunc("POST /api/mcp", s.pgSaveMCP)
	mux.HandleFunc("DELETE /api/mcp/{id}", s.pgDeleteMCP)
	mux.HandleFunc("GET /api/mcp/{id}/tools", s.pgMCPTools)
	mux.HandleFunc("POST /api/mcp/{id}/refresh", s.pgRefreshMCP)
	// Shodan 연결 테스트(API 키 있으면 /api-info 확인, 비어 있으면 무료 InternetDB 탐지).
	mux.HandleFunc("POST /api/mcp/shodan/test", s.testShodanConfig)
	// 자산 동기화 — reNgine-ng 데이터 소스
	mux.HandleFunc("GET /api/sync/rengine/status", s.syncRengineStatus)
	mux.HandleFunc("POST /api/sync/rengine/datasource", s.syncRengineDatasource)
	mux.HandleFunc("GET /api/sync/rengine/projects", s.syncRengineProjects)
	mux.HandleFunc("GET /api/sync/rengine/scans", s.syncRengineScans)
	mux.HandleFunc("POST /api/sync/rengine/sync", s.syncRengineRun)
	// Skill CRUD (파일 시스템)
	mux.HandleFunc("GET /api/skills", s.fsListSkills)
	mux.HandleFunc("POST /api/skills", s.fsCreateSkill)
	mux.HandleFunc("POST /api/skills/upload", s.fsUploadSkill)
	mux.HandleFunc("DELETE /api/skills/{name}", s.fsDeleteSkill)
	mux.HandleFunc("GET /api/skills/missing", s.fsMissingSkills)   // 미적중(호출하려 했지만 없는) skill 이름
	mux.HandleFunc("GET /api/skills/{name}/usage", s.fsSkillUsage) // skill 하나의 최근 호출
	mux.HandleFunc("PUT /api/skills/{name}/meta", s.fsUpdateSkillMeta)
	mux.HandleFunc("POST /api/skills/{name}/dirs", s.fsCreateDir)
	mux.HandleFunc("GET /api/skills/{name}/files", s.fsListFiles)
	// {file...} captures path segments including slashes (e.g. scripts/extract.py)
	mux.HandleFunc("GET /api/skills/{name}/files/{file...}", s.fsReadFile)
	mux.HandleFunc("PUT /api/skills/{name}/files/{file...}", s.fsWriteFile)
	mux.HandleFunc("DELETE /api/skills/{name}/files/{file...}", s.fsDeletePath)
	// MCP 자원 쪽 가시성(더 구체적인 skill 라우트가 우선 일치)
	mux.HandleFunc("GET /api/visibility/{kind}/{id}", s.pgResourceVisibility)
	mux.HandleFunc("POST /api/visibility/toggle", s.pgToggleVisibility)
	// Skill 가시성(이름 기준, 더 구체적이라 위의 와일드카드 라우트보다 우선)
	mux.HandleFunc("GET /api/visibility/skill/{name}", s.pgSkillVisibility)
	mux.HandleFunc("POST /api/visibility/skill/toggle", s.pgToggleSkillVisibility)
	// LLM 多 profile
	mux.HandleFunc("GET /api/llm/profiles", s.pgListProfiles)
	mux.HandleFunc("POST /api/llm/profiles", s.pgSaveProfile)
	mux.HandleFunc("POST /api/llm/vision-probe", s.llmVisionProbe)
	mux.HandleFunc("DELETE /api/llm/profiles/{id}", s.pgDeleteProfile)
	mux.HandleFunc("POST /api/llm/profiles/active", s.pgActivateProfile)
	mux.HandleFunc("GET /api/llm/retry-policy", s.pgGetLLMRetryPolicy)
	mux.HandleFunc("POST /api/llm/retry-policy", s.pgSaveLLMRetryPolicy)
	mux.HandleFunc("GET /api/llm/pool", s.pgLLMPoolStatus)
	mux.HandleFunc("POST /api/llm/pool/reset", s.pgLLMPoolReset)
	mux.HandleFunc("POST /api/llm/models", s.pgListModels)
	// LLM 한도 카드(v0.11 이식): 공급사 요금제/잔액을 읽기 전용 표시. 조회 실패는 카드 문구에만 영향.
	mux.HandleFunc("GET /api/llm/quotas", s.listLLMQuotas)
	mux.HandleFunc("POST /api/llm/quotas/refresh", s.refreshAllLLMQuotas)
	mux.HandleFunc("POST /api/llm/profiles/{id}/quota", s.saveLLMQuota)
	mux.HandleFunc("POST /api/llm/profiles/{id}/quota/refresh", s.refreshLLMQuotaHandler)
	// 업체 지식 계층(v0.4.91 설정 리팩터, 읽기 전용 증분): 프리셋 목록 / 모델 메타데이터 추론 / 연결 분류
	mux.HandleFunc("GET /api/llm/presets", s.llmPresets)
	mux.HandleFunc("GET /api/llm/model-meta", s.llmModelMeta)
	mux.HandleFunc("POST /api/llm/check", s.llmCheck)
	// Base URL 정규화 안내와 자동 탐지(저장 전 즉시 안내 / 저장 후 실측해 다시 씀).
	mux.HandleFunc("POST /api/llm/url-hint", s.llmURLHint)
	mux.HandleFunc("POST /api/llm/probe", s.llmProbe)

	// 차단 규칙 관리
	mux.HandleFunc("GET /api/intercept/rules", s.interceptListRules)
	mux.HandleFunc("POST /api/intercept/rules", s.interceptCreateRule)
	mux.HandleFunc("PUT /api/intercept/rules/{id}", s.interceptUpdateRule)
	mux.HandleFunc("DELETE /api/intercept/rules/{id}", s.interceptDeleteRule)
	mux.HandleFunc("POST /api/intercept/rules/{id}/toggle", s.interceptToggleRule)

	// 자산 차단 규칙 관리(전역 블랙리스트: 도메인/IP/URL/CIDR)
	mux.HandleFunc("GET /api/asset-intercept/rules", s.assetInterceptListRules)
	mux.HandleFunc("POST /api/asset-intercept/rules", s.assetInterceptCreateRule)
	mux.HandleFunc("PUT /api/asset-intercept/rules/{id}", s.assetInterceptUpdateRule)
	mux.HandleFunc("DELETE /api/asset-intercept/rules/{id}", s.assetInterceptDeleteRule)
	mux.HandleFunc("POST /api/asset-intercept/rules/{id}/toggle", s.assetInterceptToggleRule)

	mux.HandleFunc("GET /api/intercept/pending", s.interceptListPending)
	mux.HandleFunc("GET /api/intercept/pending/{id}", s.interceptGetOne)
	mux.HandleFunc("POST /api/intercept/pending/{id}/decide", s.interceptDecide)
	mux.HandleFunc("GET /api/intercept/history", s.interceptHistory)
	mux.HandleFunc("GET /api/intercept/history/{id}", s.interceptDetail)
	mux.HandleFunc("GET /api/intercept/history/{id}/execution", s.interceptExecution)
	mux.HandleFunc("GET /api/intercept/task/{taskID}", s.interceptListTaskItems)
	mux.HandleFunc("GET /api/intercept/tool-config", s.interceptGetToolConfig)
	mux.HandleFunc("PUT /api/intercept/tool-config", s.interceptSetToolConfig)
	mux.HandleFunc("GET /api/intercept/judge", s.interceptGetJudgeConfig)
	mux.HandleFunc("PUT /api/intercept/judge", s.interceptSetJudgeConfig)
	mux.HandleFunc("GET /api/intercept/judge/usage", s.interceptJudgeUsage) // 대비 승인의 누적 token 사용량

	// /api/* goes through CORS + JWT; everything else is served by the embedded
	// frontend (public — auth is enforced client-side and on the API). With the
	// no-embed build the webui handler just 404s (run `next dev` separately).
	api := securityHeaders(limitRequestBody(s.requireAuth(mux)))
	root := http.NewServeMux()
	root.Handle("/api/", api)
	// Register the exact /api path too: otherwise ServeMux answers it with a
	// 301 to /api/ (a cacheable redirect that also turns POST into GET), or the
	// frontend shell swallows it.
	root.Handle("/api", api)
	root.Handle("/", s.webuiHandler())
	// 정적 페이지에도 CSP/HSTS/XFO 필요: /api만 감싸면 HTML 응답에 보안 헤더가 없다.
	// API는 안쪽의 같은 이름 미들웨어를 거치며 같은 값을 중복 설정해도 부작용 없음.
	// adminGuard가 껍질 계층에서 Host/접두 판정을 하므로 생기는 400/404도 보안 헤더를 가짐.
	return securityHeaders(s.adminGuard(root))
}

// --- handlers ---

// health는 **미인증** 생존 확인 엔드포인트, deliberately 어떤 신원 정보도 담지 않음 —
// 공인망 배포에서 service 이름과 정확한 버전 번호는 측량 엔진(Shodan/Censys류)이
// body 지문으로 쓰기 가장 쉬운 내용. 버전 조회는 인증된 /api/version으로.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "status": "ok"})
}

// version은 인증된 버전 조회(업데이트 카드가 교체 완료를 폴링). web_build는 내장 프런트엔드의
// 내용 요약: 같은 백엔드 버전에서 프런트엔드를 다시 빌드해도 바뀌며 업데이트 카드와 페이지 자체 점검이 기준.
func (s *Server) version(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"service": "pojun", "version": BuildVersion, "web_build": BuildWeb})
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{}
	out["engine_mode"] = "idle"              // spec enum; overridden below when a task is active
	out["llm_configured"] = s.engine.Ready() // is an LLM provider installed at all
	if tr := s.m.Traffic(); tr != nil {
		c, _ := tr.Count()
		out["traffic"] = c
		out["traffic_enabled"] = true
	}
	if counts, err := s.m.Assets().CountsByType(); err == nil {
		total := 0
		for _, n := range counts {
			total += n
		}
		out["assets"] = total
		out["asset_counts"] = counts
	}

	// resolve the task: explicit ?task=<id> binds to that task (so a detail view
	// never silently follows a globally-changed active task); empty = active.
	taskParam := r.URL.Query().Get("task")
	t := s.m.ResolveTask(taskParam)
	if t == nil {
		if taskParam != "" && taskParam != "active" {
			writeErr(w, 404, "task not found")
			return
		}
		writeJSON(w, 200, out) // no task selected: only global fields
		return
	}
	out["llm_configured"] = s.engine.ReadyFor(t)

	st, _ := t.Store.Stats()
	out["exploration"] = st

	// per-task running state + heartbeat (distinct from "LLM configured").
	intents, _ := t.Store.ListByKind(db.KindIntent, 100000)
	inFlight := 0
	for _, in := range intents {
		if in.State == "running" {
			inFlight++
		}
	}
	goals, _ := t.Store.ListByKind(db.KindGoal, 10000)
	goalsMet := 0
	for _, g := range goals {
		if g.State == "met" {
			goalsMet++
		}
	}
	last := s.engine.LastActivity(t.ID)
	paused := s.engine.IsPaused(t.ID)
	activeCalls := s.engine.ActiveLLMCalls(t.ID)
	running := s.engine.ReadyFor(t) && s.engine.Started(t.ID) && !paused
	// A live event-driven engine with no work is healthy idle. Only a persisted
	// running intent without any corresponding LLM call can be considered stalled.
	stalled := running && activeCalls == 0 && inFlight > 0 && last > 0 && time.Now().Unix()-last > 120

	// engine_mode follows the spec enum (exploring|paused|stalled|idle).
	engineMode := "idle"
	switch {
	case paused:
		engineMode = "paused"
	case stalled:
		engineMode = "stalled"
	case running && activeCalls > 0:
		engineMode = "exploring"
	}
	out["engine_mode"] = engineMode

	out["active_task"] = map[string]any{
		"id": t.ID, "description": t.Description, "goal": t.Goal,
		"running":       running,
		"paused":        paused,
		"engine_mode":   engineMode,
		"in_flight":     inFlight,
		"llm_in_flight": activeCalls,
		"last_activity": last,
		"stalled":       stalled,
		"goals_total":   len(goals),
		"goals_met":     goalsMet,
	}
	writeJSON(w, 200, out)
}

func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	active := ""
	if t := s.m.ActiveTask(); t != nil {
		active = t.ID
	}
	list := s.m.List()
	metrics, _ := s.m.PG().TaskListMetricsAll()
	archiveBlockers, _ := s.m.PG().TaskArchiveBlockers()
	dtos := make([]TaskDTO, 0, len(list))
	for _, t := range list {
		dto := taskDTO(t, s.resolvedTaskStatus(t))
		applyTaskArchiveBlocker(&dto, archiveBlockers)
		metric := metrics[t.ExpID]
		dto.Tokens = tokenTotalDTO(metric.Tokens)
		// prefer the live in-memory heartbeat (fresher) and fall back to the
		// persisted max activity time (survives restarts) for run-duration display.
		dto.LastActivity = metric.LastActivity
		if live := s.engine.LastActivity(t.ID); live > dto.LastActivity {
			dto.LastActivity = live
		}
		dto.GoalsTotal = metric.Goals.Total
		dto.GoalsMet = metric.Goals.Met
		dto.InFlight = metric.RunningIntents
		dto.OpenIntents = metric.OpenIntents
		dto.Findings = FindingSeverityDTO{
			Critical: metric.Findings.Critical,
			High:     metric.Findings.High,
			Medium:   metric.Findings.Medium,
			Low:      metric.Findings.Low,
		}
		dtos = append(dtos, dto)
	}
	writeJSON(w, 200, map[string]any{"tasks": dtos, "active": active})
}

func (s *Server) resolvedTaskStatus(t *Task) string {
	if t == nil {
		return "created"
	}
	lifecycle := t.lifecycleSnapshot()
	switch {
	case isTerminalStatus(lifecycle.Status):
		return lifecycle.Status
	case lifecycle.Queued:
		return "queued"
	case lifecycle.Paused || s.engine.IsPaused(t.ID):
		return "paused"
	case t.llmStateSnapshot().FailoverState == "chain_exhausted" && s.engine.Started(t.ID):
		// LLM readiness is an execution dependency, not lifecycle state. Keeping
		// an exhausted task running lets the user edit/reset its chain directly.
		return "running"
	case s.engine.ReadyFor(t) && s.engine.Started(t.ID):
		return "running"
	default:
		return "created"
	}
}

func (s *Server) setActive(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if !s.m.SetActive(req.ID) {
		writeErr(w, 404, "task not found")
		return
	}
	// resume the engine for the opened task (idempotent — no-op if already running).
	// 대기 중 작업: 활성으로 설정해 보기만 하고 엔진은 안 켬(동시성 상한 유지, reconcile이 보충).
	if t, ok := s.m.Task(req.ID); ok && !t.lifecycleSnapshot().Queued {
		s.engine.Run(s.ctx, t)
	}
	writeJSON(w, 200, map[string]any{"active": req.ID})
}

// taskAutopilot은 작업 하나의 「자율 추진」을 켜거나 끔.
//
// enabled=true + resume=true는 「원클릭 추진」: 일시 중지/대기 작업은 즉시 복구해 planner를 깨움.
// 이미 끝난 작업은 거부(먼저 의도를 다시 실행하거나 목표를 추가해 살려야 함) — 이미 마무리한
// 작업이 이 버튼으로 연명 가능하다고 화면이 암시하지 않게.
func (s *Server) taskAutopilot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, ok := s.m.Task(id)
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
		Resume  bool  `json:"resume"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Enabled == nil {
		writeErr(w, 400, "enabled는 필수입니다(true|false)")
		return
	}
	ls := t.lifecycleSnapshot()
	if *req.Enabled && req.Resume && isTerminalStatus(ls.Status) {
		writeErr(w, 409, "작업이 종료됨: 먼저 의도를 재실행하거나 목표를 추가해 복구한 뒤 자율 추진을 켜세요")
		return
	}
	updated, err := s.m.SetTaskAutopilot(id, *req.Enabled)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	resumed := false
	status := ls.Status
	if updated != nil {
		status = updated.lifecycleSnapshot().Status
		if *req.Enabled {
			if cur := updated.lifecycleSnapshot(); req.Resume && (cur.Paused || cur.Queued) {
				if _, err := s.applyTaskControl(updated, "resume"); err != nil {
					writeErr(w, 409, err.Error())
					return
				}
				resumed = true
				status = updated.lifecycleSnapshot().Status
			}
			updated.Notify() // planner를 깨워 바로 자율 추진 모드로 계획
		}
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "autopilot": *req.Enabled, "resumed": resumed, "status": status,
	})
}

// control pauses/resumes a task's autonomous execution (planner + workers).
func (s *Server) control(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.Action != "pause" && req.Action != "resume" {
		writeErr(w, 400, "action must be pause|resume")
		return
	}
	result, err := s.applyTaskControl(t, req.Action)
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	// 사용자의 수동 조작이 박자를 인수: 플랫폼이 예약한 자동 복구를 취소하고 백오프 단계 초기화.
	s.cancelEgressResume(t.ID)
	writeJSON(w, 200, result)
}

// taskAutopilotEvents는 작업 자율 추진의 이벤트 타임라인을 반환(v0.4.68 데이터는 있었지만 라우트와 페이지가 없었음).
func (s *Server) taskAutopilotEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.m.Task(id); !ok {
		writeErr(w, 404, "task not found")
		return
	}
	if s.m.pg == nil {
		writeJSON(w, 200, []any{})
		return
	}
	events, err := s.m.pg.ListAutopilotEvents(id, 200)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, events)
}

// controlIntent pauses, resumes, or cancels one local worker intent. A running
// worker is always stopped before state mutation/cleanup, preventing tool output
// that arrives after the user action from recreating deleted blackboard records.
func (s *Server) controlIntent(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "작업이 삭제 중이라 의도를 제어할 수 없습니다")
		return
	}
	defer s.engine.decInflight(t.ID)

	iid, err := strconv.ParseInt(r.PathValue("iid"), 10, 64)
	if err != nil || iid <= 0 {
		writeErr(w, 400, "bad intent id")
		return
	}
	var req struct {
		Action string `json:"action"`
		Reason string `json:"reason"` // cancel(삭제) 때 필수: 삭제 사유
		Mode   string `json:"mode"`   // cancel 전용: soft(기본, 가짜 삭제) | hard(진짜 삭제, 독점 자손까지 연쇄 제거)
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "bad json: "+err.Error())
		return
	}
	if req.Action != "pause" && req.Action != "resume" && req.Action != "cancel" {
		writeErr(w, 400, "action must be pause|resume|cancel")
		return
	}

	result, err := s.applyIntentControl(r.Context(), t, iid, req.Action, req.Reason, req.Mode)
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, result)
}

// rerunIntent는 성공하지 못한 의도(blocked/exhausted/stopped) 하나를 다시 실행: open으로 되돌려 worker가
// 다시 인수해 처음부터 실행(그래프에 쓴 fact/finding/asset은 유지). 작업이 종료/일시 중지면 함께 부활.
// 「오류 난 work를 눌러 계속 실행」용 — 네트워크/LLM 흔들림으로 blocked된 뒤 원클릭 재시도.
func restoreRerunIntent(t *Task, before *db.Node) error {
	if t == nil || before == nil {
		return fmt.Errorf("missing intent rollback snapshot")
	}
	if before.State == "blocked" && before.BlockedReason != "" {
		return t.Store.SetIntentBlockedReason(before.ID, before.BlockedReason)
	}
	return t.Store.SetIntentState(before.ID, before.State)
}

func (s *Server) rerunIntent(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	iid, err := strconv.ParseInt(r.PathValue("iid"), 10, 64)
	if err != nil {
		writeErr(w, 400, "bad intent id")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "작업이 삭제 중이라 의도를 재실행할 수 없습니다")
		return
	}
	defer s.engine.decInflight(t.ID)
	before, err := t.Store.GetNode(iid)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	reopened, err := t.Store.ReopenIntent(iid)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if !reopened {
		writeErr(w, 409, "이 의도는 재실행 가능한 상태가 아닙니다(blocked/exhausted/stopped만 재실행 가능)")
		return
	}
	queued, err := s.admitTask(t, "resume")
	if err != nil {
		if rollbackErr := restoreRerunIntent(t, before); rollbackErr != nil {
			err = fmt.Errorf("%w; restore intent %d after admission failure: %v", err, iid, rollbackErr)
		}
		writeErr(w, 500, err.Error())
		return
	}
	log.Printf("[task] #%s 의도 #%d 재개됨(재실행)", t.ID, iid)
	writeJSON(w, 200, map[string]any{"id": t.ID, "reopened": iid, "queued": queued})
}

// rerunBlocked는 이 작업의 blocked 의도 전부를 일괄 다시 실행(네트워크/LLM 끊김으로 여러 건이 blocked된 뒤
// 한 번에 전부 재시도할 때). open으로 되돌리고 작업을 부활. 다시 연 건수를 반환.
func (s *Server) rerunBlocked(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	if !s.engine.beginTaskOperation(t.ID) {
		writeErr(w, 409, "작업이 삭제 중이라 의도를 재실행할 수 없습니다")
		return
	}
	defer s.engine.decInflight(t.ID)
	intents, err := t.Store.ListByKind(db.KindIntent, 1000000)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	before := make([]*db.Node, 0)
	for _, intent := range intents {
		if intent.State == "blocked" {
			copy := *intent
			before = append(before, &copy)
		}
	}
	n, err := t.Store.ReopenBlockedIntents()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	queued := false
	if n > 0 {
		queued, err = s.admitTask(t, "resume")
		if err != nil {
			rollbackErrors := make([]string, 0)
			for _, intent := range before {
				if rollbackErr := restoreRerunIntent(t, intent); rollbackErr != nil {
					rollbackErrors = append(rollbackErrors, fmt.Sprintf("intent %d: %v", intent.ID, rollbackErr))
				}
			}
			if len(rollbackErrors) > 0 {
				err = fmt.Errorf("%w; restore blocked intents after admission failure: %s", err, strings.Join(rollbackErrors, "; "))
			}
			writeErr(w, 500, err.Error())
			return
		}
		log.Printf("[task] #%s blocked 의도 %d개 일괄 재개", t.ID, n)
	}
	writeJSON(w, 200, map[string]any{"id": t.ID, "reopened": n, "queued": queued})
}

// getLLM returns the current LLM config (key never exposed).
func (s *Server) getLLM(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	writeJSON(w, 200, map[string]any{
		"configured":       s.llmOn,
		"provider":         s.llmCfg.Provider(),
		"model":            s.llmCfg.Model,
		"base_url":         s.llmCfg.BaseURL,
		"proxy":            s.llmCfg.Proxy,
		"key_set":          s.llmCfg.APIKey != "",
		"rate_per_second":  s.llmCfg.RatePerSecond,
		"rate_per_minute":  s.llmCfg.RatePerMinute,
		"context_window_k": s.llmCfg.ContextWindowK,
		"thinking_type":    s.llmCfg.ThinkingType,
		"reasoning_effort": s.llmCfg.ReasoningEffort,
	})
}

// setLLM configures the LLM at runtime. A blank api_key keeps the existing key.
func (s *Server) setLLM(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider        string  `json:"provider"`
		Model           string  `json:"model"`
		BaseURL         string  `json:"base_url"`
		Proxy           string  `json:"proxy"`
		APIKey          string  `json:"api_key"`
		RatePerSecond   float64 `json:"rate_per_second"`
		RatePerMinute   float64 `json:"rate_per_minute"`
		ContextWindowK  int     `json:"context_window_k"`
		ThinkingType    string  `json:"thinking_type"`
		ReasoningEffort string  `json:"reasoning_effort"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	// 마스킹 회신 보호(6차 A5): 프런트엔드가 보여주는 것은 마스킹된 프록시라 *** 형태를 제출하면 옛 값을 유지하고 안 덮음
	if preserveMaskedProxy(req.Proxy) {
		s.cfgMu.Lock()
		prev := s.llmCfg
		s.cfgMu.Unlock()
		if prev.Proxy != "" {
			req.Proxy = prev.Proxy
		}
	}
	cfg := agent.ConfigFrom(req.Provider, req.Model, req.BaseURL, req.APIKey, req.Proxy)
	cfg.RatePerSecond, cfg.RatePerMinute = req.RatePerSecond, req.RatePerMinute
	cfg.ThinkingType = req.ThinkingType
	cfg.ReasoningEffort = req.ReasoningEffort
	if k := req.ContextWindowK; k > 0 { // 0 = keep default (200K); cap at 1M
		if k > 1000 {
			k = 1000
		}
		cfg.ContextWindowK = k
	}
	if cfg.APIKey == "" {
		s.cfgMu.Lock()
		cfg.APIKey = s.llmCfg.APIKey // keep existing key if not re-entered
		s.cfgMu.Unlock()
	}
	if cfg.APIKey == "" {
		writeErr(w, 400, "api_key required")
		return
	}
	// Validate provider construction before persisting it as the active profile.
	if _, err := cfg.NewProvider(); err != nil {
		writeErr(w, 400, "provider init failed: "+err.Error())
		return
	}
	if err := s.saveLLMConfig(cfg); err != nil {
		writeErr(w, 500, "persist provider failed: "+err.Error())
		return
	}
	s.invalidateProfileAgents()
	if _, ok := s.loadLLMConfig(); !ok {
		writeErr(w, 500, "saved provider is unavailable")
		return
	}
	if err := s.applyLLM(cfg); err != nil {
		writeErr(w, 400, "provider init failed: "+err.Error())
		return
	}
	log.Printf("[engine] LLM configured via UI: %s / %s", cfg.Provider(), cfg.Model)
	s.getLLM(w, r)
}

// testLLM makes a real minimal completion to verify the config works.
func (s *Server) testLLM(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider             string `json:"provider"`
		Model                string `json:"model"`
		BaseURL              string `json:"base_url"`
		Proxy                string `json:"proxy"`
		APIKey               string `json:"api_key"`
		ThinkingType         string `json:"thinking_type"`
		ReasoningEffort      string `json:"reasoning_effort"`
		ProfileID            *int64 `json:"profile_id"`             // 저장된 profile 테스트 때 전달: api_key가 비면 저장된 key를 사용
		Streaming            *bool  `json:"streaming"`              // 생략 = 스트리밍, profile 저장 때와 같은 기본
		SessionHeaderKey     string `json:"session_header_key"`     // 비어 있지 않으면 테스트에도 그 커스텀 세션 헤더를 담음. 값은 일회용 무작위 session id
		StripHistoryThinking bool   `json:"strip_history_thinking"` // 테스트 요청도 과거 thinking을 제거해 실제 실행과 동일
		UserAgent            string `json:"user_agent"`             // 비어 있지 않으면 테스트 요청도 이 UA 사용. 비면 그 profile 저장 값/기본값
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	cfg := agent.ConfigFrom(req.Provider, req.Model, req.BaseURL, req.APIKey, req.Proxy)
	// mirror production: send the SAME thinking params so a provider that rejects the
	// reasoning_effort/thinking field fails the test too (no false "test ok, run 400").
	cfg.ThinkingType = req.ThinkingType
	cfg.ReasoningEffort = req.ReasoningEffort
	// 마찬가지로 송수신 모드도 profile 선택을 따름: 한 가지 채널만 지원하는 엔드포인트는 여기서 드러나야 하며
	// 세션에서야 「테스트 통과한 설정이 아예 안 돎」을 발견하면 안 됨.
	if req.Streaming != nil {
		cfg.Stream = *req.Streaming
	}
	// 커스텀 세션 헤더 이름도 그 설정을 따름: 비어 있지 않으면 테스트 요청도 이 헤더를 보냄(값은 일회용 무작위 session id,
	// TestConnection 참조). opencode zen처럼 x-opencode-session을 강제하는 엔드포인트는 빠지면
	// 바로 400이라 테스트 경로에도 담아야 함. 아니면 「대화는 되는데 테스트는 400」.
	cfg.SessionHeaderKey = req.SessionHeaderKey
	// 과거 thinking 제거는 테스트 경로에서도 적용: 테스트는 실제 실행의 요청 형태와 같아야 함.
	cfg.StripHistoryThinking = req.StripHistoryThinking
	// User-Agent도 설정을 따름: 테스트 요청은 실제 실행과 완전히 같아야 하며 아니면
	// 「테스트 통과, 작업 실행은 403」이 생긴다 — WAF가 기본 UA를 막는 상황이 이 필드가 풀려는 것.
	cfg.UserAgent = req.UserAgent
	// API Key 해석 우선순위: 양식 입력 > 지정 profile의 저장 key > 전역 설정 key.
	// 저장 profile의 key는 브라우저에 안 돌려주므로 저장 설정 테스트 때 양식이 비어 DB에서 가져와야 함.
	// 세션 헤더 이름/UA도 동일: 양식에 없으면 저장 profile 값으로 대비.
	if req.ProfileID != nil && (cfg.APIKey == "" || cfg.SessionHeaderKey == "" || cfg.UserAgent == "") {
		if p, err := s.m.pg.ProfileByID(*req.ProfileID); err == nil && p != nil {
			if cfg.APIKey == "" {
				cfg.APIKey = p.APIKey
			}
			if cfg.SessionHeaderKey == "" {
				cfg.SessionHeaderKey = p.SessionHeaderKey
			}
			if cfg.UserAgent == "" {
				cfg.UserAgent = p.UserAgent
			}
		}
	}
	if cfg.APIKey == "" {
		s.cfgMu.Lock()
		cfg.APIKey = s.llmCfg.APIKey
		s.cfgMu.Unlock()
	}
	if cfg.APIKey == "" {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "API Key가 제공되지 않았습니다"})
		return
	}
	// 재시도 인자는 연결 테스트에 【안】 넣음: 테스트는 30s 하드 타임아웃이 있어 설정의 재시도 횟수/긴 간격을 얹으면
	// 원래 쓸 수 있는 엔드포인트가 「타임아웃 실패」가 된다. 테스트는 「이 엔드포인트가 통하는가」를 보는 것이며
	// 재시도 박자는 실행한 뒤의 일.
	lat, reply, err := agent.TestConnection(r.Context(), cfg)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// 모델의 실제 답변을 돌려줘 「테스트 통과」에 근거를 남김: HTTP 200만이 아니라 정말 말한 것을 볼 수 있음.
	writeJSON(w, 200, map[string]any{
		"ok": true, "latency_ms": lat.Milliseconds(), "model": cfg.Model, "reply": truncateReply(reply),
	})
}

// truncateReply clips a connection-test reply for display. A model told to answer
// "OK" can still ramble (or think out loud); the UI only needs enough to show it
// really said something. Rune-based so multibyte text never splits mid-character.
func truncateReply(s string) string {
	const max = 200
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// maxTaskTextLen은 작업 설명/목표 길이를 제한. 둘 다 planner/worker 프롬프트 접두에 들어가고
// 작업 목록 API도 그대로 반환. 상한이 없으면 1 MiB 설명이 바로 DB에 들어간다(로컬 사격장 실측
// POST /api/tasks가 201을 반환한 뒤 매 라운드가 이 길이로 token을 태움).
const maxTaskTextLen = 64 << 10

// validateTaskText는 설명/목표 길이를 검증. 필드 이름은 오류 문구용.
func validateTaskText(field, v string) error {
	if len(v) > maxTaskTextLen {
		return fmt.Errorf("%s이(가) 너무 깁니다(최대 %d바이트)", field, maxTaskTextLen)
	}
	return nil
}

type createTaskReq struct {
	Name                 string   `json:"name,omitempty"` // 선택 작업 이름. 생략/빈 값 = 이름 없음
	CategoryID           *int64   `json:"category_id,omitempty"`
	Description          string   `json:"description"`
	Goal                 string   `json:"goal"`
	LLMProfileID         *int64   `json:"llm_profile_id,omitempty"`    // 이 작업을 돌릴 LLM 설정 지정. 생략/null = 활성 설정 사용
	LLMProfileIDs        []int64  `json:"llm_profile_ids,omitempty"`   // 순서 있는 작업 수준 설정 사슬. 첫 항목이 처음 적용
	SourceTaskIDs        []string `json:"source_task_ids,omitempty"`   // 직접, 읽기 전용으로 상속하는 원본 작업만
	CompanyIDs           []int64  `json:"company_ids,omitempty"`       // 기업 범위를 연관하고 현재 기업 자산을 스냅샷 연관. 자산 복사나 의도 강제 생성 안 함
	TimeoutSeconds       int      `json:"timeout_seconds"`             // 작업 수준 타임아웃(초). 0/생략 = 무제한
	PlanHeartbeatSeconds int      `json:"plan_heartbeat_seconds"`      // planner 하트비트 트리거 간격(초). 0/생략 = 기본 600(10min). 하한 = 기본 = 600, 낮으면 자동으로 600으로 올림
	SeedFirstIntent      *bool    `json:"seed_first_intent,omitempty"` // 생성 때 씨앗 의도(내용 = 설명 + 목표)를 바로 내려 worker가 첫 라운드 planner를 기다리지 않고 실행. 생략/null = 기본 끔, 표준은 먼저 계획 후 실행. true를 명시해야 켬(CTF는 흔히 work 하나로 해결돼 시작 전 planner 라운드를 생략 가능)
	CoverageEnabled      *bool    `json:"coverage_enabled,omitempty"`  // 자산 커버리지 기능. 생략/null = 기본 켬(true). false = 커버리지 계산/표시/자동 누적 범위 끔 + add_task_scope/list_untested_assets 숨김. company 연관은 영향 없음.
	// InterceptRules 작업 수준 자산 차단/허용 규칙(생성 때 입력, task_intercept_rules에 저장하며 전역 테이블에는 안 넣음).
	InterceptRules []taskInterceptRuleReq `json:"intercept_rules,omitempty"`
	// AuthConfig 작업 수준 대상 로그인 자격 증명(v0.4.8): worker가 먼저 로그인하고 테스트. 생성 후
	// POST /api/tasks/{id}/auth-check로 로그인 자체 점검 가능. 비밀번호/TOTP는 DB에만.
	AuthConfig *db.TaskAuthConfig `json:"auth_config,omitempty"`
}

func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	var req createTaskReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "bad json: "+err.Error())
		return
	}
	if err := validateTaskText("description", req.Description); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := validateTaskText("goal", req.Goal); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if strings.TrimSpace(req.Description) == "" {
		req.Description = "이름 없는 작업"
	}
	if len(req.LLMProfileIDs) == 0 && req.LLMProfileID != nil {
		req.LLMProfileIDs = []int64{*req.LLMProfileID}
	}
	if err := s.validateTaskProfileIDs(req.LLMProfileIDs); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.TimeoutSeconds < 0 {
		req.TimeoutSeconds = 0
	}
	if len(req.SourceTaskIDs) > db.MaxTaskSourceCount {
		writeErr(w, 400, fmt.Sprintf("연관 작업은 최대 %d개까지 선택할 수 있습니다", db.MaxTaskSourceCount))
		return
	}
	sourceIDs := make([]int64, 0, len(req.SourceTaskIDs))
	seenSources := map[int64]bool{}
	for _, raw := range req.SourceTaskIDs {
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || id <= 0 || seenSources[id] {
			writeErr(w, 400, "연관 작업 id가 잘못되었거나 중복됩니다")
			return
		}
		if _, ok := s.m.Task(strconv.FormatInt(id, 10)); !ok {
			writeErr(w, 400, fmt.Sprintf("연관 작업 #%d이(가) 없습니다", id))
			return
		}
		seenSources[id] = true
		sourceIDs = append(sourceIDs, id)
	}
	companyIDs, err := db.NormalizeTaskCompanyIDs(req.CompanyIDs)
	if err != nil {
		writeErr(w, 400, fmt.Sprintf("연관 기업이 잘못됨: 유효한 기업을 최대 %d개까지 선택", db.MaxTaskCompanyCount))
		return
	}
	req.CompanyIDs = companyIDs
	interceptRules, err := buildTaskInterceptRules(req.InterceptRules)
	if err != nil {
		writeErr(w, 400, "작업 단위 인터셉트 규칙이 잘못됨: "+err.Error())
		return
	}
	if req.AuthConfig != nil {
		if err := req.AuthConfig.Normalize(); err != nil {
			writeErr(w, 400, "로그인 설정이 잘못됨: "+err.Error())
			return
		}
	}
	t, err := s.m.CreateTaskWithOptions(req.Description, req.Goal, db.TaskCreateOptions{
		Name: strings.TrimSpace(req.Name), CategoryID: req.CategoryID,
		SourceTaskIDs: sourceIDs, CompanyIDs: req.CompanyIDs, LLMProfileIDs: req.LLMProfileIDs,
		TimeoutSeconds: req.TimeoutSeconds, PlanHeartbeatSeconds: req.PlanHeartbeatSeconds,
		CoverageEnabled: req.CoverageEnabled,
		InterceptRules:  interceptRules,
		AuthConfig:      req.AuthConfig,
	})
	if err != nil {
		if errors.Is(err, db.ErrTaskCategoryInvalid) || errors.Is(err, db.ErrTaskCategoryNotFound) {
			writeErr(w, 400, "작업 분류가 없거나 잘못되었습니다")
			return
		}
		if errors.Is(err, db.ErrTaskCompanyIDsInvalid) || errors.Is(err, db.ErrTaskCompanyNotFound) {
			writeErr(w, 400, "연관 기업이 없거나 잘못되었습니다")
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	log.Printf("[task] 새 작업 #%s «%s» 목표: %s", t.ID, req.Description, req.Goal)
	// 피크·비피크 스케줄: 피크 시간에 만든 작업은 자동으로 peak_hold 표시(비피크에 시작).
	s.applyPeakHoldToNewTask(t.ID)
	// 자율 추진 기본값(issue #147): 설정 페이지 autopilot_default를 따름(기본 끔).
	// 요청이 명시하지 않으면 설정을 기준으로 해 「기본 끔/기본 켬」이 여기서 실제 적용.
	apc := autopilotConfigFromPG(s.m.pg)
	if apc.Default {
		if _, err := s.m.SetTaskAutopilot(t.ID, true); err != nil {
			log.Printf("[task] #%s 설정에 따라 자율 추진 켜기 실패: %v", t.ID, err)
		}
	}
	// 공용 생성 후 절차(seed + 씨앗 의도 + 백그라운드 목표 분해 + engine.Run), spawn_task와 같은 구간 재사용.
	// launchTask 내부는 비동기라 UI를 막지 않음 — 목표 분해는 백그라운드에서 보이게 진행.
	s.launchTask(t, req.Description+" "+req.Goal, req.SeedFirstIntent != nil && *req.SeedFirstIntent)
	writeJSON(w, 201, taskDTO(t, s.resolvedTaskStatus(t)))
}

func (s *Server) validateTaskProfileIDs(ids []int64) error {
	seen := map[int64]bool{}
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return fmt.Errorf("LLM 설정 id가 잘못되었거나 중복됩니다")
		}
		seen[id] = true
		if _, ok := s.loadProfileConfig(id); !ok {
			return fmt.Errorf("LLM 설정 #%d이(가) 없거나 API Key가 설정되지 않았습니다", id)
		}
	}
	return nil
}

func (s *Server) updateTaskLLMProfiles(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	// 어떤 생명주기 상태(종료 상태 포함)에서도 사슬을 바꿀 수 있음: 작업 종료 후의 주 Agent 대화도 이 사슬을 타며,
	// 모델이 불가한데 사슬을 못 바꾸면 완료된 작업의 상호작용까지 잠긴다.
	before := t.llmStateSnapshot()
	var req struct {
		LLMProfileIDs      []int64 `json:"llm_profile_ids"`
		ActiveLLMProfileID *int64  `json:"active_llm_profile_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "bad json: "+err.Error())
		return
	}
	if err := s.validateTaskProfileIDs(req.LLMProfileIDs); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	active := int64(0)
	if req.ActiveLLMProfileID != nil {
		active = *req.ActiveLLMProfileID
	}
	reopened, err := s.m.ReplaceTaskLLMProfiles(t.ID, req.LLMProfileIDs, active)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	// Profile edits affect only subsequent LLM calls. Existing in-flight calls
	// retain their provider. Concurrency reconciliation treats ActiveLLMCalls as a
	// live slot and postpones an unavailable task's pause/queue transition until
	// the call returns; a nudge lets an idle running task resume promptly.
	t.Notify()
	go s.reconcileConcurrency()
	llmState := t.llmStateSnapshot()
	result := map[string]any{
		"id": t.ID, "llm_profile_ids": llmState.ProfileIDs,
		"active_llm_profile_id": llmState.ActiveID,
		"llm_failover_state":    llmState.FailoverState, "reopened_intents": reopened,
	}
	if !sameOptionalID(before.ActiveID, llmState.ActiveID) {
		event := s.emitManualTaskLLMSwitch(t, before.ActiveID, llmState.ActiveID)
		result["switch_event"] = activityDTO(event)
	}
	writeJSON(w, 200, result)
}

var (
	reURL    = regexp.MustCompile(`https?://[^\s'"]+`)
	reCIDR   = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}/\d{1,2}\b`)
	reIPPort = regexp.MustCompile(`\b((?:\d{1,3}\.){3}\d{1,3})(?::(\d{1,5}))?`)
	reDomain = regexp.MustCompile(`\b((?:[a-zA-Z0-9-]+\.)+[a-zA-Z]{2,})(?::(\d{1,5}))?`)
)

// hostToken은 URL에서 뽑은 host를 호스트 이름이 아닌 첫 글자에서 자름. 중국어 작업 설명에는
// 「https://host（설명）」처럼 전각 괄호가 도메인에 붙고 괄호 안에 글자까지 있는 표기가 흔함. url.Parse는
// 통째로 host로 보고 이후 그 host로 사이트 자산을 만든다(내부판 v0.10.25 실측).
func hostToken(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	cut := len(h)
	for i, r := range h {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == ':' {
			continue
		}
		cut = i
		break
	}
	// 앞뒤의 "." / "-"만 자름. ":"은 IPv6에 속해 양끝에서 자르면 안 됨(아니면 "::1"이 "1"로 깎임).
	return strings.Trim(h[:cut], ".-")
}

// parseTarget extracts a target (scheme, host, port) from free text, supporting
// full URLs, IP[:port] and domain[:port]. ok=false when nothing parseable.
func parseTarget(text string) (scheme, host string, port int, ok bool) {
	text = strings.TrimSpace(text)
	if m := reURL.FindString(text); m != "" {
		if u, err := url.Parse(m); err == nil && u.Hostname() != "" {
			scheme = strings.ToLower(u.Scheme)
			// 내부판과 같은 기준: 중국어 설명의 전각 괄호는 도메인 뒤에 붙으므로 안 자르면
			// 「host（설명」으로 사이트 자산을 만든다(내부판 v0.10.25 실측).
			host = hostToken(u.Hostname())
			if host == "" {
				return "", "", 0, false
			}
			port = portOr(u.Port(), defaultPort(scheme))
			return scheme, host, port, true
		}
	}
	if m := reIPPort.FindStringSubmatch(text); m != nil {
		host = m[1]
		port = portOr(m[2], 80)
		return schemeForPort(port), host, port, true
	}
	if m := reDomain.FindStringSubmatch(text); m != nil {
		host = strings.ToLower(m[1])
		if m[2] == "" {
			return "https", host, 443, true
		}
		port = portOr(m[2], 443)
		return schemeForPort(port), host, port, true
	}
	return "", "", 0, false
}

func portOr(s string, d int) int {
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n
	}
	return d
}
func defaultPort(scheme string) int {
	if scheme == "http" {
		return 80
	}
	return 443
}
func schemeForPort(p int) string {
	if p == 443 || p == 8443 {
		return "https"
	}
	return "http"
}

// llmHost returns the host of the configured LLM endpoint (to keep it out of scope).
func (s *Server) llmHost() string {
	s.cfgMu.Lock()
	base := s.llmCfg.BaseURL
	s.cfgMu.Unlock()
	if base == "" {
		return ""
	}
	if u, err := url.Parse(base); err == nil {
		return strings.ToLower(u.Hostname())
	}
	return ""
}

func (s *Server) seed(t *Task, text string) {
	scheme, host, port, ok := parseTarget(text)
	if !ok {
		log.Printf("[seed] task %s: %q에서 대상 host/IP를 해석하지 못해 사이트를 만들지 않음(수동으로 scope 설정)", t.ID, text)
		return
	}
	// P0-1 guard: never treat the configured LLM gateway as a target.
	if gw := s.llmHost(); gw != "" && host == gw {
		log.Printf("[seed] task %s: 대상 %q이(가) LLM 게이트웨이라 침투 대상으로 거부", t.ID, host)
		return
	}

	u := scheme + "://" + host
	if !(scheme == "https" && port == 443) && !(scheme == "http" && port == 80) {
		u += ":" + strconv.Itoa(port)
	}
	var rootID int64
	if as := s.m.Assets(); as != nil {
		taskID, _ := strconv.ParseInt(t.ID, 10, 64)
		if net.ParseIP(host) != nil {
			rootID, _ = as.UpsertIP(db.UpsertIPReq{IP: host, TaskID: taskID})
		} else if scheme == "https" || scheme == "http" {
			rootID, _ = as.UpsertHTTPService(db.UpsertHTTPServiceReq{URL: u, TaskID: taskID})
		} else {
			rootID, _ = as.UpsertRootDomain(db.UpsertRootDomainReq{Domain: host, TaskID: taskID})
		}
		if rootID > 0 {
			_ = as.SetTaskAssetSource(taskID, rootID, "task", "작업 설명 또는 목표로 초기화", nil)
		}
	}
	// anchor the seeded assets to this task's begin root as lineage/provenance
	// (the asset graph is global and shared; anchoring no longer gates reads).
	if rootID > 0 {
		if begin, _ := t.Store.OriginFactID(); begin > 0 {
			_ = t.Store.Anchor(begin, rootID)
		}
	}
	log.Printf("[seed] task %s: 대상 사이트 %s", t.ID, u)
	// 여기서 Notify하지 않음: 첫 라운드 발동은 engine.Run의 HasActiveIntent가 일괄 결정(씨앗 의도 작업은
	// 첫 라운드 건너뜀). seed는 Run보다 먼저라 여기서 Notify하면 채널에 버퍼됐다가 plannerLoop 시작 때
	// 소비돼 Run의 게이트를 우회 → 씨앗 작업이 여전히 첫 라운드를 잘못 발동.
}

// seedFirstIntent writes ONE open intent (summary = 描述+目标) into the task's
// frontier at creation, so a worker can claim and run it immediately without first
// waiting a planner round. Mirrors a planner top-level intent: it links from the
// origin fact (RelDerivedFrom) so it still traces back to a fact node. Best-effort —
// a failure just falls back to the normal planner-driven flow.
func (s *Server) seedFirstIntent(t *Task) {
	// v0.4.46: 씨앗 의도는 단순 작업에만 — 설명+목표 합계 200자 이하일 때만 내림.
	// 복잡한 작업(침투 테스트 전 과정 설명은 흔히 천 자 넘음)은 planner가 구체 의도 3-5개로 분해하고
	// 「작업 전체를 하기」 씨앗은 안 만듦 — 아니면 worker가 작업 전체를 받은 것과 같음.
	combined := strings.TrimSpace(t.Goal + " " + t.Description)
	if len([]rune(combined)) > 200 {
		log.Printf("[seed] task %s: 설명+목표 합계 %d자가 200을 초과, 시드 의도 건너뜀(planner가 분해)", t.ID, len([]rune(combined)))
		return
	}
	summary := fmt.Sprintf("작업 목표 완료: %s", t.Goal)
	id, err := t.Store.AddIntent(map[string]any{"summary": summary}, 8, nil, "seed")
	if err != nil {
		log.Printf("[seed] task %s: 시드 의도 하달 실패: %v", t.ID, err)
		return
	}
	if origin, _ := t.Store.OriginFactID(); origin > 0 {
		_ = t.Store.Link(origin, db.RelDerivedFrom, id)
	}
	log.Printf("[seed] task %s: 시드 의도 #%d 하달됨(짧은 작업)", t.ID, id)
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	dto := taskDTO(t, s.resolvedTaskStatus(t))
	archiveBlockers, _ := s.m.PG().TaskArchiveBlockers()
	applyTaskArchiveBlocker(&dto, archiveBlockers)
	// 상세 API가 원래 집계 필드(취약점 수/token/의도 수/최근 활동)를 안 채워 목록 페이지와 어긋남:
	// 목록에 취약점 N개인데 상세는 전부 0. 목록이 계산하는 방식으로 여기도 계산(같은 출처·기준).
	if m, ok, err := s.m.PG().TaskListMetrics(t.ExpID); err == nil && ok {
		dto.Tokens = tokenTotalDTO(m.Tokens)
		dto.LastActivity = m.LastActivity
		if live := s.engine.LastActivity(t.ID); live > dto.LastActivity {
			dto.LastActivity = live
		}
		dto.GoalsTotal = m.Goals.Total
		dto.GoalsMet = m.Goals.Met
		dto.InFlight = m.RunningIntents
		dto.OpenIntents = m.OpenIntents
		dto.Findings = FindingSeverityDTO{
			Critical: m.Findings.Critical,
			High:     m.Findings.High,
			Medium:   m.Findings.Medium,
			Low:      m.Findings.Low,
		}
	}
	writeJSON(w, 200, dto)
}

// taskCoverage returns a task's rough asset test coverage (denominator/tested/backlog).
func (s *Server) taskCoverage(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	as := s.m.Assets()
	if as == nil {
		writeErr(w, 503, "asset store가 활성화되지 않았습니다")
		return
	}
	// 자산 커버리지 기능 꺼짐 → {enabled:false}로 바로 반환, 프런트엔드가 커버리지 카드/진행률을 숨김.
	if !t.CoverageEnabled {
		writeJSON(w, 200, &db.Coverage{Enabled: false, ByType: []db.CoverageByType{}})
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	cov, err := as.TaskCoverageWithSources(taskID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	cov.Enabled = true
	writeJSON(w, 200, cov)
}

// taskRetestCandidates 일괄 재시험(v0.4.27): 이 작업에서 status=pending이고 진행 중 재시험이 없는
// 취약점 목록(기본 critical/high, severities로 좁히거나 넓힘) + 모든 취약점의
// 최신 재시험 상태(프런트엔드가 「재시험함/안 함」 표시)를 반환. 순수 읽기 API — 실제 재시험 시작은
// 여전히 건별 POST /findings/{id}/retests(동시성은 프런트엔드가 직렬 제어, 한 번에 재시험 세션 하나).
func (s *Server) taskRetestCandidates(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	severities := []string{"critical", "high"}
	if raw := strings.TrimSpace(r.URL.Query().Get("severities")); raw != "" {
		severities = nil
		for _, v := range strings.Split(raw, ",") {
			if v = strings.TrimSpace(v); db.ValidSeverity(v) {
				severities = append(severities, v)
			}
		}
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	candidates, err := s.m.pg.RetestCandidates(taskID, severities, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	states, err := s.m.pg.RetestStatesByTask(taskID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	stateList := make([]db.RetestState, 0, len(states))
	for _, st := range states {
		stateList = append(stateList, st)
	}
	writeJSON(w, 200, map[string]any{"candidates": candidates, "retest_states": stateList})
}

// taskCoverageGraph returns the force-directed asset coverage graph for a task:
// all in-scope assets (모든 유형) + 연결용 루트 도메인/회사 노드, each carrying tested/in_scope.
func (s *Server) taskCoverageGraph(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	as := s.m.Assets()
	if as == nil {
		writeErr(w, 503, "asset store가 활성화되지 않았습니다")
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	g, err := as.BuildCoverageGraph(taskID, t.ExpID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, g)
}

// taskAssetRefs returns the intents / facts / findings in this task anchored to a
// given asset id — powers the coverage-graph node drawer's「关联意图 / 关联事实」。
func (s *Server) taskAssetRefs(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	assetID, _ := strconv.ParseInt(r.URL.Query().Get("asset_id"), 10, 64)
	if assetID <= 0 {
		writeErr(w, 400, "asset_id가 필요합니다")
		return
	}
	refs, err := t.Store.AssetRefsWithSources(assetID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	intents := []CoverageAssetRefDTO{}
	facts := []CoverageAssetRefDTO{}
	findings := []CoverageAssetRefDTO{}
	for _, ref := range refs {
		dto := coverageAssetRefDTO(ref)
		switch ref.Kind {
		case "intent":
			intents = append(intents, dto)
		case "fact":
			facts = append(facts, dto)
		case "finding":
			findings = append(findings, dto)
		}
	}
	writeJSON(w, 200, map[string]any{"intents": intents, "facts": facts, "findings": findings})
}

// taskScopeList returns a task's scope rows (coverage denominator sources).
func (s *Server) taskScopeList(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	as := s.m.Assets()
	if as == nil {
		writeErr(w, 503, "asset store가 활성화되지 않았습니다")
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	rows, err := as.ListTaskScopeWithSources(taskID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"scope": rows})
}

func (s *Server) taskScopeAdd(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	as := s.m.Assets()
	if as == nil {
		writeErr(w, 503, "asset store가 활성화되지 않았습니다")
		return
	}
	var body struct {
		Kind   string `json:"kind"`
		Value  string `json:"value"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "invalid JSON")
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	ts, err := as.AddAgentScope(taskID, body.Kind, body.Value, body.Reason, "manual")
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, ts)
}

// taskScopeApprove / taskScopeReject는 운영자가 agent가 신청한 범위를 처리(S1).
// pending 행만 전이 가능. 이미 처리됨 또는 없음은 각각 409 / 404 반환.
func (s *Server) taskScopeApprove(w http.ResponseWriter, r *http.Request) {
	s.taskScopeSetState(w, r, db.StateScopeApproved)
}

func (s *Server) taskScopeReject(w http.ResponseWriter, r *http.Request) {
	s.taskScopeSetState(w, r, db.StateScopeRejected)
}

func (s *Server) taskScopeSetState(w http.ResponseWriter, r *http.Request, state string) {
	if rejectMalformedActionBody(w, r) {
		return
	}
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	as := s.m.Assets()
	if as == nil {
		writeErr(w, 503, "asset store가 활성화되지 않았습니다")
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	scopeID, err := strconv.ParseInt(r.PathValue("sid"), 10, 64)
	if err != nil {
		writeErr(w, 400, "invalid scope id")
		return
	}
	ts, err := as.SetTaskScopeState(taskID, scopeID, state, "operator")
	if errors.Is(err, db.ErrTaskScopeNotPending) {
		if exists, e := as.TaskScopeExists(taskID, scopeID); e == nil && !exists {
			writeErr(w, 404, "scope row not found")
			return
		}
		writeErr(w, 409, "이 범위가 승인 대기 상태가 아닙니다(이미 승인되었거나 거부되었을 수 있음)")
		return
	}
	if err != nil {
		writeInternalError(w, "api", err)
		return
	}
	writeJSON(w, 200, ts)
}

// taskQuarantineList / taskQuarantineDelete는 S1b 자산 격리 구역을 노출: 범위 밖 자산은
// 전역 자산으로만 등록. 운영자가 작업 페이지에서 보고 버리거나 범위 승인 후 다시 저장.
func (s *Server) taskQuarantineList(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	as := s.m.Assets()
	if as == nil {
		writeErr(w, 503, "asset store가 활성화되지 않았습니다")
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	rows, err := as.ListAssetQuarantine(taskID)
	if err != nil {
		writeInternalError(w, "api", err)
		return
	}
	writeJSON(w, 200, map[string]any{"quarantine": rows})
}

func (s *Server) taskQuarantineDelete(w http.ResponseWriter, r *http.Request) {
	if rejectMalformedActionBody(w, r) {
		return
	}
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	as := s.m.Assets()
	if as == nil {
		writeErr(w, 503, "asset store가 활성화되지 않았습니다")
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	qid, err := strconv.ParseInt(r.PathValue("qid"), 10, 64)
	if err != nil {
		writeErr(w, 400, "invalid quarantine id")
		return
	}
	okDeleted, err := as.DeleteAssetQuarantine(taskID, qid)
	if err != nil {
		writeInternalError(w, "api", err)
		return
	}
	if !okDeleted {
		writeErr(w, 404, "quarantine row not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// taskScopeViolations는 최근 범위 이탈 기록과 최근 24시간 카운트를 반환(S2 게이트 4).
func (s *Server) taskScopeViolations(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	as := s.m.Assets()
	if as == nil {
		writeErr(w, 503, "asset store가 활성화되지 않았습니다")
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	limit := 50
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	rows, err := as.ListScopeViolations(taskID, limit)
	if err != nil {
		writeInternalError(w, "api", err)
		return
	}
	count, _ := as.CountScopeViolationsSince(taskID, time.Now().Add(-24*time.Hour))
	writeJSON(w, 200, map[string]any{"violations": rows, "count_24h": count})
}

func (s *Server) taskScopeDelete(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	as := s.m.Assets()
	if as == nil {
		writeErr(w, 503, "asset store가 활성화되지 않았습니다")
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	scopeID, err := strconv.ParseInt(r.PathValue("sid"), 10, 64)
	if err != nil {
		writeErr(w, 400, "invalid scope id")
		return
	}
	deleted, err := as.DeleteTaskScope(taskID, scopeID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if !deleted {
		writeErr(w, 404, "scope row not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) frontier(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeJSON(w, 200, []any{})
		return
	}
	fr, _ := t.Store.Frontier(atoiDefault(r.URL.Query().Get("limit"), 100))
	writeJSON(w, 200, taskNodeDTOs(fr))
}

func (s *Server) findings(w http.ResponseWriter, r *http.Request) {
	// task 인자 없음 → 전역 「발견」 페이지: 독립 findings 테이블에서 읽음(작업이 삭제돼도 finding은 남음).
	// task 인자 있음 → 그 작업만(작업 개요/발견 Tab용), exploration_nodes에서 읽음(작업이 있으면 노드도 있음).
	q := r.URL.Query()
	taskParam := q.Get("task")
	if taskParam == "" {
		// page/limit 있음 → 서버 페이지 {items,total,...}. 없음 → 맨 배열(dashboard 합산용,
		// intents 엔드포인트와 같은 호환 전략). 필터/정렬은 SQL로 일괄 내림.
		if q.Get("page") == "" && q.Get("limit") == "" {
			fs, _ := s.m.pg.ListFindings(500)
			assets := s.resolveFindingAssets(fs)
			out := make([]FindingDTO, 0, len(fs))
			for _, f := range fs {
				out = append(out, findingFromDB(f, assets))
			}
			writeJSON(w, 200, out)
			return
		}
		page := findingPaginationParam(q.Get("page"), 1, 0)
		limit := findingPaginationParam(q.Get("limit"), 20, 200)
		fs, total, err := s.m.pg.ListFindingsPage(findingFilterFromQuery(q), page, limit)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		assets := s.resolveFindingAssets(fs)
		out := make([]FindingDTO, 0, len(fs))
		for _, f := range fs {
			out = append(out, findingFromDB(f, assets))
		}
		writeJSON(w, 200, map[string]any{"items": out, "total": total, "page": page, "page_size": limit})
		return
	}
	t := s.m.ResolveTask(taskParam)
	if t == nil {
		writeJSON(w, 200, []any{})
		return
	}
	f, err := t.Store.ListByKind(db.KindFinding, 200)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	tid, _ := strconv.ParseInt(t.ID, 10, 64)
	meta, err := s.m.pg.FindingMetaByNodeID(tid)
	if err != nil {
		log.Printf("[findings] task=%s meta: %v", t.ID, err)
	}
	var aidSet []int64
	for _, m := range meta {
		aidSet = append(aidSet, m.AssetIDs...)
	}
	assets := s.resolveAssetIDs(aidSet)
	out := findingDTOsForTask(t, f, meta, assets)

	// Related-task findings are a live, read-only view. Provenance metadata lets
	// the task UI suppress mutation affordances while retaining stable ids.
	sources, err := t.Store.DirectSourceStores()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	for _, source := range sources {
		nodes, listErr := source.Store.ListByKind(db.KindFinding, 200)
		if listErr != nil {
			writeErr(w, 500, listErr.Error())
			return
		}
		for _, node := range nodes {
			node.SourceTaskID = source.Task.TaskID
			node.Inherited = true
		}
		sourceMeta, metaErr := s.m.pg.FindingMetaByNodeID(source.Task.TaskID)
		if metaErr != nil {
			log.Printf("[findings] source_task=%d meta: %v", source.Task.TaskID, metaErr)
		}
		var sourceAssetIDs []int64
		for _, item := range sourceMeta {
			sourceAssetIDs = append(sourceAssetIDs, item.AssetIDs...)
		}
		out = append(out, findingDTOsForOwner(
			i64s(source.Task.TaskID),
			source.Task.Description,
			nodes,
			sourceMeta,
			s.resolveAssetIDs(sourceAssetIDs),
		)...)
	}
	writeJSON(w, 200, out)
}

// normFilter maps the frontend's "all" sentinel (and empty) to "" so the DB layer
// treats it as no filter.
func normFilter(v string) string {
	if v == "all" {
		return ""
	}
	return v
}

// resolveFindingAssets loads every asset anchored by the given findings, keyed by
// id, so each finding DTO can render its assets' labels.
func (s *Server) resolveFindingAssets(fs []*db.DBFinding) map[int64]*db.Asset {
	var ids []int64
	for _, f := range fs {
		ids = append(ids, f.AssetIDs...)
	}
	return s.resolveAssetIDs(ids)
}

// resolveAssetIDs de-dupes ids and loads their asset rows into an id→asset map.
func (s *Server) resolveAssetIDs(ids []int64) map[int64]*db.Asset {
	assets := map[int64]*db.Asset{}
	seen := map[int64]bool{}
	var uniq []int64
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			uniq = append(uniq, id)
		}
	}
	if len(uniq) == 0 {
		return assets
	}
	list, err := s.m.pg.Assets().GetByIDs(uniq)
	if err != nil {
		log.Printf("[findings] resolve assets: %v", err)
	}
	for _, a := range list {
		assets[a.ID] = a
	}
	return assets
}

// findingStats serves the whole-table aggregates (stat cards + vuln-class filter)
// for the paginated 发现 page.
func (s *Server) findingStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.m.pg.FindingStats()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, st)
}

// getFinding returns one finding by its standalone-table id (DTO finding_id),
// with anchored assets resolved for display.
func (s *Server) getFinding(w http.ResponseWriter, r *http.Request) {
	id := int64(atoiDefault(r.PathValue("id"), 0))
	if id <= 0 {
		writeErr(w, 400, "bad finding id")
		return
	}
	f, err := s.m.pg.GetFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if f == nil {
		writeErr(w, 404, "finding not found")
		return
	}
	assets := s.resolveAssetIDs(f.AssetIDs)
	dto := findingFromDB(f, assets)
	if contextTaskID := strings.TrimSpace(r.URL.Query().Get("context_task")); contextTaskID != "" {
		contextTask := s.m.ResolveTask(contextTaskID)
		if contextTask == nil {
			writeErr(w, 404, "context task not found")
			return
		}
		sourceTaskID, inherited, allowed := findingProvenanceInTask(contextTask, f.TaskID)
		if !allowed {
			writeErr(w, 404, "finding not available in task context")
			return
		}
		dto.SourceTaskID = sourceTaskID
		dto.Inherited = inherited
	}
	writeJSON(w, 200, dto)
}

// findingsExport 발견 페이지의 취약점 내보내기.
//
//	scope   = filtered(페이지 필터 계승) | all(전부) | selected(선택한 ids)
//	format  = md-single(.md 하나로 통합) | md-zip(취약점당 .md 하나, zip 압축)
//	          | csv | json
//	ids     = 쉼표 구분 finding id(scope=selected일 때 필수)
//	필터 인자 severity/status/vulnclass/task_id/q/sort는 목록 API와 같음(scope=filtered용).
func (s *Server) findingsExport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	scope := q.Get("scope")
	format := q.Get("format")

	var ids []int64
	var filter db.FindingFilter
	switch scope {
	case "selected":
		for _, part := range strings.Split(q.Get("ids"), ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			id, err := strconv.ParseInt(part, 10, 64)
			if err != nil || id <= 0 {
				writeErr(w, 400, "bad finding id: "+part)
				return
			}
			ids = append(ids, id)
		}
		if len(ids) == 0 {
			writeErr(w, 400, "no findings selected")
			return
		}
	case "all":
		// 빈 filter = 조건 없음.
	case "filtered", "":
		filter = findingFilterFromQuery(q)
	default:
		writeErr(w, 400, "bad scope: "+scope)
		return
	}

	fs, err := s.m.pg.ListFindingsForExport(filter, ids)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}

	stage, err := os.MkdirTemp("", "pojun-finding-export-")
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer os.RemoveAll(stage)
	if err = s.evidenceStore().StageFindingsExport(r.Context(), fs, stage, format == "md-zip"); err != nil {
		evidenceError(w, err)
		return
	}
	now := time.Now()
	stamp := now.Format("20060102-150405")
	setDownload := func(contentType, filename string) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	}

	switch format {
	case "md-single":
		setDownload("text/markdown; charset=utf-8", "findings-"+stamp+".md")
		_, _ = w.Write([]byte(report.FindingsMarkdown(fs, now)))
	case "md-zip":
		path := filepath.Join(stage, "findings.zip")
		if err := buildFindingsEvidenceZip(path, fs, stage, now); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		file, err := os.Open(path)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		defer file.Close()
		setDownload("application/zip", "findings-"+stamp+".zip")
		http.ServeContent(w, r, "findings.zip", now, file)
	case "docx-zip", "hwpx-zip":
		// 일괄 Word 내보내기(v0.4.48): 취약점마다 독립 .docx를 만들어 zip 압축.
		for _, f := range fs {
			fCopy := *f
			names := s.reportAssetNames([]*db.DBFinding{&fCopy})
			retests, _ := s.m.pg.ListFindingRetests(fCopy.ID)
			customer := ""
			classification := "내부 자료 · 인가된 대상에 한함"
			if fCopy.TaskID != nil && *fCopy.TaskID > 0 {
				if tt := s.m.ResolveTask(strconv.FormatInt(*fCopy.TaskID, 10)); tt != nil {
					customer = s.taskCustomerNames(tt)
				}
			}
			doc := report.BuildFindingDocx(report.FindingDocxInput{
				Finding:        &fCopy,
				GeneratedAt:    now,
				AssetNameMap:   names,
				Retests:        retests,
				Customer:       customer,
				Classification: classification,
				ArtifactImage: func() func(int64) ([]byte, string, bool) {
					if fCopy.TaskID == nil || *fCopy.TaskID <= 0 {
						return nil
					}
					return s.artifactImageResolver(strconv.FormatInt(*fCopy.TaskID, 10), fCopy.ID)
				}(),
			})
			fname := findingDocName(fCopy.ID, fCopy.Name)
			encode := doc.Encode
			if format == "hwpx-zip" {
				fname = strings.TrimSuffix(fname, ".docx") + ".hwpx"
				encode = doc.EncodeHWPX
			}
			docFile := filepath.Join(stage, fname)
			file, err := os.Create(docFile)
			if err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			if err = encode(file); err != nil {
				file.Close()
				writeErr(w, 500, err.Error())
				return
			}
			file.Close()
		}
		prefix := "findings-word-"
		if format == "hwpx-zip" {
			prefix = "findings-hwpx-"
		}
		zipPath := filepath.Join(stage, prefix+stamp+".zip")
		if err := zipDocxFiles(stage, zipPath); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		file, err := os.Open(zipPath)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		defer file.Close()
		setDownload("application/zip", prefix+stamp+".zip")
		http.ServeContent(w, r, prefix+stamp+".zip", now, file)
	case "csv":
		setDownload("text/csv; charset=utf-8", "findings-"+stamp+".csv")
		_, _ = w.Write(report.FindingsCSV(fs))
	case "json":
		assets := s.resolveFindingAssets(fs)
		out := make([]FindingDTO, 0, len(fs))
		for _, f := range fs {
			for i := range f.TrafficBindings {
				f.TrafficBindings[i].Snapshot.ReqHead = ""
				f.TrafficBindings[i].Snapshot.RespHead = ""
			}
			out = append(out, findingFromDB(f, assets))
		}
		setDownload("application/json; charset=utf-8", "findings-"+stamp+".json")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
	default:
		writeErr(w, 400, "bad format: "+format)
	}
}

func findingProvenanceInTask(contextTask *Task, findingTaskID *int64) (sourceTaskID string, inherited, allowed bool) {
	if contextTask == nil || findingTaskID == nil {
		return "", false, false
	}
	contextID, err := strconv.ParseInt(contextTask.ID, 10, 64)
	if err != nil {
		return "", false, false
	}
	if *findingTaskID == contextID {
		return "", false, true
	}
	for _, sourceID := range contextTask.lifecycleSnapshot().SourceTaskIDs {
		if sourceID == *findingTaskID {
			return i64s(sourceID), true, true
		}
	}
	return "", false, false
}

// findingLineage returns the exploration sub-DAG from the task root to this
// finding's node — the finding node + all its ancestors + edges among them — so
// the detail page can show "how this finding was reached". Empty {nodes,edges}
// when the finding has no node/task (e.g. the originating task was deleted).
func (s *Server) findingLineage(w http.ResponseWriter, r *http.Request) {
	id := int64(atoiDefault(r.PathValue("id"), 0))
	if id <= 0 {
		writeErr(w, 400, "bad finding id")
		return
	}
	f, err := s.m.pg.GetFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if f == nil {
		writeErr(w, 404, "finding not found")
		return
	}
	empty := map[string]any{"nodes": []any{}, "edges": []any{}}
	if f.NodeID == nil || f.TaskID == nil {
		writeJSON(w, 200, empty)
		return
	}
	t := s.m.ResolveTask(i64s(*f.TaskID))
	if t == nil {
		writeJSON(w, 200, empty)
		return
	}
	nodes, edges, err := t.Store.FindingLineage(*f.NodeID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"nodes": taskNodeDTOs(nodes), "edges": edgeDTOs(edges)})
}

// patchFinding partially updates a finding: any subset of {status, severity}.
// The id is the standalone findings-table id (DTO finding_id). Severity edits are
// mirrored onto the originating exploration node so the per-task view stays in
// sync. Returns the updated finding DTO.
func (s *Server) patchFinding(w http.ResponseWriter, r *http.Request) {
	id := int64(atoiDefault(r.PathValue("id"), 0))
	if id <= 0 {
		writeErr(w, 400, "bad finding id")
		return
	}
	var body struct {
		Status    *string `json:"status"`
		Severity  *string `json:"severity"`
		Name      *string `json:"name"`
		VulnClass *string `json:"vulnclass"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "bad json: "+err.Error())
		return
	}
	if body.Status == nil && body.Severity == nil && body.Name == nil && body.VulnClass == nil {
		writeErr(w, 400, "nothing to update: provide status/severity/name/vulnclass")
		return
	}
	if body.Status != nil {
		if !db.ValidFindingStatus(*body.Status) {
			writeErr(w, 400, "bad status: "+*body.Status)
			return
		}
		// 알림 포함 버전을 탐: 상태 갱신과 「상태 변경 알림 이벤트」를 같은 트랜잭션에 저장해
		// 상태는 바뀌고 알림 이벤트가 유실되는 창을 없앰. 이벤트 등록 실패는 상태 갱신에 영향 없으므로
		// 로그만 남기고 호출 측에 오류를 안 냄.
		from, found, notified, err := s.m.pg.SetFindingStatusWithNotify(r.Context(), id, *body.Status)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if !found {
			writeErr(w, 404, "finding not found")
			return
		}
		if !notified && from != *body.Status {
			log.Printf("[notify] 상태 변경 이벤트 미등록 finding=%d %s→%s(상태는 업데이트됨)", id, from, *body.Status)
		}
	}
	if body.Severity != nil {
		if !db.ValidSeverity(*body.Severity) {
			writeErr(w, 400, "bad severity: "+*body.Severity)
			return
		}
		n, err := s.m.pg.SetFindingSeverity(id, *body.Severity)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if n == 0 {
			writeErr(w, 404, "finding not found")
			return
		}
	}
	if body.Name != nil {
		n, err := s.m.pg.SetFindingName(id, strings.TrimSpace(*body.Name))
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if n == 0 {
			writeErr(w, 404, "finding not found")
			return
		}
	}
	if body.VulnClass != nil {
		n, err := s.m.pg.SetFindingVulnClass(id, strings.TrimSpace(*body.VulnClass))
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if n == 0 {
			writeErr(w, 404, "finding not found")
			return
		}
	}
	f, err := s.m.pg.GetFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if f == nil {
		writeErr(w, 404, "finding not found")
		return
	}
	writeJSON(w, 200, findingFromDB(f, s.resolveAssetIDs(f.AssetIDs)))
}

// deleteFinding removes a finding (findings row + originating exploration node).
// id is the standalone findings-table id (DTO finding_id).
// deleteFinding removes a finding (findings row + originating exploration node).
// 병합 주 기록 가드(내부판 v0.12.64 장점, 6차 A9): 병합된 원본(duplicate 원본)이 남은
// 기록을 바로 삭제하면 「duplicate + merged_into_id 댕글링」 좀비 행이 남는다 — 목록/통계/내보내기가
// 모두 duplicate를 걸러 영영 못 찾음. 기본은 409로 확인 요구. include_merged=1이면
// 원본 기록과 출처 노드까지 함께 삭제.
func (s *Server) deleteFinding(w http.ResponseWriter, r *http.Request) {
	id := int64(atoiDefault(r.PathValue("id"), 0))
	if id <= 0 {
		writeErr(w, 400, "bad finding id")
		return
	}
	includeMerged := r.URL.Query().Get("include_merged") == "1"
	if !includeMerged {
		var srcCount int
		if err := s.m.pg.QueryRow(`SELECT count(*) FROM findings
WHERE merged_into_id=$1 AND status='duplicate'`, id).Scan(&srcCount); err == nil && srcCount > 0 {
			writeErr(w, 409, fmt.Sprintf("이 기록은 출처 기록 %d건을 병합했습니다: 바로 삭제하면 보이지 않는 좀비 행이 남습니다. 출처까지 함께 삭제하려면 요청에 include_merged=1을 추가하세요.", srcCount))
			return
		}
	}
	n, err := s.m.pg.DeleteFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if n == 0 {
		writeErr(w, 404, "finding not found")
		return
	}
	if includeMerged {
		// 이 기록을 가리키는 duplicate 원본(출처 노드 포함)을 연쇄 삭제해 좀비 행을 안 남김.
		if _, err := s.m.pg.Exec(`DELETE FROM exploration_nodes WHERE id IN (
SELECT node_id FROM findings WHERE merged_into_id=$1 AND status='duplicate')`, id); err != nil {
			log.Printf("[findings] task 병합 출처 노드 정리 실패 id=%d: %v", id, err)
		}
		if _, err := s.m.pg.Exec(`DELETE FROM findings WHERE merged_into_id=$1 AND status='duplicate'`, id); err != nil {
			log.Printf("[findings] 병합 출처 기록 정리 실패 id=%d: %v", id, err)
		}
	}
	writeJSON(w, 200, map[string]any{"deleted": true, "id": id})
}

func (s *Server) intents(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		// Back-compat: bare list shape when the task can't be resolved.
		writeJSON(w, 200, []any{})
		return
	}
	q := r.URL.Query()
	limit := min(atoiDefault(q.Get("limit"), 300), 500)
	// No paging params → preserve the legacy bare-array response so existing callers
	// (and the poll) keep working unchanged.
	if q.Get("before") == "" && q.Get("page") == "" {
		in, err := t.Store.ListByKind(db.KindIntent, limit)
		if err != nil {
			log.Printf("[intents] task=%s limit=%d: %v", t.ID, limit, err)
			writeErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, taskNodeDTOs(in))
		return
	}
	// Paged form: ?before=<id> (or ?page as a marker) → {items, has_more} so the
	// worker session list can reach past the old fixed 300 boundary on scroll. It
	// also includes immutable intent results from directly related tasks; those
	// rows never participate in this task's frontier or claim path.
	before := int64(atoiDefault(q.Get("before"), 0))
	in, hasMore, err := taskIntentHistoryPage(t.Store, before, limit, false, 0)
	if err != nil {
		log.Printf("[intents] task=%s before=%d limit=%d: %v", t.ID, before, limit, err)
		writeErr(w, 500, err.Error())
		return
	}
	sources, err := t.Store.DirectSourceStores()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	for _, source := range sources {
		items, sourceMore, sourceErr := taskIntentHistoryPage(source.Store, before, limit, true, source.Task.TaskID)
		if sourceErr != nil {
			writeErr(w, 500, sourceErr.Error())
			return
		}
		in = append(in, items...)
		hasMore = hasMore || sourceMore
	}
	sort.Slice(in, func(i, j int) bool { return in[i].ID > in[j].ID })
	if len(in) > limit {
		in = in[:limit]
		hasMore = true
	}
	writeJSON(w, 200, map[string]any{"items": taskNodeDTOs(in), "has_more": hasMore})
}

func inheritedIntentResult(state string) bool {
	switch state {
	case "done", "blocked", "exhausted", "stopped":
		return true
	default:
		return false
	}
}

// inheritedGraphSnapshot exposes immutable source-task history without leaking
// work that is still open or running. Edges are filtered with the nodes so the
// response cannot contain dangling ids that reveal hidden live intent topology.
func inheritedGraphSnapshot(nodes []*db.Node, edges []db.Edge, sourceTaskID int64) ([]*db.Node, []db.Edge) {
	visible := make(map[int64]struct{}, len(nodes))
	filteredNodes := make([]*db.Node, 0, len(nodes))
	for _, node := range nodes {
		if node == nil || (node.Kind == db.KindIntent && !inheritedIntentResult(node.State)) {
			continue
		}
		node.SourceTaskID = sourceTaskID
		node.Inherited = true
		visible[node.ID] = struct{}{}
		filteredNodes = append(filteredNodes, node)
	}
	filteredEdges := make([]db.Edge, 0, len(edges))
	for _, edge := range edges {
		if _, ok := visible[edge.From]; !ok {
			continue
		}
		if _, ok := visible[edge.To]; !ok {
			continue
		}
		filteredEdges = append(filteredEdges, edge)
	}
	return filteredNodes, filteredEdges
}

// taskIntentHistoryPage returns one newest-first page for an exploration.
// A source may have many open/running intents, so keep paging until enough
// historical results are collected instead of leaking its frontier into the UI.
func taskIntentHistoryPage(store *db.ExplorationStore, before int64, limit int, inherited bool, sourceTaskID int64) ([]*db.Node, bool, error) {
	if !inherited {
		return store.ListByKindPage(db.KindIntent, before, limit)
	}
	batch := max(limit, 300)
	cursor := before
	out := make([]*db.Node, 0, limit+1)
	for {
		page, more, err := store.ListByKindPage(db.KindIntent, cursor, batch)
		if err != nil {
			return nil, false, err
		}
		for _, node := range page {
			if !inheritedIntentResult(node.State) {
				continue
			}
			node.SourceTaskID = sourceTaskID
			node.Inherited = true
			out = append(out, node)
			if len(out) > limit {
				return out[:limit], true, nil
			}
		}
		if !more || len(page) == 0 {
			return out, false, nil
		}
		cursor = page[len(page)-1].ID
	}
}

// explorationGraph returns the whole exploration chain (task graph) as nodes+edges.
func (s *Server) explorationGraph(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeJSON(w, 200, map[string]any{"nodes": []any{}, "edges": []any{}})
		return
	}
	nodes, err := t.Store.Nodes(2000)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	edges, err := t.Store.Edges(5000)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	sources, err := t.Store.DirectSourceStores()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	for _, source := range sources {
		sourceNodes, nodeErr := source.Store.Nodes(2000)
		if nodeErr != nil {
			writeErr(w, 500, nodeErr.Error())
			return
		}
		sourceEdges, edgeErr := source.Store.Edges(5000)
		if edgeErr != nil {
			writeErr(w, 500, edgeErr.Error())
			return
		}
		sourceNodes, sourceEdges = inheritedGraphSnapshot(sourceNodes, sourceEdges, source.Task.TaskID)
		nodes = append(nodes, sourceNodes...)
		edges = append(edges, sourceEdges...)
	}
	writeJSON(w, 200, map[string]any{"nodes": taskNodeDTOs(nodes), "edges": edgeDTOs(edges)})
}

// explorationNodes serves the 播报板: this task's own exploration nodes as a
// paged time series (newest first unless ?order=asc), filterable by kind/state
// and a payload substring. Inherited nodes are deliberately out of scope — the
// board reports what this task is doing right now, and paging across the source
// tasks' stores would make the cursor meaningless.
// Response also carries the edges touching the page plus the neighbour nodes
// they point at, so each row can state where it came from and what it produced.
func (s *Server) explorationNodes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page := atoiDefault(q.Get("page"), 1)
	size := atoiDefault(q.Get("size"), 20)
	t := s.m.ResolveTask(q.Get("task"))
	if t == nil {
		writeJSON(w, 200, map[string]any{
			"items": []any{}, "total": 0, "page": page, "size": size,
			"edges": []any{}, "refs": map[string]any{},
		})
		return
	}
	filter := db.NodeFilter{
		Kinds:  csvValues(q.Get("kind")),
		States: csvValues(q.Get("state")),
		Query:  q.Get("q"),
		Asc:    q.Get("order") == "asc",
	}
	nodes, total, err := t.Store.NodesPage(filter, page, size)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	ids := make([]int64, 0, len(nodes))
	onPage := make(map[int64]bool, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.ID)
		onPage[n.ID] = true
	}
	edges, err := t.Store.EdgesTouching(ids)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	neighbourSet := map[int64]bool{}
	for _, e := range edges {
		if !onPage[e.From] {
			neighbourSet[e.From] = true
		}
		if !onPage[e.To] {
			neighbourSet[e.To] = true
		}
	}
	neighbourIDs := make([]int64, 0, len(neighbourSet))
	for id := range neighbourSet {
		neighbourIDs = append(neighbourIDs, id)
	}
	neighbours, err := t.Store.NodesByIDs(neighbourIDs)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	refs := make(map[string]TaskNodeDTO, len(neighbours))
	for _, n := range neighbours {
		refs[i64s(n.ID)] = taskNodeDTO(n)
	}
	writeJSON(w, 200, map[string]any{
		"items":  taskNodeDTOs(nodes),
		"total":  total,
		"page":   page,
		"size":   size,
		"edges":  edgeDTOs(edges),
		"refs":   refs,
		"assets": s.nodeAnchoredAssets(t, append(ids, neighbourIDs...)),
	})
}

// nodeAnchoredAssets resolves the exploration_anchors of the given nodes into
// display-ready asset labels, keyed by node id. Anchors are provenance decoration
// for the 播报板 — a failure here must not cost the caller its page, so errors are
// logged and degrade to "no assets".
func (s *Server) nodeAnchoredAssets(t *Task, nodeIDs []int64) map[string][]FindingAssetDTO {
	out := map[string][]FindingAssetDTO{}
	anchors, err := t.Store.NodeAssets(nodeIDs)
	if err != nil {
		log.Printf("[broadcast] node assets: %v", err)
		return out
	}
	var flat []int64
	for _, ids := range anchors {
		flat = append(flat, ids...)
	}
	assets := s.resolveAssetIDs(flat)
	for nodeID, ids := range anchors {
		if dtos := findingAssetDTOs(ids, assets); len(dtos) > 0 {
			out[i64s(nodeID)] = dtos
		}
	}
	return out
}

// csvValues splits a comma-separated query parameter, dropping empty entries.
func csvValues(s string) []string {
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// activity returns the worker execution step log (incremental via ?since=seq).
func (s *Server) activity(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeJSON(w, 200, map[string]any{"items": []any{}, "cursor": 0})
		return
	}
	since := int64(atoiDefault(r.URL.Query().Get("since"), 0))
	limit := atoiDefault(r.URL.Query().Get("limit"), 300)
	var intentPtr *int64
	if iv := r.URL.Query().Get("intent"); iv != "" {
		if n, err := strconv.ParseInt(iv, 10, 64); err == nil {
			intentPtr = &n
		}
	}
	var (
		items  []db.Activity
		cursor int64
		err    error
	)
	if intentPtr != nil {
		items, cursor, err = t.Store.ActivityListWithSources(*intentPtr, since, limit)
	} else {
		items, cursor, err = t.Store.ActivityList(nil, since, limit)
	}
	if err != nil {
		log.Printf("[activity] task=%s since=%d limit=%d intent=%v: %v", t.ID, since, limit, intentPtr, err)
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": activityDTOs(items), "cursor": cursor})
}

// parseActivitySession maps a stable session key (main | plan | intent:<ID>) to a
// DB session filter. Goal Agent + Planner both live under worker="planner" (the
// single Plan session); a Worker session is one intent, keyed by its node id.
func parseActivitySession(sess string) (db.ActivitySessionFilter, bool) {
	switch {
	case sess == "" || sess == "main":
		// bare "main" = the current segment; caller resolves MainSeg via the store.
		return db.ActivitySessionFilter{Main: true}, true
	case strings.HasPrefix(sess, "main:"):
		seg, err := strconv.Atoi(strings.TrimPrefix(sess, "main:"))
		if err != nil || seg < 0 {
			return db.ActivitySessionFilter{}, false
		}
		return db.ActivitySessionFilter{Main: true, MainSeg: &seg}, true
	case sess == "plan":
		return db.ActivitySessionFilter{Worker: "planner"}, true
	case strings.HasPrefix(sess, "intent:"):
		id, err := strconv.ParseInt(strings.TrimPrefix(sess, "intent:"), 10, 64)
		if err != nil {
			return db.ActivitySessionFilter{}, false
		}
		return db.ActivitySessionFilter{NodeID: &id}, true
	}
	return db.ActivitySessionFilter{}, false
}

// activitySessionStore resolves a worker session against the current task and
// its direct sources. Planner/main always stay local; inherited intent sessions
// are immutable history and use the source exploration only for reads.
func activitySessionStore(t *Task, filter db.ActivitySessionFilter) (*db.ExplorationStore, int64, error) {
	if filter.NodeID == nil {
		return t.Store, 0, nil
	}
	node, err := t.Store.GetNodeWithSources(*filter.NodeID)
	if err != nil {
		return nil, 0, err
	}
	if node == nil || node.Kind != db.KindIntent {
		return nil, 0, nil
	}
	if !node.Inherited {
		return t.Store, 0, nil
	}
	if !inheritedIntentResult(node.State) {
		return nil, 0, nil
	}
	sources, err := t.Store.DirectSourceStores()
	if err != nil {
		return nil, 0, err
	}
	for _, source := range sources {
		if source.Task.TaskID == node.SourceTaskID {
			return source.Store, source.Task.TaskID, nil
		}
	}
	return nil, 0, nil
}

// activityHistory serves one reverse-paginated page of a session's activity history.
// The latest page (no ?before) opens a session; ?before=<id> pulls the older page on
// scroll-up. snapshot_cursor is the TASK-level max id at query time — the client uses
// it to open the single task SSE at since=snapshot_cursor so history (id<=cursor) and
// the live tail (id>cursor) meet with no gap and no overlap.
func (s *Server) activityHistory(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "task not found")
		return
	}
	q := r.URL.Query()
	sess := q.Get("session")
	filter, ok := parseActivitySession(sess)
	if !ok {
		writeErr(w, 400, "bad session")
		return
	}
	if filter.Main && filter.MainSeg == nil { // bare "main" → the current segment
		seg, err := t.Store.CurrentMainSeg()
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		filter.MainSeg = &seg
	}
	before := int64(atoiDefault(q.Get("before"), 0))
	limit := min(atoiDefault(q.Get("limit"), 200), 500) // cap so one request can't pull an unbounded slice
	store, sourceTaskID, err := activitySessionStore(t, filter)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if store == nil {
		writeErr(w, 404, "session not found")
		return
	}
	// The browser tails only this task's broadcaster. Keep the SSE join cursor
	// local even when the opened worker transcript comes from a related task.
	snapshot, err := t.Store.ActivityMaxID()
	if err != nil {
		log.Printf("[activity/history] task=%s session=%s snapshot: %v", t.ID, sess, err)
		writeErr(w, 500, err.Error())
		return
	}
	var items []db.Activity
	var hasMore bool
	if sourceTaskID > 0 {
		// Source sessions are readable only while the intent remains terminal. The
		// DB query also removes model reasoning/accounting rows from inherited data.
		items, hasMore, err = store.ActivityPageForTerminalIntent(*filter.NodeID, before, limit)
	} else {
		items, hasMore, err = store.ActivityPage(filter, before, limit)
	}
	if err != nil {
		log.Printf("[activity/history] task=%s session=%s before=%d limit=%d: %v", t.ID, sess, before, limit, err)
		writeErr(w, 500, err.Error())
		return
	}
	if sourceTaskID > 0 {
		for i := range items {
			items[i].SourceTaskID = sourceTaskID
			items[i].Inherited = true
		}
	}
	earliest := before
	if len(items) > 0 {
		earliest = items[0].ID
	}
	writeJSON(w, 200, map[string]any{
		"items":           activityDTOs(items),
		"snapshot_cursor": snapshot,
		"earliest_cursor": earliest,
		"has_more":        hasMore,
	})
}

// tokenStats returns per-worker token usage (input/output/cache read/write) for a
// task — main agent, planner, and each work#N.
func (s *Server) tokenStats(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeJSON(w, 200, map[string]any{
			"workers":  []db.TokenUsage{},
			"sessions": []db.SessionTokenUsage{},
			"total":    tokenTotalDTO(db.TokenUsage{}),
		})
		return
	}
	stats, err := t.Store.TokenStatsByWorker()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	sessions, err := t.Store.TokenStatsBySession()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	total, err := t.Store.TokenTotal() // whole-task total (all agents)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"workers": stats, "sessions": sessions, "total": tokenTotalDTO(total)})
}

// tokenDailyStats returns global token consumption aggregated by calendar day
// (UTC) across all tasks for the past ?days=N days (default 30).
func (s *Server) tokenDailyStats(w http.ResponseWriter, r *http.Request) {
	days := atoiDefault(r.URL.Query().Get("days"), 30)
	if s.m.pg == nil {
		writeJSON(w, 200, []any{})
		return
	}
	buckets, err := s.m.pg.TokenDailyAll(days)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if buckets == nil {
		buckets = []db.DailyTokenBucket{}
	}
	writeJSON(w, 200, buckets)
}

// conversationTokens returns per-conversation token summaries so the dashboard can
// merge chat (conversation) usage into its per-profile / daily token stats — which
// otherwise count only task (exploration) usage.
func (s *Server) conversationTokens(w http.ResponseWriter, r *http.Request) {
	if s.m.pg == nil {
		writeJSON(w, 200, []any{})
		return
	}
	rows, err := s.m.pg.ConversationTokenSummaries()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, rows)
}

// streamActivity is the live SSE tail: it replays history after ?since=<seq>, then
// pushes each newly appended activity for the task. The seq cursor makes history +
// live join gap-free; on reconnect the client passes its last seq to catch any
// dropped events. Optional ?intent=<id> scopes the stream to one worker session.
// getLogs returns recent backend log lines (Seq > since), newest-last.
func (s *Server) getLogs(w http.ResponseWriter, r *http.Request) {
	since := int64(atoiDefault(r.URL.Query().Get("since"), 0))
	limit := atoiDefault(r.URL.Query().Get("limit"), 500)
	lines, cursor := logSink.recent(since, limit)
	writeJSON(w, 200, map[string]any{"items": lines, "cursor": cursor})
}

// getLogsHistory returns older log lines from the DB (before a given db_id).
// GET /api/logs/history?before=<db_id>&limit=200
// Returns {items:[LogLine], has_more: bool}.
func (s *Server) getLogsHistory(w http.ResponseWriter, r *http.Request) {
	if s.m.pg == nil {
		writeJSON(w, 200, map[string]any{"items": []any{}, "has_more": false})
		return
	}
	before := int64(atoiDefault(r.URL.Query().Get("before"), 0))
	limit := atoiDefault(r.URL.Query().Get("limit"), 200)
	if limit > 500 {
		limit = 500
	}
	// If no before given, return the most recent DB rows (mirrors ring restore).
	var (
		rows []*db.DBLog
		err  error
	)
	if before <= 0 {
		rows, err = s.m.pg.RecentLogs(limit)
	} else {
		rows, err = s.m.pg.ListLogsBefore(before, limit)
	}
	if err != nil {
		writeErr(w, 500, "db: "+err.Error())
		return
	}
	items := make([]LogLine, 0, len(rows))
	for _, r := range rows {
		items = append(items, LogLine{
			DBID:  r.ID,
			TS:    r.CreatedAt.Format(time.RFC3339),
			Level: r.Level,
			Tag:   r.Tag,
			Text:  r.Text,
		})
	}
	writeJSON(w, 200, map[string]any{"items": items, "has_more": len(rows) == limit})
}

// streamLogs is the live SSE tail of the backend log: replays history after
// ?since=<seq>, then pushes each new line.
func (s *Server) streamLogs(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, "streaming unsupported")
		return
	}
	since := int64(atoiDefault(r.URL.Query().Get("since"), 0))
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsub := logSink.subscribe()
	defer unsub()
	loc := currentUILocale()
	send := func(l LogLine) {
		// SSE는 writeJSON을 안 거침: 로그 줄 텍스트는 인스턴스 언어에 맞춰 따로 현지화(/api/logs와 동일).
		if loc != "zh-CN" && hasHanFast([]byte(l.Text)) {
			l.Text = i18n.LocalizeZh(loc, l.Text)
		}
		b, _ := json.Marshal(l)
		fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}
	lines, cursor := logSink.recent(since, 1000)
	for _, l := range lines {
		send(l)
	}
	if cursor > since {
		since = cursor
	}
	flusher.Flush()

	ctx := r.Context()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case l, ok := <-ch:
			if !ok {
				return
			}
			if l.Seq <= since {
				continue
			}
			since = l.Seq
			send(l)
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) streamActivity(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "task not found")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, "streaming unsupported")
		return
	}
	var intentPtr *int64
	if iv := r.URL.Query().Get("intent"); iv != "" {
		if n, err := strconv.ParseInt(iv, 10, 64); err == nil {
			intentPtr = &n
		}
	}
	// Cursor precedence: the browser's automatic reconnect sends Last-Event-ID (the
	// last id it received) — trust it over the query so an auto-reconnect resumes
	// exactly where it dropped. A fresh/manual connect has no header and passes
	// since=<snapshot_cursor> from the history page instead.
	since := int64(atoiDefault(r.URL.Query().Get("since"), 0))
	if le := r.Header.Get("Last-Event-ID"); le != "" {
		if n, err := strconv.ParseInt(le, 10, 64); err == nil {
			since = n
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // disable proxy buffering

	// Subscribe BEFORE replaying history so events in between aren't lost; dedup the
	// overlap by skipping channel events whose id was already replayed.
	ch, unsub := s.engine.Broadcaster().Subscribe(t.ID)
	defer unsub()

	// Emit a standard SSE id: line so the browser echoes it as Last-Event-ID on
	// auto-reconnect (see cursor precedence above).
	sendSSE := func(a db.Activity) {
		b, _ := json.Marshal(activityDTO(a))
		fmt.Fprintf(w, "id: %d\ndata: %s\n\n", a.ID, b)
		flusher.Flush()
	}

	// Compensate the DB backlog after `since` in batches until caught up. This is the
	// gap between the history snapshot and the live tail — NOT the first-page history
	// (that's the /activity/history endpoint). A long task can have far more than one
	// batch, so loop instead of a single fixed read; on a query error log it and close
	// so the client reconnects and retries from its last id (broadcast is lossy — the
	// DB is the source of truth). The Broadcaster keeps buffering live events meanwhile;
	// the id<=since skip below drops any that this replay already covered.
	const replayBatch = 500
	for {
		items, cursor, err := t.Store.ActivityList(intentPtr, since, replayBatch)
		if err != nil {
			log.Printf("[activity/stream] task=%s replay since=%d: %v", t.ID, since, err)
			return
		}
		for _, a := range items {
			sendSSE(a)
		}
		if cursor > since {
			since = cursor
		}
		if len(items) < replayBatch {
			break
		}
	}
	flusher.Flush()

	ctx := r.Context()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case a, ok := <-ch:
			if !ok {
				return
			}
			if a.ID <= since {
				continue // already replayed
			}
			if intentPtr != nil && (a.NodeID == nil || *a.NodeID != *intentPtr) {
				continue // scoped session: only this intent's steps
			}
			since = a.ID
			sendSSE(a)
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

// activityDetail lazily returns the full detail blob for one step.
func (s *Server) activityDetail(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "no task")
		return
	}
	seq, _ := strconv.ParseInt(r.PathValue("seq"), 10, 64)
	d, err := taskActivityDetail(t, seq)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"detail": d})
}

// taskActivityDetail keeps the legacy local-task behavior (including thinking
// rows), while inherited details are restricted to terminal worker intents.
// This prevents a guessed global activity id from exposing source planner/main
// or in-flight transcripts.
func taskActivityDetail(t *Task, seq int64) (string, error) {
	return t.Store.ActivityDetailWithSources(seq)
}

func (s *Server) getTraffic(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeJSON(w, 200, map[string]any{"enabled": false, "exchanges": []any{}})
		return
	}
	q := r.URL.Query()
	page := atoiDefault(q.Get("page"), 0)
	size := atoiDefault(q.Get("size"), 100)
	ex, matched, _ := tr.Page(traffic.PageQuery{
		Host:    q.Get("host"),
		Method:  q.Get("method"),
		Query:   q.Get("q"),
		Body:    q.Get("body"),
		Path:    q.Get("path"),
		Status:  q.Get("status"),
		RespMin: int64(atoiDefault(q.Get("resp_min"), -1)),
		RespMax: int64(atoiDefault(q.Get("resp_max"), -1)),
		Sort:    q.Get("sort"),
		Order:   q.Get("order"),
	}, page, size)
	count, _ := tr.Count() // global total, for the stat card
	writeJSON(w, 200, map[string]any{
		"enabled":   s.m.TrafficEnabled(), // reflect the capture toggle
		"proxy":     s.m.ProxyAddr(),
		"count":     count,   // total recorded (unfiltered)
		"total":     matched, // rows matching the current filter (for pagination)
		"page":      page,
		"size":      size,
		"exchanges": trafficDTOs(ex),
	})
}

// getTrafficHosts returns distinct recorded hosts with counts, for the page's
// target picker (pick a host → filter the list, then delete it).
func (s *Server) getTrafficHosts(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeJSON(w, 200, map[string]any{"hosts": []any{}})
		return
	}
	hosts, err := tr.Hosts()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"hosts": hosts})
}

// deleteTraffic removes recorded traffic for every host containing the query's
// host substring (the page's host filter is substring-based, so what you
// filtered is what gets deleted): index rows + each host's file tree, then
// garbage-collects blobs no remaining exchange references. Empty host → 400.
// Returns the number of exchanges deleted.
func (s *Server) deleteTraffic(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "traffic disabled")
		return
	}
	host := strings.TrimSpace(r.URL.Query().Get("host"))
	if host == "" {
		writeErr(w, 400, "missing host")
		return
	}
	n, err := tr.DeleteHost(host)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": n})
}

// deleteTrafficHosts removes traffic for a set of EXACT hosts (JSON body
// {"hosts": [...]}) — the batch path for the page's multi-select delete. Exact
// match, so picking "api.example.com" never sweeps "api.example.com.cn".
// Returns the number of exchanges deleted.
func (s *Server) deleteTrafficHosts(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "traffic disabled")
		return
	}
	var req struct {
		Hosts []string `json:"hosts"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	hosts := make([]string, 0, len(req.Hosts))
	for _, h := range req.Hosts {
		if h = strings.TrimSpace(h); h != "" {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		writeErr(w, 400, "missing hosts")
		return
	}
	n, err := tr.DeleteHostsExact(hosts)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": n})
}

// deleteAllTraffic purges every recorded exchange, then compacts the index so
// the space is actually returned to the filesystem — an emptied index is the one
// moment a full rewrite is cheap. Evidence already bound to a finding lives in
// the evidence store and is deliberately left alone. Returns the number of
// exchanges deleted and the bytes of index reclaimed.
func (s *Server) deleteAllTraffic(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "traffic disabled")
		return
	}
	n, reclaimed, err := tr.DeleteAll()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": n, "reclaimed": reclaimed})
}

// getTrafficExchange returns the full raw request/response of one exchange,
// read on demand from the traffic tree (bodies are not in the paged list).
func (s *Server) getTrafficExchange(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "traffic disabled")
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		writeErr(w, 400, "missing id")
		return
	}
	req, resp, err := tr.Get(id)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"req": req, "resp": resp})
}

// getTrafficBlob streams one oversized body by its sha256. Bodies past the inline
// threshold are not carried by the exchange endpoint — it returns a preview plus
// an "@blob sha256:<hash>" pointer — so this is how the UI fetches them whole.
// Streamed rather than buffered: these are the bodies too large to hold in memory.
func (s *Server) getTrafficBlob(w http.ResponseWriter, r *http.Request) {
	tr := s.m.Traffic()
	if tr == nil {
		writeErr(w, 404, "traffic disabled")
		return
	}
	hash := strings.TrimSpace(r.URL.Query().Get("hash"))
	if hash == "" {
		writeErr(w, 400, "missing hash")
		return
	}
	f, size, err := tr.Blob(hash)
	if err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", hash+".bin"))
	if _, err := io.Copy(w, f); err != nil {
		log.Printf("[traffic] blob %s 다운로드 중단: %v", hash, err)
	}
}

// getSettings returns the runtime app settings the UI toggles. The Brave API key
// is returned as a boolean presence flag (brave_key_set), never the value itself,
// so the UI can show "configured" without echoing the secret back.
func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.settingsPayload())
}

func (s *Server) settingsPayload() map[string]any {
	on, backend, braveKey, tavilyKey, proxy := s.m.WebSearch()
	dsBaseURL, dsAPIKey, dsModel := s.m.WebSearchIndependent()
	pyStored, _, _ := s.m.pg.GetSetting(settingPythonInterp)
	concOn, concLimit := s.m.ConcurrencyLimit()
	if concLimit == 0 {
		concLimit = defaultConcurrencyLimit // 꺼져 있어도 UI에 합리적인 기본값을 돌려줌
	}
	af := autoFinishConfigFromPG(s.m.pg)
	apc := autopilotConfigFromPG(s.m.pg)
	ib := intentBudgetFromPG(s.m.pg)
	tb := taskBudgetFromPG(s.m.pg)
	updateProxySaved, updateProxyEffective, updateProxySource := s.updateProxyInfo()
	return map[string]any{
		"traffic_capture":               s.m.TrafficEnabled(),
		"peak_valley_enabled":           s.m.pg.GetBool(settingPeakValleyEnabled, false),
		"peak_start":                    s.peakSettingStr(settingPeakStart, "22:00"),
		"peak_end":                      s.peakSettingStr(settingPeakEnd, "06:00"),
		"peak_timezone":                 s.peakSettingStr(settingPeakTimezone, ""),
		"auto_resume_on_restart":        s.m.pg.GetBool(settingAutoResumeRestart, true),
		"traffic_mode":                  s.m.TrafficMode(),
		"traffic_retention_days":        s.trafficRetentionDays(),
		"storage_ledger_keep_days":      s.ledgerKeepDays(),
		"intent_stall_minutes":          s.engine.intentStallMinutes(),
		"traffic_evidence_window_hours": s.trafficEvidenceHours(),
		"traffic_evidence_max_gb":       s.trafficEvidenceMaxGB(),
		"ui_locale":                     s.uiLocale(),
		"storage_llm_keep_days":         s.llmKeepDays(),
		"storage_llm_max_rows":          s.llmMaxRows(),
		"agent_traffic_binding":         s.m.pg.GetBool(settingAgentTrafficBinding, false),
		"scope_auto_approve":            scopeAutoApproveFromPG(s.m.PG()),
		"llm_record":                    s.m.LLMRecordEnabled(),
		"llm_record_body_mode":          s.m.LLMRecordBodyMode(),
		"web_search_enabled":            on,
		"web_search_backend":            backend,
		"brave_key_set":                 strings.TrimSpace(braveKey) != "",
		"tavily_key_set":                strings.TrimSpace(tavilyKey) != "",
		"web_search_base_url":           dsBaseURL, // DeepSeek 독립 검색 base_url. 비면 활성 LLM 설정으로 폴백
		"web_search_api_key_set":        strings.TrimSpace(dsAPIKey) != "",
		"web_search_model":              dsModel,                                                   // 호환용 보존: 네이티브 검색 API는 모델을 안 쓰므로 무시
		"web_search_proxy":              proxy,                                                     // 독립 출구 프록시(http/https/socks5), 비면 직접 연결
		"global_proxy":                  s.m.GlobalProxy(),                                         // 전역 출구 프록시(http/https/socks5), 모든 대상 트래픽이 경유, 비면 직접 연결
		"artifact_max_count":            func() int { c, _ := s.m.pg.ArtifactQuota(); return c }(), // #45/#50 증거 첨부 한도(유효 값)
		"artifact_max_bytes":            func() int64 { _, b := s.m.pg.ArtifactQuota(); return b }(),
		"install_proxy":                 s.installProxy(),            // 설치 프록시: 호스트 도구 설치와 프로그램 업데이트 등 유지보수 요청용
		"update_proxy":                  updateProxySaved,            // 업데이트 전용 프록시(빈 값 = 환경 변수/설치/전역을 따름)
		"update_proxy_effective":        updateProxyEffective,        // 업데이트 경로가 현재 실제 쓰는 프록시(빈 값 = 직접 연결)
		"update_proxy_source":           updateProxySource,           // update/env/install/global/direct
		"python_interpreter":            strings.TrimSpace(pyStored), // 사용자/자동 설정 값(빈 값 = 실행 때 감지값 사용)
		"workers":                       s.m.Workers(),               // 동시 작업 agent 수(기본 3). 이후 시작하는 작업에 적용
		// 콜드 노드 압축의 출력 예산과 벽시계 상한. 0 = 기본값(32768 token / 20분).
		"compaction_max_tokens":      s.m.CompactionTokens(),
		"compaction_timeout_seconds": s.m.CompactionTimeout(),
		"compaction_max_members":     s.m.CompactionMaxMembers(),
		// B10: 압축기가 고정하는 LLM 설정 id. 0 = 계획자를 따름(기존 동작). >0 = 압축 호출이 항상
		// 지정 설정에서 실행(작업 사슬 순환에 불참). 이후 시작하는 작업/실행 중 작업의 다음 라운드에 적용.
		"compactor_profile_id":     s.m.CompactorProfileID(),
		"task_concurrency_enabled": concOn,    // 작업 동시성 상한 스위치(기본 끔)
		"task_concurrency_limit":   concLimit, // 동시 실행 작업 상한(켜면 기본 5)
		// 작업 자동 마무리(v0.5.0): 연속 신규 없음 / 커버리지 달성 / 최대 계획 라운드 수.
		"auto_finish_enabled":            af.Enabled,
		"auto_finish_idle_rounds":        af.IdleRounds,
		"auto_finish_min_rounds":         af.MinRounds,
		"auto_finish_coverage_pct":       af.CoveragePct,
		"auto_finish_max_rounds":         af.MaxRounds,
		"auto_finish_extend_on_progress": af.ExtendOnProgress, // v0.12.71 장점: max에 도달해도 산출이 있으면 연장(기본 켬)
		// 디스패치 절제(v0.4.68): 이번 라운드 신규 상한 문턱. 직렬 선행 게이트는 기본 끔.
		"intent_queue_limit":   intentQueueLimitFromPG(s.m.pg),
		"intent_requires_gate": intentRequiresGateFromPG(s.m.pg),
		// 자율 추진(v0.4.68): 기본 스위치 / 정체 창 / deadline 연장 상한 / 이어 채우기 회차.
		"autopilot_default":        apc.Default,
		"autopilot_stall_minutes":  apc.StallMinutes,
		"autopilot_max_extensions": apc.MaxExtensions,
		"autopilot_extend_waves":   autopilotExtendWavesFromPG(s.m.pg),
		// 의도 수준 소프트 예산(v0.4.28): 의도 하나의 token이 상한에 닿으면 마무리 알림 주입(프로세스는 안 죽임).
		"intent_budget_enabled":   ib.Enabled,
		"intent_budget_tokens":    ib.Tokens,
		"intent_budget_minutes":   ib.Minutes,                   // v0.4.92: 벽시계 예산(0=끔)
		"playbook_inject_enabled": playbookInjectFromPG(s.m.pg), // v0.4.94 경험 계층
		"variant_intents_enabled": variantIntentsFromPG(s.m.pg),
		"intent_budget_mode":      map[bool]string{true: "hard", false: "soft"}[ib.HardMode],
		// 작업 수준 예산(v0.4.101): 0=제한 없음. 80% 사전 경보, 100% 마무리.
		"task_budget_tokens":   tb.Tokens,
		"task_budget_usd":      tb.USD,
		"task_budget_minutes":  tb.Minutes,
		"task_budget_warn_pct": tb.WarnPct,
		// 증거 글자 단위 재검증(v0.4.29): off|warn|block, 기본 warn.
		"finding_evidence_verify":     evidenceVerifyModeFromPG(s.m.pg).String(),
		"tool_output_injection_guard": injectionGuardFromPG(s.m.pg),
		// LLM 라운드로빈(장애 전환). 기본 끔. 켜면 전역 활성 설정을 타는 agent가 현재 설정이 불가할 때
		// 다음 설정으로 자동 전환. bind_fallback은 라운드로빈이 켜졌을 때만 의미(기본 끔).
		"llm_pool_enabled":       s.m.LLMPoolEnabled(),
		"llm_pool_bind_fallback": s.m.LLMPoolBindFallback(),
		// 작업 제약 주입 범위(기본 둘 다 켬): 이 작업의 allow/deny 제약을 해당 agent의 시스템 프롬프트에 이어붙임.
		"constraints_inject_planner": s.constraintInjectPlanner(),
		"constraints_inject_worker":  s.constraintInjectWorker(),
		// 실험 기능: noa 모델 구동 컨텍스트 압축(기본 끔). 켜면 플랫폼에 연결된 4종 agent의 컨텍스트 압축을
		// noa가 인수해 내장 compaction을 대체. run마다 한 번 읽어 이후 시작하는 run에 적용.
		"noa_compaction": s.m.NoaCompactionEnabled(),
		// 취약점 IM 알림의 전역 항목. 채널 자체는 독립 자원이라 /api/notify/*로 관리.
		// 여기에는 「모든 채널에 적용」되는 세 항목만.
		"notify_enabled":             s.m.pg.GetBool(settingNotifyEnabled, true),
		"notify_public_base_url":     notifyPublicBaseURL(s.m.pg),
		"notify_digest_interval_min": notifyDigestIntervalMin(s.m.pg),
		// 취약점 인텔/콜백 설정(net_context 도구가 읽어 agent에 보여줌)
		"egress_hint":     egressHint(s.m.pg),
		"egress_port_map": egressPortMap(s.m.pg),
	}
}

// notifyPublicBaseURL은 알림 링크용 외부 주소를 읽음.
func notifyPublicBaseURL(pg *db.DB) string {
	v, _, _ := pg.GetSetting(settingNotifyPublicBaseURL)
	return v
}

// notifyDigestIntervalMin은 요약 주기(분)를 읽으며 불법이거나 미설정이면 기본값.
// 빈 문자열 대신 기본값을 돌려줘야 UI가 현재 적용 값을 입력란에 채울 수 있음.
func notifyDigestIntervalMin(pg *db.DB) int {
	v, ok, _ := pg.GetSetting(settingNotifyDigestMinutes)
	if !ok {
		return notifyDefaultDigestMinutes
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n <= 0 {
		return notifyDefaultDigestMinutes
	}
	return n
}

// pgDetectPython re-runs interpreter detection, stores + returns it.
func (s *Server) pgDetectPython(w http.ResponseWriter, r *http.Request) {
	p := detectPython()
	if p == "" {
		writeErr(w, 404, "python이 감지되지 않음(python3/python 모두 PATH에 없음)")
		return
	}
	if err := s.m.pg.SetSetting(settingPythonInterp, p); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"python_interpreter": p})
}

// putSettings applies a settings change. Toggling traffic_capture rebuilds the
// agents (applyLLM) so the new proxy/traffic-tools/prompt state takes hold — when
// off, agents get no proxy config, no traffic tools, and no proxy prompt content.
func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TrafficCapture       *bool   `json:"traffic_capture"`
		PeakValleyEnabled    *bool   `json:"peak_valley_enabled"`
		PeakStart            *string `json:"peak_start"`
		PeakEnd              *string `json:"peak_end"`
		PeakTimezone         *string `json:"peak_timezone"`
		AutoResumeRestart    *bool   `json:"auto_resume_on_restart"`
		TrafficMode          *string `json:"traffic_mode"` // off/evidence/full
		TrafficRetentionDays *int    `json:"traffic_retention_days"`
		// 증거 모드의 짧은 창과 용량 상한. LLM 감사 보존(0=끔).
		TrafficEvidenceHours *int    `json:"traffic_evidence_window_hours"`
		TrafficEvidenceMaxGB *int    `json:"traffic_evidence_max_gb"`
		UILocale             *string `json:"ui_locale"`
		StorageLLMKeepDays   *int    `json:"storage_llm_keep_days"`
		StorageLLMMaxRows    *int    `json:"storage_llm_max_rows"`
		AgentTrafficBinding  *bool   `json:"agent_traffic_binding"`
		LLMRecord            *bool   `json:"llm_record"` // LLM 녹화 스위치(기본 끔). 즉시 적용, agent 재생성 불필요
		LLMRecordBodyMode    *string `json:"llm_record_body_mode"`
		// Web search. WebSearchEnabled/Backend toggle the tool + backend; BraveKey/TavilyKey
		// are optional — omit (null) to leave a stored key untouched, send "" to clear.
		WebSearchEnabled *bool   `json:"web_search_enabled"`
		WebSearchBackend *string `json:"web_search_backend"`
		BraveKey         *string `json:"brave_search_api_key"`
		TavilyKey        *string `json:"tavily_search_api_key"`
		WebSearchBaseURL *string `json:"web_search_base_url"` // DeepSeek 독립 검색 base_url. null=유지, ""=활성 설정으로 폴백
		WebSearchAPIKey  *string `json:"web_search_api_key"`  // DeepSeek 독립 검색 Key. null=유지, ""=삭제
		WebSearchModel   *string `json:"web_search_model"`    // 호환용 보존: 네이티브 검색 API는 모델을 안 쓰므로 무시
		WebSearchProxy   *string `json:"web_search_proxy"`    // 독립 출구 프록시(http/https/socks5). null=유지, ""=비우기
		GlobalProxy      *string `json:"global_proxy"`        // 전역 출구 프록시(http/https/socks5). null=유지, ""=비우기(직접 연결)
		InstallProxy     *string `json:"install_proxy"`       // 설치 프록시: null=유지, ""=설정 비우기. agent 재생성을 발동하지 않음
		UpdateProxy      *string `json:"update_proxy"`        // 업데이트 전용 프록시. null=유지, ""=삭제하고 환경 변수/설치/전역 프록시를 상속
		UpdateMirrors    *string `json:"update_mirrors"`      // 업데이트 미러 접두 후보(쉼표/줄바꿈 구분). null=유지, ""=비우고 내장 탐지 표만 사용
		PythonInterp     *string `json:"python_interpreter"`  // 커스텀 스크립트 도구의 python 인터프리터 경로
		Workers          *int    `json:"workers"`             // 동시 작업 agent 수(>0). 이후 시작하는 작업에 적용
		// 콜드 노드 압축의 출력 예산과 벽시계 상한. null=유지, <=0=기본 복원.
		// agent.Compactor.outTokens 참조: 사고형 모델의 사고 길이는 max_tokens 예산에 선형으로 늘어나므로
		// 예산이 작으면 모델이 계속 생각만 하고 본문을 한 글자도 못 낸다.
		CompactionMaxTokens  *int `json:"compaction_max_tokens"`
		CompactionTimeoutSec *int `json:"compaction_timeout_seconds"`
		CompactionMaxMembers *int `json:"compaction_max_members"`
		// B10: 압축기가 고정하는 LLM 설정 id. null=유지. <=0=비우기(계획자를 따르도록 복귀).
		// >0=그 id 고정. 적용 시점: 실행 중 작업의 다음 라운드(bundle 재구축)와 이후 새 작업.
		CompactorProfile *int64 `json:"compactor_profile_id"`
		// 작업 동시성 상한: 동시에 「실행 중」인 작업 수 상한. 끄면 무제한. 켜면 상한 초과 신규 작업은 대기하고 빈자리가 생기면 자동 시작.
		ConcurrencyEnabled *bool `json:"task_concurrency_enabled"`
		ConcurrencyLimit   *int  `json:"task_concurrency_limit"`
		// 작업 자동 마무리(v0.5.0): 연속 N라운드 신규 0 / 커버리지 문턱 / 최대 계획 라운드 수.
		AutoFinishEnabled    *bool `json:"auto_finish_enabled"`
		AutoFinishIdleRounds *int  `json:"auto_finish_idle_rounds"`
		AutoFinishMinRounds  *int  `json:"auto_finish_min_rounds"`
		AutoFinishCoverage   *int  `json:"auto_finish_coverage_pct"`
		AutoFinishMaxRounds  *int  `json:"auto_finish_max_rounds"`
		// v0.12.71 장점(7차 A14): 라운드 상한에 도달해도 최근 창에 새 산출이 있으면 상한 연장(하드 상한=설정×3).
		AutoFinishExtendOnProgress *bool `json:"auto_finish_extend_on_progress"`
		// 의도 수준 소프트 예산(v0.4.28): 의도 하나의 token 상한, 500k–20M.
		IntentBudgetEnabled *bool   `json:"intent_budget_enabled"`
		IntentBudgetTokens  *int    `json:"intent_budget_tokens"`
		IntentBudgetMinutes *int    `json:"intent_budget_minutes"`   // v0.4.92: 0=끔, 1-240
		PlaybookInject      *bool   `json:"playbook_inject_enabled"` // v0.4.94 경험 계층 스위치
		VariantIntents      *bool   `json:"variant_intents_enabled"`
		IntentBudgetMode    *string `json:"intent_budget_mode"` // soft|hard
		// 작업 수준 예산(v0.4.101): 0/null=제한 없음. 80% 사전 경보, 100% 마무리.
		TaskBudgetTokens  *int64   `json:"task_budget_tokens"`
		TaskBudgetUSD     *float64 `json:"task_budget_usd"`
		TaskBudgetMinutes *int     `json:"task_budget_minutes"`
		TaskBudgetWarnPct *int     `json:"task_budget_warn_pct"`
		// 증거 첨부 한도(#45/#50): null=유지. <=0=기본 복원(300개 / 500MB).
		ArtifactMaxCount *int   `json:"artifact_max_count"`
		ArtifactMaxBytes *int64 `json:"artifact_max_bytes"`
		// 승인 경계 가드와 작업 간 중복 제거(v0.4.63).
		ScopeWriteGuard      *bool   `json:"scope_write_guard"`
		ScopeAutoApprove     *string `json:"scope_auto_approve"` // off/covered/all: Agent의 범위 신청 자동 승인 기준
		ScopeInheritWrites   *bool   `json:"scope_inherit_writes"`
		NotifyCrossTaskDedup *bool   `json:"notify_cross_task_dedup"`
		// 심층 공백 알림(v0.4.63).
		DepthNudgeEnabled *bool `json:"depth_nudge_enabled"`
		// 자율 추진(v0.4.68): 기본 스위치 / 정체 창 / deadline 연장 상한 / 이어 채우기 회차.
		AutopilotDefault       *bool `json:"autopilot_default"`
		AutopilotStallMinutes  *int  `json:"autopilot_stall_minutes"`
		AutopilotMaxExtensions *int  `json:"autopilot_max_extensions"`
		AutopilotExtendWaves   *int  `json:"autopilot_extend_waves"`
		// 디스패치 절제(v0.4.68).
		IntentQueueLimit   *int  `json:"intent_queue_limit"`
		IntentRequiresGate *bool `json:"intent_requires_gate"`
		// 증거 글자 단위 재검증(v0.4.29): off|warn|block. 도구 출력 주입 경보 스위치.
		EvidenceVerify *string `json:"finding_evidence_verify"`
		InjectionGuard *bool   `json:"tool_output_injection_guard"`
		// LLM 라운드로빈(장애 전환) 스위치 + 「바인딩 설정 실패 때도 라운드로빈 사슬로 대비」 스위치. 둘 다
		// provider 사슬을 재구축해야 적용되며 아래의 changed → applyLLM 경로를 탐.
		LLMPoolEnabled      *bool `json:"llm_pool_enabled"`
		LLMPoolBindFallback *bool `json:"llm_pool_bind_fallback"`
		// 작업 제약 주입 범위 스위치(기본 모두 켬). 즉시 적용(planner/worker가 라운드마다 읽음), agent 재생성 불필요.
		ConstraintsInjectPlanner *bool `json:"constraints_inject_planner"`
		ConstraintsInjectWorker  *bool `json:"constraints_inject_worker"`
		// 실험 기능: noa 컨텍스트 압축 스위치(기본 끔). run마다 읽어 이후 시작하는 run에 적용, agent 재생성 불필요.
		NoaCompaction *bool `json:"noa_compaction"`
		// 취약점 IM 알림의 전역 항목. 셋 모두 전달 엔진이 라운드마다 한 번 읽어 수정 즉시 적용,
		// agent 재생성이나 재시작 불필요.
		NotifyEnabled    *bool   `json:"notify_enabled"`
		NotifyBaseURL    *string `json:"notify_public_base_url"`
		NotifyDigestMins *int    `json:"notify_digest_interval_min"`
		// 취약점 인텔/콜백: 외부에서 닿는 주소 설명과 포트 매핑 설명(자유 텍스트, net_context
		// 도구가 읽어 agent에 보여줌). null=유지, 빈 문자열=비우기.
		EgressHint    *string `json:"egress_hint"`
		EgressPortMap *string `json:"egress_port_map"`
		// 원장 세 테이블의 보존 일수(엔지니어링 검토 1차 A2): 0=끔, 1–3650일, 기본 14.
		StorageLedgerKeep *int `json:"storage_ledger_keep_days"`
		// 의도 정체 감시견 문턱(엔지니어링 검토 3차 B2): 0=끔. 1–1440분, 기본 120.
		IntentStallMinutes *int `json:"intent_stall_minutes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.ConstraintsInjectPlanner != nil {
		if err := s.m.pg.SetBool(settingConstraintsInjectPlanner, *req.ConstraintsInjectPlanner); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.ConstraintsInjectWorker != nil {
		if err := s.m.pg.SetBool(settingConstraintsInjectWorker, *req.ConstraintsInjectWorker); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.NoaCompaction != nil {
		// run마다 읽는 해석기. 전환하면 이후 시작하는 run에 즉시 적용, applyLLM 재구축 불필요.
		if err := s.m.SetNoaCompaction(*req.NoaCompaction); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	// 알림 전역 항목: 전달 엔진이 라운드마다 다시 읽으므로 즉시 적용, 재시작 불필요.
	if req.EgressHint != nil {
		if err := s.m.pg.SetSetting("egress_hint", strings.TrimSpace(*req.EgressHint)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.EgressPortMap != nil {
		if err := s.m.pg.SetSetting("egress_port_map", strings.TrimSpace(*req.EgressPortMap)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.NotifyEnabled != nil {
		if err := s.m.pg.SetBool(settingNotifyEnabled, *req.NotifyEnabled); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.NotifyBaseURL != nil {
		// 끝 슬래시를 일괄 제거: 링크는 fmt.Sprintf("%s/function/...")로 이어붙이므로
		// 끝 슬래시가 남으면 "//function/..." 같은 이중 슬래시 경로가 된다.
		base := trimTrailingSlash(strings.TrimSpace(*req.NotifyBaseURL))
		if base != "" && !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
			writeErr(w, 400, "콜백 주소는 http:// 또는 https://로 시작해야 합니다")
			return
		}
		if err := s.m.pg.SetSetting(settingNotifyPublicBaseURL, base); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.NotifyDigestMins != nil {
		// 하한 1분: 더 짧은 주기는 실시간 알림과 같으니 채널을 realtime 모드로 바꿔야 함.
		if *req.NotifyDigestMins < 1 || *req.NotifyDigestMins > 24*60 {
			writeErr(w, 400, "집계 주기는 1에서 1440분 사이여야 합니다")
			return
		}
		if err := s.m.pg.SetSetting(settingNotifyDigestMinutes, strconv.Itoa(*req.NotifyDigestMins)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.Workers != nil {
		if err := s.m.SetWorkers(*req.Workers); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	if req.CompactionMaxTokens != nil {
		if err := s.m.SetCompactionTokens(*req.CompactionMaxTokens); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	if req.CompactionTimeoutSec != nil {
		if err := s.m.SetCompactionTimeout(*req.CompactionTimeoutSec); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	if req.CompactionMaxMembers != nil {
		if err := s.m.SetCompactionMaxMembers(*req.CompactionMaxMembers); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	if req.CompactorProfile != nil {
		// 고정 id의 존재는 여기서 검증 안 함: providerForProfile은 pin이 무효면 자연히
		// 폴백 사슬로 떨어지므로(B10 의미) 삭제된 설정을 잘못 가리켜도 압축이 끊기지 않음. 프런트 드롭다운은 유효한 설정만 나열.
		if err := s.m.SetCompactorProfileID(*req.CompactorProfile); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		// bundle은 task별 캐시라 재구축해야 새 pin을 가짐. 재구축은 안전(agent는 상태 없는 조립기).
		s.invalidateTaskAgents()
	}
	if req.ConcurrencyEnabled != nil || req.ConcurrencyLimit != nil {
		// 부분 PUT: 안 준 필드는 현재 값으로 채워 하나만 바꿀 때 다른 것이 초기화되지 않게.
		curOn, curLimit := s.m.ConcurrencyLimit()
		if curLimit == 0 {
			curLimit = defaultConcurrencyLimit
		}
		on, limit := curOn, curLimit
		if req.ConcurrencyEnabled != nil {
			on = *req.ConcurrencyEnabled
		}
		if req.ConcurrencyLimit != nil {
			limit = *req.ConcurrencyLimit
		}
		if err := s.m.SetConcurrency(on, limit); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		// 즉시 한 번 조정: 끄면 대기 전부를 풀고, 상한을 올리면 보충 시작. 다음 tick을 안 기다림.
		go s.reconcileConcurrency()
	}
	// 작업 자동 마무리(v0.5.0): 즉시 적용, 다음 planner 라운드가 읽음.
	if req.AutoFinishEnabled != nil {
		if err := s.m.pg.SetBool(settingAutoFinishEnabled, *req.AutoFinishEnabled); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.AutoFinishIdleRounds != nil {
		if *req.AutoFinishIdleRounds < 2 || *req.AutoFinishIdleRounds > 20 {
			writeErr(w, 400, "auto_finish_idle_rounds는 2–20 사이여야 합니다")
			return
		}
		if err := s.m.pg.SetSetting(settingAutoFinishIdleRounds, strconv.Itoa(*req.AutoFinishIdleRounds)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.AutoFinishMinRounds != nil {
		if *req.AutoFinishMinRounds < 1 || *req.AutoFinishMinRounds > 50 {
			writeErr(w, 400, "auto_finish_min_rounds는 1–50 사이여야 합니다")
			return
		}
		if err := s.m.pg.SetSetting(settingAutoFinishMinRounds, strconv.Itoa(*req.AutoFinishMinRounds)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.AutoFinishCoverage != nil {
		if *req.AutoFinishCoverage < 0 || *req.AutoFinishCoverage > 100 {
			writeErr(w, 400, "auto_finish_coverage_pct는 0–100 사이여야 합니다(0=끄기)")
			return
		}
		if err := s.m.pg.SetSetting(settingAutoFinishCoverage, strconv.Itoa(*req.AutoFinishCoverage)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.AutoFinishMaxRounds != nil {
		if *req.AutoFinishMaxRounds < 0 || *req.AutoFinishMaxRounds > 500 {
			writeErr(w, 400, "auto_finish_max_rounds는 0–500 사이여야 합니다(0=무제한)")
			return
		}
		if err := s.m.pg.SetSetting(settingAutoFinishMaxRounds, strconv.Itoa(*req.AutoFinishMaxRounds)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.AutoFinishExtendOnProgress != nil {
		if err := s.m.pg.SetBool(settingAutoFinishExtendOnProgress, *req.AutoFinishExtendOnProgress); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.IntentBudgetEnabled != nil {
		if err := s.m.pg.SetBool(settingIntentBudgetEnabled, *req.IntentBudgetEnabled); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.IntentBudgetTokens != nil {
		if *req.IntentBudgetTokens < 500_000 || *req.IntentBudgetTokens > 20_000_000 {
			writeErr(w, 400, "intent_budget_tokens는 500000–20000000 사이여야 합니다")
			return
		}
		if err := s.m.pg.SetSetting(settingIntentBudgetTokens, strconv.Itoa(*req.IntentBudgetTokens)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.IntentBudgetMinutes != nil {
		if *req.IntentBudgetMinutes < 0 || *req.IntentBudgetMinutes > 240 {
			writeErr(w, 400, "intent_budget_minutes는 0–240이어야 합니다(0=끄기)")
			return
		}
		if err := s.m.pg.SetSetting(settingIntentBudgetMinutes, strconv.Itoa(*req.IntentBudgetMinutes)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.PlaybookInject != nil {
		if err := s.m.pg.SetSetting(settingPlaybookInject, strconv.FormatBool(*req.PlaybookInject)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.VariantIntents != nil {
		if err := s.m.pg.SetSetting(settingVariantIntents, strconv.FormatBool(*req.VariantIntents)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	// 작업 수준 예산(v0.4.101): 0=제한 없음. token 최소 100k, USD 최소 0.01, 분 1-10080.
	if req.TaskBudgetTokens != nil {
		if *req.TaskBudgetTokens != 0 && (*req.TaskBudgetTokens < 100_000 || *req.TaskBudgetTokens > 2_000_000_000) {
			writeErr(w, 400, "task_budget_tokens는 0(무제한) 또는 100000–2000000000이어야 합니다")
			return
		}
		if err := s.m.pg.SetSetting(settingTaskBudgetTokens, strconv.FormatInt(*req.TaskBudgetTokens, 10)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.TaskBudgetUSD != nil {
		if *req.TaskBudgetUSD < 0 || *req.TaskBudgetUSD > 1_000_000 {
			writeErr(w, 400, "task_budget_usd는 0–1000000이어야 합니다(0=무제한)")
			return
		}
		if err := s.m.pg.SetSetting(settingTaskBudgetUSD, strconv.FormatFloat(*req.TaskBudgetUSD, 'f', 2, 64)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.TaskBudgetMinutes != nil {
		if *req.TaskBudgetMinutes < 0 || *req.TaskBudgetMinutes > 10080 {
			writeErr(w, 400, "task_budget_minutes는 0–10080이어야 합니다(0=무제한)")
			return
		}
		if err := s.m.pg.SetSetting(settingTaskBudgetMinutes, strconv.Itoa(*req.TaskBudgetMinutes)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.TaskBudgetWarnPct != nil {
		if *req.TaskBudgetWarnPct < 50 || *req.TaskBudgetWarnPct > 95 {
			writeErr(w, 400, "task_budget_warn_pct는 50–95여야 합니다")
			return
		}
		if err := s.m.pg.SetSetting(settingTaskBudgetWarnPct, strconv.Itoa(*req.TaskBudgetWarnPct)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.IntentBudgetMode != nil {
		mode := strings.TrimSpace(*req.IntentBudgetMode)
		if mode != "" && mode != "soft" && mode != "hard" {
			writeErr(w, 400, "intent_budget_mode는 soft|hard만 지원합니다")
			return
		}
		if err := s.m.pg.SetSetting(settingIntentBudgetMode, mode); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}

	if req.ArtifactMaxCount != nil {
		if *req.ArtifactMaxCount <= 0 {
			_ = s.m.pg.SetSetting(db.SettingArtifactMaxCount, "")
		} else {
			if err := s.m.pg.SetSetting(db.SettingArtifactMaxCount, strconv.Itoa(*req.ArtifactMaxCount)); err != nil {
				writeErr(w, 500, "저장 실패: "+err.Error())
				return
			}
		}
	}
	if req.ArtifactMaxBytes != nil {
		if *req.ArtifactMaxBytes <= 0 {
			_ = s.m.pg.SetSetting(db.SettingArtifactMaxBytes, "")
		} else {
			if err := s.m.pg.SetSetting(db.SettingArtifactMaxBytes, strconv.FormatInt(*req.ArtifactMaxBytes, 10)); err != nil {
				writeErr(w, 500, "저장 실패: "+err.Error())
				return
			}
		}
	}

	if req.ScopeWriteGuard != nil {
		if err := s.m.pg.SetBool("scope_write_guard", *req.ScopeWriteGuard); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.ScopeAutoApprove != nil {
		v := normalizeScopeAutoApprove(*req.ScopeAutoApprove)
		if err := s.m.pg.SetSetting("scope_auto_approve", v); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		// 정책을 넓힌(covered/all) 뒤 기존 pending을 새 정책으로 한 번 마감해 건건이 클릭하지 않게.
		if v != "off" {
			go s.reconcileAllTaskScopes()
		}
	}
	if req.ScopeInheritWrites != nil {
		if err := s.m.pg.SetBool("scope_inherit_writes", *req.ScopeInheritWrites); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.NotifyCrossTaskDedup != nil {
		if err := s.m.pg.SetBool("notify_cross_task_dedup", *req.NotifyCrossTaskDedup); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.DepthNudgeEnabled != nil {
		if err := s.m.pg.SetBool("depth_nudge_enabled", *req.DepthNudgeEnabled); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.IntentQueueLimit != nil {
		if *req.IntentQueueLimit < 0 || *req.IntentQueueLimit > 200 {
			writeErr(w, 400, "intent_queue_limit는 0–200 사이여야 합니다(0=스로틀링 끄기)")
			return
		}
		if err := s.m.pg.SetSetting(settingIntentQueueLimit, strconv.Itoa(*req.IntentQueueLimit)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.IntentRequiresGate != nil {
		if err := s.m.pg.SetBool(settingIntentRequiresGate, *req.IntentRequiresGate); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.AutopilotDefault != nil {
		if err := s.m.pg.SetBool(settingAutopilotDefault, *req.AutopilotDefault); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.AutopilotStallMinutes != nil {
		if *req.AutopilotStallMinutes < 3 || *req.AutopilotStallMinutes > 120 {
			writeErr(w, 400, "autopilot_stall_minutes는 3–120 사이여야 합니다")
			return
		}
		if err := s.m.pg.SetSetting(settingAutopilotStallMinutes, strconv.Itoa(*req.AutopilotStallMinutes)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.AutopilotMaxExtensions != nil {
		if *req.AutopilotMaxExtensions < 0 || *req.AutopilotMaxExtensions > 10 {
			writeErr(w, 400, "autopilot_max_extensions는 0–10 사이여야 합니다(0=연장 안 함)")
			return
		}
		if err := s.m.pg.SetSetting(settingAutopilotMaxExtensions, strconv.Itoa(*req.AutopilotMaxExtensions)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.AutopilotExtendWaves != nil {
		if *req.AutopilotExtendWaves < 0 || *req.AutopilotExtendWaves > 10 {
			writeErr(w, 400, "autopilot_extend_waves는 0–10 사이여야 합니다(0=리필 끄기)")
			return
		}
		if err := s.m.pg.SetSetting(settingAutopilotExtendWaves, strconv.Itoa(*req.AutopilotExtendWaves)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.EvidenceVerify != nil {
		v := strings.ToLower(strings.TrimSpace(*req.EvidenceVerify))
		if v != "off" && v != "warn" && v != "block" {
			writeErr(w, 400, "finding_evidence_verify는 off/warn/block이어야 합니다")
			return
		}
		if err := s.m.pg.SetSetting(settingEvidenceVerify, v); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.InjectionGuard != nil {
		if err := s.m.pg.SetBool(settingInjectionGuard, *req.InjectionGuard); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.PythonInterp != nil {
		if err := s.m.pg.SetSetting(settingPythonInterp, strings.TrimSpace(*req.PythonInterp)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.LLMRecord != nil {
		// 녹화기가 호출마다 이 표시를 읽으므로 전환 즉시 적용, applyLLM 재구축 불필요.
		if err := s.m.SetLLMRecordEnabled(*req.LLMRecord); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.PeakValleyEnabled != nil {
		if err := s.m.pg.SetBool(settingPeakValleyEnabled, *req.PeakValleyEnabled); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.PeakStart != nil {
		if _, _, err := parseHHMM(*req.PeakStart); err != nil {
			writeErr(w, 400, "peak_start 형식 오류: "+err.Error())
			return
		}
		_ = s.m.pg.SetSetting(settingPeakStart, strings.TrimSpace(*req.PeakStart))
	}
	if req.PeakEnd != nil {
		if _, _, err := parseHHMM(*req.PeakEnd); err != nil {
			writeErr(w, 400, "peak_end 형식 오류: "+err.Error())
			return
		}
		_ = s.m.pg.SetSetting(settingPeakEnd, strings.TrimSpace(*req.PeakEnd))
	}
	if req.PeakTimezone != nil {
		tz := strings.TrimSpace(*req.PeakTimezone)
		if tz != "" {
			if _, lErr := time.LoadLocation(tz); lErr != nil {
				writeErr(w, 400, "peak_timezone이 잘못됨: "+lErr.Error())
				return
			}
		}
		_ = s.m.pg.SetSetting(settingPeakTimezone, tz)
	}
	if req.AutoResumeRestart != nil {
		if err := s.m.pg.SetBool(settingAutoResumeRestart, *req.AutoResumeRestart); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.LLMRecordBodyMode != nil {
		if err := s.m.SetLLMRecordBodyMode(*req.LLMRecordBodyMode); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	changed := false
	if req.LLMPoolEnabled != nil {
		if err := s.m.SetLLMPoolEnabled(*req.LLMPoolEnabled); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		changed = true // the provider chain itself changes shape → rebuild
	}
	if req.LLMPoolBindFallback != nil {
		if err := s.m.SetLLMPoolBindFallback(*req.LLMPoolBindFallback); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		changed = true
	}
	if req.LLMPoolEnabled != nil || req.LLMPoolBindFallback != nil {
		// Pinned tasks' planner/worker and per-profile chat agents hold providers
		// built under the OLD switch state — drop them so they pick up the new one.
		s.invalidateProfileAgents()
	}
	if req.AgentTrafficBinding != nil {
		if err := s.m.pg.SetBool(settingAgentTrafficBinding, *req.AgentTrafficBinding); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.TrafficMode != nil {
		if err := s.m.SetTrafficMode(*req.TrafficMode); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		changed = true
	} else if req.TrafficCapture != nil {
		// 옛 클라이언트는 bool만 있음: true는 전체로 매핑, false는 끔.
		if err := s.m.SetTrafficEnabled(*req.TrafficCapture); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		changed = true
	}
	if req.TrafficRetentionDays != nil {
		days := *req.TrafficRetentionDays
		if days < 0 || days > maxTrafficRetentionDays {
			writeErr(w, 400, fmt.Sprintf("traffic_retention_days는 0-%d 사이여야 합니다", maxTrafficRetentionDays))
			return
		}
		if err := s.m.pg.SetSetting(settingTrafficRetentionDays, strconv.Itoa(days)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	// 원장 세 테이블의 보존 일수(엔지니어링 검토 1차 A2): -1 불가. 0=끔. 1–3650일.
	if req.StorageLedgerKeep != nil {
		days := *req.StorageLedgerKeep
		if days < 0 || days > 3650 {
			writeErr(w, 400, "storage_ledger_keep_days는 0-3650 사이여야 합니다(0=끄기)")
			return
		}
		if err := s.m.pg.SetSetting(settingStorageLedgerKeep, strconv.Itoa(days)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	// 의도 정체 감시견 문턱(엔지니어링 검토 3차 B2): 0=끔. 1–1440분, 기본 120.
	if req.IntentStallMinutes != nil {
		mins := *req.IntentStallMinutes
		if mins < 0 || mins > 1440 {
			writeErr(w, 400, "intent_stall_minutes는 0-1440 사이여야 합니다(0=끄기)")
			return
		}
		if err := s.m.pg.SetSetting(settingIntentStallMinutes, strconv.Itoa(mins)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	for _, item := range []struct {
		key   string
		value *int
		max   int
		label string
	}{
		{settingTrafficEvidenceHours, req.TrafficEvidenceHours, maxTrafficEvidenceHours, "traffic_evidence_window_hours"},
		{settingTrafficEvidenceMaxGB, req.TrafficEvidenceMaxGB, maxTrafficEvidenceMaxGB, "traffic_evidence_max_gb"},
		{settingStorageLLMKeepDays, req.StorageLLMKeepDays, maxStorageLLMKeepDays, "storage_llm_keep_days"},
		{settingStorageLLMMaxRows, req.StorageLLMMaxRows, maxStorageLLMMaxRows, "storage_llm_max_rows"},
	} {
		if item.value == nil {
			continue
		}
		if *item.value < 0 || *item.value > item.max {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("%s은(는) 0-%d 사이여야 합니다(0=끄기)", item.label, item.max))
			return
		}
		if err := s.m.pg.SetSetting(item.key, strconv.Itoa(*item.value)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	// 인터페이스 언어(v0.4.138): 5개 언어 카탈로그. 불법 값은 400. settings 테이블에 쓰고 캐시 새로고침.
	if req.UILocale != nil {
		loc := i18n.NormalizeLocale(*req.UILocale)
		if loc == "" {
			writeErr(w, 400, "지원되지 않는 언어; 선택 가능: zh-CN / en / ru / ja / ko")
			return
		}
		if err := s.m.pg.SetSetting("ui_locale", loc); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		s.setUILocale(loc)
	}
	if req.GlobalProxy != nil {
		if s.proxyLoopsToRecorder(*req.GlobalProxy) {
			writeErr(w, 400, "전역 출구 프록시는 기록 프록시 자신을 가리킬 수 없습니다(요청 루프가 생겨 502/트래픽 미기록으로 나타남)")
			return
		}
		// Validation failure (bad scheme/host) is a client error, not a 500.
		if err := s.m.SetGlobalProxy(*req.GlobalProxy); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		changed = true // capture-off egress is baked into agents at build time → rebuild
	}
	if req.InstallProxy != nil {
		raw := strings.TrimSpace(*req.InstallProxy)
		// 도우미 쪽과 같은 검증 재사용: http/https/socks5만 허용하고 host:port 필수.
		// 줄바꿈/공백 차단(이 값은 apt의 Acquire 옵션에 이어붙여짐).
		clean, err := hostd.ValidateProxy(raw)
		if err != nil {
			writeErr(w, 400, "설치 프록시가 잘못됨: "+err.Error())
			return
		}
		if err := s.m.pg.SetSetting(settingInstallProxy, clean); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		// 이후 설치 동작에만 영향, agent 동작은 안 바꾸며 applyLLM 재구축 불필요.
	}
	if req.UpdateProxy != nil {
		if err := s.saveUpdateProxy(*req.UpdateProxy); err != nil {
			if errors.Is(err, errUpdateProxyInvalid) {
				writeErr(w, 400, err.Error())
				return
			}
			writeErr(w, 500, err.Error())
			return
		}
		// 업데이트 경로 캐시는 saveUpdateProxy에서 이미 무효화. agent는 안 건드림(대상 트래픽과 무관).
	}
	if req.UpdateMirrors != nil {
		if err := s.saveUpdateMirrors(*req.UpdateMirrors); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		// 캐시는 saveUpdateMirrors에서 이미 무효화. agent는 안 건드림(대상 트래픽과 무관).
	}
	if req.WebSearchEnabled != nil || req.WebSearchBackend != nil || req.BraveKey != nil || req.TavilyKey != nil || req.WebSearchProxy != nil ||
		req.WebSearchBaseURL != nil || req.WebSearchAPIKey != nil || req.WebSearchModel != nil {
		// Fill unspecified fields from current state so a partial PUT doesn't reset them.
		on, backend, _, _, _ := s.m.WebSearch()
		if req.WebSearchEnabled != nil {
			on = *req.WebSearchEnabled
		}
		if req.WebSearchBackend != nil {
			backend = *req.WebSearchBackend
		}
		if err := s.m.SetWebSearch(on, backend, req.BraveKey, req.TavilyKey, req.WebSearchProxy, req.WebSearchBaseURL, req.WebSearchAPIKey, req.WebSearchModel); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		changed = true
	}
	if changed {
		// rebuild agents so the new proxy/tools/prompt/web-search take hold (only if LLM configured).
		s.cfgMu.Lock()
		cfg, on := s.llmCfg, s.llmOn
		s.cfgMu.Unlock()
		if on {
			if err := s.applyLLM(cfg); err != nil {
				writeErr(w, 500, err.Error())
				return
			}
		}
	}
	writeJSON(w, 200, s.settingsPayload())
}

// testWebSearch runs a real "test" search with the given (or currently saved)
// backend/proxy/key to verify the config can actually reach a search backend —
// mirroring testLLM. Backend/proxy come from the request (so the form's unsaved
// edits are tested); empty API keys fall back to stored values so the user need
// not retype them. Always 200 with {ok, error?, count?, backend?}.
func (s *Server) testWebSearch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Backend   string `json:"web_search_backend"`
		Proxy     string `json:"web_search_proxy"`
		BraveKey  string `json:"brave_search_api_key"`
		TavilyKey string `json:"tavily_search_api_key"`
		BaseURL   string `json:"web_search_base_url"`
		APIKey    string `json:"web_search_api_key"`
		Model     string `json:"web_search_model"` // 호환용 보존, 무시
	}
	// Empty body is fine — fall back entirely to the saved config below.
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		writeErr(w, 400, err.Error())
		return
	}
	_, backend, storedBraveKey, storedTavilyKey, _ := s.m.WebSearch()
	if strings.TrimSpace(req.Backend) != "" {
		backend = req.Backend
	}
	// Proxy is taken from the form as-is (empty = direct), so testing reflects exactly
	// what's shown — including an intentional "clear proxy to test direct" before saving.
	proxy := strings.TrimSpace(req.Proxy)
	// API keys are secrets the form omits when already saved, so fall back to stored.
	braveKey := storedBraveKey
	if strings.TrimSpace(req.BraveKey) != "" {
		braveKey = req.BraveKey
	}
	tavilyKey := storedTavilyKey
	if strings.TrimSpace(req.TavilyKey) != "" {
		tavilyKey = req.TavilyKey
	}
	cfg := actool.WebSearchConfig{Backend: backend, BraveAPIKey: braveKey, TavilyAPIKey: tavilyKey, Proxy: proxy}
	// Hard cap so a slow/blocked proxy can't hang the request.
	wall := 30 * time.Second
	// deepseek 자격 증명도 양식에서 올 수 있음(안 채운 부분은 독립 설정 / 활성 설정으로 폴백).
	// 네이티브 검색 API는 페이지 요약 추출을 할 수 있어 30s가 빠듯해 따로 60s로 넓힘. 여기서 설정이
	// 쓸 수 있는지 미리 판정하지 않음 — 이 테스트가 사용자 스스로 확인하는 수단이며 안 되면 아래의 오류가
	// 사전 판정보다 정보량이 많다.
	probeQuery := "test"
	if strings.TrimSpace(backend) == deepSeekWebSearchBackend {
		cfg.DeepSeekBaseURL, cfg.DeepSeekAPIKey, _ = s.m.deepSeekSearchCreds()
		if v := strings.TrimSpace(req.BaseURL); v != "" {
			cfg.DeepSeekBaseURL = v
		}
		if v := strings.TrimSpace(req.APIKey); v != "" {
			cfg.DeepSeekAPIKey = v
		}
		if strings.TrimSpace(cfg.DeepSeekAPIKey) != "" && !deepSeekBaseUsable(cfg.DeepSeekBaseURL) {
			writeJSON(w, 200, map[string]any{"ok": false, "error": "DeepSeek Base URL이 잘못됨: 공식 도메인은 반드시 https를 써야 함", "backend": backend})
			return
		}
		wall = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), wall)
	defer cancel()
	results, err := actool.WebSearchProbe(ctx, cfg, probeQuery, 3)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error(), "backend": backend})
		return
	}
	if len(results) == 0 {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "검색 결과가 0건 반환됨(속도 제한되었거나 프록시가 불통일 수 있음)", "backend": backend})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "count": len(results), "backend": backend})
}

// mainSessions lists the task's main-agent conversation segments (newest-first) and
// the current one. The frontend renders these as switchable sessions under 主 Agent.
func (s *Server) mainSessions(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "task not found")
		return
	}
	list, err := t.Store.ListMainSessions()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	current := 0
	if len(list) > 0 {
		current = list[0].Seq // newest-first
	}
	writeJSON(w, 200, map[string]any{"sessions": list, "current": current})
}

// newMainSession starts a fresh main-agent conversation segment. Only the segment
// counter advances — the task's exploration graph, assets and goal are untouched, so
// the main agent continues over the same task with a clean transcript/context.
func (s *Server) newMainSession(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "task not found")
		return
	}
	if s.engine.IsDeleting(t.ID) {
		writeErr(w, 409, "작업이 삭제 중이라 새 세션을 만들 수 없습니다")
		return
	}
	m, err := t.Store.NewMainSession()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"seq": m.Seq, "created_at": rfc3339(m.CreatedAt), "current": m.Seq})
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "no active task")
		return
	}
	if s.engine.IsDeleting(t.ID) {
		writeErr(w, 409, "작업이 삭제 중이라 새 메시지를 보낼 수 없습니다")
		return
	}
	// 주의: 작업 일시 중지(paused)는 주 Agent 대화를 막지 않음. 주 Agent 편성 세션은 planner/
	// worker의 일시 중지와 독립이라 중지 중에도 계속 대화 가능(중지는 진행 중인 그 라운드만 끝냄, control() 참조).
	var req struct {
		Message     string           `json:"message"`
		Attachments []chatAttachment `json:"attachments,omitempty"` // 방식 1로 업로드한 파일(경로는 작업 작업 디렉터리 상대)
		Seg         *int             `json:"seg,omitempty"`         // 대상 주 세션 구간. 생략 = 최신 구간
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	agentMessage, ok := s.prepareChatMentionMessage(w, req.Message)
	if !ok {
		return
	}
	// Admission is serialized with deletion's chat cancellation. Mark every chat
	// turn busy before its first activity/file write, including rule-mode turns.
	// If deletion wins the race, the second barrier check rejects this request.
	s.chatMu.Lock()
	if s.engine.IsDeleting(t.ID) {
		s.chatMu.Unlock()
		writeErr(w, 409, "작업이 삭제 중이라 새 메시지를 보낼 수 없습니다")
		return
	}
	if s.chatBusy[t.ID] {
		s.chatMu.Unlock()
		writeErr(w, 409, "메인 Agent가 이전 메시지를 처리 중입니다. 잠시 기다리세요")
		return
	}
	ctx, cancel := context.WithCancelCause(s.ctx)
	ctx = intercept.WithReviewContext(ctx, "", intercept.ReviewBackground{Source: intercept.BackgroundUserMessage, Text: req.Message})
	s.chatBusy[t.ID] = true
	s.chatCancel[t.ID] = cancel
	s.chatMu.Unlock()

	// The turn belongs to whichever main-agent segment the user is chatting in (any
	// segment is interactive, like the top-level chat conversations). Stamp every
	// mainagent row with it so this turn's transcript + activity land in that segment.
	// Missing seg (older clients) falls back to the newest segment.
	mainSeg := 0
	if req.Seg != nil && *req.Seg >= 0 {
		mainSeg = *req.Seg
	} else {
		mainSeg, _ = t.Store.CurrentMainSeg()
	}
	segPtr := &mainSeg

	// Persist + broadcast the human turn so the 主 Agent 编排会话 survives page
	// reloads and updates live: the conversation lives in the activity stream as
	// worker="mainagent" (the per-task activity table, replayed via SSE). With
	// attachments, the activity's Detail carries {text, attachments} so the transcript
	// renders attachment cards.
	humanTurn := userActivityWithAttachments("mainagent", req.Message, req.Attachments)
	humanTurn.MainSeg = segPtr
	s.engine.emitActivity(t, humanTurn)
	var ma *agent.MainAgent
	if s.taskRuntimeAvailable(t, "mainagent") {
		ma = s.agentsForTask(t).main
	}
	if ma != nil {
		// Run the agent on a per-turn cancellable ctx (NOT r.Context()): the turn can
		// take minutes (multi-tool loop), and binding it to the request lifecycle meant
		// a page reload / proxy timeout cancelled it mid-run ("context canceled"). The
		// steps + final answer stream back live via SSE (worker="mainagent"), so the
		// handler returns immediately and the browser never needs to hold the request.
		go func() {
			defer func() {
				s.finishTaskChat(t.ID, cancel)
			}()
			// emit every step (thinking/tool_use/tool_result/text/result) so the main
			// agent session shows its work live, like worker/planner. The final answer
			// is the captured "result" step — no separate reply emit (would duplicate).
			emit := func(rec db.Activity) {
				rec.MainSeg = segPtr
				s.engine.emitActivity(t, rec)
			}
			maTaskID, _ := strconv.ParseInt(t.ID, 10, 64)
			resume := func() { s.reviveTask(t) } // set_goals가 목표를 추가 → 작업을 running으로 되돌림
			// 업로드 첨부의 【절대 경로】 목록을 agent에게 보내는 메시지에 이어붙이며 agent는 이를 근거로 Read/Bash로 파일을 연다.
			// taskDir = agent의 작업 디렉터리(CWD)이며 chatUpload 저장, ensureRunDir와 일치.
			taskDir := filepath.Join(s.m.dir, "tasks", t.ID)
			agentMsg := composeAgentMessage(agentMessage, req.Attachments, taskDir)
			s.engine.BeginLLMCall(t.ID)
			_, err := ma.Chat(ctx, maTaskID, mainSeg, s.m.Assets(), t.Store, t.Goal, agentMsg, emit, t.Notify, resume, t.NotifyGoal, t.NotifyHint)
			s.engine.EndLLMCall(t.ID)
			if err != nil && ctx.Err() == nil {
				s.engine.emitActivity(t, db.Activity{Worker: "mainagent", Kind: "text", IsError: true, Summary: "(메인 Agent 오류: " + err.Error() + "）", MainSeg: segPtr})
			}
		}()
		writeJSON(w, 202, map[string]any{"status": "accepted", "mode": "llm"})
		return
	}
	reply := s.fallbackChat(t, req.Message)
	s.engine.emitActivity(t, db.Activity{Worker: "mainagent", Kind: "text", Summary: reply, MainSeg: segPtr})
	s.finishTaskChat(t.ID, cancel)
	writeJSON(w, 200, map[string]any{"reply": reply, "mode": "rule"})
}

func (s *Server) cancelTaskChat(taskID string, cause error) bool {
	s.chatMu.Lock()
	cancel := s.chatCancel[taskID]
	if cancel != nil {
		cancel(cause)
	}
	s.chatMu.Unlock()
	return cancel != nil
}

func (s *Server) finishTaskChat(taskID string, cancel context.CancelCauseFunc) {
	cancel(agent.AbortChatTurnFinished)
	s.chatMu.Lock()
	delete(s.chatBusy, taskID)
	delete(s.chatCancel, taskID)
	s.chatMu.Unlock()
}

// taskChatStatus reports the authoritative state of the task's main-agent turn.
// Activity timestamps are not a reliable proxy because a tool or LLM call may run
// for minutes without emitting an intermediate frame.
func (s *Server) taskChatStatus(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.PathValue("id"))
	if t == nil {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	s.chatMu.Lock()
	running := s.chatBusy[t.ID]
	s.chatMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"running": running})
}

// stopChat aborts the in-flight main-agent turn for a task (manual stop button).
// Mirrors pgStopConversation: cancels only the current turn; planner/workers are
// unaffected and continue running. The user can send a new message immediately.
func (s *Server) stopChat(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.PathValue("id"))
	if t == nil {
		writeErr(w, 404, "task not found")
		return
	}
	if !s.cancelTaskChat(t.ID, agent.AbortChatStoppedByUser) {
		writeJSON(w, 200, map[string]any{"status": "idle"})
		return
	}
	writeJSON(w, 200, map[string]any{"status": "stopping"})
}

// fallbackChat is the no-LLM human-steering handler: simple 명령 + 정세 요약.
func (s *Server) fallbackChat(t *Task, msg string) string {
	m := strings.TrimSpace(msg)
	lower := strings.ToLower(m)
	switch {
	case strings.HasPrefix(m, "의도") || strings.HasPrefix(m, "意图") || strings.HasPrefix(lower, "intent"):
		text := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(m, "의도"), "意图"), "intent"))
		_, _ = t.Store.AddIntent(map[string]any{"summary": text}, 9, nil, "human")
		return "고우선순위 의도 하나를 주입함: " + text
	case strings.HasPrefix(m, "힌트") || strings.HasPrefix(m, "提示") || strings.HasPrefix(lower, "hint"):
		text := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(m, "힌트"), "提示"), "hint"))
		_, _ = t.Store.AddNode(db.KindHint, map[string]any{"text": text}, 0, "active", "human", nil)
		return "힌트를 기록함, 플래너가 다음에 읽습니다: " + text
	default:
		assetCounts, _ := s.m.Assets().CountsByType()
		assets := 0
		for _, c := range assetCounts {
			assets += c
		}
		fnd, _ := t.Store.ListByKind(db.KindFinding, 1000)
		fr, _ := t.Store.Frontier(1000)
		return fmt.Sprintf("(규칙 모드, LLM 미설정) 현재 상황: 자산 %d, 수령 대기 의도 %d, 확인된 발견 %d.\n사용 가능한 명령: \"의도 ...\"로 의도 주입, \"힌트 ...\"로 플래너에 힌트.", assets, len(fr), len(fnd))
	}
}

func (s *Server) getReport(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "no active task")
		return
	}
	findings, _ := t.Store.ListByKind(db.KindFinding, 1000) // 순수 취약점(사실은 독립한 KindFact이며 보고서에 안 들어감)
	// 미리보기는 내보내기/발견 페이지와 같은 기준(엔지니어링 검토 P1-1, 내부판 v0.12.83 장점):
	// duplicate/false_positive/ignored/risk_accepted를 제외 — 옛 구현은 모든 finding 노드를 바로 렌더해
	// 병합된 duplicate까지 보고서에 넣어 요약의 「확인 발견」이 발견 페이지/내보내기보다
	// 병합 기록만큼 많았다.
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	if taskID > 0 {
		if excluded, err := s.m.pg.ExcludedFindingNodeIDs(taskID, exportExcludeStatuses); err == nil && len(excluded) > 0 {
			active := findings[:0]
			for _, n := range findings {
				if n != nil && !excluded[n.ID] {
					active = append(active, n)
				}
			}
			findings = active
		}
	}
	counts := map[string]int{}
	for _, ty := range []string{"root_domain", "ip", "subdomain", "app", "service", "endpoint"} {
		// 이 작업의 자산만 셈. 전역 카운트는 다중 작업 배치에서 보고서 숫자를 섞음
		// （내부판 v0.10.25와 같은 수정).
		ns, _ := s.m.Assets().QueryByTask(taskID, ty, 100000, 0)
		if len(ns) > 0 {
			counts[ty] = len(ns)
		}
	}
	goals, _ := t.Store.ListByKind(db.KindGoal, 1000)
	md := report.Markdown(report.Input{
		Title: t.Description, Goal: t.Goal, GeneratedAt: time.Now(),
		AssetCounts: counts, Findings: findings, Goals: report.GoalLines(goals),
		Coverage: s.reportCoverage(t),
	})
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.WriteHeader(200)
	_, _ = w.Write([]byte(md))
}

func (s *Server) getAudit(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeJSON(w, 200, []any{})
		return
	}
	writeJSON(w, 200, map[string]any{"entries": t.Guard.Audit(), "attributions": t.Guard.Attributions()})
}

// gc is a no-op stub (GC not yet implemented in the new asset store).
func (s *Server) gc(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"removed": 0})
}

// --- utils ---

// securityHeaders는 원래 cors 미들웨어를 대체: 프런트엔드와 API가 같은 출처로 배치돼
// Access-Control-Allow-Origin:*은 여기서 정당한 용도가 없고 교차 사이트 읽기만 넓힌다.
// 동시에 공인망 배포에 필요한 기본 보안 헤더를 보충.
// maxAPIBody는 인증된 JSON 요청 body의 기본 상한(decode()를 우회해 NewDecoder를 바로 쓰는
// handler도 덮임). 감사 B3: 상한 없는 json.Decoder는 body 전체를 메모리에 올려
// 인증 사용자의 큰 요청 하나로 메모리를 터뜨릴 수 있음.
const maxAPIBody = 32 << 20

// limitRequestBody는 모든 API 요청 body에 상한을 둠. 자체 더 큰 MaxBytesReader를 가진 파일 업로드
// 엔드포인트 둘(workspace 512MB / chat 128MB)은 면제. 나머지 파일 업로드(skill 20MB 등)는
// 상한 이하라 영향 없음.
func limitRequestBody(next http.Handler) http.Handler {
	exempt := map[string]bool{
		"POST /api/workspace/upload": true,
		"POST /api/chat/upload":      true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if exempt[r.Method+" "+r.URL.Path] {
			next.ServeHTTP(w, r)
			return
		}
		if r.ContentLength > maxAPIBody {
			writeErr(w, http.StatusRequestEntityTooLarge,
				fmt.Sprintf("요청 본문이 너무 큽니다(상한 %d MB)", maxAPIBody>>(10*3)))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxAPIBody)
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		// HSTS는 TLS 종단(직접 TLS 또는 리버스 프록시가 https 선언)이고 설정 페이지에서 켠 때만 내려보냄:
		// 자체 서명 인증서는 기본 끔. 아니면 브라우저가 사용자가 인증서 경고를 넘긴 뒤에도 HTTPS를 강제한다.
		if tlsHSTS.Load() && (r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")) {
			h.Set("Strict-Transport-Security", "max-age=15552000; includeSubDomains")
		}
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			// 인증 응답과 업무 데이터는 모두 캐시/프록시 로그 스냅샷에 안 남김.
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// writeJSON은 모든 JSON 응답의 단일 출구: 프로세스를 떠나기 전에 화이트리스트 표시 필드를
// 인스턴스 언어로 현지화(localize.go 참조). 초대형 응답(transcript/파일 내용)은 건너뜀.
func writeJSON(w http.ResponseWriter, code int, v any) {
	raw, err := json.Marshal(v)
	// 비용 0인 지름길 둘: 인스턴스 언어가 중국어이거나 응답에 중국어 바이트가 아예 없음.
	if err == nil && len(raw) <= localizeMaxBytes && hasHanFast(raw) {
		if loc := currentUILocale(); loc != "zh-CN" {
			var x any
			if json.Unmarshal(raw, &x) == nil {
				raw, err = json.Marshal(localizeNode(x, loc))
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err != nil {
		_, _ = w.Write([]byte(`{"error":"encode failed"}`))
		return
	}
	_, _ = w.Write(raw)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

// writeInternalError returns a generic 5xx message to the caller and logs the real
// cause server-side: database/driver details must not reach the browser.
func writeInternalError(w http.ResponseWriter, scope string, err error) {
	log.Printf("[api] %s: %v", scope, err)
	writeErr(w, http.StatusInternalServerError, "서버 내부 오류")
}

func atoiDefault(s string, d int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return d
}

// zipDocxFiles는 stage 디렉터리의 .docx 파일을 zip으로 묶음(v0.4.48 일괄 Word 내보내기).
func zipDocxFiles(stage, zipPath string) error {
	zipFile, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer zipFile.Close()
	zw := zip.NewWriter(zipFile)
	defer zw.Close()
	entries, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if ext := strings.ToLower(filepath.Ext(e.Name())); e.IsDir() || (ext != ".docx" && ext != ".hwpx") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(stage, e.Name()))
		if err != nil {
			continue
		}
		f, err := zw.Create(e.Name())
		if err != nil {
			continue
		}
		_, _ = f.Write(data)
	}
	return nil
}

// pruneNotificationHistory는 알림 이력 보존 정책의 백그라운드 구동(v0.12.14를 v0.4.137로 하향 이식):
// 24h마다 90일 이전의 종료 상태 전달과 더는 참조되지 않는 분배 완료 이벤트를 정리. pending/sending과
// 미분배 이벤트는 절대 삭제 안 함. 알림 테이블은 작지만 보존 정책이 없으면 무한히 늘어남.
func (s *Server) pruneNotificationHistory() {
	if s.m == nil || s.m.pg == nil {
		return
	}
	const notifyKeepDays = 90
	run := func() {
		ctx, cancel := context.WithTimeout(s.ctx, 5*time.Minute)
		defer cancel()
		dN, eN, err := s.m.pg.PruneNotificationsBefore(ctx, time.Now().Add(-notifyKeepDays*24*time.Hour))
		if err != nil {
			log.Printf("[notify] 이력 정리 실패: %v", err)
			return
		}
		if dN+eN > 0 {
			log.Printf("[notify] 이력 정리: 투입 %d건 / 이벤트 %d건 삭제(%d일 보존)", dN, eN, notifyKeepDays)
		}
	}
	run() // 시작 즉시 한 번 정리
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}

// normalizeScopeAutoApprove는 설정 값을 off/covered/all로 정규화(모르면 covered).
func normalizeScopeAutoApprove(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "off", "none", "false":
		return "off"
	case "all", "always", "true", "on":
		return "all"
	default:
		return "covered"
	}
}

// scopeAutoApproveFromPG는 자동 승인 정책을 읽음. 공개판 기본은 all(내부판과 동일:
// Agent 신청 즉시 승인, 위험 범위 검증은 여전히 적용, 틀리거나 너무 넓은 것은 remove_task_scope로 철회 가능).
// POJUN_SCOPE_AUTO_APPROVE가 DB 설정을 덮을 수 있음.
func scopeAutoApproveFromPG(pg *db.DB) string {
	if v := strings.TrimSpace(os.Getenv("POJUN_SCOPE_AUTO_APPROVE")); v != "" {
		return normalizeScopeAutoApprove(v)
	}
	if pg == nil {
		return "all"
	}
	v, ok, err := pg.GetSetting("scope_auto_approve")
	if err != nil || !ok {
		return "all"
	}
	return normalizeScopeAutoApprove(v)
}

// reconcileAllTaskScopes는 pending 범위가 남은 모든 작업을 현재 정책으로 한 번 마감.
// 설정 페이지에서 scope_auto_approve를 바꾼 뒤 비동기 호출. 정책 off면 db 계층이 바로 0 반환.
func (s *Server) reconcileAllTaskScopes() {
	if s.m == nil || s.m.pg == nil || s.m.pg.Assets() == nil {
		return
	}
	rows, err := s.m.pg.Query(`SELECT DISTINCT task_id FROM task_scope WHERE state='pending'`)
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	rows.Close()
	total := 0
	for _, id := range ids {
		n, rerr := s.m.pg.Assets().ReconcileAutoApprovableScopes(id)
		if rerr != nil {
			log.Printf("[scope] 작업 %d 자동 승인 실패: %v", id, rerr)
			continue
		}
		total += n
	}
	if total > 0 {
		log.Printf("[scope] 현재 정책에 따라 범위 %d건 자동 승인(총 %d개 작업 스캔)", total, len(ids))
	}
}
