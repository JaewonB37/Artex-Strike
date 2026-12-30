// 취약점 인텔 API: 상태와 설정, 수동 동기화, 연결성 진단.
//
// 상태 페이지는 원래 순수 읽기 전용: 건수와 「정상/오류」 badge 둘만 보이고 실패 원인은
// badge의 title에 숨어 설정 입구도 수동 재시도도 없었다. 여기서 「설정·테스트·수리」가 가능하게
// 보완 — 설정은 settings에서 읽고 쓰며 동기화와 템플릿 갱신은 같은 pass 공유(상호 배제), 연결성
// 진단은 현재 프록시로 소스마다 탐지해 실행 가능한 수리 제안을 반환.
package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	pgdb "github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/traffic"
	"github.com/chu0119/pojun/vulnintel"
)

// 인텔 설정(대외 마스킹: key/token은 set 불리언과 끝자리만).
type vulnintelConfigDTO struct {
	Enabled        bool   `json:"enabled"`
	NvdAPIKey      string `json:"nvd_api_key"` // 쓰기용. 읽을 때는 마스크
	NvdKeySet      bool   `json:"nvd_key_set"`
	GitHubToken    string `json:"github_token"` // 쓰기용. 읽을 때는 마스크
	GitHubSet      bool   `json:"github_token_set"`
	Proxy          string `json:"proxy"`
	PocEnabled     bool   `json:"poc_enabled"`
	// EPSSEnabled는 FIRST EPSS 일일 점수 동기화를 제어(기본 끔).
	EPSSEnabled    bool   `json:"epss_enabled"`
	BackfillDays   int    `json:"backfill_days"`
	MaxRuntimeMin  int    `json:"max_runtime_minutes"`
	MaintenanceURL string `json:"maintenance_proxy"` // 읽기 전용 회신: 「유지보수 프록시를 따름」일 때의 대비 값
}

func (s *Server) vulnintelConfigForWrite() vulnintelConfigDTO {
	pg := s.m.pg
	return vulnintelConfigDTO{
		Enabled:        pg.GetBool(settingVulnIntelOn, true),
		NvdAPIKey:      strings.TrimSpace(settingString(pg, settingNvdApiKey)),
		GitHubToken:    strings.TrimSpace(settingString(pg, settingVulnIntelGitHubToken)),
		Proxy:          strings.TrimSpace(settingString(pg, settingVulnIntelProxy)),
		PocEnabled:     pg.GetBool(settingVulnIntelPocEnabled, true),
		EPSSEnabled:    pg.GetBool(settingVulnIntelEPSSEnabled, true),
		BackfillDays:   intSetting(pg, settingVulnIntelBackfillDays, 0),
		MaxRuntimeMin:  intSetting(pg, settingVulnIntelMaxRuntimeMin, defaultVulnIntelMaxRuntimeMin),
		MaintenanceURL: s.m.maintenanceProxy(),
	}
}

