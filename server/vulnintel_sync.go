// 취약점 인텔 동기화의 실행 시점 설정, 수동 발동, 동시성 제어.
//
// 정시 루프(runVulnIntelSync)와 페이지의 「지금 동기화」는 같은 pass를 공유: 한 시점에
// 한 라운드만 허용해 두 goroutine이 vuln_sync_state를 동시에 쓰거나 NVD 속도 제한을 다투지 않게.
package server

import (
	"context"
	"errors"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/vulnintel"
)

// 취약점 인텔의 설정 가능 항목(settings).
const (
	settingVulnIntelGitHubToken   = "vulnintel_github_token"
	settingVulnIntelPocEnabled    = "vulnintel_poc_enabled"
	settingVulnIntelBackfillDays  = "vulnintel_backfill_days"
	settingVulnIntelMaxRuntimeMin = "vulnintel_max_runtime_minutes"
	// settingVulnIntelEPSSEnabled는 EPSS 일일 점수 동기화 스위치.
	//
	// 공개판 기본 끔: EPSS는 기본 인텔이 아닌 「정렬 보강」이며 첫 동기화는 약
	// 2.8MB의 CSV.gz를 받아 기존 CVE를 갱신해야 함. 기본 켬이면 새 배치마다 예상 못한
	// 외부 연결과 전체 테이블 갱신이 생긴다. 켜면 NVD/KEV와 한 라운드를 공유하되 독립 예산이 있음
	// （NVD 백필이 30분을 다 써도 굶지 않음, vulnintel.Run 참조).
	settingVulnIntelEPSSEnabled = "vulnintel_epss_enabled"
	// 동기화 전용 외부 프록시. 빈 값 = 유지보수 외부 폴백 사슬(설치 프록시 → 전역 → 검색 프록시).
	settingVulnIntelProxy = "vulnintel_proxy"
)

const (
	defaultVulnIntelMaxRuntimeMin = 30
	defaultVulnIntelInterval      = 6 * time.Hour
)

// errVulnSyncRunning은 동기화 라운드가 이미 실행 중임을 뜻함. 호출 측은 「수락됨/나중에 재시도」로 처리.
var errVulnSyncRunning = errors.New("vulnintel sync already running")

// vulnIntelProxy resolves the egress proxy for intel sync. 전용 프록시 우선, 다음
// 유지보수 사슬 재사용(설치 프록시 → 전역 → 검색 프록시) — 업데이트 가져오기/도구 설치와 같은 출구.
func (m *Manager) vulnIntelProxy() string {
	if m == nil || m.pg == nil {
		return ""
	}
	if v, _, _ := m.pg.GetSetting(settingVulnIntelProxy); strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return m.maintenanceProxy()
}

// vulnIntelConfig assembles the full sync config from settings. Every field is
// read fresh so a change in the UI applies on the next pass without a restart.
func (m *Manager) vulnIntelConfig() vulnintel.Config {
	cfg := vulnintel.Config{
		PocEnabled:   m.pg.GetBool(settingVulnIntelPocEnabled, false),
		EPSSEnabled:  m.pg.GetBool(settingVulnIntelEPSSEnabled, false),
		BackfillDays: intSetting(m.pg, settingVulnIntelBackfillDays, 0),
	}
	cfg.ProxyURL = m.vulnIntelProxy()
	cfg.NvdAPIKey = strings.TrimSpace(settingString(m.pg, settingNvdApiKey))
	if cfg.NvdAPIKey == "" {
		cfg.NvdAPIKey = strings.TrimSpace(os.Getenv("NVD_API_KEY"))
	}
	cfg.GitHubToken = strings.TrimSpace(settingString(m.pg, settingVulnIntelGitHubToken))
	if cfg.GitHubToken == "" {
		cfg.GitHubToken = strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	}
	if mins := intSetting(m.pg, settingVulnIntelMaxRuntimeMin, defaultVulnIntelMaxRuntimeMin); mins > 0 {
		cfg.MaxRuntime = time.Duration(mins) * time.Minute
	}
	return cfg
}

