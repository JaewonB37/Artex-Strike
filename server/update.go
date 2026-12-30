package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/chu0119/pojun/hostd"
	"github.com/chu0119/pojun/selfupdate"
)

// 페이지 원클릭 업데이트의 HTTP 면. 실제 다운로드/검증/교체 로직은 모두 selfupdate 패키지에 있고
// 여기서는 인증 경계, 동시 상호 배제, 진행 브로드캐스트, "이제 종료해야 함"을 main에 알리기만 함.
//
// 재시작은 이 프로세스가 안 함: 새 버전을 임시 저장한 뒤 selfupdate.ExitRestart로 종료하면
// 감시 스크립트(start.sh / start.bat, Docker는 ENTRYPOINT)가 다시 띄움.

// restartCh는 업그레이드 준비 또는 롤백 완료 후 닫힘. main은 받으면 ExitRestart로 종료.
var (
	restartOnce sync.Once
	restartCh   = make(chan struct{})
)

// RestartRequested는 "종료하고 감시 프로세스가 다시 띄워 달라" 때 닫히는 channel을 반환.
func RestartRequested() <-chan struct{} { return restartCh }

func requestRestart() { restartOnce.Do(func() { close(restartCh) }) }

// bootState는 이번 시작 때 selfupdate.Bootstrap의 결론(업그레이드 성공 / 방금 롤백 /
// 임시 파일 폐기)이며 main이 주입해 /api/update/check가 지난 업그레이드 결과를 프런트에 사실대로 알림.
var (
	bootStateMu sync.Mutex
	bootState   selfupdate.State
)

// SetBootUpdateState는 main이 시작 때 한 번 호출.
func SetBootUpdateState(st selfupdate.State) {
	bootStateMu.Lock()
	defer bootStateMu.Unlock()
	bootState = st
}

func bootUpdateState() selfupdate.State {
	bootStateMu.Lock()
	defer bootStateMu.Unlock()
	return bootState
}

// releaseCache는 GitHub 최신 버전 조회 결과를 캐시.
//
// 상단의 "새 버전" 안내는 전체 페이지 로드마다 한 번 조회하는데 미인증 GitHub API는
// IP당 시간당 60회 — 캐시가 없으면 탭 몇 개를 열거나 새로고침 몇 번이면 할당량이 바닥나
// 정작 업데이트할 때 조회가 안 됨. 사용자가 "업데이트 확인"을 명시하면 force로 캐시를 우회.
type releaseCache struct {
	mu  sync.Mutex
	rel *selfupdate.Release
	err error
	at  time.Time
	// fetch는 데이터 가져오기 함수이며 테스트용 주입점. nil이면 실제 GitHub 조회.
	fetch func(context.Context, *http.Client) (*selfupdate.Release, error)
}

const (
	releaseTTL = 30 * time.Minute
	// 실패 결과도 잠깐 캐시: 아니면 GitHub이 안 닿을 때 페이지 로드마다 타임아웃을 기다림.
	// 다만 TTL은 짧아야 네트워크 복구 후 금방 스스로 낫는다.
	releaseErrTTL = 2 * time.Minute
	// 조회용 타임아웃. NewClient의 30분 타임아웃은 전체 패키지 다운로드용이라 버전 조회에는 너무 김.
	releaseTimeout = 20 * time.Second
)

var relCache = &releaseCache{}

// invalidate는 캐시를 비움: 업데이트 프록시를 바꾸면 다음 확인/다운로드가 즉시 원본에서 가져와야 함.
// 아니면 옛 프록시의 오류는 2분, 성공 결과는 30분 뒤에야 무효.
func (c *releaseCache) invalidate() {
	c.mu.Lock()
	c.rel, c.err, c.at = nil, nil, time.Time{}
	c.mu.Unlock()
}

