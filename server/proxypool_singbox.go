package server

// 프록시 풀 → sing-box 코어 API: 상태, 설치, 시작, 지연 측정, 중지.
//
// 프런트엔드는 sing-box JSON 또는 Clash YAML 구독을 /api/proxypool/singbox/start에
// POST할 수 있다. 서버는 sing-box를 시작하고 로컬 mixed 포트를 일반 HTTP 상위로
// 프록시 풀에 추가한다. 중지하면 이 코어의 항목("singbox-local")만 제거한다.

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/JaewonB37/Artex-Strike/singbox"
	"github.com/JaewonB37/Artex-Strike/traffic"
)

const settingProxySingboxPath = "proxypool_singbox_path"
const settingSingboxMirrors = "proxypool_singbox_mirrors"

func (s *Server) proxyPoolSingboxStatus(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.singbox == nil {
		writeErr(w, 503, "sing-box 관리자가 초기화되지 않았습니다")
		return
	}
	st := s.m.singbox.Status()
	configured := settingOr(s.m.pg, settingProxySingboxPath, "")
	if configured != "" {
		if info, err := os.Stat(configured); err == nil && info.Mode().IsRegular() {
			st.Installed = true
			st.Binary = configured
		}
	}
	writeJSON(w, 200, map[string]any{
		"ok":     true,
		"status": st,
		"path":   configured,
	})
}

func (s *Server) proxyPoolSingboxConfig(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.singbox == nil {
		writeErr(w, 503, "sing-box 관리자가 초기화되지 않았습니다")
		return
	}
	st := s.m.singbox.Status()
	if strings.TrimSpace(st.ConfigPath) == "" {
		writeErr(w, 404, "아직 사용 가능한 sing-box 설정이 없습니다")
		return
	}
	raw, err := os.ReadFile(st.ConfigPath)
	if err != nil {
		writeErr(w, 404, "현재 sing-box 설정 읽기 실패: "+err.Error())
		return
	}
	nodes, groups, err := singbox.DescribeConfig(raw)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	groupNames := make([]string, 0, len(groups))
	for _, g := range groups {
		groupNames = append(groupNames, g.Name)
	}
	// 구독 조회 응답과 같은 형식(프런트엔드 ProxyPoolSubscription). clash_yaml은 시작 요청에 그대로 되돌아온다.
	writeJSON(w, 200, map[string]any{
		"format":       "singbox",
		"supported":    []string{},
		"text":         "",
		"unsupported":  0,
		"invalid":      0,
		"clash_yaml":   string(raw),
		"proxies":      len(nodes),
		"nodes":        nodes,
		"proxy_groups": len(groups),
		"groups":       groups,
		"group_names":  groupNames,
		"note":         "마지막으로 성공적으로 시작한 sing-box 설정입니다",
	})
}

func (s *Server) proxyPoolSingboxInstall(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.singbox == nil {
		writeErr(w, 503, "sing-box 관리자가 초기화되지 않았습니다")
		return
	}
	var req struct {
		Proxy  string `json:"proxy"`
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
		Path   string `json:"path"`
		Source string `json:"source"`
	}
	_ = decode(r, &req)
	proxy := strings.TrimSpace(req.Proxy)
	if proxy == "" {
		proxy = settingOr(s.m.pg, settingGlobalProxy, "")
	}
	var res singbox.InstallResult
	var err error
	installCtx, cancelInstall := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Minute)
	defer cancelInstall()
	switch {
	case strings.TrimSpace(req.Path) != "":
		res, err = s.m.singbox.InstallFromFile(req.Path)
	case strings.TrimSpace(req.URL) != "":
		res, err = s.m.singbox.InstallFromURL(installCtx, req.URL, req.SHA256, proxy)
	default:
		mirrors := singbox.ParseMirrors(settingOr(s.m.pg, settingSingboxMirrors, strings.Join(singbox.DefaultMirrors, ",")))
		res, err = s.m.singbox.Install(installCtx, proxy, mirrors)
	}
	if err != nil {
		writeErr(w, 502, "sing-box 설치 실패: "+err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "install": res})
}

