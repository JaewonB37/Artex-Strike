// 호스트 환경 API: 점검 + 원클릭 설치.
//
// 「원클릭 설치」 구현은 특권 도우미 pojun-hostd에 있다(hostd 패키지 참조) — 주 서비스는
// NoNewPrivileges + ProtectSystem=strict 제약으로 권한 상승이 불가해 Unix socket으로 요청을
// 넘길 수밖에 없다. 이 파일은 그 전달 계층 + 프런트엔드 계약.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/chu0119/pojun/hostd"
	"github.com/chu0119/pojun/hosttools"
	"github.com/chu0119/pojun/proxyprobe"
	"github.com/chu0119/pojun/selfupdate"
)

// 기본 socket 경로이며 hostd 유닛의 -socket과 일치. 환경 변수로 덮어쓸 수 있다.
const defaultHostdSocket = "/run/pojun/hostd.sock"

func hostdSocket() string {
	if p := strings.TrimSpace(os.Getenv("POJUN_HOSTD_SOCKET")); p != "" {
		return p
	}
	return defaultHostdSocket
}

// hostdClient는 Unix socket으로만 도우미에 접근: TCP 면이 전혀 없음.
func hostdClient() *http.Client {
	sock := hostdSocket()
	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sock)
			},
		},
	}
}

// hostdProbe는 도우미가 온라인인지 탐지해 (온라인, 원인)을 반환. 원인은 프런트엔드가 설치 불가 이유를 설명할 때 씀.
func (s *Server) hostdProbe(ctx context.Context) (bool, string) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://hostd/healthz", nil)
	if err != nil {
		return false, err.Error()
	}
	resp, err := hostdClient().Do(req)
	if err != nil {
		return false, "호스트 도우미가 실행되지 않음(pojun-hostd 미설치, 또는 현재 Docker 배포)"
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, "호스트 도우미 응답 이상: HTTP " + resp.Status
	}
	return true, ""
}

// installProxy는 「설치 프록시」 설정을 읽어 호스트 도구 설치와 프로그램 업데이트 등 유지보수 요청에 쓴다.
//
// 환경 변수 POJUN_INSTALL_PROXY는 대비: Docker 형태에는 config.json이 없고 install.sh는 compose로만
// 전달할 수 있다. DB setting이 우선(페이지에서 덮어쓰기 가능)이며 환경 변수는 setting이 없을 때만 적용.
func (s *Server) installProxy() string {
	if s.m != nil && s.m.pg != nil {
		v, _, _ := s.m.pg.GetSetting(settingInstallProxy)
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return strings.TrimSpace(os.Getenv("POJUN_INSTALL_PROXY"))
}

// maintenanceProxy는 유지보수류 외부 통신(업데이트 확인/다운로드, 호스트 도우미 업그레이드)이 탈 프록시.
//
// 「설치 프록시」 우선 — 원래 「GitHub에서 받아오기」용이다. 설정한 적 없는 옛 배치는 전역 프록시로 대체해
// 동작을 유지. 두 의미는 다르다: 전역 프록시는 **대상 트래픽**의 출발지 IP를 숨기는 용도이며
// 업데이트에 쓴 것은 역사적으로 다른 선택이 없었을 뿐.
func (s *Server) maintenanceProxy() string {
	if p := s.installProxy(); p != "" {
		return p
	}
	if s.m == nil {
		return ""
	}
	return s.m.GlobalProxy()
}

// pickUpdateProxy는 업데이트 경로(버전 조회 / 전체 패키지 다운로드 / hostd 동반 업그레이드)의 프록시를 고른다.
// 우선순위: 업데이트 전용 설정 → 환경 변수 → 설치 프록시 → 전역 프록시 → 직접 연결.
// 순수 함수라 단위 테스트 용이. source는 페이지가 「현재 적용값의 출처」를 표시할 때 씀.
func pickUpdateProxy(saved, env, install, global string) (value, source string) {
	if v := strings.TrimSpace(saved); v != "" {
		return v, "update"
	}
	if v := strings.TrimSpace(env); v != "" {
		return v, "env"
	}
	if v := strings.TrimSpace(install); v != "" {
		return v, "install"
	}
	if v := strings.TrimSpace(global); v != "" {
		return v, "global"
	}
	return "", "direct"
}

// updateProxyInfo는 (저장한 원래 값, 적용값, 출처)를 반환. 원래 값은 페이지 채우기용.
//
// 업데이트 프록시는 「버전 조회 / 패키지 다운로드 / hostd 동반 업그레이드」에만 작용 — 대상 트래픽 출구는
// 작업별 egress가 정하며 둘을 일부러 공유하지 않는다: 업데이트 프록시로 대상을 스캔하면 노드가 드러남.
func (s *Server) updateProxyInfo() (saved, effective, source string) {
	if s != nil && s.m != nil && s.m.pg != nil {
		if v, _, err := s.m.pg.GetSetting(settingUpdateProxy); err == nil {
			saved = strings.TrimSpace(v)
		}
	}
	env := strings.TrimSpace(os.Getenv("POJUN_UPDATE_PROXY"))
	install := s.installProxy()
	global := ""
	if s != nil && s.m != nil {
		global = s.m.GlobalProxy()
	}
	effective, source = pickUpdateProxy(saved, env, install, global)
	return saved, effective, source
}

// updateProxy는 업데이트 경로가 실제 쓰는 프록시(빈 값=직접 연결).
func (s *Server) updateProxy() string {
	_, effective, _ := s.updateProxyInfo()
	return effective
}

const settingHostInstallSources = "host_install_sources"

func (s *Server) hostInstallSources() (hostd.InstallSources, error) {
	var sources hostd.InstallSources
	if s.m == nil || s.m.pg == nil {
		return sources, nil
	}
	raw, ok, err := s.m.pg.GetSetting(settingHostInstallSources)
	if err != nil || !ok || raw == "" {
		return sources, err
	}
	if err := json.Unmarshal([]byte(raw), &sources); err != nil {
		return sources, err
	}
	return sources, sources.Validate()
}

func (s *Server) hostenvSaveSources(w http.ResponseWriter, r *http.Request) {
	var sources hostd.InstallSources
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&sources); err != nil {
		writeErr(w, http.StatusBadRequest, "설치 소스 설정 형식 오류")
		return
	}
	if err := sources.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.m == nil || s.m.pg == nil {
		writeErr(w, http.StatusServiceUnavailable, "설정 저장소를 사용할 수 없습니다")
		return
	}
	raw, _ := json.Marshal(sources)
	if err := s.m.pg.SetSetting(settingHostInstallSources, string(raw)); err != nil {
		writeErr(w, http.StatusInternalServerError, "설치 소스 설정 저장 실패")
		return
	}
	writeJSON(w, http.StatusOK, sources)
}