// vulnintelStatus는 상태를 읽음. store의 sources/counts를 그대로 반환하는 것 외에 추가로:
// 마스킹 설정, 소스별 오류의 사람 말 제안, 실행 중 상태, nuclei 템플릿 트리 현황을 보충.
func (s *Server) vulnintelStatus(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	m := s.m
	if m == nil || m.vulnintel == nil {
		writeErr(w, 503, "취약점 인텔리전스 저장소가 초기화되지 않았습니다")
		return
	}
	st := m.vulnintel.StatusSnapshot(r.Context())
	st["enabled"] = pg.GetBool(settingVulnIntelOn, true)
	st["nuclei_templates_dir"] = m.nucleiDir

	// 소스마다 오류 진단 보충, last_error 전문은 그대로 유지(프런트에서 펼칠 수 있음).
	if raw, ok := st["sources"].([]vulnintel.SyncState); ok {
		rows := make([]map[string]any, 0, len(raw))
		for _, src := range raw {
			rows = append(rows, map[string]any{
				"source":       src.Source,
				"last_sync_at": src.LastSyncAt,
				"cursor":       src.Cursor,
				"total_synced": src.TotalSynced,
				"last_error":   src.LastError,
				"enabled":      src.Enabled,
				"error_hint":   vulnIntelErrorHint(src.LastError),
				"ok":           src.LastError == "" && src.LastSyncAt != nil,
			})
		}
		st["sources"] = rows
	}

	cfg := s.vulnintelConfigForWrite()
	// 읽기 경로는 마스크만 돌려주며 평문은 응답 본문에 절대 안 들어감.
	cfg.NvdAPIKey = maskSecret(cfg.NvdAPIKey)
	cfg.GitHubToken = maskSecret(cfg.GitHubToken)
	cfg.NvdKeySet = settingString(pg, settingNvdApiKey) != ""
	cfg.GitHubSet = settingString(pg, settingVulnIntelGitHubToken) != ""
	st["config"] = cfg
	running, startedAt := m.VulnIntelSyncState()
	st["sync_running"] = running
	st["sync_started_at"] = startedAt
	st["sync_phase"] = m.SyncPhase()
	st["next_tick_hint"] = "정시 동기화는 6시간마다 한 라운드(시작 후 약 90초에 첫 라운드 실행)"
	st["nuclei"] = nucleiTemplatesStatus(m.nucleiDir)
	writeJSON(w, 200, st)
}

// maskSecret은 자격 증명을 가림: 빈 문자열은 그대로(UI "미설정"), 값이 있으면 길이와 끝부분만.
func maskSecret(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if len(v) <= 4 {
		return "****"
	}
	return "••••••••" + v[len(v)-4:]
}

// nucleiTemplateStats reports the local template tree at a glance: 클론 여부,
// yaml 템플릿 수, 최근 git 갱신 시각. 사용자가 "템플릿 사용 불가"가 못 받은 것인지
// 받았지만 낡은 것인지 판단.
type nucleiTemplatesDTO struct {
	Dir       string `json:"dir"`
	Exists    bool   `json:"exists"`
	IsGit     bool   `json:"is_git"`
	Templates int    `json:"templates"`
	UpdatedAt string `json:"updated_at,omitempty"`
	Hint      string `json:"hint"`
}

func nucleiTemplatesStatus(dir string) nucleiTemplatesDTO {
	out := nucleiTemplatesDTO{Dir: dir}
	if dir == "" {
		out.Hint = "템플릿 디렉터리가 설정되지 않음"
		return out
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		out.Hint = "템플릿 트리가 아직 클론되지 않음: 위의 「지금 동기화」를 눌러 가져오세요(실패 시 동기화 로그의 프록시 문제를 확인)"
		return out
	}
	out.Exists = true
	_, err = os.Stat(filepath.Join(dir, ".git"))
	out.IsGit = err == nil
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".yaml") {
			out.Templates++
		}
		return nil
	})
	if out.IsGit {
		if fi, err := os.Stat(filepath.Join(dir, ".git", "FETCH_HEAD")); err == nil {
			out.UpdatedAt = fi.ModTime().Format(time.RFC3339)
		} else if fi, err := os.Stat(filepath.Join(dir, ".git", "index")); err == nil {
			out.UpdatedAt = fi.ModTime().Format(time.RFC3339)
		}
	}
	if out.Templates == 0 {
		out.Hint = "디렉터리는 있으나 yaml 템플릿이 없음 — 클론이 완료되지 않았거나 중단됨, 이 디렉터리를 삭제한 뒤 「지금 동기화」를 다시 누르세요"
	} else {
		out.Hint = fmt.Sprintf("준비 완료: 템플릿 %d개", out.Templates)
	}
	return out
}