// SyncVulnIntelNow starts one pass in the background (manual trigger). Returns
// false when a pass is already running. The enabled switch is intentionally
// ignored: clicking "sync now" means sync now.
func (m *Manager) SyncVulnIntelNow() bool {
	if m == nil || m.vulnintel == nil {
		return false
	}
	if !m.vulnSyncMu.TryLock() {
		return false
	}
	m.vulnSyncRunning.Store(true)
	m.vulnSyncStartedAt.Store(time.Now().Unix())
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	m.storeSyncCancel(cancel)
	go func() {
		defer m.vulnSyncMu.Unlock()
		defer m.vulnSyncRunning.Store(false)
		defer m.clearSyncCancel()
		if err := m.vulnIntelPassLocked(ctx); err != nil {
			log.Printf("[vulnintel] 수동 동기화가 완전히 끝나지 않음: %v", err)
		}
	}()
	return true
}

// storeSyncCancel / clearSyncCancel / CancelVulnIntelSync / SyncPhase:
// 「중단 가능한 동기화」 3종(v0.3.96). 그 전에는 한 라운드가 최장 45분이고 중단 경로 0이라
// 걸리면 멈출 수도 새 라운드를 열 수도 없어(TryLock 거부) 기다리기만 — UI에서는
// 「계속 동기화 중」.
func (m *Manager) storeSyncCancel(cancel context.CancelFunc) {
	m.vulnSyncCancel.Store(cancel)
}

func (m *Manager) clearSyncCancel() {
	m.vulnSyncCancel.Store(context.CancelFunc(func() {}))
}

// CancelVulnIntelSync는 현재 동기화 라운드를 중단(있으면). false = 실행 중 라운드 없음.
// 취소는 협조식: ctx가 vulnintel.Run / EnsureTemplates의 exec.CommandContext에 닿아
// 자식 프로세스(git/curl)가 죽고 이번 라운드는 「취소됨」 오류로 종료하며 잠금과 상태는 defer가 복원.
func (m *Manager) CancelVulnIntelSync() bool {
	if !m.vulnSyncRunning.Load() {
		return false
	}
	if cancel, ok := m.vulnSyncCancel.Load().(context.CancelFunc); ok {
		cancel()
		log.Printf("[vulnintel] 중단 요청 수신, 현재 동기화 라운드가 취소됨")
		return true
	}
	return false
}

// SetVulnSyncPhase는 현재 라운드의 단계 설명을 갱신(상태 페이지 표시). f = "漏洞情报同步中（CVE/KEV/GHSA/PoC）" 등.
func (m *Manager) SetVulnSyncPhase(f string) {
	if m == nil {
		return
	}
	m.vulnSyncPhase.Store(f)
}

// SyncPhase는 현재 단계 설명을 반환(빈 문자열 = 미실행 또는 미설정).
func (m *Manager) SyncPhase() string {
	if m == nil {
		return ""
	}
	if v, ok := m.vulnSyncPhase.Load().(string); ok {
		return v
	}
	return ""
}

// VulnIntelSyncState reports whether a pass is running and when it started
// (unix seconds, 0 = never). Used by the status API.
func (m *Manager) VulnIntelSyncState() (running bool, startedAt int64) {
	if m == nil {
		return false, 0
	}
	return m.vulnSyncRunning.Load(), m.vulnSyncStartedAt.Load()
}

// runVulnIntelPass is the scheduled-loop entry: it takes the same lock, so a
// manual trigger and the timer can never overlap.
func (m *Manager) runVulnIntelPass(ctx context.Context) error {
	if !m.vulnSyncMu.TryLock() {
		return errVulnSyncRunning
	}
	defer m.vulnSyncMu.Unlock()
	m.vulnSyncRunning.Store(true)
	m.vulnSyncStartedAt.Store(time.Now().Unix())
	runCtx, runCancel := context.WithCancel(ctx)
	m.storeSyncCancel(runCancel)
	defer m.vulnSyncRunning.Store(false)
	defer m.clearSyncCancel()
	return m.vulnIntelPassLocked(runCtx)
}

