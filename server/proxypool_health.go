// 프록시 풀의 능동 상태 점검과 Agent 쪽 도구.
//
// 수동 차단은 「연속 5회 실패」를 기다려야 하는데 이미 죽은 프록시를 5번 더 시도하는 것은 요청만 늦춘다.
// 여기에 백그라운드 순찰을 추가: N분마다 활성화된 모든 상위를 동시에 검증해 불통이면 즉시 차단.
//
// Agent 쪽에는 도구 두 개: proxy_status(풀 상태 보기)와 proxy_report(「이 대상이 속도 제한/
// 불통」 보고, 플랫폼이 이를 근거로 출구를 바꿈). Agent는 명령마다 어떤 프록시를 탔는지 알 필요 없음 —
// 출구 선택은 항상 플랫폼이 정책대로 하며 Agent는 「이 출구는 안 먹힌다」만 피드백.
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/traffic"
)

// StartProxyPoolHealthCheck launches the background probe loop. It is a no-op
// when the interval is 0 (health check disabled).
func (m *Manager) StartProxyPoolHealthCheck() {
	if m == nil || m.pg == nil {
		return
	}
	interval := time.Duration(intSetting(m.pg, settingProxyHealthMinutes, defaultProxyHealthMinutes)) * time.Minute
	if interval <= 0 {
		log.Printf("[proxypool] 능동 헬스 체크가 꺼짐(proxypool_health_minutes=0)")
		return
	}
	go func() {
		// 시작 지연: 프로세스가 막 뜬 때의 트래픽 정점을 피하고 hostd/traffic 프록시에도 시간을 줌.
		time.Sleep(90 * time.Second)
		for {
			m.RunProxyPoolHealthCheck()
			time.Sleep(interval)
		}
	}()
}

// RunProxyPoolHealthCheck probes every enabled upstream once and melts down the
// dead ones. Safe to call from the API (manual "check all") as well.
func (m *Manager) RunProxyPoolHealthCheck() {
	if m == nil || m.traffic == nil || m.pg == nil {
		return
	}
	if !m.proxyCheckInFlight.CompareAndSwap(false, true) {
		return // 이미 한 라운드가 실행 중
	}
	defer m.proxyCheckInFlight.Store(false)

	st := loadProxyPoolState(m.pg)
	if !st.Enabled {
		return // 총 스위치 꺼짐: 무의미한 탐지 안 함
	}
	enabled := make([]traffic.PoolEntry, 0, len(st.Entries))
	for _, e := range st.Entries {
		if e.Enabled {
			enabled = append(enabled, e)
		}
	}
	if len(enabled) == 0 {
		return
	}
	target := settingOr(m.pg, settingProxyCheckTarget, defaultProxyCheckTarget)
	cooldown := time.Duration(intSetting(m.pg, settingProxyHealthCooldown, defaultProxyHealthCooldown)) * time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	results := s_probeAll(ctx, m, enabled, target)
	dead := 0
	for i, res := range results {
		raw := enabled[i].URL
		if res.OK {
			m.traffic.ProxyPoolReportOK(raw)
			continue
		}
		dead++
		m.traffic.ProxyPoolMarkBad(raw, cooldown)
	}
	if dead > 0 {
		log.Printf("[proxypool] 헬스 체크: 상류 %d/%d개 사용 불가, 차단됨", dead, len(enabled))
		// 로컬 sing-box 프로세스가 죽으면 자동으로 다시 띄움(실패한 출구가 loopback일 때만): sing-box는
		// 플랫폼이 직접 관리하는 로컬 코어이며 systemd 감시가 없다. 자동 복구가 없으면 녹화 프록시의 출구
		// 전체가 장기간 무효(작업 21 실측 6시간 트래픽 0).
		if dead == len(enabled) && m.singbox != nil {
			for _, e := range enabled {
				u, err := url.Parse(e.URL)
				if err != nil || u.Hostname() != "127.0.0.1" {
					continue
				}
				port, _ := strconv.Atoi(u.Port())
				if st, rerr := m.singbox.RestartFromConfig(ctx, port); rerr != nil {
					log.Printf("[proxypool] sing-box 자동 기동 실패: %v", rerr)
				} else if st.Running {
					log.Printf("[proxypool] sing-box 자동 기동됨(포트 %d), 다음 라운드 헬스 체크에서 재검증", st.Port)
				}
				break
			}
		}
	}
	// 풀이 비어 있지 않은데 사용 가능 0: 명시적으로 경보해야 함. 엄격 출구에서는 요청이 빨리 실패(실제 IP 비노출),
	// 비엄격 모드에서만 직접 연결/전역 프록시로 폴백 — 문구가 구분해야 하며 아니면 worker를 오도.
	if n := m.traffic.ProxyPoolAvailable(); n == 0 && len(enabled) > 0 {
		if m.traffic.StrictEgress() && m.traffic.ProxyPoolConfigured() {
			log.Printf("[proxypool] 경고: 풀 내 상류 %d개 전부 사용 불가이고 엄격 출구가 직접 연결을 막음 — 대상 요청이 빠르게 실패함(실제 IP 비노출), 상류를 복구하거나 엄격 출구를 일시 해제해야 함", len(enabled))
		} else {
			log.Printf("[proxypool] 경고: 풀 내 상류 %d개 전부 사용 불가, 작업 출구가 직접 연결/전역 프록시로 되돌아감(실제 IP 노출)", len(enabled))
		}
	}
	// 페이지의 「최근 점검」 타임스탬프와 수동 검증이 같은 스냅샷을 공유.
	m.proxyCheckMu.Lock()
	m.proxyCheckLast = map[string]any{
		"at":       time.Now().Format(time.RFC3339),
		"target":   target,
		"count":    len(results),
		"ok_count": countOK(results),
		"auto":     true,
	}
	m.proxyCheckMu.Unlock()
	// 차단 결과를 저장: 다음 재시작에도 죽은 프록시를 건너뜀.
	m.persistProxyBreaks()
}