// 업데이트 경로 설정 키.
const (
	// settingUpdateProxy는 업데이트 전용 프록시(빈 값=환경 변수/설치/전역을 따름).
	settingUpdateProxy = "update_proxy"
	// settingUpdateLastRun은 최근 업데이트 결과(재시작을 넘어 보존).
	settingUpdateLastRun = "update_last_run"
	// settingUpdateMirrors는 미러 접두 후보(쉼표/줄바꿈 구분. 빈 값=내장 탐지 표만 사용).
	// zip 자산 다운로드에만 적용. SHA256SUMS는 항상 공식 원본을 타며 미러 내용은 공식
	// 요약 검증을 통과해야 저장.
	settingUpdateMirrors = "update_mirrors"
)

// updateMirrors는 미러 접두 후보 목록을 반환: 사용자 설정 먼저, 내장 탐지 표로 보충(중복 제거,
// 총 상한 8). 항목은 https://host 형식 접두이며 실제 조합과 화이트리스트 검증은
// selfupdate/mirror.go 참조.
func (s *Server) updateMirrors() []string {
	out := make([]string, 0, 8)
	seen := map[string]bool{}
	add := func(m string) {
		m = strings.TrimRight(strings.TrimSpace(m), "/")
		if m == "" || !strings.HasPrefix(m, "https://") || seen[m] || len(m) > 128 {
			return
		}
		seen[m] = true
		out = append(out, m)
	}
	if s != nil && s.m != nil && s.m.pg != nil {
		if raw, ok, _ := s.m.pg.GetSetting(settingUpdateMirrors); ok {
			for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' }) {
				add(part)
			}
		}
	}
	for _, m := range selfupdate.BuiltinMirrors() {
		add(m)
	}
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

// saveUpdateMirrors는 미러 접두 목록을 검증해 저장. 빈 문자열=삭제(내장 탐지 표로 복귀).
func (s *Server) saveUpdateMirrors(raw string) error {
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' }) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if len(part) > 128 || strings.ContainsAny(part, " \t") {
			return fmt.Errorf("미러 접두사는 https://host 형식이어야 합니다(공백 없이): %q", part)
		}
		u, err := url.Parse(part)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.RawQuery != "" {
			return fmt.Errorf("미러 접두사는 https://host 형식이어야 합니다: %q", part)
		}
	}
	if s == nil || s.m == nil || s.m.pg == nil {
		return errors.New("설정 저장소를 사용할 수 없습니다")
	}
	if err := s.m.pg.SetSetting(settingUpdateMirrors, strings.TrimSpace(raw)); err != nil {
		return err
	}
	relCache.invalidate()
	return nil
}

// updateLastRun은 최근 업데이트 결과이며 프로세스 재시작을 넘어 보존.
//
// 다운로드 진행 자체는 프로세스 안에만 있음. 재시작 후 프런트는 이 기록으로 「업데이트 성공」
// 「업데이트 실패」「지난 업데이트 미완료」를 구분하며 바뀐 버전 번호만 보는 것이 아님.
type updateLastRun struct {
	From   string    `json:"from"`
	To     string    `json:"to"`
	Status string    `json:"status"` // running | staged | failed
	Error  string    `json:"error,omitempty"`
	At     time.Time `json:"at"`
}

// saveUpdateLast는 최근 업데이트 상태를 기록. 쓰기 실패는 업그레이드 자체에 영향 없음.
func (s *Server) saveUpdateLast(run updateLastRun) {
	if s == nil || s.m == nil || s.m.pg == nil {
		return
	}
	b, err := json.Marshal(run)
	if err != nil {
		return
	}
	if err := s.m.pg.SetSetting(settingUpdateLastRun, string(b)); err != nil {
		log.Printf("[update] 업데이트 결과 기록 실패: %v", err)
	}
}

// loadUpdateLast는 최근 업데이트 상태를 읽음. 기록이 없으면 ok=false.
func (s *Server) loadUpdateLast() (updateLastRun, bool) {
	var run updateLastRun
	if s == nil || s.m == nil || s.m.pg == nil {
		return run, false
	}
	raw, ok, err := s.m.pg.GetSetting(settingUpdateLastRun)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return run, false
	}
	if err := json.Unmarshal([]byte(raw), &run); err != nil {
		return run, false
	}
	return run, true
}