// ── 최근 고위험 고속 차선 ──────────────────────────────────────────────
//
// 주 동기화는 lastModifiedDate 창(≤120일)을 타고 커서가 창 단위로 진행해 한 라운드 MaxRuntime에
// 다 못 훑음 — 이 구조는 「과거 목록 채우기」에는 맞지만 「막 터진 취약점」에는 틀렸다:
// 어제 공개된 CRITICAL은 주 동기화 커서가 그 창까지 기어올라야 DB에 들어온다.
//
// 고속 차선은 publishedDate로 작은 창을 당기고 CVSS≥9.0 또는 CISA KEV만 남겨 「막 공개된
// 고위험」을 수십 분 안에 DB에 넣는다. 주 동기화와 **vuln_cves 테이블을 공유**(agent가 같은
// DB를 조회)하지만 **커서 독립**, **잠금 독립**(주 동기화 한 라운드는 30분이라 고속 차선이 끌리면 안 되고
// 반대도 마찬가지).
//
// 2026-10-22 실측은 실제 대상 둘: CVE-2026-109618 / CVE-2026-109619
// （어제 공개된 PHP CRITICAL RCE) — 주 동기화가 아직 그 창에 못 갔고 NVD
// 버전 구간은 비어 있음(「버전 미정」은 vulnintel.VersionRangeUndetermined가 표시).

const (
	// settingVulnIntelFastLaneOn은 고속 차선의 독립 스위치.
	settingVulnIntelFastLaneOn = "vulnintel_fast_lane_enabled"
	// settingVulnIntelFastLaneMinutes는 고속 차선의 폴링 간격(분).
	settingVulnIntelFastLaneMinutes = "vulnintel_fast_lane_interval_minutes"
	// settingVulnIntelFastLaneWindowDays는 고속 차선의 소급 창(일).
	settingVulnIntelFastLaneWindowDays = "vulnintel_fast_lane_window_days"
	// settingVulnIntelGhsaCursor는 GHSA 동기화의 커서(지난 동기화의 최신 updated 시각).
	settingVulnIntelGhsaCursor = "vulnintel_ghsa_cursor"
)

// vulnintelSourceGhsa는 GHSA 데이터 소스가 vuln_sync_state에서 쓰는 source 이름.
const vulnintelSourceGhsa = "ghsa"

const (
	// defaultVulnIntelGhsaMaxPages는 GHSA 한 라운드의 최대 페이지 수.
	//
	// 3페이지 × 100건 = 라운드당 300건, 30분에 한 라운드면 충분 — GHSA의 가치는 버전 구간 보충이며
	// 과거 목록 채우기가 아니다(과거는 NVD 주 동기화 담당).
	defaultVulnIntelGhsaMaxPages = 3
)

const (
	// defaultVulnIntelFastLaneInterval은 고속 차선의 기본 폴링 간격.
	//
	// 30분: 실측 7일 창 전부 당기는 데 17초뿐이라 간격은 주로 「얼마나 빨리 DB에 들어가는가」를 결정.
	// 15분은 의미가 적고(NVD의 새 기록 색인 지연이 시간 단위) 1시간은 너무 느림
	// （「막 터진」의 가치는 몇 시간 안).
	defaultVulnIntelFastLaneInterval = 30 * time.Minute
	// defaultVulnIntelFastLaneWindowDays는 고속 차선의 기본 소급 창.
	//
	// 하한은 vulnintel.fastLaneMinWindowDays가 받침(실측 1~3일 창은 타임아웃).
	defaultVulnIntelFastLaneWindowDays = 7
	// defaultVulnIntelFastLaneMaxRuntime은 고속 차선 한 라운드의 벽시계 상한.
	//
	// 주 동기화보다 짧음: 고속 차선의 가치는 적시성이며 한 라운드 예산을 다 차지하면 안 됨.
	defaultVulnIntelFastLaneMaxRuntime = 5 * time.Minute
)

// fastLaneEnabled reports whether the recent-critical fast lane is on.
//
// 총 스위치(vulnintel_enabled)를 따름: 인텔 동기화 전체를 끄면 고속 차선도 돌 필요 없음.
// 「고속 차선을 먼저 끄고 주 동기화 동작을 관찰」용 독립 스위치가 따로 있음.
func (m *Manager) fastLaneEnabled() bool {
	if m == nil || m.pg == nil {
		return false
	}
	if !m.pg.GetBool(settingVulnIntelOn, true) {
		return false
	}
	return m.pg.GetBool(settingVulnIntelFastLaneOn, true)
}