// restoreProxyBreaks는 이전 프로세스가 저장한 차단 상태를 복원: 안 하면 재시작 후 불통으로 판정한
// 모든 출구가 다시 「가능」이 돼 작업이 타임아웃 한 라운드를 헛기다린다(운영 240건 중 231건이 죽은 프록시).
func (m *Manager) restoreProxyBreaks() {
	if m == nil || m.traffic == nil || m.pg == nil {
		return
	}
	raw, ok, err := m.pg.GetSetting(settingProxyBreaks)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return
	}
	state := map[string]int64{}
	if json.Unmarshal([]byte(raw), &state) != nil {
		return
	}
	if n := m.traffic.RestoreProxyBreaks(state); n > 0 {
		log.Printf("[proxypool] 출구 %d개의 차단 상태 복구됨(재시작해도 죽은 프록시는 되살리지 않음)", n)
	}
}

// persistProxyBreaks는 현재 만료 전 차단 상태를 settings에 다시 써 재시작을 넘어 보존.
func (m *Manager) persistProxyBreaks() {
	if m == nil || m.traffic == nil || m.pg == nil {
		return
	}
	state := m.traffic.SnapshotProxyBreaks()
	raw, err := json.Marshal(state)
	if err != nil {
		return
	}
	if err := m.pg.SetSetting(settingProxyBreaks, string(raw)); err != nil {
		log.Printf("[proxypool] 차단 상태 영속화 실패: %v", err)
	}
}

// proxyTools는 agent에게 주는 프록시 풀 도구를 반환. 수집 중 꺼짐이면 풀이 적용 안 되며 도구는
// 오류 대신 이를 명확히 설명 — agent는 「지금 직접 연결/전역 프록시」임을 알아야 함.
func (s *Server) proxyTools() []actool.CoreTool {
	proxyStatus := actool.Build(actool.Spec{
		Name:        "proxy_status",
		Description: "현재 출구 프록시 풀의 상태를 조회합니다: 정책, 각 상류의 가용성/차단 남은 시간/최근 성공·실패 시각, 현재 적용 여부. 「대상 연결 안 됨」이 출구 문제인지 판단할 때 먼저 보세요.",
		Schema: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			return s.proxyStatusResult()
		},
	})
	proxyReport := actool.Build(actool.Spec{
		Name: "proxy_report",
		Description: "「현재 출구가 이 대상에 맞지 않음」(속도 제한 / 연결 안 됨 / 차단됨)을 보고하면, 플랫폼이 즉시 그 출구를 차단하고 다른 것으로 바꿉니다." +
			"target에는 방금 접근한 대상 host를 넣으세요(포트 포함 가능). 출구 문제라고 확인될 때만 호출하세요 — 대상 자체의 서비스 거부는 해당하지 않습니다.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"target": map[string]any{"type": "string", "description": "방금 접근한 대상 host(포트 포함 가능, 예: 10.10.0.5:8080)"},
				"reason": map[string]any{"type": "string", "description": "원인(속도 제한/타임아웃/연결 거부 등), 감사에 사용"},
			},
			"required": []any{"target"},
		},
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			return s.proxyReportResult(in)
		},
	})
	return []actool.CoreTool{proxyStatus, proxyReport}
}