// hostenvStatus 점검 페이지의 총 입구: 도구 목록 + 원클릭 설치 지원 여부.
func (s *Server) hostenvStatus(w http.ResponseWriter, r *http.Request) {
	sources, err := s.hostInstallSources()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "설치 소스 설정 읽기 실패")
		return
	}
	info, present := s.hostdInfo(r.Context())
	ver := info.Version
	reason := ""
	if !present {
		reason = "호스트 도우미가 실행되지 않음(pojun-hostd 미설치, 또는 현재 Docker 배포)"
	}
	writeJSON(w, 200, map[string]any{
		"tools":       hosttools.Inventory(),
		"deploy_mode": deployMode(),
		"installer": map[string]any{
			"available": present,
			"reason":    reason,
			"version":   ver,
			// 옛 도우미(0.3.22 전)는 버전을 안 알리고 /self-upgrade도 없어 스스로 교체할 수 없다.
			// 운영자가 install.sh 안내를 한 번 다시 돌려야 하며, 이후에는 주 프로그램을 자동으로 따라 업그레이드.
			"upgrade_required":  present && ver == "",
			"socket":            hostdSocket(),
			"proxy":             s.installProxy(),
			"sources":           sources,
			"sources_supported": info.InstallSources,
		},
	})
}

// hostenvInstall은 도구 하나의 설치를 요청해 도우미에 전달.
func (s *Server) hostenvInstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "bad json: "+err.Error())
		return
	}
	if strings.TrimSpace(req.ID) == "" {
		writeErr(w, 400, "도구 id가 없습니다")
		return
	}
	// 화이트리스트는 주 서비스에서 먼저 한 번 막고(도우미도 다시 막음), 불필요한 프로세스 간 호출을 피함.
	tool, ok := hosttools.Lookup(req.ID)
	if !ok {
		writeErr(w, 400, "알 수 없는 도구: "+req.ID)
		return
	}
	sources, err := s.hostInstallSources()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "설치 소스 설정 읽기 실패")
		return
	}
	body, code, err := s.forwardHostInstall(r.Context(), tool, s.installProxy(), sources)
	if err != nil {
		writeErr(w, 503, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(body)
}

func (s *Server) forwardHostInstall(ctx context.Context, tool hosttools.Tool, proxy string, sources hostd.InstallSources) ([]byte, int, error) {
	path := "/jobs"
	if tool.Kind == hosttools.KindApt && sources.APT != "" || tool.Kind == hosttools.KindPip && sources.PyPI != "" {
		path = "/jobs/with-sources"
	}
	payload, _ := json.Marshal(map[string]any{
		"tool_id": tool.ID,
		"proxy":   proxy,
		"sources": sources,
	})
	body, code, err := s.hostdCall(ctx, http.MethodPost, path, payload)
	if err == nil && code == http.StatusNotFound && path == "/jobs/with-sources" {
		return []byte(`{"error":"호스트 도우미 버전이 설치 소스 옵션을 지원하지 않습니다. 도우미를 업그레이드하거나 시스템 기본 소스로 복원하세요"}`), http.StatusConflict, nil
	}
	return body, code, err
}

// hostenvInstallBatch 배치 설치 — 「원클릭 전부 설치」의 백엔드.
//
// 도우미의 작업 모델이 대기열을 원래 지원(실행 세마포어 용량 1, 이후 작업은 queued로 직렬 대기)하므로
// 여기서는 N개 단일 도구 설치를 **순서대로 전달**할 뿐: 도우미 쪽에 새 프로토콜을 더하지 않고 동시 설치를
// 하지 않음(apt 동시 실행은 잠금 충돌). 어떤 도구의 발기 실패(이미 설치/원클릭 미지원/도우미 바빠 거절)는
// 나머지에 영향 없음 — 결과에 항목별 성공/건너뜀을 담아 프런트엔드가 표시.
func (s *Server) hostenvInstallBatch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "bad json: "+err.Error())
		return
	}
	if len(req.IDs) == 0 {
		writeErr(w, 400, "도구 id 목록이 없습니다")
		return
	}
	if len(req.IDs) > 100 {
		writeErr(w, 400, "한 번에 최대 100개 도구")
		return
	}
	proxy := s.installProxy()
	sources, err := s.hostInstallSources()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "설치 소스 설정 읽기 실패")
		return
	}
	type jobOK struct {
		JobID  string `json:"job_id"`
		ToolID string `json:"tool_id"`
	}
	type skip struct {
		ToolID string `json:"tool_id"`
		Reason string `json:"reason"`
	}
	var started []jobOK
	var skipped []skip
	seen := map[string]bool{}
	for _, id := range req.IDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue // 빈 항목과 중복 항목은 조용히 건너뜀
		}
		seen[id] = true
		tool, ok := hosttools.Lookup(id)
		if !ok {
			skipped = append(skipped, skip{ToolID: id, Reason: "알 수 없는 도구"})
			continue
		}
		body, code, err := s.forwardHostInstall(r.Context(), tool, proxy, sources)
		if err != nil {
			// 도우미 전체 사용 불가: 남은 것도 실패하므로 계속 부를 필요 없음.
			writeErr(w, 503, err.Error())
			return
		}
		if code/100 != 2 {
			// 도우미의 명시 거절(이미 설치/KindManual/프록시 불법) — 원인을 기록하고 다음으로.
			skipped = append(skipped, skip{ToolID: id, Reason: strings.TrimSpace(string(body))})
			continue
		}
		var j struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(body, &j) != nil || j.ID == "" {
			skipped = append(skipped, skip{ToolID: id, Reason: "도우미 응답에 작업 id가 없습니다"})
			continue
		}
		started = append(started, jobOK{JobID: j.ID, ToolID: id})
	}
	if started == nil {
		started = []jobOK{}
	}
	if skipped == nil {
		skipped = []skip{}
	}
	// nil 슬라이스는 null(빈 배열 아님)로 직렬화되어 프런트엔드 skipped.length가 바로 터진다 —
	// 원클릭 전부 성공/전부 건너뜀이라는 가장 흔한 두 경로에서 모두 걸린다(issue 피드백
	// "can't access property \"length\", t.skipped is null").
	writeJSON(w, 200, map[string]any{
		"started": started,
		"skipped": skipped,
	})
}