// fastLaneConfig는 고속 차선 설정을 조립.
func (m *Manager) fastLaneConfig() vulnintel.FastLaneConfig {
	cfg := vulnintel.FastLaneConfig{
		ProxyURL:  m.vulnIntelProxy(),
		NvdAPIKey: strings.TrimSpace(settingString(m.pg, settingNvdApiKey)),
		WindowDays: intSetting(m.pg, settingVulnIntelFastLaneWindowDays,
			defaultVulnIntelFastLaneWindowDays),
		MaxRuntime: defaultVulnIntelFastLaneMaxRuntime,
	}
	if cfg.NvdAPIKey == "" {
		cfg.NvdAPIKey = strings.TrimSpace(os.Getenv("NVD_API_KEY"))
	}
	// 페이지 간격은 API key에서 유도해야 하며 감으로 정하면 안 됨.
	//
	// NVD 익명 접근의 속도 제한은 약 5회/30s(약 6.5s/회), key가 있으면 50회/30s
	// （0.7s/회). 원래 고속 차선은 1초를 하드코드 — key 없으면 반드시 429에 부딪힘
	// （2026-10-22 첫 실행에서 바로 부딪힘: nvd rate limited, 한 페이지도 못 당김).
	//
	// 유도 로직은 주 동기화와 공유(vulnintel 패키지의 pageDelayFor)해 두 곳에 속도 제한 숫자를
	// 따로 적고 나중에 하나만 고치는 것을 방지.
	cfg.PageDelay = vulnintel.PageDelayFor(cfg.NvdAPIKey)
	return cfg
}

// runVulnIntelFastLane drives the recent-critical fast lane.
//
// 독립 goroutine, 독립 잠금: 주 동기화 한 라운드는 최장 30분이며 고속 차선은 그동안에도
// 새로 공개된 고위험을 DB에 넣어야 함. 둘이 vuln_cves 테이블을 공유하고 upsert는 멱등이라 겹쳐
// 같은 기록을 당겨도 문제없음.
func (m *Manager) runVulnIntelFastLane() {
	// 시작 지연은 주 동기화의 90s와 **크게 어긋나야** 함.
	//
	// 원래 30초만 어긋남 — 주 동기화 90s 시작, 고속 차선 120s 시작인데 둘 다
	// NVD를 치고 NVD 익명 접근 속도 제한은 5회/30s(**공유 할당량**). 첫 실행 실측:
	// 고속 차선 0페이지에서 바로 "nvd rate limited", 한 페이지도 못 당김.
	//
	// 7분 어긋남: 주 동기화 라운드(최장 30분)가 거의 끝났거나 끝날 즈음
	// 고속 차선이 시작해 양쪽이 할당량을 안 다툼.
	time.Sleep(7 * time.Minute)
	for {
		if m.fastLaneEnabled() {
			m.fastLaneOnce()
		}
		interval := defaultVulnIntelFastLaneInterval
		if m.pg != nil {
			if mins := intSetting(m.pg, settingVulnIntelFastLaneMinutes, 0); mins > 0 {
				interval = time.Duration(mins) * time.Minute
			}
		}
		time.Sleep(interval)
	}
}

// fastLaneOnce runs one fast-lane pass: pull → store → link assets.
//
// 주 동기화처럼 고속 차선도 당긴 뒤 자산 연동을 해야 함 — 아니면 새 취약점이 DB에 들어가도 작업 쪽에서
// hint를 못 봐 「막 터진 것」이 DB에만 머문다.
func (m *Manager) fastLaneOnce() {
	if m == nil || m.vulnintel == nil {
		return
	}
	// 독립 잠금: 고속 차선끼리도 동시에 돌면 안 됨(같은 창을 중복으로 당김).
	if !m.vulnFastLaneMu.TryLock() {
		return
	}
	defer m.vulnFastLaneMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), defaultVulnIntelFastLaneMaxRuntime+time.Minute)
	defer cancel()

	res, err := vulnintel.RunFastLane(ctx, m.vulnintel, m.fastLaneConfig())
	if err != nil {
		log.Printf("[vulnintel] 빠른 채널 이번 라운드 실패: %v", err)
		return
	}
	if res.Stored > 0 {
		log.Printf("[vulnintel] 빠른 채널: %d건 스캔, %d건 저장(그중 버전 미정 %d건), 커서 %s",
			res.Scanned, res.Stored, res.VersionUndetermined, res.Cursor)
		// 새 취약점이 DB에 들어옴 → 바로 자산 연동해 영향받는 작업이 보게.
		m.linkVulnIntelAssets()
	}
	if res.Truncated {
		log.Printf("[vulnintel] 빠른 채널 이번 라운드 미완(페이지 수/시간 상한), 커서 %s 보존됨", res.Cursor)
	}

	// GHSA로 버전 구간 보충(두 번째 데이터 소스).
	//
	// 연결하는 이유: NVD는 새로 공개한 CVE에 버전 구간을 흔히 안 채움(PHP 두 CVE가
	// `cpe:2.3:a:php:php:*:*`)이라 「버전 미정」 표시만 가능 — 지혈이지 해법이 아니다.
	// GHSA의 버전 구간은 필수라 이 빈틈을 메움.
	//
	// 주 동기화가 아닌 고속 차선에 두는 이유: GHSA의 가치는 「버전 구간의 적시 보충」이며
	// 고속 차선의 위치가 바로 「막 공개된 취약점 우선」.
	m.syncGhsaVersions(ctx)
}