func (s *Server) proxyStatusResult() (actool.Result, error) {
	if s.m == nil || s.m.traffic == nil {
		return actool.Errorf("프록시 풀이 초기화되지 않았습니다"), nil
	}
	st := s.loadProxyPool()
	available := 0
	if s.m.traffic != nil {
		available = s.m.traffic.ProxyPoolAvailable()
	}
	eff, socks5Blocked := s.effectivePoolEntries(st)
	out := map[string]any{
		"enabled":        st.Enabled,
		"strategy":       st.Strategy,
		"total":          len(st.Entries),
		"usable":         available,
		"effective":      len(eff),
		"socks5_blocked": socks5Blocked,
		"capturing":      s.m.TrafficEnabled(),
		"global_proxy":   s.m.GlobalProxy() != "",
		"upstreams":      s.m.traffic.ProxyPoolStatus(),
		"health_check":   settingOr(s.m.pg, settingProxyCheckTarget, defaultProxyCheckTarget),
	}
	if socks5Blocked > 0 {
		out["socks5_note"] = fmt.Sprintf("socks5 상류 %d건이 기본 정책으로 적용되지 않음(이전 버전은 socks5 다이얼 실패 시 panic). 활성화하려면 설정에서 proxypool_allow_socks5를 켜세요.", socks5Blocked)
	}
	switch {
	case len(st.Entries) == 0:
		out["note"] = "프록시 풀이 비어 있음: 트래픽이 이 머신에서 직접 나감(또는 「전역 출구 프록시」 경유). 출구를 로테이션하려면 시스템 → 프록시 풀에서 설정하세요."
	case !st.Enabled:
		out["note"] = "프록시 풀이 총 스위치로 비활성화됨: 출구가 전역 프록시/직접 연결로 되돌아감."
	case available == 0:
		if s.m.traffic != nil && s.m.traffic.StrictEgress() && s.m.traffic.ProxyPoolConfigured() {
			out["note"] = "풀 내 모든 상류가 현재 차단되었고 엄격 출구가 직접 연결을 막음: 대상 요청이 빠르게 실패함(실제 IP 비노출). 먼저 상류를 복구하거나 엄격 출구를 일시 해제한 뒤 계속하세요."
		} else {
			out["note"] = "풀 내 모든 상류가 현재 차단됨: 출구가 직접 연결/전역 프록시로 되돌아감(실제 IP 노출). 먼저 연결성을 검증한 뒤 계속하세요."
		}
	case !s.m.TrafficEnabled():
		out["note"] = "프록시 풀이 활성화됨(트래픽 캡처 꺼짐): Agent의 Bash/WebFetch가 풀 내 출구를 직접 주입하며, 각 worker는 상류 하나를 고정하고 트래픽 흔적이 남지 않습니다."
	}
	return jsonResult(out)
}

func (s *Server) proxyReportResult(in json.RawMessage) (actool.Result, error) {
	var a struct {
		Target string `json:"target"`
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(in, &a)
	target := strings.TrimSpace(a.Target)
	if target == "" {
		return actool.Errorf("target은 필수입니다"), nil
	}
	if s.m == nil || s.m.traffic == nil {
		return actool.Errorf("프록시 풀이 초기화되지 않았습니다"), nil
	}
	cooldown := time.Duration(intSetting(s.m.pg, settingProxyHealthCooldown, defaultProxyHealthCooldown)) * time.Minute
	broken := s.m.traffic.ProxyPoolReportBad(target, cooldown)
	if broken == "" {
		return jsonResult(map[string]any{
			"ok":   false,
			"note": "이 대상은 프록시 풀을 거치지 않음(직접 연결 또는 전역 출구 프록시 경유), 전환할 출구가 없습니다.",
		})
	}
	return jsonResult(map[string]any{
		"ok":              true,
		"broken_upstream": broken,
		"cooldown_min":    int(cooldown / time.Minute),
		"note":            "이 출구를 차단했으며 이후 요청은 자동으로 다른 상류로 바뀝니다; 그래도 안 되면 대상 측 문제입니다.",
	})
}
