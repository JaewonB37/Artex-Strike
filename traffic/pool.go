package traffic

// 프록시 풀: 여러 상위 출구의 요청 단위 순환. 연결점은 go-mitmproxy의 per-request
// upstream 훅(SetUpstreamProxy의 함수 서명이 자연히 지원)이며 selector가 훅 안에서
// 정책대로 사용 가능한 프록시를 고름. 요청 실패(RequestError)는 상위별 실패 수를 세고 연속 실패면 차단.
//
// global_proxy와의 관계: 풀이 비어 있지 않으면 풀 우선(전역 프록시 무시), 풀이 비면 전역
// 단일 프록시/직접 연결로 폴백 — 기존 사용자의 이행 비용 0.
// 차단 의미는 llmpool과 같은 발상: 연속 N번 실패하면 냉각에 들어가고 냉각이 끝나면 자동 재시도.

import (
	"fmt"
	"hash/fnv"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// PoolEntry는 풀의 상위 프록시 하나.
type PoolEntry struct {
	URL      string `json:"url"`      // http/https/socks5, user:pass 포함 가능(출력 때 마스킹)
	Name     string `json:"name"`     // 표시 이름
	Enabled  bool   `json:"enabled"`  // 수동 스위치
	Weight   int    `json:"weight"`   // 라운드로빈 가중치(round_robin에서 유효, ≥1)
	Failures int    `json:"failures"` // 연속 실패 수(차단 창)
	LastOK   string `json:"last_ok,omitempty"`
	LastFail string `json:"last_fail,omitempty"`
	// BreakRemaining은 이 상위의 현재 남은 차단 초(0=차단 아님). 능동 상태 점검과
	// 수동 검증이 last_ok/last_fail/break를 읽고 쓰며 페이지가 이로써 죽은 프록시를 거름.
	BreakRemaining int `json:"break_remaining,omitempty"`
}

// selector는 풀의 메모리 상태와 정책을 가짐. 영속화는 server 쪽(settings+json), 여기는 선택만.
type selector struct {
	mu       sync.Mutex
	entries  []*poolUpstream // enabled 항목
	strategy string          // round_robin / sticky_host / sticky_host_random / random
	rr       atomic.Uint64   // 라운드로빈 커서(round_robin/random 공용)
	// hostPick은 sticky_host_random의 「대상 → 고른 상위」 바인딩을 기록해 같은 대상이
	// 한 세션 동안 같은 출구를 안정적으로 타게 함(실제 사용자처럼), host마다 주사위를 다시 안 던짐.
	// 포인터가 아닌 URL 문자열 저장: 풀 전체를 다시 로드하면 항목 포인터가 바뀌지만 문자열은 여전히 맞음.
	hostPick      sync.Map
	hostPickCount atomic.Int64
}

type poolUpstream struct {
	raw       *url.URL
	name      string
	weight    int
	failures  atomic.Int64
	lastFail  atomic.Int64 // unix
	lastOK    atomic.Int64 // unix
	breakOpen atomic.Int64 // 차단 만료 시각(unix. 0=차단 아님)
}

const (
	breakAfterFails = 5                // 연속 N번 실패 → 차단
	breakCooldown   = 10 * time.Minute // 냉각 기간
)

// SetPool은 풀 전체를 원자 교체(server가 CRUD마다 전체 푸시).
//
// 풀 저장이 건강 상태를 초기화하면 안 됨: 같은 URL 항목은 연속 실패 수, 차단 기간,
// 최근 성공/실패 시각을 온전히 계승. 아니면 페이지에서 저장할 때마다 모든 죽은 프록시가 부활.
func (s *selector) SetPool(items []PoolEntry, strategy string) error {
	strategy = strings.ToLower(strings.TrimSpace(strategy))
	switch strategy {
	case "", "round_robin", "sticky_host", "sticky_host_random", "random":
	default:
		return fmt.Errorf("알 수 없는 정책 %q(round_robin/sticky_host/sticky_host_random/random)", strategy)
	}
	s.mu.Lock()
	prev := s.entries
	s.mu.Unlock()
	ups := make([]*poolUpstream, 0, len(items))
	for _, it := range items {
		if !it.Enabled {
			continue
		}
		u, err := ValidateProxyURL(it.URL)
		if err != nil {
			continue // server 쪽에서 검증 완료. 이중 안전으로 나쁜 항목은 건너뜀
		}
		w := it.Weight
		if w < 1 {
			w = 1
		}
		nu := &poolUpstream{raw: u, name: it.Name, weight: w}
		// 풀 전체 재푸시 때 옛 항목의 건강 상태를 계승(URL로 매칭)해 저장마다 차단이 초기화되지 않게.
		// 옛 구현은 잠금 없이 s.entries를 읽는 데이터 경쟁이었음. 지금은 먼저 스냅샷 후 매칭.
		for _, old := range prev {
			if old.raw.String() == nu.raw.String() {
				nu.failures.Store(old.failures.Load())
				nu.breakOpen.Store(old.breakOpen.Load())
				nu.lastFail.Store(old.lastFail.Load())
				nu.lastOK.Store(old.lastOK.Load())
				break
			}
		}
		ups = append(ups, nu)
	}
	s.mu.Lock()
	s.entries = ups
	s.strategy = strategy
	s.mu.Unlock()

	// 풀에서 없어진 sticky_host_random 고정 관계를 정리해 장기 실행에서 map이 늘기만 하지 않게.
	keep := make(map[string]struct{}, len(ups))
	for _, u := range ups {
		keep[u.raw.String()] = struct{}{}
	}
	s.hostPick.Range(func(k, v any) bool {
		if raw, ok := v.(string); ok {
			if _, still := keep[raw]; !still {
				s.hostPick.Delete(k)
			}
		}
		return true
	})
	return nil
}

// Pick은 대상 요청의 상위를 고름. 풀이 비었거나 전부 차단이면 nil 반환(직접 연결, 전역 로직으로 폴백).
// host는 대상 "host:port"이며 sticky_host 정책은 이로써 안정 해시.
func (s *selector) Pick(host string) *url.URL {
	s.mu.Lock()
	entries := s.entries
	strategy := s.strategy
	s.mu.Unlock()
	if len(entries) == 0 {
		return nil
	}
	now := time.Now().Unix()
	available := make([]*poolUpstream, 0, len(entries))
	for _, e := range entries {
		if bo := e.breakOpen.Load(); bo != 0 && now < bo {
			continue // 차단 중
		}
		available = append(available, e)
	}
	if len(available) == 0 {
		return nil
	}
	switch strategy {
	case "sticky_host":
		h := fnv.New32a()
		_, _ = h.Write([]byte(host))
		return available[h.Sum32()%uint32(len(available))].raw
	case "sticky_host_random":
		// 그 대상을 처음 만나면 상위 하나를 무작위로 고정하고 이후 그대로 — 「같은 대상은 같은 출구」와
		// 「대상마다 출구 분포는 무작위」를 함께 얻음. 고정한 것이 차단되면 자동으로 다시 고정.
		if raw, ok := s.hostPick.Load(host); ok {
			if u := findUpstream(available, raw.(string)); u != nil {
				return u.raw
			}
		}
		u := available[s.rr.Add(1)%uint64(len(available))]
		s.hostPick.Store(host, u.raw.String())
		s.capHostPick() // 장시간 host 수십만 개를 스캔할 때 바인딩 표가 늘기만 하지 않게
		return u.raw
	case "random":
		return available[s.rr.Add(1)%uint64(len(available))].raw
	default: // round_robin, 가중치대로 전개(가중치가 클수록 더 자주 등장)
		total := 0
		for _, e := range available {
			total += e.weight
		}
		n := s.rr.Add(1) - 1
		idx := n % uint64(total)
		for _, e := range available {
			if idx < uint64(e.weight) {
				return e.raw
			}
			idx -= uint64(e.weight)
		}
		return available[0].raw
	}
}

func (s *selector) ReportResult(proxyRaw string, ok bool) {
	if proxyRaw == "" {
		return
	}
	s.mu.Lock()
	entries := s.entries
	s.mu.Unlock()
	for _, e := range entries {
		if e.raw.String() != proxyRaw {
			continue
		}
		now := time.Now().Unix()
		if ok {
			e.failures.Store(0)
			e.breakOpen.Store(0) // 한 번 성공하면 차단 해제
			e.lastOK.Store(now)
			return
		}
		e.lastFail.Store(now)
		if n := e.failures.Add(1); n >= breakAfterFails {
			e.breakOpen.Store(time.Now().Add(breakCooldown).Unix())
			e.failures.Store(0)
		}
		return
	}
}

// MarkBad는 상위를 즉시 cooldown 차단(능동 상태 점검 / Agent 보고용).
// 수동 차단은 연속 5번 실패를 기다려야 하는데 「이미 불통」인 프록시를 5번 더 시도하면 요청만 늦음 —
// 능동 판정이 서면 즉시 냉각. 차단한 상위의 마스킹 URL을 반환하며 빈 문자열이면 못 찾음.
func (s *selector) MarkBad(proxyRaw string, cooldown time.Duration) string {
	if proxyRaw == "" {
		return ""
	}
	if cooldown <= 0 {
		cooldown = breakCooldown
	}
	s.mu.Lock()
	entries := s.entries
	s.mu.Unlock()
	for _, e := range entries {
		if e.raw.String() != proxyRaw {
			continue
		}
		e.breakOpen.Store(time.Now().Add(cooldown).Unix())
		e.lastFail.Store(time.Now().Unix())
		e.failures.Store(0)
		// 고정 관계도 함께 무효. sticky_host_random은 다음 Pick 때 다른 출구를 고름.
		s.hostPick.Range(func(k, v any) bool {
			if raw, _ := v.(string); raw == proxyRaw {
				s.hostPick.Delete(k)
			}
			return true
		})
		return maskURL(e.raw)
	}
	return ""
}

// BreakRemaining은 이 상위의 현재 남은 차단 초를 반환(0 = 차단 아님 / 풀에 없음).
func (s *selector) BreakRemaining(proxyRaw string) int {
	if proxyRaw == "" {
		return 0
	}
	s.mu.Lock()
	entries := s.entries
	s.mu.Unlock()
	for _, e := range entries {
		if e.raw.String() != proxyRaw {
			continue
		}
		rest := int(e.breakOpen.Load() - time.Now().Unix())
		if rest < 0 {
			return 0
		}
		return rest
	}
	return 0
}

// Status는 풀 상태를 내보냄(UI 표시. URL 자격 증명 마스킹).
func (s *selector) Status() []PoolEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	out := make([]PoolEntry, 0, len(s.entries))
	for _, e := range s.entries {
		item := PoolEntry{
			URL:      maskURL(e.raw),
			Name:     e.name,
			Enabled:  true,
			Weight:   e.weight,
			Failures: int(e.failures.Load()),
		}
		if bo := e.breakOpen.Load(); bo > now {
			item.BreakRemaining = int(bo - now)
		}
		if t := e.lastOK.Load(); t > 0 {
			item.LastOK = time.Unix(t, 0).Format(time.RFC3339)
		}
		if t := e.lastFail.Load(); t > 0 {
			item.LastFail = time.Unix(t, 0).Format(time.RFC3339)
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// maskURL은 user:pass를 숨김(user 유지, pass → ****).
func maskURL(u *url.URL) string {
	c := *u
	if c.User != nil {
		if _, hasPass := c.User.Password(); hasPass {
			c.User = url.UserPassword(c.User.Username(), "****")
		}
	}
	return c.String()
}

// SetProxyPool은 프록시 풀을 원자 교체(Traffic 파사드).
//
// selector가 이미 있으면 새로 만들지 않고 항목과 정책을 제자리 갱신: 풀 저장은 차단 상태,
// 최근 성공/실패 시각, sticky 바인딩을 보존해야 함. 아니면 페이지에서 저장할 때마다 죽은 프록시가 모두 부활.
func (t *Traffic) SetProxyPool(items []PoolEntry, strategy string) error {
	t.poolSetMu.Lock()
	defer t.poolSetMu.Unlock()
	if len(items) == 0 {
		t.pool.Store(nil) // 풀 비움 = 전역 프록시/직접 연결로 폴백
		return nil
	}
	if sel := t.pool.Load(); sel != nil {
		return sel.SetPool(items, strategy)
	}
	sel := &selector{}
	if err := sel.SetPool(items, strategy); err != nil {
		return err
	}
	t.pool.Store(sel)
	return nil
}

// ProxyPoolStatus는 풀 항목을 내보냄(마스킹 URL + 차단 카운트). UI 표시용.
func (t *Traffic) ProxyPoolStatus() []PoolEntry {
	if pool := t.pool.Load(); pool != nil {
		return pool.Status()
	}
	return []PoolEntry{}
}

// ProxyPoolReportOK는 성공 한 번을 보고(연속 실패 초기화, 시각 기록).
func (t *Traffic) ProxyPoolReportOK(proxyRaw string) {
	pool := t.pool.Load()
	if pool == nil {
		return
	}
	pool.ReportResult(proxyRaw, true)
}

// ProxyPoolReportFail은 실패 한 번을 보고(연속 실패만 누적하고 즉시 차단 안 함 — 수동 경로의 문턱은 5번).
func (t *Traffic) ProxyPoolReportFail(proxyRaw string) {
	pool := t.pool.Load()
	if pool == nil {
		return
	}
	pool.ReportResult(proxyRaw, false)
}

// ProxyPoolMarkBad는 상위를 즉시 cooldown 차단(능동 상태 점검 / 수동 검증 실패용).
// 차단한 마스킹 URL을 반환하며 빈 문자열이면 풀에 없음.
func (t *Traffic) ProxyPoolMarkBad(proxyRaw string, cooldown time.Duration) string {
	pool := t.pool.Load()
	if pool == nil {
		return ""
	}
	return pool.MarkBad(proxyRaw, cooldown)
}

// ProxyPoolReportBad는 호출자(Agent)가 어떤 대상이 「지금 쓰는 출구」를 즉시 차단하게 함.
// target은 완전한 host:port도 가능 — MITM 쪽이 host별 최근 선택한 상위를 기록해
// 요청자가 어떤 프록시를 탔는지 몰라도 됨. 차단한 마스킹 URL을 반환하며 빈 문자열이면
// 풀이 비었거나 / 그 대상이 풀 상위를 안 탐(직접 연결이나 전역 단일 프록시 등).
func (t *Traffic) ProxyPoolReportBad(target string, cooldown time.Duration) string {
	pool := t.pool.Load()
	if pool == nil {
		return ""
	}
	raw, ok := t.lastPick.Load(hostOnly(target))
	if !ok {
		return ""
	}
	u, _ := raw.(string)
	return pool.MarkBad(u, cooldown)
}

// Available은 현재 차단되지 않은 상위 수를 반환.
func (s *selector) Available() int {
	s.mu.Lock()
	entries := s.entries
	s.mu.Unlock()
	now := time.Now().Unix()
	n := 0
	for _, e := range entries {
		if bo := e.breakOpen.Load(); bo != 0 && now < bo {
			continue
		}
		n++
	}
	return n
}

// SnapshotBreaks는 「아직 만료 전」 차단 상태를 내보냄(마스킹 전 원본 URL → 해제 시각 unix).
// 프로세스 재시작은 selector를 다시 만들므로 영속화하지 않으면 불통 판정한 모든 출구가 다시 「가능」이 되고
// 작업은 타임아웃 한 라운드를 또 기다림 — 운영 실측 240건 중 231건 죽은 프록시가 재시작 후 전부 부활.
func (s *selector) SnapshotBreaks() map[string]int64 {
	s.mu.Lock()
	entries := s.entries
	s.mu.Unlock()
	now := time.Now().Unix()
	out := map[string]int64{}
	for _, e := range entries {
		if bo := e.breakOpen.Load(); bo > now {
			out[e.raw.String()] = bo
		}
	}
	return out
}

// RestoreBreaks는 영속화한 차단 상태를 적용(아직 유효 기간 안의 항목만 인정).
func (s *selector) RestoreBreaks(state map[string]int64) int {
	if len(state) == 0 {
		return 0
	}
	s.mu.Lock()
	entries := s.entries
	s.mu.Unlock()
	now := time.Now().Unix()
	n := 0
	for _, e := range entries {
		until, ok := state[e.raw.String()]
		if !ok || until <= now {
			continue
		}
		e.breakOpen.Store(until)
		if e.lastFail.Load() == 0 {
			e.lastFail.Store(now)
		}
		n++
	}
	return n
}

// maxHostPick은 sticky_host_random 바인딩 표의 소프트 상한. 넘으면 전체를 비우고 다시 고정해
// 긴 작업이 /16을 훑을 때 map이 무한히 커지지 않게(「같은 대상 고정 출구」의 안정성에만 영향, 정확성에는 영향 없음).
const maxHostPick = 100000

func (s *selector) capHostPick() {
	if s.hostPickCount.Add(1)%4096 != 0 {
		return
	}
	n := 0
	s.hostPick.Range(func(_, _ any) bool { n++; return true })
	if n <= maxHostPick {
		return
	}
	s.hostPick.Range(func(k, _ any) bool { s.hostPick.Delete(k); return true })
	s.hostPickCount.Store(0)
}

// findUpstream은 후보에서 원본 URL로 항목을 되찾음(고정 관계는 URL 문자열로 대조해 풀 재로드 후에도 유효).
func findUpstream(list []*poolUpstream, raw string) *poolUpstream {
	for _, e := range list {
		if e.raw.String() == raw {
			return e
		}
	}
	return nil
}

// ReportFailure는 상위 프록시의 실패 한 번을 보고(진단용 대상 host 포함, 지금은 카운트만).
// 연속 실패가 문턱에 닿으면 → 10분 차단. 한 번 성공하면 초기화.

// ClearBreak는 상위의 차단/연속 실패 상태를 지움(가져오기 생존 확인이나 수동 확인 통과 후 호출).
// 초기화 안 하면 「확인은 통과인데 페이지는 여전히 0 가능」 — 옛 차단 상태가 풀 재푸시 때 계승됨.
func (s *selector) ClearBreak(proxyRaw string) bool {
	if proxyRaw == "" {
		return false
	}
	s.mu.Lock()
	entries := s.entries
	s.mu.Unlock()
	for _, e := range entries {
		if e.raw.String() != proxyRaw {
			continue
		}
		e.failures.Store(0)
		e.breakOpen.Store(0)
		return true
	}
	return false
}

// MarkBad는 상위를 즉시 cooldown 차단(능동 상태 점검 / Agent 보고용). // 수동 차단은 연속 5번 실패를 기다려야 하는데 「이미 불통」인 프록시를 5번 더 시도하면 요청만 늦음 —
// 능동 판정이 서면 즉시 냉각. 차단한 상위의 마스킹 URL을 반환하며 빈 문자열이면 못 찾음.

// ProxyPoolClearBreak는 상위의 차단 상태를 지움(가져오기 생존 확인/수동 확인 성공 후 호출).
// 항목을 찾았는지 반환. 풀이 비면 false.
func (t *Traffic) ProxyPoolClearBreak(proxyRaw string) bool {
	pool := t.pool.Load()
	if pool == nil {
		return false
	}
	return pool.ClearBreak(proxyRaw)
}

// ProxyPoolMarkBad는 상위를 즉시 cooldown 차단(능동 상태 점검 / 수동 검증 실패용).
// 차단한 마스킹 URL을 반환하며 빈 문자열이면 풀에 없음.

// host가 비면 정책상 같은 「가상 대상」으로 봄. 그래서 sticky_host_random은 머신 전체를
// 같은 출구에 고정하며 「작업 하나에 출구 하나」 직감에 맞음.
func (t *Traffic) ProxyPoolPick(host string) string {
	pool := t.pool.Load()
	if pool == nil {
		return ""
	}
	if u := pool.Pick(host); u != nil {
		return u.String()
	}
	return ""
}

// ProxyPoolAvailable은 현재 차단되지 않은 상위 수를 반환(UI의 「가능 N/M」 안내용).
func (t *Traffic) ProxyPoolAvailable() int {
	pool := t.pool.Load()
	if pool == nil {
		return 0
	}
	return pool.Available()
}

// SnapshotProxyBreaks는 만료 전 차단 상태를 내보냄(server가 영속화, 재시작 넘어 보존).
func (t *Traffic) SnapshotProxyBreaks() map[string]int64 {
	pool := t.pool.Load()
	if pool == nil {
		return nil
	}
	return pool.SnapshotBreaks()
}

// RestoreProxyBreaks는 영속화한 차단 상태를 적용하고 복원한 항목 수를 반환.
func (t *Traffic) RestoreProxyBreaks(state map[string]int64) int {
	pool := t.pool.Load()
	if pool == nil {
		return 0
	}
	return pool.RestoreBreaks(state)
}

// strictBlockProxy는 「엄격 출구」 모드에서 풀이 전부 차단됐을 때 반환하는 보초 주소:
// 127.0.0.1:1은 반드시 연결 실패하며 직접 연결로 실제 IP가 새는 대신 요청이 빨리 오류.
const strictBlockProxy = "http://127.0.0.1:1"

// SetStrictEgress는 엄격 출구 스위치: 풀이 설정됐지만 사용 가능한 상위가 없으면 MITM과 Agent 모두 실패하고
// 직접 연결로 폴백 안 함. server가 설정 항목 egress_strict_proxy대로 주입.
func (t *Traffic) SetStrictEgress(on bool) { t.strictEgress.Store(on) }

// SetDirectRecordFallback enables "direct dial but still record" when strict
// egress is on and every pool upstream is broken. Operators opt in explicitly;
// it trades real-IP exposure for continuous traffic evidence.
func (t *Traffic) SetDirectRecordFallback(on bool) { t.directRecordFallback.Store(on) }

// DirectRecordFallback reports the current fallback switch.
func (t *Traffic) DirectRecordFallback() bool { return t.directRecordFallback.Load() }

// StrictEgress는 현재 엄격 출구 스위치 상태를 반환.
func (t *Traffic) StrictEgress() bool { return t.strictEgress.Load() }

// ProxyPoolConfigured는 풀에 활성 항목이 있는지 보고(전부 차단이어도 설정됨으로 침).
func (t *Traffic) ProxyPoolConfigured() bool {
	pool := t.pool.Load()
	if pool == nil {
		return false
	}
	return pool.Configured()
}

// ProxyPoolStrategy는 선택기의 현재 순환 정책을 반환. 풀 미적재면 빈 문자열.
// 출구 영수증 등 관측 면용 읽기 전용 접근자이며 Pick/차단 동작에 영향 없음.
func (t *Traffic) ProxyPoolStrategy() string {
	pool := t.pool.Load()
	if pool == nil {
		return ""
	}
	return pool.Strategy()
}

// Strategy는 현재 정책 이름을 반환(round_robin/sticky_host/sticky_host_random/random).
func (s *selector) Strategy() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.strategy
}

// Configured는 선택기에 활성 항목이 하나라도 실렸는지 보고.
func (s *selector) Configured() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries) > 0
}

// HasExit는 「지금 쓸 수 있는 출구가 있는지」를 보고: 풀에 차단 안 된 상위가 있거나 전역
// 단일 프록시가 설정됨. 녹화 프록시가 불가할 때 출구 폴백 판정이 이로써 「프록시 갈 길이 있음」과 「직접 연결뿐」을 구분.
func (t *Traffic) HasExit() bool {
	if t == nil {
		return false
	}
	if t.ProxyPoolAvailable() > 0 {
		return true
	}
	return t.upstream.Load() != nil
}
