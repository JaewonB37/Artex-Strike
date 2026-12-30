package server

import (
	"math"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/chu0119/pojun/resource"
)

// 상단 상태 표시줄(v0.12.14에서 v0.4.136로 내려옴): CPU / 메모리 / 디스크 / 실행 시간.
//
// /api/resource를 재사용하지 않고 별도 엔드포인트를 둔 이유: 그 API는 매번 resource.Detect
// (cgroup + statfs + 메모리 탐지)를 돌고 용량과 계획 전체를 돌려줘, 페이지가 폴링하기에는 낭비.
// 상태 표시줄은 숫자 넷이면 된다. 여기서는 resource.SampleUsage(순수 /proc 읽기)에 3초
// 프로세스 내 캐시를 더해 여러 탭이 동시에 폴링해도 한 번만 계산.

const statusBarCacheTTL = 3 * time.Second

var statusBarCache struct {
	mu    sync.Mutex
	at    time.Time
	usage resource.Usage
	dir   string
}

// statusBarUsage는 캐시 샘플을 반환. dataDir이 바뀌면(이론상 없음) 캐시 무효.
func statusBarUsage(dataDir string) resource.Usage {
	statusBarCache.mu.Lock()
	defer statusBarCache.mu.Unlock()
	now := time.Now()
	if statusBarCache.dir == dataDir && now.Sub(statusBarCache.at) < statusBarCacheTTL {
		return statusBarCache.usage
	}
	u := resource.SampleUsage(dataDir)
	statusBarCache.usage = u
	statusBarCache.at = now
	statusBarCache.dir = dataDir
	return u
}