// vulnintelSaveConfig는 설정 저장. key/token에 빈 문자열을 보내면 "유지", "-"는 삭제.
func (s *Server) vulnintelSaveConfig(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		Enabled       *bool   `json:"enabled"`
		NvdAPIKey     *string `json:"nvd_api_key"`
		GitHubToken   *string `json:"github_token"`
		Proxy         *string `json:"proxy"`
		PocEnabled    *bool   `json:"poc_enabled"`
		EPSSEnabled   *bool   `json:"epss_enabled"`
		BackfillDays  *int    `json:"backfill_days"`
		MaxRuntimeMin *int    `json:"max_runtime_minutes"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if req.Enabled != nil {
		if err := pg.SetBool(settingVulnIntelOn, *req.Enabled); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	// 자격 증명: 필드 생략 = 유지. "-" = 삭제. 그 외 = 덮어쓰기.
	setSecret := func(key string, val *string) error {
		if val == nil {
			return nil
		}
		v := strings.TrimSpace(*val)
		if v == "-" {
			return pg.SetSetting(key, "")
		}
		if v == "" {
			return nil // 비움 = 현재 값 유지. 프런트가 입력란을 비워 자격 증명을 잃지 않게
		}
		return pg.SetSetting(key, v)
	}
	if err := setSecret(settingNvdApiKey, req.NvdAPIKey); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := setSecret(settingVulnIntelGitHubToken, req.GitHubToken); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if req.Proxy != nil {
		p := strings.TrimSpace(*req.Proxy)
		if p != "" {
			if _, err := traffic.ValidateProxyURL(p); err != nil {
				writeErr(w, 400, err.Error())
				return
			}
		}
		if err := pg.SetSetting(settingVulnIntelProxy, p); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.PocEnabled != nil {
		if err := pg.SetBool(settingVulnIntelPocEnabled, *req.PocEnabled); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.EPSSEnabled != nil {
		if err := pg.SetBool(settingVulnIntelEPSSEnabled, *req.EPSSEnabled); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.BackfillDays != nil {
		d := *req.BackfillDays
		if d < 0 {
			d = 0
		}
		if err := pg.SetSetting(settingVulnIntelBackfillDays, fmt.Sprintf("%d", d)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.MaxRuntimeMin != nil {
		mn := *req.MaxRuntimeMin
		if mn < 5 {
			mn = 5
		}
		if err := pg.SetSetting(settingVulnIntelMaxRuntimeMin, fmt.Sprintf("%d", mn)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// vulnintelSyncNow는 동기화 한 라운드를 수동 발동(자산 연동과 템플릿 트리 포함).
func (s *Server) vulnintelSyncNow(w http.ResponseWriter, r *http.Request) {
	if pg := s.pg(w); pg == nil {
		return
	}
	if !s.m.SyncVulnIntelNow() {
		writeErr(w, 409, "이미 진행 중인 동기화 라운드가 있습니다(「중단」을 누른 뒤 다시 시작 가능)")
		return
	}
	writeJSON(w, 200, map[string]any{"accepted": true})
}

// vulnintelSyncCancel은 현재 동기화 라운드를 중단(v0.3.96: 그 전에는 한 라운드가 최장 45분이고 중단 불가라
// 걸리면 사용자는 기다리기만 했다). 협조식 취소: ctx가 NVD/GHSA 요청과 nuclei git 자식 프로세스를 관통.
func (s *Server) vulnintelSyncCancel(w http.ResponseWriter, r *http.Request) {
	if pg := s.pg(w); pg == nil {
		return
	}
	if !s.m.CancelVulnIntelSync() {
		writeErr(w, 409, "현재 실행 중인 동기화 라운드가 없습니다")
		return
	}
	writeJSON(w, 200, map[string]any{"cancelling": true})
}

// --- 연결성 진단 ---

type probeResult struct {
	Source    string `json:"source"`
	Target    string `json:"target"`
	OK        bool   `json:"ok"`
	Status    int    `json:"status"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
	Hint      string `json:"hint,omitempty"`
	ProxyUsed string `json:"proxy_used,omitempty"`
}