// syncGhsaVersions는 GHSA 동기화 한 라운드를 돌려 버전 구간을 보충.
//
// 기존 GitHub token(settingVulnIntelGitHubToken) 재사용 — 같은 자격 증명이며
// 설정 항목 추가 안 함. token이 비어도 사용 가능(GHSA 공개 advisory는 익명 읽기 가능, 속도 제한이 느슨).
//
// 실패는 주 흐름에 영향 없음: GHSA는 보충 출처일 뿐이라 죽어도 NVD 동기화가 따라 죽으면 안 됨.
func (m *Manager) syncGhsaVersions(ctx context.Context) {
	if m == nil || m.vulnintel == nil {
		return
	}
	token := strings.TrimSpace(settingString(m.pg, settingVulnIntelGitHubToken))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	}
	client, err := vulnintel.NewGhsaClient(token, m.vulnIntelProxy())
	if err != nil {
		log.Printf("[vulnintel] GHSA 클라이언트 초기화 실패: %v", err)
		return
	}
	// 커서: 지난 동기화 시각. 첫 라운드는 「7일 전」 — GHSA의 updated_at 정렬과
	// since 필터가 증분. 첫 라운드는 과거를 쫓지 않음(과거 보충은 NVD 주 동기화에 맡김).
	since := time.Now().Add(-7 * 24 * time.Hour)
	if v := strings.TrimSpace(settingString(m.pg, settingVulnIntelGhsaCursor)); v != "" {
		if t, perr := time.Parse(time.RFC3339, v); perr == nil {
			since = t
		}
	}
	res, err := m.vulnintel.SyncGhsa(ctx, client, since, defaultVulnIntelGhsaMaxPages)
	if err != nil {
		log.Printf("[vulnintel] GHSA 동기화 실패: %v", err)
		m.recordGhsaState(ctx, since, 0, err)
		return
	}
	if res.Upserted > 0 || res.Merged > 0 {
		log.Printf("[vulnintel] GHSA: %d건 가져옴, %d건 신규, 버전 구간 보충 %d건",
			res.Fetched, res.Upserted, res.Merged)
	}
	if len(res.Errors) > 0 {
		log.Printf("[vulnintel] GHSA 이번 라운드 %d건 오류(첫 번째: %s)", len(res.Errors), res.Errors[0])
	}
	// 커서 기록: 이번 라운드의 가장 늦은 updated를 사용.
	latest := m.latestGhsaUpdated(ctx)
	if latest.After(since) {
		_ = m.pg.SetSetting(settingVulnIntelGhsaCursor, latest.UTC().Format(time.RFC3339))
		since = latest
	}
	m.recordGhsaState(ctx, since, int64(res.Upserted+res.Merged), nil)
}

// recordGhsaState는 GHSA 소스의 동기화 상태를 기록(상태 페이지가 소스별 표시).
//
// 실패하면 오류를 last_error에 씀 — 상태 페이지가 이를 근거로 사람 말 제안.
func (m *Manager) recordGhsaState(ctx context.Context, cursor time.Time, total int64, syncErr error) {
	if m == nil || m.pg == nil {
		return
	}
	st, err := m.vulnintel.GetSyncState(ctx, vulnintelSourceGhsa)
	if err != nil {
		return
	}
	st.Source = vulnintelSourceGhsa
	st.Enabled = true
	st.Cursor = cursor.UTC().Format(time.RFC3339)
	st.TotalSynced += total
	if syncErr != nil {
		st.LastError = syncErr.Error()
	} else {
		st.LastError = ""
		now := time.Now()
		st.LastSyncAt = &now
	}
	_ = m.vulnintel.SaveSyncState(ctx, st)
}

