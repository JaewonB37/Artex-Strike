package server

// 로컬 Clash / sing-box 포트 탐지.
//
// 배경: 사용자가 구독을 가져온 뒤 가장 흔한 실제 용법은 「구독의 노드를 전부 프록시 풀에 넣기」가 아니라
// 「로컬에서 Clash가 이미 돌고 있으니 플랫폼이 그 mixed-port를 재사용」이다.
// 옛 구현은 사용자가 직접 적은 프록시 URL만 받아, 풀에 죽은 항목(127.0.0.1:12500 등)이 있으면
// 페이지에 usable=0이 뜨고 정작 쓸 수 있는 127.0.0.1:7897은 자동 발견되지 않았다.
//
// 여기서 하는 일은 셋:
//  1. 흔한 mixed-port(7890/7891/7897/1080/…)를 스캔하고 프록시 경유 실제 요청으로 생존 확인;
//  2. global_proxy가 루프백 주소면 후보에 포함;
//  3. 시작 때 풀이 비었거나 전부 차단이면 첫 번째 사용 가능한 로컬 포트를 자동으로 풀에 추가(끌 수 있음).

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chu0119/pojun/traffic"
)

const (
	settingProxyLocalPorts = "proxypool_local_ports" // 쉼표 구분, 기본 탐지 포트를 덮어씀
)

var defaultLocalProxyPorts = []int{7890, 7891, 7897, 7898, 7899, 1080, 10808, 10809, 12500, 2080, 8889, 9090}

type localProxyCandidate struct {
	URL  string `json:"url"`
	Port int    `json:"port"`
	// Listening은 TCP 포트가 리슨 중임을 뜻함. OK는 추가로 그 경유로 실제 외부 연결 성공을 요구: 둘을 나눠야
	// 프런트엔드가 「Clash 미기동」과 「코어는 도는데 출구 노드/규칙이 사용 불가」를 구분한다.
	Listening bool   `json:"listening"`
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	ExitIP    string `json:"exit_ip,omitempty"`
	Error     string `json:"error,omitempty"`
	Source    string `json:"source"` // clash-port / sing-box-managed / global-proxy / subscription-port
}

// parseLocalPorts는 설정의 포트 목록을 해석. 비었거나 불법이면 기본 목록으로 폴백.
func parseLocalPorts(raw string) []int {
	seen := map[int]bool{}
	out := make([]int, 0, len(defaultLocalProxyPorts))
	for _, part := range strings.Split(raw, ",") {
		p, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || p <= 0 || p > 65535 || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	if len(out) == 0 {
		return append([]int(nil), defaultLocalProxyPorts...)
	}
	return out
}

// localProxyPorts는 설정의 포트 목록을 읽음. 추가로 넘긴 포트(구독 YAML의
// mixed-port 등)는 앞에 합침.
func localProxyPorts(pg interface {
	GetSetting(string) (string, bool, error)
}, extra ...int) []int {
	raw := ""
	if pg != nil {
		if v, ok, err := pg.GetSetting(settingProxyLocalPorts); err == nil && ok {
			raw = v
		}
	}
	base := parseLocalPorts(raw)
	seen := map[int]bool{}
	out := make([]int, 0, len(base)+len(extra))
	for _, p := range append(append([]int{}, extra...), base...) {
		if p > 0 && p <= 65535 && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// detectLocalProxyCandidates는 로컬 포트 묶음을 동시에 탐지. target이 비면 기본 확인 주소를 읽음.
// 「그 포트로 실제 외부 연결이 되는」 후보만 OK. 포트 닫힘/프록시 불통은 모두 오류 사유를 줌.
func detectLocalProxyCandidates(ctx context.Context, pg interface {
	GetSetting(string) (string, bool, error)
}, extraPorts []int, target string) []localProxyCandidate {
	if strings.TrimSpace(target) == "" {
		target = defaultProxyCheckTarget
	}
	ports := localProxyPorts(pg, extraPorts...)

	// 중복 제거: 같은 포트는 한 번만 검사.
	cands := make([]localProxyCandidate, len(ports))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, p := range ports {
		wg.Add(1)
		go func(idx, port int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			url := fmt.Sprintf("http://127.0.0.1:%d", port)
			c := localProxyCandidate{URL: url, Port: port, Source: "clash-port"}
			// 닫힌 포트에 HTTP 타임아웃을 다 쓰지 않도록 TCP 사전 점검을 먼저.
			conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 500*time.Millisecond)
			if err != nil {
				c.Error = "포트가 리스닝하지 않음: " + err.Error()
				cands[idx] = c
				return
			}
			_ = conn.Close()
			c.Listening = true
			// 주 확인 대상이 실패하면 generate_204로 대비: 일부 Clash 규칙이 ipify를 차단하지만
			// 204 탐지는 「이 포트로 외부 연결 가능」을 여전히 증명.
			probes := []string{target, "http://www.gstatic.com/generate_204"}
			var last proxyCheckResult
			for _, probe := range probes {
				last = checkOneProxy(ctx, idx, maskProxy(url), url, probe, 5*time.Second)
				if last.OK {
					break
				}
			}
			c.OK = last.OK
			c.LatencyMS = last.LatencyMS
			c.ExitIP = last.ExitIP
			c.Error = last.Error
			cands[idx] = c
		}(i, p)
	}
	wg.Wait()
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].OK != cands[j].OK {
			return cands[i].OK
		}
		return cands[i].LatencyMS < cands[j].LatencyMS
	})
	return cands
}