// get은 최신 Release를 반환하며 캐시 적중이면 네트워크에 접근 안 함.
//
// 가져오는 동안 계속 잠금: 동시 요청은 같은 조회 결과를 줄 서서 기다리고 각자 GitHub을 때리지 않음
// （페이지가 막 로드돼 여러 탭이 동시에 조회하는 순간이 속도 제한을 유발하기 가장 쉬움).
func (c *releaseCache) get(ctx context.Context, client *http.Client, force bool) (*selfupdate.Release, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !force {
		ttl := releaseTTL
		if c.err != nil {
			ttl = releaseErrTTL
		}
		if !c.at.IsZero() && time.Since(c.at) < ttl {
			return c.rel, c.err
		}
	}

	fetch := c.fetch
	if fetch == nil {
		fetch = selfupdate.FetchLatest
	}
	ctx, cancel := context.WithTimeout(ctx, releaseTimeout)
	defer cancel()
	rel, err := fetch(ctx, client)
	// 요청 취소(사용자가 탭을 닫음)는 GitHub 문제라는 뜻이 아니라 캐시에 쓰면 안 됨.
	// 아니면 다음 방문자가 영문 모를 "취소됨" 오류를 받음.
	if err != nil && ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
		return c.rel, err
	}
	c.rel, c.err, c.at = rel, err, time.Now()
	return rel, err
}

// updateProgress는 프런트에 보내는 진행 하나.
type updateProgress struct {
	Phase   selfupdate.Phase `json:"phase"`
	Percent int              `json:"percent"` // 다운로드 단계에만 의미. 나머지는 -1
	Message string           `json:"message"`
	Version string           `json:"version,omitempty"`
	Error   string           `json:"error,omitempty"`
}

// updateHub는 업그레이드 진행을 갖고 SSE 구독자에게 브로드캐스트.
//
// running은 상호 배제도 겸함: 업그레이드 중 POST /api/update/apply를 다시 하면 바로 409,
// 두 goroutine이 같은 pojun.new에 동시에 쓰는 것 방지.
type updateHub struct {
	mu      sync.Mutex
	running bool
	cur     updateProgress
	subs    map[chan updateProgress]struct{}
}

var updHub = &updateHub{
	cur:  updateProgress{Phase: selfupdate.PhaseIdle, Percent: -1},
	subs: map[chan updateProgress]struct{}{},
}

// begin은 업그레이드 권한을 선점. 이미 진행 중이면 false.
func (h *updateHub) begin(version string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.running {
		return false
	}
	h.running = true
	h.cur = updateProgress{Phase: selfupdate.PhaseDownload, Percent: 0, Message: "준비 중…", Version: version}
	h.fanout(h.cur)
	return true
}

// finish는 업그레이드 하나를 끝냄. err가 nil이면 임시 저장 성공이며 재시작 대기.
func (h *updateHub) finish(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.running = false
	if err != nil {
		h.cur = updateProgress{Phase: selfupdate.PhaseFailed, Percent: -1, Message: "업데이트 실패", Error: err.Error(), Version: h.cur.Version}
	} else {
		h.cur = updateProgress{Phase: selfupdate.PhaseStaged, Percent: 100, Message: "새 버전이 준비됨, 재시작 중…", Version: h.cur.Version}
	}
	h.fanout(h.cur)
}

func (h *updateHub) publish(ph selfupdate.Phase, pct int, msg string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cur = updateProgress{Phase: ph, Percent: pct, Message: msg, Version: h.cur.Version}
	h.fanout(h.cur)
}

// fanout은 h.mu를 쥔 채 호출해야 함. 구독자 channel은 버퍼가 있고 차면 버림 —
// 진행은 버려도 되는 순간 정보이며 멈춘 SSE 연결이 업그레이드 자체를 막으면 안 됨.
func (h *updateHub) fanout(p updateProgress) {
	for ch := range h.subs {
		select {
		case ch <- p:
		default:
		}
	}
}