// resetStatusBarCacheForTest는 캐시를 지움(테스트 전용).
func resetStatusBarCacheForTest() {
	statusBarCache.mu.Lock()
	statusBarCache.at = time.Time{}
	statusBarCache.dir = ""
	statusBarCache.mu.Unlock()
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func (s *Server) systemStatusBar(w http.ResponseWriter, r *http.Request) {
	dir := ""
	if s.m != nil {
		dir = s.m.dir
	}
	u := statusBarUsage(dir)
	writeJSON(w, http.StatusOK, map[string]any{
		"available":         u.Available,
		"cpu_percent":       round1(u.CPUPercent),
		"mem_used":          u.MemUsed,
		"mem_total":         u.MemTotal,
		"disk_used_percent": round1(u.DiskUsedPct),
		"uptime_seconds":    u.UptimeSeconds,
		"sampled_at":        u.SampledAt,
	})
}

// EgressStatus는 읽기 전용 출구 상태 스냅샷(v0.4.136에서 내려옴): 프런트엔드 상시 배너가 15s마다 폴링하며
// 「차단됨(빨강)」 또는 「직접 연결로 새어나감(호박)」일 때만 나타난다. Peek 의미: 프록시 풀 순환을
// 진행시키지 않고 작업 임대도 점유하지 않음.
type EgressStatus struct {
	Capture       bool   `json:"capture"`
	Strict        bool   `json:"strict"`
	Source        string `json:"source"`
	Proxy         string `json:"proxy,omitempty"`
	Ready         bool   `json:"ready"`
	Blocked       bool   `json:"blocked"`
	Reason        string `json:"reason,omitempty"`
	CAReady       bool   `json:"ca_ready"`
	PoolAvailable int    `json:"pool_available"`
	Direct        *bool  `json:"direct,omitempty"`
	Leaking       *bool  `json:"leaking,omitempty"`
}

// egressStatusPublic은 공개판의 출구 해석 의미를 읽기 전용 스냅샷 하나로 모은다.
// 판정 순서는 Manager.ProxyAddr / traffic 업스트림 콜백과 동일(server/manager.go 참조):
//   - 녹화 켬: 녹화 프록시가 출구. 그 업스트림 = 풀 → 전역 → (직접 연결 또는 차단)
//   - 녹화 끔: 풀 → 전역 → 직접 연결. 풀이 설정됐는데 전부 차단 = pool-block 닫는 쪽 실패
func (m *Manager) egressStatusSnapshot() EgressStatus {
	if m == nil {
		return EgressStatus{Source: "direct", Ready: true}
	}
	st := EgressStatus{Strict: m.traffic != nil && m.traffic.StrictEgress()}
	if m.traffic != nil {
		st.PoolAvailable = m.traffic.ProxyPoolAvailable()
	}
	global := strings.TrimSpace(m.GlobalProxy())
	poolConfigured := m.traffic != nil && m.traffic.ProxyPoolConfigured()

	if m.traffic != nil && m.TrafficEnabled() {
		st.Capture = true
		ca := m.ProxyCACert()
		if ca != "" {
			if _, err := os.Stat(ca); err == nil {
				st.CAReady = true
			}
		}
		if m.RecorderReady() {
			st.Source = "recording"
			st.Ready = true
			// 녹화 가능 시 MITM의 업스트림: 풀 → 전역 → 직접 연결(업스트림 없음=대상 직접).
			hasUpstream := st.PoolAvailable > 0 || global != ""
			direct := !hasUpstream
			leaking := direct && (poolConfigured || global != "")
			st.Direct, st.Leaking = &direct, &leaking
			if direct {
				st.Reason = "기록 프록시에 상류 출구가 전혀 없음: 대상 트래픽이 실제 IP에서 직접 연결됨(투명 터널 부분은 기록되지 않음)"
			}
			return st
		}
		// 녹화가 죽음: 풀/전역으로 대체. 풀이 설정됐거나 엄격 출구면 닫는 쪽 실패(P0).
		if st.PoolAvailable > 0 {
			st.Source = "pool"
			st.Ready = true
			st.Reason = "기록 프록시가 준비되지 않아 출구는 프록시 풀을 거침"
			return st
		}
		if global != "" {
			st.Source = "global"
			st.Ready = true
			st.Proxy = proxyDisplayAddr(global)
			st.Reason = "기록 프록시가 준비되지 않아 출구는 전역 프록시를 거침"
			return st
		}
		st.Source = "recording-unavailable"
		if poolConfigured || st.Strict {
			st.Blocked = true
			st.Reason = "기록 프록시가 시작되지 않았고 사용 가능한 출구도 없음: 요청이 빠르게 실패함(직접 연결로 폴백하지 않음)"
		} else {
			st.Ready = true
			st.Direct = ptrBool(true)
			st.Reason = "기록 프록시가 시작되지 않음: 대상 트래픽 직접 연결(실제 IP 노출)"
		}
		return st
	}

	// 캡처 꺼짐: 풀 → 전역 → 직접 연결. 풀이 설정됐는데 전부 차단 = pool-block(P0 닫는 쪽 실패).
	if st.PoolAvailable > 0 {
		st.Source = "pool"
		st.Ready = true
		st.Proxy = "<런타임에 프록시 풀로 선택>"
		return st
	}
	if global != "" {
		st.Source = "global"
		st.Ready = true
		st.Proxy = proxyDisplayAddr(global)
		return st
	}
	if poolConfigured {
		st.Source = "strict-block"
		st.Blocked = true
		st.Reason = "프록시 풀이 설정되었으나 모든 회선을 사용할 수 없음: 직접 연결 거부(실제 IP 비노출); 회선을 복구하거나 프록시 풀을 비우면 복구됨"
		return st
	}
	st.Source = "direct"
	st.Ready = true
	st.Direct = ptrBool(true)
	return st
}

func ptrBool(v bool) *bool { return &v }

func (s *Server) egressStatusPublic(w http.ResponseWriter, r *http.Request) {
	if s.m == nil {
		writeErr(w, http.StatusServiceUnavailable, "출구 상태가 준비되지 않았습니다")
		return
	}
	writeJSON(w, http.StatusOK, s.m.egressStatusSnapshot())
}