// hostenvProxyCheck는 프록시가 정말 쓸 수 있는지 테스트.
//
// 사용자의 요구는 「프록시는 언제든 바꿀 수 있어야」 — 프록시는 죽으므로 바꾼 뒤 바로 확인해야 하고,
// 도구 설치 때야 연결 안 됨을 알면 안 된다. proxy를 안 주면 현재 적용 프록시를 테스트.
//
// 판정 기준은 install.sh 설치 시점과 동일(모두 proxyprobe 패키지): 양쪽이 「통함」이면 정말 같은 링크.
func (s *Server) hostenvProxyCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Proxy string `json:"proxy"`
		// UseCurrent = true면 현재 적용 프록시를 테스트(body의 proxy 무시).
		UseCurrent bool `json:"use_current"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}

	raw := strings.TrimSpace(req.Proxy)
	if req.UseCurrent || raw == "" {
		raw = s.installProxy()
	}
	raw = proxyprobe.Normalize(raw)

	clean, err := proxyprobe.Validate(raw)
	if err != nil {
		writeJSON(w, 400, map[string]any{
			"ok":    false,
			"proxy": raw,
			"error": err.Error(),
			"hint":  "형식은 http://host:port, https://host:port, socks5://host:port 또는 socks5h://host:port여야 합니다(user:pass@ 포함 가능)",
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res := proxyprobe.Probe(ctx, clean, "", "https://api.ipify.org?format=json")

	// 200에 ok:false는 「테스트했는데 안 통함」 — API 오류가 아니며 프런트엔드가 구분해야 함.
	writeJSON(w, 200, res)
}

// hostenvJob은 설치 작업 진행 조회(프런트엔드 폴링).
func (s *Server) hostenvJob(w http.ResponseWriter, r *http.Request) {
	body, code, err := s.hostdCall(r.Context(), http.MethodGet, "/jobs/"+r.PathValue("id"), nil)
	if err != nil {
		writeErr(w, 503, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(body)
}

// hostenvCancel 설치 작업 취소.
func (s *Server) hostenvCancel(w http.ResponseWriter, r *http.Request) {
	body, code, err := s.hostdCall(r.Context(), http.MethodPost, "/jobs/"+r.PathValue("id")+"/cancel", nil)
	if err != nil {
		writeErr(w, 503, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(body)
}

// hostdCall은 요청 하나를 도우미에 전달하고 상태 코드와 응답 body를 그대로 돌려줌.
func (s *Server) hostdCall(ctx context.Context, method, path string, payload []byte) ([]byte, int, error) {
	var bodyReader io.Reader
	if payload != nil {
		bodyReader = bytes.NewReader(payload)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://hostd"+path, bodyReader)
	if err != nil {
		return nil, 0, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hostdClient().Do(req)
	if err != nil {
		return nil, 0, errConnectHostd(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return body, resp.StatusCode, nil
}

type hostdUnavailable struct{ msg string }

func (e hostdUnavailable) Error() string { return e.msg }

func errConnectHostd(err error) error {
	return hostdUnavailable{"호스트 도우미를 사용할 수 없음(pojun-hostd 미설치, 또는 현재 Docker 배포): " + err.Error()}
}

// hostdVersion은 도우미 버전을 조회.
//
// present=false는 도우미가 없음(Docker 배치 / 미설치 / 미기동).
// version=""이고 present=true는 도우미가 응답하지만 버전 보고 능력이 없음 — `/version`은
// 0.3.22에서야 추가됐으므로 이 도우미는 반드시 0.3.22보다 이전이고 **/self-upgrade도 없어**
// 스스로 교체할 수 없으며 운영자가 install.sh 안내를 다시 돌려야 한다.
func (s *Server) hostdVersion(ctx context.Context) (version string, present bool) {
	info, present := s.hostdInfo(ctx)
	return info.Version, present
}

type hostdInfo struct {
	Version        string `json:"version"`
	InstallSources bool   `json:"install_sources"`
}

func (s *Server) hostdInfo(ctx context.Context) (hostdInfo, bool) {
	if body, code, err := s.hostdCall(ctx, http.MethodGet, "/version", nil); err == nil && code == http.StatusOK {
		var info hostdInfo
		if json.Unmarshal(body, &info) == nil {
			info.Version = strings.TrimSpace(info.Version)
			if info.Version != "" || info.InstallSources {
				return info, true
			}
		}
	}
	// /healthz로 대체: 옛 버전에는 있고 /version은 없음. 응답하면 도우미가 있다는 뜻.
	_, code, err := s.hostdCall(ctx, http.MethodGet, "/healthz", nil)
	return hostdInfo{}, err == nil && code == http.StatusOK
}

// StartHostdReconcile은 백그라운드에서 도우미 버전을 주 프로그램 버전에 맞춘다.
//
// 필요한 이유: 도우미 pojun-hostd는 root 소유의 /usr/local/bin에 설치되고 주 서비스는
// ProtectSystem=strict 제약으로 쓸 수 없어 **도우미 업그레이드는 도우미만 할 수 있다**.
// 주 프로그램은 자기 업그레이드 후 재시작하며, 여기서 버전이 뒤처진 것을 발견하면 도우미에게 스스로
// 교체하라고 알린다. 도우미는 공식 Release에서 직접 받아 SHA256SUMS로 검증하며, 주 프로그램이 영향을 줄
// 수 있는 것은 「배포된 어느 버전을 설치할지」뿐.
func (s *Server) StartHostdReconcile() {
	s.goBackground(func() {
		// 주 서비스와 도우미가 모두 안정된 뒤에. 기동과 자원을 다투지 않게.
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(45 * time.Second):
		}
		// 약한 망에서 도우미 자기 교체는 이어받기를 여러 번 거칠 수 있어 10×30s로 완화(#104).
		for attempt := 1; attempt <= 10; attempt++ {
			if s.reconcileHostdOnce() {
				return
			}
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
		}
		log.Printf("[hostd] 버전 정렬 재시도 포기(도우미가 계속 도달 불가)")
	})
}

// reconcileHostdOnce는 버전 맞춤을 한 번 수행. true면 재시도 불필요.
func (s *Server) reconcileHostdOnce() bool {
	want := strings.TrimSpace(BuildVersion)
	// dev / git describe 빌드(접미 있음)는 맞춤에 참여하지 않음. 개발판이 정식 도우미를 덮지 않게.
	if _, ok := selfupdate.CompareVersions(want, want); !ok {
		return true
	}
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()

	got, present := s.hostdVersion(ctx)
	if !present {
		return false // 도우미가 아직 안 뜸, 나중에 재시도
	}
	if got == want {
		return true
	}
	if got == "" {
		// 옛 도우미는 버전을 안 알리고 /self-upgrade도 없어 — 스스로 교체할 수 없다.
		// 일회성 안내 창: install.sh를 다시 돌려 자기 교체 능력이 있는 새 도우미로 바꾸면,
		// 이후 릴리스마다 자동으로 따라온다.
		log.Printf("[hostd] 도우미 버전이 너무 오래됨(버전 보고와 자체 교체 미지원), install.sh를 한 번 다시 실행해 부트스트랩을 완료하세요")
		return true
	}
	// 감사 B9: 도우미 버전이 주 프로그램보다 높으면 자동 강등하지 않음 — 주 프로그램을 수동 롤백하면
	// 맞춤 루프가 도우미까지 옛 버전으로 끌어내려 이미 알려진 수정을 조용히 되돌린다. hostd도 강등 요청을 거부.
	if cmp, comparable := selfupdate.CompareVersions(got, want); comparable && cmp > 0 {
		log.Printf("[hostd] 도우미 버전 %s이(가) 메인 프로그램 %s보다 높아 자동 다운그레이드를 건너뜀(정렬하려면 install.sh 재실행)", got, want)
		return true
	}
	log.Printf("[hostd] 버전 불일치(도우미 %s / 메인 프로그램 %s), 도우미에 자체 교체 요청", got, want)

	payload, _ := json.Marshal(map[string]any{
		"tag": want,
		// hostd 동반 업그레이드는 같은 GitHub Release를 받으므로 주 프로그램 업데이트와 업데이트 경로
		// 프록시(update_proxy/POJUN_UPDATE_PROXY 포함)를 공유하며, 설치 프록시가 아님.
		"proxy": s.updateProxy(),
		// 미러 접두는 주 프로그램 업데이트와 같은 목록 공유(hostd 쪽은 https 형태만 거르며,
		// 내용은 여전히 공식 SHA256SUMS가 대비).
		"mirrors": s.updateMirrors(),
	})
	body, code, err := s.hostdCall(ctx, http.MethodPost, "/self-upgrade", payload)
	if err != nil {
		log.Printf("[hostd] 자체 교체 요청 실패: %v", err)
		return false
	}
	if code/100 != 2 {
		log.Printf("[hostd] 자체 교체 요청 거부됨(HTTP %d): %s", code, strings.TrimSpace(string(body)))
		return true // 거절됨(버전 번호 불법 / 이미 업그레이드 중), 재시도 무의미
	}
	log.Printf("[hostd] %s(으)로 교체 요청함, 도우미가 스스로 재시작함", want)
	return true
}