// vulnintelProbe는 소스마다 실제로 한 번 탐지해 "소스가 죽었는지, 프록시가 죽었는지, 네트워크가 안 되는지" 답함.
// 항목당 10s 타임아웃이며 전체가 느린 소스에 끌려 죽지 않음.
func (s *Server) vulnintelProbe(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		Proxy *string `json:"proxy"`
	}
	_ = decode(r, &req)
	proxy := s.m.vulnIntelProxy()
	if req.Proxy != nil && strings.TrimSpace(*req.Proxy) != "" {
		proxy = strings.TrimSpace(*req.Proxy)
	}
	client, err := vulnintel.NewNvdClient("", proxy)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	ghToken := ""
	if v, ok, _ := pg.GetSetting("vulnintel_github_token"); ok {
		ghToken = strings.TrimSpace(v)
	}
	// 하트비트는 전체 feed보다 훨씬 빠름. 연결만 되면 되고 전체 다운로드 불필요.
	checks := []struct {
		source string
		target string
		dbSrc  string
		token  string
	}{
		{"nvd", "https://services.nvd.nist.gov/rest/json/cves/2.0?resultsPerPage=1", "nvd", ""},
		{"kev", "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json", "kev", ""},
		{"github", "https://api.github.com/rate_limit", "poc", ghToken},
		// GHSA의 실제 엔드포인트: advisories API는 익명 읽기 가능. api.github.com 루트 경로가 아닌
		// 이것을 탐지 — 루트가 된다고 advisory를 가져올 수 있다는 뜻은 아님.
		{"ghsa", "https://api.github.com/advisories?per_page=1", "ghsa", ghToken},
		// EPSS 일일 점수(gz, 약 2.8MB): probeURL은 앞 4KB만 읽고 끊으며 전체 다운로드 안 함.
		// 이를 탐지하는 것은 「EPSS를 켰는데 동기화 실패」가 네트워크 문제인지 소스 문제인지 구분하기 위해.
		{"epss", defaultEPSSProbeURL, "epss", ""},
		// 템플릿 트리: 로컬에서 fetch를 바로 한 번 재 보는 것이 단순 ls-remote보다 실제 갱신 경로에 가깝다.
		{"nuclei_templates", "https://github.com/projectdiscovery/nuclei-templates.git/info/refs?service=git-upload-pack", "nuclei_templates", ""},
		// KISA KNVD (KVE 및 국내 벤더 CVE 공개 피드)
		{"knvd", "https://knvd.krcert.or.kr/rss/security/info", "knvd", ""},
	}
	results := make([]probeResult, len(checks))
	var wg sync.WaitGroup
	for i, c := range checks {
		wg.Add(1)
		go func(idx int, chk struct {
			source string
			target string
			dbSrc  string
			token  string
		}) {
			defer wg.Done()
			res := probeURL(r.Context(), client.HTTP, chk.source, chk.target, proxy, chk.token)
			results[idx] = res
			if res.OK && chk.dbSrc != "" {
				// 연결성 정상 확인 시 이전 일시 오류(last_error)가 상태표에 계속 남아 오해시키지 않도록 정리.
				_, _ = pg.ExecContext(r.Context(), `UPDATE vuln_sync_state SET last_error='' WHERE source=$1 AND last_error <> ''`, chk.dbSrc)
			}
		}(i, c)
	}
	wg.Wait()

	writeJSON(w, 200, map[string]any{
		"proxy":     proxy,
		"effective": proxy == "",
		"results":   results,
	})
}

// defaultEPSSProbeURL은 EPSS 일일 점수 주소의 탐지 사본(생존 확인은 앞 4KB만 읽음).
// vulnintel 패키지 내장 기본값과 일치 유지. server에 해석 구현을 노출하지 않으려 독립 상수.
const defaultEPSSProbeURL = "https://epss.empiricalsecurity.com/epss_scores-current.csv.gz"