// latestGhsaUpdated는 최근 동기화된 GHSA 항목의 updated 시각을 조회.
func (m *Manager) latestGhsaUpdated(ctx context.Context) time.Time {
	if m == nil || m.pg == nil {
		return time.Time{}
	}
	var v string
	// PostgreSQL의 timestamptz::text는 "2026-12-23 07:12:50+08"(공백 구분,
	// 오프셋에 콜론 없음)로 RFC3339가 아님. 바로 Parse하면 실패해 영값을 반환하고 커서가 영영
	// 안 나아가 30분마다 같은 7일 창을 반복해 당김. 여기서는 SQL에서 UTC RFC3339로
	// 형식화한 뒤 해석.
	err := m.pg.QueryRowContext(ctx, `SELECT COALESCE(to_char(MAX(modified_at) AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),'') FROM vuln_cves WHERE source='ghsa'`).Scan(&v)
	if err != nil || v == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}
	}
	return t
}

// vulnIntelPassLocked is one full pass: CVE/KEV/PoC sync → asset linking →
// nuclei template tree. The caller holds vulnSyncMu.
func (m *Manager) vulnIntelPassLocked(ctx context.Context) error {
	cfg := m.vulnIntelConfig()
	m.SetVulnSyncPhase("취약점 정보 동기화 중(CVE / KEV / GHSA / EPSS / PoC)")
	err := vulnintel.Run(ctx, m.vulnintel, cfg)
	if ctx.Err() != nil {
		m.SetVulnSyncPhase("중단됨")
		log.Printf("[vulnintel] 이번 동기화 라운드가 중단됨(진행 상황 보존, 다시 시작 가능)")
		return ctx.Err()
	}
	if err != nil {
		log.Printf("[vulnintel] 이번 동기화 라운드가 완전히 끝나지 않음: %v(커서 보존됨, 다음 라운드에 이어 실행)", err)
	}
	// 자산 연동: 새로 동기화한 CVE를 service 자산 지문에 역매칭하고 영향 작업에 hint를 걸기.
	// 동기화가 완전히 안 끝나도 실행 — KEV stub과 upsert된 기록은 이미 조회 가능.
	m.SetVulnSyncPhase("자산 지문 연동")
	m.linkVulnIntelAssets()
	m.SetVulnSyncPhase("nuclei 템플릿 트리 업데이트")
	m.refreshNucleiTemplates(cfg.ProxyURL)
	m.SetVulnSyncPhase("")
	return nil
}

// refreshNucleiTemplates keeps the local template tree moving. It is deliberately
// called outside the "enabled" gate: scan_with_nuclei is an independent feature
// and the tree must not rot when intel sync is switched off. Caller owns
// vulnSyncMu.
func (m *Manager) refreshNucleiTemplates(proxyURL string) {
	// 15분: nuclei-templates depth-1은 약 100-200MB라 느린 프록시에서 5분은 반드시 타임아웃 —
	// 타임아웃으로 죽은 clone이 반쪽 디렉터리를 남기며 이것이 Kali 「템플릿 0개」 사고의 근본 원인(v0.3.96).
	tplCtx, tplCancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer tplCancel()
	if err := vulnintel.EnsureTemplates(tplCtx, m.nucleiDir, proxyURL); err != nil {
		log.Printf("[vulnintel] nuclei 템플릿 트리 업데이트 실패: %v", err)
	}
}

// intSetting reads an integer setting with a default.
func intSetting(pg interface {
	GetSetting(string) (string, bool, error)
}, key string, def int) int {
	v, ok, err := pg.GetSetting(key)
	if err != nil || !ok {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return def
	}
	return n
}

func settingString(pg interface {
	GetSetting(string) (string, bool, error)
}, key string) string {
	v, _, _ := pg.GetSetting(key)
	return v
}