func (h *updateHub) snapshot() (updateProgress, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cur, h.running
}

func (h *updateHub) subscribe() (<-chan updateProgress, func()) {
	ch := make(chan updateProgress, 64)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs, ch)
			h.mu.Unlock()
			close(ch)
		})
	}
}

// updateCheck는 GitHub의 최신 정식 버전을 조회해 현재 버전과 비교.
//
// 프런트도 api.github.com에 직접 연결할 수 있지만(GitHub의 CORS는 *) **이 API를 기준**으로:
// 다운로드는 백엔드가 하므로 백엔드가 GitHub에 닿아야 업데이트를 말할 수 있다. 브라우저는 되는데 서버는
// 안 되는 상황이 흔함(서버가 내부망이거나 프록시가 브라우저에만 설정)하며 그때 업데이트를 누르면 반드시 실패하니
// 확인 단계에서 사실대로 오류를 내는 편이 낫다.
func (s *Server) updateCheck(w http.ResponseWriter, r *http.Request) {
	current := BuildVersion
	mode := "binary"
	if selfupdate.InDocker() {
		mode = "docker"
	}
	boot := bootUpdateState()
	out := map[string]any{
		"current":     current,
		"mode":        mode,
		"os":          runtime.GOOS,
		"arch":        runtime.GOARCH,
		"has_backup":  selfupdate.HasBackup(),
		"repo":        selfupdate.Repo,
		"boot_notice": boot.Detail,
		"rolled_back": boot.RolledBack,
	}
	// 실행 상태: 페이지 새로고침 후 이를 근거로 SSE를 자동 재연결해 진행 중 업데이트를 「안 함」으로 보지 않게.
	cur, running := updHub.snapshot()
	out["update"] = map[string]any{
		"running": running,
		"phase":   cur.Phase,
		"percent": cur.Percent,
		"message": cur.Message,
		"version": cur.Version,
		"error":   cur.Error,
	}
	// 업데이트 프록시: 원 값은 페이지 채움용, 유효 값+출처는 「어느 길로 가는지」 설명용.
	savedProxy, effectiveProxy, proxySource := s.updateProxyInfo()
	out["update_proxy"] = savedProxy
	out["update_proxy_effective"] = effectiveProxy
	out["update_proxy_source"] = proxySource
	// 미러 접두: 원 값 채움 + 유효 목록 수(내장 탐지 표 포함)를 설정 카드에 표시.
	savedMirrors := ""
	if s.m != nil && s.m.pg != nil {
		if raw, ok, _ := s.m.pg.GetSetting(settingUpdateMirrors); ok {
			savedMirrors = raw
		}
	}
	out["update_mirrors"] = savedMirrors
	out["update_mirrors_effective"] = s.updateMirrors()
	// 지난 업데이트 결과(재시작 넘어): 페이지 새로고침 후에도 성공/실패/미완료를 볼 수 있음.
	if last, ok := s.loadUpdateLast(); ok {
		out["last_update"] = last
	}

	// 상단 안내는 캐시를 탐(기본). 사용자가 "업데이트 확인"을 누르면 force=1로 원본 조회 강제.
	force := r.URL.Query().Get("force") != ""
	// vulnintel의 GitHub token을 업데이트 확인에 재사용 — 같은 자격 증명, 같은 API 속도 제한.
	// 호출마다 읽음(설정 페이지에서 token을 저장하면 즉시 적용), 비면 익명 60/hour로 폴백.
	if s.m != nil && s.m.pg != nil {
		selfupdate.SetGitHubToken(settingString(s.m.pg, settingVulnIntelGitHubToken))
	}
	client := selfupdate.NewClient(effectiveProxy)
	rel, err := relCache.get(r.Context(), client, force)
	if err != nil {
		out["error"] = err.Error()
		writeJSON(w, 200, out)
		return
	}

	latest := rel.TagName
	out["latest"] = latest
	out["notes"] = rel.Body
	out["html_url"] = rel.HTMLURL
	if !rel.PublishedAt.IsZero() {
		out["published_at"] = rel.PublishedAt.Format(time.RFC3339)
	}

	asset := selfupdate.AssetName(latest, runtime.GOOS, runtime.GOARCH)
	out["asset"] = asset
	if a, ok := rel.FindAsset(asset); ok {
		out["asset_available"] = true
		out["size"] = a.Size
	} else {
		out["asset_available"] = false
	}

	cmp, comparable := selfupdate.CompareVersions(current, latest)
	out["comparable"] = comparable
	out["has_update"] = comparable && cmp < 0
	if !comparable {
		// 개발 빌드(dev / git describe에 접미)는 비교할 버전 번호가 없음. 통과시키면
		// 정식 버전이 로컬에서 디버그 중인 바이너리를 덮을 뿐이라 업데이트를 바로 주지 않음.
		out["reason"] = fmt.Sprintf("현재 버전 %q이(가) 정식 릴리스 버전이 아니라 원클릭 업데이트가 비활성화됨", current)
	}
	writeJSON(w, 200, out)
}