func probeURL(ctx context.Context, hc *http.Client, source, target, proxy, token string) probeResult {
	res := probeResult{Source: source, Target: target, ProxyUsed: proxy}
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	var resp *http.Response
	var err error
	start := time.Now()
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				break
			case <-time.After(time.Second):
			}
		}
		qctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		req, rerr := http.NewRequestWithContext(qctx, http.MethodGet, target, nil)
		if rerr != nil {
			cancel()
			res.Error = rerr.Error()
			res.Hint = vulnIntelErrorHint(res.Error)
			return res
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err = hc.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			cancel()
			break
		}
		cancel()
	}
	res.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		res.Error = err.Error()
		res.Hint = vulnIntelErrorHint(res.Error)
		return res
	}
	res.Status = resp.StatusCode
	res.OK = resp.StatusCode >= 200 && resp.StatusCode < 300
	if !res.OK {
		res.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	res.Hint = vulnIntelErrorHint(res.Error)
	return res
}

// vulnIntelErrorHint는 하위 오류를 「따라 고칠 수 있는」 제안으로 번역.
// 동기화 실패가 페이지에서 갖는 유일한 설명 입구이므로 장황해도 다음 동작을 줘야 함.
func vulnIntelErrorHint(err string) string {
	e := strings.ToLower(err)
	switch {
	case err == "":
		return ""
	case strings.Contains(e, "proxyconnect") || strings.Contains(e, "socks") ||
		strings.Contains(e, "proxy is unreachable"):
		return "프록시에 연결할 수 없음: 프록시 주소/포트가 사용 가능한지 확인하거나, 「동기화 프록시」를 비워 시스템 설정의 설치 프록시를 쓰도록 바꾸세요."
	case strings.Contains(e, "no such host") || strings.Contains(e, "dial tcp: lookup"):
		return "DNS 해석 실패: 직접 연결로 해당 도메인을 해석하지 못함(cisa.gov / github.com에서 흔함). 외부로 나갈 수 있는 프록시를 하나 입력하면 됩니다."
	case strings.Contains(e, "context deadline") || strings.Contains(e, "client.timeout"):
		return "요청 타임아웃: 네트워크가 느리거나 프록시 노드를 사용할 수 없음. 다른 프록시로 바꾸거나 「단일 라운드 상한」을 늘려 재시도에 더 많은 시간을 주세요."
	case strings.Contains(e, "status 401"):
		return "401 미인증: API Key / Token이 무효이거나 만료됨, 새로 입력하세요."
	case strings.Contains(e, "status 403"):
		return "403 거부됨: 대부분 데이터 소스 속도 제한에 걸린 경우(NVD 익명은 30초당 5회만). NVD API Key를 입력하거나 프록시를 바꾸세요."
	case strings.Contains(e, "status 404"):
		return "404: 데이터 소스 경로가 바뀌었거나 프록시가 차단 페이지를 반환함. 위의 「연결성 테스트」를 눌러 어느 단계인지 확인하세요."
	case strings.Contains(e, "429") || strings.Contains(e, "rate limit"):
		return "속도 제한됨: 잠시 후 자동 재시도(커서는 이어 실행됨), 또는 NVD API Key / GitHub Token을 설정해 할당량을 높이세요."
	case strings.Contains(e, "x509") || strings.Contains(e, "tls"):
		return "TLS 인증서 검증 실패: 대개 프록시가 MITM을 한 경우입니다. CA가 있는 기록 프록시를 쓰거나 일반 http 프록시로 바꾸세요."
	case strings.Contains(e, "i/o timeout"):
		return "연결 타임아웃: 프록시를 바꾸거나 잠시 후 다시 시도하세요."
	default:
		return "전체 오류를 보세요; 먼저 「연결성 테스트」를 눌러 네트워크/프록시 문제인지 데이터 소스 문제인지 구분하세요."
	}
}

// egressHint / egressPortMap은 콜백 설정을 읽음(settings. 읽기 실패는 빈 문자열).
func egressHint(pg *pgdb.DB) string {
	v, _, _ := pg.GetSetting("egress_hint")
	return strings.TrimSpace(v)
}

func egressPortMap(pg *pgdb.DB) string {
	v, _, _ := pg.GetSetting("egress_port_map")
	return strings.TrimSpace(v)
}