func (s *Server) proxyPoolSingboxStart(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.singbox == nil {
		writeErr(w, 503, "sing-box 관리자가 초기화되지 않았습니다")
		return
	}
	var req struct {
		Config   string   `json:"config"`
		YAML     string   `json:"yaml"`
		URL      string   `json:"url"`
		Port     int      `json:"port"`
		Binary   string   `json:"binary"`
		Outbound string   `json:"outbound"`
		Mode     string   `json:"mode"`
		Nodes    []string `json:"nodes"`
		Use      *bool    `json:"use"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, "요청 형식 오류")
		return
	}
	cfgText := strings.TrimSpace(req.Config)
	if cfgText == "" {
		cfgText = strings.TrimSpace(req.YAML)
	}
	if cfgText == "" && strings.TrimSpace(req.URL) != "" {
		body, _, err := fetchSubscriptionBody(r.Context(), req.URL)
		if err != nil {
			writeErr(w, 502, err.Error())
			return
		}
		cfgText = string(body)
	}
	if cfgText == "" {
		writeErr(w, 400, "config(sing-box JSON), yaml 또는 url 중 최소 하나를 제공하세요")
		return
	}
	binary := strings.TrimSpace(req.Binary)
	if binary == "" {
		binary = settingOr(s.m.pg, settingProxySingboxPath, "")
	}
	const loopMsg = "sing-box 포트가 기록 프록시와 같아 접속을 거부함(루프가 생김); 다른 포트로 바꾼 뒤 다시 시도하세요"
	if req.Port > 0 && s.proxyLoopsToRecorder(fmt.Sprintf("http://127.0.0.1:%d", req.Port)) {
		writeErr(w, http.StatusConflict, loopMsg)
		return
	}
	st, err := s.m.singbox.Start(r.Context(), cfgText, binary, req.Port, singbox.StartOptions{
		Preferred: req.Outbound,
		Mode:      req.Mode,
		Nodes:     req.Nodes,
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}

	use := true
	if req.Use != nil {
		use = *req.Use
	}
	proxyURL := fmt.Sprintf("http://127.0.0.1:%d", st.Port)
	if s.proxyLoopsToRecorder(proxyURL) {
		_ = s.m.singbox.Stop()
		writeErr(w, http.StatusConflict, loopMsg)
		return
	}
	added := false
	if use && st.Port > 0 {
		ps := s.loadProxyPool()
		if ps.Entries == nil {
			ps.Entries = []traffic.PoolEntry{}
		}
		found := false
		for i := range ps.Entries {
			if ps.Entries[i].Name == "singbox-local" || ps.Entries[i].URL == proxyURL {
				ps.Entries[i].URL = proxyURL
				ps.Entries[i].Name = "singbox-local"
				ps.Entries[i].Enabled = true
				found = true
				added = true
				break
			}
		}
		if !found {
			ps.Entries = append(ps.Entries, traffic.PoolEntry{URL: proxyURL, Name: "singbox-local", Enabled: true, Weight: 1})
			added = true
		}
		ps.Enabled = true
		if err := s.applyProxyPool(*ps); err != nil {
			writeErr(w, 500, "sing-box가 시작되었으나 프록시 풀 쓰기 실패: "+err.Error())
			return
		}
		if err := s.saveProxyPool(*ps); err != nil {
			writeErr(w, 500, "sing-box가 시작되었으나 프록시 풀 저장 실패: "+err.Error())
			return
		}
		if s.m.traffic != nil {
			s.m.traffic.ProxyPoolClearBreak(proxyURL)
			s.m.persistProxyBreaks()
		}
	}
	writeJSON(w, 200, map[string]any{
		"ok":     true,
		"status": st,
		"proxy":  proxyURL,
		"added":  added,
		"note":   "sing-box가 시작됨; 출구 탐지가 실패하면 노드/설정이 사용 가능한지 확인하세요",
	})
}

func (s *Server) proxyPoolSingboxDelays(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.singbox == nil {
		writeErr(w, 503, "sing-box 관리자가 초기화되지 않았습니다")
		return
	}
	var req struct {
		Names      []string `json:"names"`
		Target     string   `json:"target"`
		TimeoutSec int      `json:"timeout_seconds"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, "요청 형식 오류")
		return
	}
	if len(req.Names) > singbox.MaxDelayNodes {
		writeErr(w, 400, fmt.Sprintf("한 번에 최대 %d개 노드 속도 측정(현재 %d), 범위를 좁히세요", singbox.MaxDelayNodes, len(req.Names)))
		return
	}
	timeout := singbox.NormalizeDelayTimeout(time.Duration(req.TimeoutSec) * time.Second)
	budget := 10 * time.Minute
	if n := len(req.Names); n > 0 {
		rounds := (n + singbox.DelayConcurrency - 1) / singbox.DelayConcurrency
		budget = time.Duration(rounds)*(timeout+3*time.Second) + 30*time.Second
		if budget > 10*time.Minute {
			budget = 10 * time.Minute
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget)
	defer cancel()
	results, err := s.m.singbox.Delay(ctx, req.Names, req.Target, timeout)
	if err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"target":  req.Target,
		"results": results,
	})
}

func (s *Server) proxyPoolSingboxStop(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.singbox == nil {
		writeErr(w, 503, "sing-box 관리자가 초기화되지 않았습니다")
		return
	}
	st := s.m.singbox.Status()
	if err := s.m.singbox.Stop(); err != nil {
		writeErr(w, 500, "sing-box 중지 실패: "+err.Error())
		return
	}
	removed := 0
	ps := s.loadProxyPool()
	proxyURL := ""
	if st.Port > 0 {
		proxyURL = fmt.Sprintf("http://127.0.0.1:%d", st.Port)
	}
	kept := ps.Entries[:0]
	for _, e := range ps.Entries {
		if e.Name == "singbox-local" || (proxyURL != "" && e.URL == proxyURL) {
			removed++
			continue
		}
		kept = append(kept, e)
	}
	if removed > 0 {
		ps.Entries = kept
		if err := s.applyProxyPool(*ps); err != nil {
			writeErr(w, 500, "sing-box가 중지되었으나 프록시 풀 핫 업데이트 실패: "+err.Error())
			return
		}
		if err := s.saveProxyPool(*ps); err != nil {
			writeErr(w, 500, "sing-box가 중지되었으나 프록시 풀 저장 실패: "+err.Error())
			return
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true, "removed": removed})
}