// updateApply는 새 버전을 내려받아 임시 저장한 뒤 프로세스를 종료해 감시 스크립트가 재시작하게 함.
//
// 즉시 202를 반환하고 실제 작업은 백그라운드 goroutine에서 실행: 전체 다운로드는 몇 분 걸릴 수 있어
// 요청에 매달면 리버스 프록시 타임아웃에 잘림. 진행은 /api/update/stream.
func (s *Server) updateApply(w http.ResponseWriter, r *http.Request) {
	current := BuildVersion

	// 캐시를 탐: 사용자가 화면에서 보고 확인한 그 버전을 설치하게 보장. 단 캐시에
	// 실패 결과(2분 오류 TTL)가 있으면 502를 사용자에게 바로 던지면 안 됨 — 한 번 강제 새로고침,
	// 네트워크가 복구됐으면 이 단계에서 살릴 수 있음.
	if s.m != nil && s.m.pg != nil {
		selfupdate.SetGitHubToken(settingString(s.m.pg, settingVulnIntelGitHubToken))
	}
	client := selfupdate.NewClient(s.updateProxy())
	rel, err := relCache.get(r.Context(), client, false)
	if err != nil {
		rel, err = relCache.get(r.Context(), client, true)
		if err != nil {
			writeErr(w, 502, err.Error())
			return
		}
	}
	cmp, comparable := selfupdate.CompareVersions(current, rel.TagName)
	if !comparable {
		writeErr(w, 400, fmt.Sprintf("현재 버전 %q이(가) 정식 릴리스 버전이 아니라 원클릭 업데이트가 비활성화됨", current))
		return
	}
	if cmp >= 0 {
		writeErr(w, 400, fmt.Sprintf("현재 이미 최신 버전 %s입니다", current))
		return
	}
	if !updHub.begin(rel.TagName) {
		writeErr(w, 409, "이미 진행 중인 업데이트가 있습니다")
		return
	}
	s.saveUpdateLast(updateLastRun{From: current, To: rel.TagName, Status: "running", At: time.Now()})

	go func() {
		// 일부러 요청 ctx가 아닌 s.ctx 사용: HTTP 응답이 반환되면 요청이 끝나므로
		// 거기에 매달면 다운로드가 즉시 취소됨.
		err := selfupdate.Stage(s.ctx, client, rel, s.updateMirrors(), current, func(ph selfupdate.Phase, pct int, msg string) {
			updHub.publish(ph, pct, msg)
		})
		if err != nil {
			s.saveUpdateLast(updateLastRun{From: current, To: rel.TagName, Status: "failed", Error: err.Error(), At: time.Now()})
		} else {
			s.saveUpdateLast(updateLastRun{From: current, To: rel.TagName, Status: "staged", At: time.Now()})
		}
		updHub.finish(err)
		if err != nil {
			log.Printf("[update] 업데이트 실패: %v", err)
			return
		}
		log.Printf("[update] %s → %s 준비됨, 교체를 완료하기 위해 곧 종료", current, rel.TagName)
		// 마지막 진행 하나를 프런트에 보낼 시간을 남기고 종료를 발동.
		time.Sleep(1500 * time.Millisecond)
		requestRestart()
	}()

	writeJSON(w, 202, map[string]any{"ok": true, "target": rel.TagName})
}