// addLocalCandidates는 사용 가능한 후보를 풀에 병합(이미 있으면 활성화, 사용자의 이름/가중치는 안 덮음).
// 신규/활성화한 URL 수를 반환.
func addLocalCandidates(st *proxyPoolState, cands []localProxyCandidate, source string) int {
	if st == nil {
		return 0
	}
	byURL := map[string]int{}
	for i, e := range st.Entries {
		byURL[e.URL] = i
	}
	added := 0
	for _, c := range cands {
		if !c.OK || strings.TrimSpace(c.URL) == "" {
			continue
		}
		if idx, ok := byURL[c.URL]; ok {
			if !st.Entries[idx].Enabled {
				st.Entries[idx].Enabled = true
				added++
			}
			continue
		}
		name := fmt.Sprintf("local-clash-%d", c.Port)
		if c.Source == "global-proxy" {
			name = "global-proxy"
		}
		if source != "" {
			name = source
		}
		st.Entries = append(st.Entries, traffic.PoolEntry{URL: c.URL, Name: name, Enabled: true, Weight: 1})
		byURL[c.URL] = len(st.Entries) - 1
		added++
	}
	return added
}

// applyDetectedLocalProxies는 detect + add + save + apply의 조합이며 API와 자동 인수가 공용.
func (s *Server) applyDetectedLocalProxies(ctx context.Context, cands []localProxyCandidate) (int, error) {
	st := s.loadProxyPool()
	added := addLocalCandidates(st, cands, "")
	if added == 0 {
		return 0, nil
	}
	if err := s.applyProxyPool(*st); err != nil {
		return 0, err
	}
	if err := s.saveProxyPool(*st); err != nil {
		return added, err
	}
	// 이번 생존 확인을 통과한 항목만 해제해 사용자 풀의 다른 죽은 항목의 차단 상태가 함께 살아나지 않게.
	if s.m != nil && s.m.traffic != nil {
		for _, c := range cands {
			if c.OK {
				s.m.traffic.ProxyPoolClearBreak(c.URL)
			}
		}
		s.m.persistProxyBreaks()
	}
	return added, nil
}

// isLoopbackHost는 host가 루프백 주소(localhost 포함)인지 판정.
func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// managedSingboxPort는 플랫폼이 관리하는 sing-box가 현재 리슨 중인 mixed-port를 반환. 미실행이면 0.
func managedSingboxPort(m *Manager) int {
	if m == nil || m.singbox == nil {
		return 0
	}
	st := m.singbox.Status()
	if !st.Running || st.Port <= 0 {
		return 0
	}
	return st.Port
}

// markCandidateSource는 지정 포트에 출처 표시를 붙임. 포트가 0이면 아무것도 안 함.
func markCandidateSource(cands []localProxyCandidate, port int, source string) {
	if port <= 0 {
		return
	}
	for i := range cands {
		if cands[i].Port == port {
			cands[i].Source = source
		}
	}
}

// proxyPoolDetectLocal은 UI의 「로컬 Clash 감지」 입구.
func (s *Server) proxyPoolDetectLocal(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ports  []int  `json:"ports"`
		Target string `json:"target"`
		Use    bool   `json:"use"`
	}
	_ = decode(r, &req)
	if strings.TrimSpace(req.Target) == "" {
		req.Target = settingOr(s.m.pg, settingProxyCheckTarget, defaultProxyCheckTarget)
	}
	managedPort := managedSingboxPort(s.m)
	extra := append([]int(nil), req.Ports...)
	if managedPort > 0 {
		extra = append(extra, managedPort)
	}
	cands := detectLocalProxyCandidates(r.Context(), s.m.pg, extra, req.Target)
	markCandidateSource(cands, managedPort, "sing-box-managed")
	added := 0
	if req.Use {
		var err error
		added, err = s.applyDetectedLocalProxies(r.Context(), cands)
		if err != nil {
			writeErr(w, 500, "감지했으나 프록시 풀 쓰기 실패: "+err.Error())
			return
		}
	}
	writeJSON(w, 200, map[string]any{
		"ok":         true,
		"target":     req.Target,
		"candidates": cands,
		"added":      added,
	})
}