// updateRollback은 직전 버전(교체 전 백업한 pojun.old)으로 능동 복귀.
func (s *Server) updateRollback(w http.ResponseWriter, r *http.Request) {
	if _, running := updHub.snapshot(); running {
		writeErr(w, 409, "업데이트 진행 중이라 롤백할 수 없습니다")
		return
	}
	if err := selfupdate.Rollback(); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	log.Printf("[update] 이전 버전으로 수동 롤백함, 전환을 완료하기 위해 곧 종료")
	writeJSON(w, 202, map[string]any{"ok": true})
	go func() {
		time.Sleep(500 * time.Millisecond)
		requestRestart()
	}()
}

// errUpdateProxyInvalid는 「프록시 형식 오류」(400)와 「설정 쓰기 실패」(500)를 구분.
var errUpdateProxyInvalid = errors.New("업데이트 프록시가 잘못됨")

// saveUpdateProxy는 업데이트 프록시를 검증해 저장. 빈 문자열=삭제해 환경 변수/설치/전역 폴백 사슬로 복귀.
func (s *Server) saveUpdateProxy(raw string) error {
	clean, err := hostd.ValidateProxy(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("%w：%v", errUpdateProxyInvalid, err)
	}
	if s == nil || s.m == nil || s.m.pg == nil {
		return errors.New("설정 저장소를 사용할 수 없습니다")
	}
	if err := s.m.pg.SetSetting(settingUpdateProxy, clean); err != nil {
		return err
	}
	// 프록시가 바뀌었으면 버전 조회/다운로드가 즉시 새 경로를 타야 하며 캐시 만료를 기다리면 안 됨.
	relCache.invalidate()
	return nil
}

// updateProxyProbe는 프록시 연결성 테스트의 가져오기 함수이며 단위 테스트가 교체 가능해 외부망을 안 때림.
var updateProxyProbe = selfupdate.FetchLatest

// updateProxyTest는 지정(또는 현재 유효한) 프록시로 GitHub Release를 실제로 한 번 조회.
//
// 고정 Release API만 접근하며 임의 URL을 안 받음 — 업데이트 경로를 검증하면서 SSRF 면이 없음.
func (s *Server) updateProxyTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Proxy string `json:"proxy"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	clean, err := hostd.ValidateProxy(strings.TrimSpace(req.Proxy))
	if err != nil {
		writeErr(w, 400, "업데이트 프록시가 잘못됨: "+err.Error())
		return
	}
	if clean == "" {
		clean = s.updateProxy() // 빈 값=현재 유효한 프록시 테스트(여전히 빈 값=직접 연결일 수 있음)
	}
	ctx, cancel := context.WithTimeout(r.Context(), releaseTimeout)
	defer cancel()
	start := time.Now()
	rel, err := updateProxyProbe(ctx, selfupdate.NewClient(clean))
	latency := time.Since(start).Milliseconds()
	if err != nil {
		writeJSON(w, 200, map[string]any{
			"ok": false, "proxy": clean, "latency_ms": latency, "error": err.Error(),
		})
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "proxy": clean, "latest": rel.TagName, "latency_ms": latency,
	})
}

// updateStream은 SSE로 업데이트 진행을 전송.
func (s *Server) updateStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, 500, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsub := updHub.subscribe()
	defer unsub()

	send := func(p updateProgress) {
		b, _ := json.Marshal(p)
		fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}
	// 현재 상태 하나를 먼저 보충해 페이지 새로고침 후 진행 중인 업그레이드를 바로 볼 수 있게.
	cur, _ := updHub.snapshot()
	send(cur)

	ctx := r.Context()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case p, ok := <-ch:
			if !ok {
				return
			}
			send(p)
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
