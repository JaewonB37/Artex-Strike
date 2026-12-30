// 프록시 풀 API: CRUD + 일괄 가져오기 + 연결성 검증 + 능동 상태 점검.
//
// 영속화는 여전히 settings(proxy_pool_entries JSONB + proxy_pool_strategy), 메모리 상태는
// Traffic.SetProxyPool로 원자 푸시. 일괄 가져오기와 검증은 원래 페이지의 「한 줄씩만 추가, 고장 여부가
// 안 보이고 걸러낼 수 없음」 문제를 해결. 상태 점검은 백그라운드 goroutine이며 「연속 5회 실패 시 차단」을
// 「불통을 능동으로 발견하면 즉시 차단」으로 올림.
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	pgdb "github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/traffic"
	"golang.org/x/net/proxy"
)

const (
	settingProxyPoolEntries    = "proxy_pool_entries"
	settingProxyPoolStrategy   = "proxy_pool_strategy"
	settingProxyPoolEnabled    = "proxy_pool_enabled"
	settingProxyBreaks         = "proxy_pool_break_state" // 재시작을 넘어 보존하는 차단 상태(URL→해제 unix 시각)
	settingProxyCheckTarget    = "proxypool_check_target"
	settingProxyHealthMinutes  = "proxypool_health_minutes"
	settingProxyHealthCooldown = "proxypool_health_cooldown_minutes"
	// settingProxyAllowSocks5: socks5 상위의 풀 편입 허용 여부. 과거 go-mitmproxy는 socks5 다이얼 실패 때
	// nil conn에 Close()를 호출해 panic을 냈다(v1.9.4에서 수정). v0.8.0부터 기본 허용 — SOCKS5는 Clash/sing-box
	// 혼합 포트의 흔한 출구이며 기본 거부면 「Clash 노드 가져오기」가 완전히 불가해 보인다. false/0을 명시할 때만 끔.
	settingProxyAllowSocks5 = "proxypool_allow_socks5"
)

const (
	defaultProxyCheckTarget    = "https://api.ipify.org?format=json"
	defaultProxyHealthMinutes  = 10 // 0 = 능동 상태 점검 끄기
	defaultProxyHealthCooldown = 30 // 능동 차단의 냉각 시간(분)
	defaultProxyCheckTimeout   = 8 * time.Second
	proxyCheckConcurrency      = 8
	// 가져오기 생존 확인: 동시성이 높고 건당 타임아웃이 짧음 — 가져오기는 동기 요청이라 240건도 약 1분 안에 결과가 나와야 함.
	importVerifyConcurrency = 32
	importVerifyTimeout     = 6 * time.Second
)

// proxyPoolState는 영속화된 풀 설정. URL은 평문 저장(LLM 설정 비밀번호와 같은 수준,
// settings 테이블은 외부 비공개), 외부 출력은 마스킹.
type proxyPoolState struct {
	Entries  []traffic.PoolEntry `json:"entries"`
	Strategy string              `json:"strategy"`
	Enabled  bool                `json:"enabled"` // 총 스위치: false면 풀이 출구 선택에 참여 안 함
}

func (s *Server) loadProxyPool() *proxyPoolState {
	return loadProxyPoolState(s.m.pg)
}
func loadProxyPoolState(pg *pgdb.DB) *proxyPoolState {
	st := proxyPoolState{Strategy: "round_robin", Enabled: true}
	if raw, ok, _ := pg.GetSetting(settingProxyPoolEntries); ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &st)
	}
	if v, ok, _ := pg.GetSetting(settingProxyPoolStrategy); ok && v != "" {
		st.Strategy = v
	}
	// 총 스위치는 별도 키: 옛 데이터에 없으면 기본 켬(업그레이드 전 풀의 의미는 「항목이 있으면 적용」).
	if v, ok, err := pg.GetSetting(settingProxyPoolEnabled); err == nil && ok {
		st.Enabled = !(v == "false" || v == "0")
	}
	if st.Entries == nil {
		st.Entries = []traffic.PoolEntry{}
	}
	return &st
}

// socks5Allowed는 「socks5 상위 허용」 스위치를 읽음(v0.8.0부터 기본 true.
// false/0을 명시적으로 쓸 때만 끔). socks5 다이얼 panic은 v1.9.4에서 수정됨.
func (s *Server) socks5Allowed() bool {
	if s == nil || s.m == nil || s.m.pg == nil {
		return true
	}
	v, ok, err := s.m.pg.GetSetting(settingProxyAllowSocks5)
	if err != nil || !ok {
		return true
	}
	v = strings.TrimSpace(strings.ToLower(v))
	return !(v == "0" || v == "false" || v == "off" || v == "no")
}

// validateProxyScheme은 URL 검증 후 scheme 정책을 추가 검증.
func (s *Server) validateProxyScheme(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if (strings.EqualFold(u.Scheme, "socks5") || strings.EqualFold(u.Scheme, "socks5h")) && !s.socks5Allowed() {
		return fmt.Errorf("현재 버전은 기본적으로 socks5 상류를 활성화하지 않습니다(이전 버전은 socks5 다이얼 실패 시 panic이 났고 핸드셰이크에 타임아웃이 없었음). http(s):// 프록시를 쓰세요; 꼭 socks5가 필요하면 시스템 설정에서 proxypool_allow_socks5를 켜세요")
	}
	return nil
}

// effectivePoolEntries는 실제 MITM에 넘기는 항목을 반환하고 scheme 정책에 걸린 수를 셈.
func (s *Server) effectivePoolEntries(st *proxyPoolState) ([]traffic.PoolEntry, int) {
	if st == nil {
		return nil, 0
	}
	if s.socks5Allowed() {
		return st.Entries, 0
	}
	kept := make([]traffic.PoolEntry, 0, len(st.Entries))
	blocked := 0
	for _, e := range st.Entries {
		if u, err := url.Parse(e.URL); err == nil && (strings.EqualFold(u.Scheme, "socks5") || strings.EqualFold(u.Scheme, "socks5h")) {
			blocked++
			continue
		}
		kept = append(kept, e)
	}
	return kept, blocked
}

func (s *Server) saveProxyPool(st proxyPoolState) error {
	return saveProxyPoolState(s.m.pg, st)
}

// saveProxyPoolState는 saveProxyPool의 패키지 수준 버전으로 Manager 시작 때의 자동 탐지용.
func saveProxyPoolState(pg *pgdb.DB, st proxyPoolState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := pg.SetSetting(settingProxyPoolEntries, string(raw)); err != nil {
		return err
	}
	if err := pg.SetSetting(settingProxyPoolStrategy, st.Strategy); err != nil {
		return err
	}
	enabled := "true"
	if !st.Enabled {
		enabled = "false"
	}
	return pg.SetSetting(settingProxyPoolEnabled, enabled)
}

// applyProxyPool은 설정을 실행 상태에 적용: 총 스위치가 꺼지면 「풀 비어 있음」과 같은 뜻(전역 프록시/직접 연결로 폴백).
func (s *Server) applyProxyPool(st proxyPoolState) error {
	t := s.m.traffic
	if t == nil {
		return nil
	}
	entries, blocked := s.effectivePoolEntries(&st)
	if blocked > 0 {
		log.Printf("[proxypool] socks5 상류 %d건 건너뜀(기본 비활성; 활성화하려면 proxypool_allow_socks5를 켜세요)", blocked)
	}
	var err error
	if !st.Enabled {
		err = t.SetProxyPool(nil, st.Strategy)
	} else {
		err = t.SetProxyPool(entries, st.Strategy)
	}
	if err != nil {
		return err
	}
	// 풀은 제자리 갱신(차단 상태 유지)이므로 현재 차단 상태를 동기로 저장.
	// 아니면 페이지 저장 후 settings에 옛 스냅샷이 남아 재시작 때 불일치 상태로 복원된다.
	s.m.persistProxyBreaks()
	s.refreshAgentsForEgressChange()
	return nil
}

// refreshAgentsForEgressChange는 「트래픽 캡처 꺼짐」일 때 Agent를 다시 만든다: 출구 주소는 Agent를 만들 때
// worker의 HTTP_PROXY에 구워지므로 풀을 바꾸면 다시 조립해야 적용.
// 캡처 켜짐이면 프록시 주소가 상수(MITM 로컬 포트)이고 풀은 MITM 훅에서 요청마다 선택해 재생성 불필요.
func (s *Server) refreshAgentsForEgressChange() {
	if s.m == nil || s.m.TrafficEnabled() {
		return
	}
	s.cfgMu.Lock()
	cfg, on := s.llmCfg, s.llmOn
	s.cfgMu.Unlock()
	if !on {
		return
	}
	if err := s.applyLLM(cfg); err != nil {
		log.Printf("[proxypool] 출구 변경 후 Agent 재구축 실패: %v", err)
	}
}

// proxyPoolGet은 현재 설정(실행 상태: 차단 카운트/마스킹/최근 검증 포함)을 반환.
func (s *Server) proxyPoolGet(w http.ResponseWriter, r *http.Request) {
	st := s.loadProxyPool()
	running := []traffic.PoolEntry{}
	if t := s.m.traffic; t != nil {
		running = t.ProxyPoolStatus()
	}
	s.m.proxyCheckMu.Lock()
	last := s.m.proxyCheckLast
	s.m.proxyCheckMu.Unlock()
	eff, socks5Blocked := s.effectivePoolEntries(st)
	writeJSON(w, 200, map[string]any{
		"entries":                st.Entries,
		"strategy":               st.Strategy,
		"enabled":                st.Enabled,
		"total":                  len(st.Entries),
		"effective_total":        len(eff),
		"socks5_blocked":         socks5Blocked,
		"socks5_allowed":         s.socks5Allowed(),
		"running":                running,
		"usable":                 s.usableProxyCount(running),
		"capturing":              s.m.TrafficEnabled(),
		"check_target":           settingOr(s.m.pg, settingProxyCheckTarget, defaultProxyCheckTarget),
		"health_minutes":         intSetting(s.m.pg, settingProxyHealthMinutes, defaultProxyHealthMinutes),
		"health_cooldown":        intSetting(s.m.pg, settingProxyHealthCooldown, defaultProxyHealthCooldown),
		"last_check":             last,
		"strict":                 s.m.traffic != nil && s.m.traffic.StrictEgress(),
		"direct_record_fallback": s.m.traffic != nil && s.m.traffic.DirectRecordFallback(),
		// effective_proxy는 Agent/Bash/WebFetch가 지금 실제로 받는 출구(자격 증명 마스킹)로
		// 「프록시 설정 후 직접 연결로 폴백하지 않았는지」 확인용. 빈 문자열 = 직접 연결.
		"effective_proxy": maskProxyURL(s.m.ProxyAddr()),
		// 녹화 프록시 준비 상태: 시작 실패 때 페이지에서 원인을 바로 볼 수 있게(풀/전역으로 폴백/엄격 끔)
		// 대상 요청이 영문 모르게 실패하는 것만 보지 않게.
		"recorder_ready": s.m.RecorderReady(),
		"recorder_error": s.m.RecorderError(),
	})
}

// maskProxyURL은 프록시 주소의 계정 비밀번호를 마스킹해 상태 API가 돌려줌.
// preserveMaskedProxy는 제출 값이 마스킹 형태(비밀번호 부분이 ***)인지 판정.
// 맞으면 true를 반환하며 호출 측은 *** 를 쓰지 말고 저장된 옛 값을 유지해야 함.
// (내부판 v0.12.69 장점, 6차 A5 동반.)
func preserveMaskedProxy(submitted string) bool {
	u, err := url.Parse(strings.TrimSpace(submitted))
	if err != nil || u.User == nil {
		return false
	}
	user, hasPass := u.User.Password()
	if !hasPass {
		// 비밀번호 부분 없음: userinfo 자체가 마스킹인지 확인(url.User("***") 형태).
		return u.User.Username() == "***"
	}
	return user == "***"
}

func maskProxyURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	u.User = url.User("***")
	return u.String()
}

// usableProxyCount는 「차단되지 않은」 항목 수를 셈(running에서 break_remaining==0).
func (s *Server) usableProxyCount(running []traffic.PoolEntry) int {
	n := 0
	for _, e := range running {
		if e.BreakRemaining == 0 {
			n++
		}
	}
	return n
}

// settingOr는 문자열 설정을 읽고 없거나 비면 기본값.
func settingOr(pg *pgdb.DB, key, def string) string {
	v, ok, err := pg.GetSetting(key)
	if err != nil || !ok || strings.TrimSpace(v) == "" {
		return def
	}
	return strings.TrimSpace(v)
}

// proxyPoolPut은 설정을 전체 교체하고 핫 적용.
func (s *Server) proxyPoolPut(w http.ResponseWriter, r *http.Request) {
	// Enabled는 「안 보냄」과 「명시적 false」를 구분하려 포인터: 옛 클라이언트가 안 보내면 원래 값 유지.
	var in struct {
		Entries  []traffic.PoolEntry `json:"entries"`
		Strategy string              `json:"strategy"`
		Enabled  *bool               `json:"enabled"`
		Strict   *bool               `json:"strict"`
		// ConfirmClear는 「비어 있지 않은 풀을 비우기」의 명시적 확인. 페이지 상태가 낡았을 때(GET 실패 / 옛 탭)
		// entries=[]를 잘못 저장하면 풀 전체가 조용히 지워지므로 호출 측이 명확히 확인해야 함.
		ConfirmClear bool `json:"confirm_clear"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if in.Entries == nil {
		in.Entries = []traffic.PoolEntry{}
	}
	st := proxyPoolState{Entries: in.Entries, Strategy: in.Strategy, Enabled: true}
	prev := s.loadProxyPool()
	if len(st.Entries) == 0 && len(prev.Entries) > 0 && !in.ConfirmClear {
		writeErr(w, 400, "프록시 풀을 비우려면 confirm_clear=true가 필요합니다(페이지 상태 만료로 인한 오삭제 방지); 비활성화만 하려면 enabled=false를 넘기세요")
		return
	}
	if st.Strategy == "" {
		st.Strategy = prev.Strategy
	}
	if in.Enabled != nil {
		st.Enabled = *in.Enabled
	} else {
		st.Enabled = prev.Enabled
	}
	// 검증: URL 해석 가능, 가중치 하한, 이름 중복 제거와 공백 정리
	seen := map[string]bool{}
	for i := range st.Entries {
		e := &st.Entries[i]
		norm, err := traffic.ValidateProxyURL(e.URL)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		// 규범화한 URL로 통일 저장: 아니면 "1.2.3.4:8080"과 "http://1.2.3.4:8080"이 서로 다른
		// 프록시로 취급되고 일괄 가져오기 중복 제거도 어긋난다(가져올수록 중복 항목 증가).
		e.URL = norm.String()
		if err := s.validateProxyScheme(e.URL); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		if s.proxyLoopsToRecorder(e.URL) {
			writeErr(w, 400, "프록시 항목은 기록 프록시 자신을 가리킬 수 없습니다(요청 루프가 생겨 502/트래픽 미기록으로 나타남)")
			return
		}
		if e.Weight < 1 {
			e.Weight = 1
		}
		if seen[e.URL] {
			writeErr(w, 400, "중복된 프록시 주소: "+e.URL)
			return
		}
		seen[e.URL] = true
	}
	if err := s.applyProxyPool(st); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := s.saveProxyPool(st); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// 엄격 출구 스위치는 풀 항목과 독립: 명시적으로 보내면 영속화하고 즉시 적용(페이지 「저장 및 핫 적용」).
	if in.Strict != nil && s.m.traffic != nil {
		val := "true"
		if !*in.Strict {
			val = "false"
		}
		if err := s.m.pg.SetSetting(settingEgressStrict, val); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		s.m.traffic.SetStrictEgress(*in.Strict)
		// 엄격 스위치는 ProxyAddr를 바꿀 수 있고(보초 주소가 될 수 있음) Agent의 HTTP_PROXY는
		// Agent 생성 때 고정이라 다시 만들어야 즉시 적용.
		s.refreshAgentsForEgressChange()
	}
	s.proxyPoolGet(w, r)
}

// --- 일괄 가져오기 ---

type proxyBulkInvalid struct {
	Line   int    `json:"line"`
	Raw    string `json:"raw"`
	Reason string `json:"reason"`
}

// parseProxyLine은 프록시 한 줄을 해석. 지원 형태(사용자가 유료 사이트에서 내보내는 흔한 형식):
//
//	1.2.3.4:8080
//	http://1.2.3.4:8080  /  socks5://user:pass@1.2.3.4:1080
//	1.2.3.4:8080:user:pass
//	이름 | 1.2.3.4:8080     (이름은 세로줄로 구분해 URL의 콜론과 혼동 방지)
//	#로 시작하거나 빈 줄 = 주석
//
// scheme을 생략하면 일괄 http를 붙임 — socks5는 명시해야 하며 아니면 http 프록시로 취급돼 연결 실패.
func parseProxyLine(raw string) (name, u string, comment bool, err error) {
	line := strings.TrimSpace(raw)
	if line == "" {
		return "", "", true, nil
	}
	if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
		return "", "", true, nil
	}
	if i := strings.Index(line, "|"); i >= 0 {
		name = strings.TrimSpace(line[:i])
		line = strings.TrimSpace(line[i+1:])
	}
	// host:port:user:pass(가장 흔한 유료 업체 내보내기 형식)
	if strings.Count(line, ":") == 3 && !strings.Contains(line, "://") {
		parts := strings.SplitN(line, ":", 4)
		if strings.Contains(parts[0], ".") && parts[1] != "" {
			u = fmt.Sprintf("http://%s:%s@%s:%s", parts[2], parts[3], parts[0], parts[1])
			return name, u, false, nil
		}
	}
	if strings.HasPrefix(strings.ToLower(line), "socks://") {
		line = "socks5://" + line[len("socks://"):]
	}
	if !strings.Contains(line, "://") {
		line = "http://" + line
	}
	if _, err := url.Parse(line); err != nil {
		return name, line, false, err
	}
	return name, line, false, nil
}

// proxyPoolBulk는 일괄 가져오기. mode=append 추가(기본), replace 전체 교체.
// verify는 기본 켬: 건별로 그 프록시를 통해 check_target을 요청해 안 붙는 줄은 **가져오지 않고** 줄마다 이유를 설명
// (사용자 요청: 「가져올 때 안 붙는 것은 들어가지 않게」). check_target 자체가 직접 연결로
// 불통이면(내부망/차단) 검증을 자동으로 건너뛰고 응답에 경고하며, 생존 확인 환경이 고장 났다고 묶음 전체를 버리지 않는다.
// 줄별 결과를 반환해 프런트엔드가 어느 줄이 왜 틀렸는지 명확히 가리킬 수 있게.
func (s *Server) proxyPoolBulk(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text             string `json:"text"`
		Mode             string `json:"mode"`
		Strategy         string `json:"strategy"`
		Weight           int    `json:"weight"`
		Verify           *bool  `json:"verify"`
		VerifyTimeoutSec int    `json:"verify_timeout_seconds"`
		Enabled          *bool  `json:"enabled"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	req.Mode = strings.TrimSpace(req.Mode)
	if req.Mode == "" {
		req.Mode = "append"
	}
	if req.Mode != "append" && req.Mode != "replace" {
		writeErr(w, 400, "mode는 append 또는 replace만 가능합니다")
		return
	}
	weight := req.Weight
	if weight < 1 {
		weight = 1
	}

	st := s.loadProxyPool()
	if req.Mode == "replace" {
		st.Entries = []traffic.PoolEntry{}
	}
	if req.Enabled != nil {
		st.Enabled = *req.Enabled
	}
	byURL := map[string]int{}
	for i, e := range st.Entries {
		byURL[e.URL] = i
	}

	var invalid []proxyBulkInvalid
	added, updated := 0, 0
	// incoming은 이번 텍스트에서 해석한 모든 항목(신규 + 기존)을 기록. 두 경로 모두 생존 확인:
	// 신규가 안 붙으면 버리고 기존이 안 붙으면 비활성(사용자 데이터는 안 지우지만 출구 선택에도 더 참여 안 함).
	type incomingEntry struct {
		line  int
		entry traffic.PoolEntry
		isNew bool
	}
	var incoming []incomingEntry
	lines := strings.Split(req.Text, "\n")
	for i, ln := range lines {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		name, raw, isComment, _ := parseProxyLine(ln)
		if isComment {
			continue
		}
		norm, verr := traffic.ValidateProxyURL(raw)
		if verr != nil {
			invalid = append(invalid, proxyBulkInvalid{Line: i + 1, Raw: strings.TrimSpace(ln), Reason: verr.Error()})
			continue
		}
		if serr := s.validateProxyScheme(norm.String()); serr != nil {
			invalid = append(invalid, proxyBulkInvalid{Line: i + 1, Raw: strings.TrimSpace(ln), Reason: serr.Error()})
			continue
		}
		if s.proxyLoopsToRecorder(norm.String()) {
			invalid = append(invalid, proxyBulkInvalid{Line: i + 1, Raw: strings.TrimSpace(ln),
				Reason: "기록 프록시 자신을 가리킴(요청 루프가 생김)"})
			continue
		}
		if name == "" {
			name = norm.Host
		}
		key := norm.String()
		if idx, ok := byURL[key]; ok {
			st.Entries[idx].Name = name
			st.Entries[idx].Enabled = true
			if st.Entries[idx].Weight < 1 {
				st.Entries[idx].Weight = weight
			}
			updated++
			incoming = append(incoming, incomingEntry{line: i + 1, entry: st.Entries[idx], isNew: false})
			continue
		}
		e := traffic.PoolEntry{URL: key, Name: name, Enabled: true, Weight: weight}
		st.Entries = append(st.Entries, e)
		byURL[key] = len(st.Entries) - 1
		added++
		incoming = append(incoming, incomingEntry{line: i + 1, entry: e, isNew: true})
	}

	if req.Mode == "replace" && len(incoming) == 0 {
		// 교체 모드 + 빈 텍스트/전부 무효 줄/주석만: st.Entries는 위에서 이미 비웠으므로
		// 더 내려가면 기존 풀이 정말 지워진다. 여기서 거부하고 원래 풀을 유지해야 함.
		msg := "교체 가져오기에 사용 가능한 프록시가 없어 거부됨(기존 풀을 비우지 않음)"
		if strings.TrimSpace(req.Text) == "" {
			msg = "교체 가져오기 텍스트가 비어 있어 거부됨(기존 풀을 비우지 않음)"
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": msg, "invalid": invalid})
		return
	}

	// --- 가져오기 생존 확인 ---
	verify := true
	if req.Verify != nil {
		verify = *req.Verify
	}
	var rejected []proxyBulkInvalid
	var verifiedOK []string
	verifySkipped, verifyNote := false, ""
	disabled := 0
	if verify && len(incoming) > 0 {
		target := settingOr(s.m.pg, settingProxyCheckTarget, defaultProxyCheckTarget)
		timeout := time.Duration(req.VerifyTimeoutSec) * time.Second
		if timeout <= 0 || timeout > 30*time.Second {
			timeout = importVerifyTimeout
		}
		if !targetReachableDirect(target, 4*time.Second) {
			// 생존 확인 환경 자체가 사용 불가: 묶음 전체를 잘못 죽이느니 전부 가져오는 편이 낫다.
			verifySkipped = true
			verifyNote = "검증 대상 " + target + " 직접 연결 도달 불가, 이번에는 연결성 검증 건너뜀(설정 페이지에서 proxypool_check_target 변경 가능)"
		} else {
			entries := make([]traffic.PoolEntry, len(incoming))
			for i, f := range incoming {
				entries[i] = f.entry
			}
			results := probeProxies(context.Background(), entries, target, timeout, importVerifyConcurrency)
			dropNew := map[string]bool{}
			disableExisting := map[string]bool{}
			for i, res := range results {
				if res.OK {
					verifiedOK = append(verifiedOK, incoming[i].entry.URL)
					continue
				}
				if incoming[i].isNew {
					dropNew[incoming[i].entry.URL] = true
				} else {
					disableExisting[incoming[i].entry.URL] = true
				}
				reason := res.Error
				if !incoming[i].isNew {
					reason = "비활성화됨(연결 안 됨): " + reason
					disabled++
				}
				rejected = append(rejected, proxyBulkInvalid{
					Line:   incoming[i].line,
					Raw:    maskProxy(incoming[i].entry.URL),
					Reason: reason,
				})
			}
			if len(dropNew) > 0 || len(disableExisting) > 0 {
				kept := st.Entries[:0]
				for _, e := range st.Entries {
					if dropNew[e.URL] {
						continue
					}
					if disableExisting[e.URL] {
						e.Enabled = false
					}
					kept = append(kept, e)
				}
				st.Entries = kept
				added -= len(dropNew)
				if added < 0 {
					added = 0
				}
			}
		}
	}

	if req.Mode == "replace" && len(st.Entries) == 0 {
		// 생존 확인이 새 프록시를 전부 사망 판정해도 풀을 비우면 안 됨(아니면 사용자는 가져오기만 실패하고
		// 동작 중인 옛 풀까지 잃는다).
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": "교체 가져온 프록시가 모두 생존 검증을 통과하지 못해 기존 풀을 유지함", "invalid": invalid, "rejected": rejected,
		})
		return
	}
	if req.Strategy != "" {
		st.Strategy = req.Strategy
	}
	if err := s.applyProxyPool(*st); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	// 생존 확인을 통과한 항목은 옛 차단을 해제해야 함: applyProxyPool은 URL로 옛 항목의
	// breakOpen을 계승하므로 여기서 안 지우면 페이지에 「확인 성공인데 사용 가능 0」이 뜬다.
	if len(verifiedOK) > 0 && s.m != nil && s.m.traffic != nil {
		for _, u := range verifiedOK {
			s.m.traffic.ProxyPoolClearBreak(u)
		}
		s.m.persistProxyBreaks()
	}
	if err := s.saveProxyPool(*st); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	out := map[string]any{
		"ok": true, "added": added, "updated": updated, "invalid": invalid,
		"rejected": rejected, "disabled": disabled, "total": len(st.Entries),
		"verified": verify && !verifySkipped,
	}
	if verifySkipped {
		out["verify_skipped"] = verifyNote
	}
	writeJSON(w, 200, out)
}

// targetReachableDirect는 생존 확인 대상이 「본기 직접 연결」로 닿는지 판정 — 안 닿으면 확인이 무의미
// (모든 프록시가 오류)하므로 묶음을 사망 판정하지 말고 건너뛰어야 함.
func targetReachableDirect(target string, timeout time.Duration) bool {
	if strings.TrimSpace(target) == "" {
		return false
	}
	// 직접 연결 강제: 설치 환경의 HTTP_PROXY/HTTPS_PROXY가 기본 Transport를 오염시켜
	// 「대상 직접 연결 가능」을 오판하게 한다(프록시 경유 가능 ≠ 직접 연결 가능). 확인 결과가 왜곡됨.
	hc := &http.Client{
		Timeout:   timeout,
		Transport: &http.Transport{Proxy: nil},
	}
	resp, err := hc.Get(target)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return true
}

// probeProxies는 지정한 동시성/타임아웃으로 프록시 묶음을 검증(가져오기 생존 확인 전용: 수동 검증보다 동시성이 높음).
func probeProxies(ctx context.Context, entries []traffic.PoolEntry, target string, timeout time.Duration, concurrency int) []proxyCheckResult {
	if concurrency < 1 {
		concurrency = importVerifyConcurrency
	}
	results := make([]proxyCheckResult, len(entries))
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i, e := range entries {
		masked := maskProxy(e.URL)
		wg.Add(1)
		go func(idx int, entry traffic.PoolEntry, echo string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = checkOneProxy(ctx, idx, echo, entry.URL, target, timeout)
		}(i, e, masked)
	}
	wg.Wait()
	return results
}

// --- 연결성 검증 ---

type proxyCheckResult struct {
	Index     int    `json:"index"`
	URL       string `json:"url"` // 마스킹
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	ExitIP    string `json:"exit_ip,omitempty"`
	Error     string `json:"error,omitempty"`
	CheckedAt string `json:"checked_at"`
}

// proxyPoolCheck는 지정(또는 전체) 프록시의 실제 사용 가능성을 검증. 결과를 메모리 상태의
// last_ok/last_fail에 다시 쓰고 실패는 바로 차단 — 「한 번에 사용 가능한 것만 거르기」가 이 결과 위에 있다.
func (s *Server) proxyPoolCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URLs        []string `json:"urls"` // 빈 값 = 활성화된 모든 항목
		Target      string   `json:"target"`
		TimeoutSec  int      `json:"timeout_seconds"`
		BreakOnFail bool     `json:"break_on_fail"`
	}
	_ = decode(r, &req)
	st := s.loadProxyPool()
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = settingOr(s.m.pg, settingProxyCheckTarget, defaultProxyCheckTarget)
	}
	timeout := time.Duration(req.TimeoutSec) * time.Second
	if timeout <= 0 || timeout > 30*time.Second {
		timeout = defaultProxyCheckTimeout
	}

	want := map[string]bool{}
	for _, u := range req.URLs {
		want[u] = true
	}
	type pick struct {
		index int // 전체 entries에서의 인덱스: 프런트엔드의 선택/삭제 무효화가 의존하므로 부분 집합 인덱스면 안 됨
		entry traffic.PoolEntry
	}
	selected := make([]pick, 0, len(st.Entries))
	for i, e := range st.Entries {
		if len(want) > 0 && !want[e.URL] {
			continue
		}
		selected = append(selected, pick{index: i, entry: e})
	}
	results := make([]proxyCheckResult, len(selected))
	sem := make(chan struct{}, proxyCheckConcurrency)
	var wg sync.WaitGroup
	for i, sel := range selected {
		// 마스킹 URL은 표시용. 실제 자격 증명은 요청 때만 사용.
		masked := maskProxy(sel.entry.URL)
		wg.Add(1)
		go func(slot int, fullIndex int, entry traffic.PoolEntry, echo string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[slot] = checkOneProxy(context.Background(), fullIndex, echo, entry.URL, target, timeout)
		}(i, sel.index, sel.entry, masked)
	}
	wg.Wait()

	// 검증 결과를 풀 상태에 다시 씀(성공이면 연속 실패 초기화, 실패면 필요 시 차단)해 다음 Pick이
	// 바로 나쁜 출구를 피하고 페이지의 last_ok/last_fail도 갱신.
	t := s.m.traffic
	cooldown := time.Duration(intSetting(s.m.pg, settingProxyHealthCooldown, defaultProxyHealthCooldown)) * time.Minute
	for i, res := range results {
		if t == nil {
			continue
		}
		raw := selected[i].entry.URL
		if res.OK {
			t.ProxyPoolReportOK(raw)
		} else if req.BreakOnFail {
			t.ProxyPoolMarkBad(raw, cooldown)
		} else {
			t.ProxyPoolReportFail(raw)
		}
	}

	// UI가 타임스탬프를 보여주도록 「최근 점검」을 한 번 기록.
	s.m.proxyCheckMu.Lock()
	s.m.proxyCheckLast = map[string]any{
		"at":       time.Now().Format(time.RFC3339),
		"target":   target,
		"count":    len(results),
		"ok_count": countOK(results),
	}
	s.m.proxyCheckMu.Unlock()
	s.m.persistProxyBreaks() // 수동 검증도 저장해 재시작 후에도 죽은 프록시를 건너뜀

	writeJSON(w, 200, map[string]any{
		"target":        target,
		"entries_total": len(st.Entries),
		"results":       results,
	})
}

func countOK(list []proxyCheckResult) int {
	n := 0
	for _, r := range list {
		if r.OK {
			n++
		}
	}
	return n
}

// s_probeAll은 상위 묶음을 동시에 검증. 수동 검증과 백그라운드 상태 점검이 같은 탐지 로직을 공유 —
// 두 경로의 「사용 가능」 이해가 같아야 하며, 아니면 페이지는 가능인데 실제는 불통이 된다.
func s_probeAll(ctx context.Context, m *Manager, entries []traffic.PoolEntry, target string) []proxyCheckResult {
	results := make([]proxyCheckResult, len(entries))
	sem := make(chan struct{}, proxyCheckConcurrency)
	var wg sync.WaitGroup
	for i, e := range entries {
		masked := maskProxy(e.URL)
		wg.Add(1)
		go func(idx int, entry traffic.PoolEntry, echo string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = checkOneProxy(ctx, idx, echo, entry.URL, target, defaultProxyCheckTimeout)
		}(i, e, masked)
	}
	wg.Wait()
	return results
}

// checkOneProxy는 그 프록시를 통해 target을 요청하고 소요 시간과 출구 IP를 기록.
func checkOneProxy(ctx context.Context, idx int, masked, raw, target string, timeout time.Duration) proxyCheckResult {
	res := proxyCheckResult{Index: idx, URL: masked, CheckedAt: time.Now().Format(time.RFC3339)}
	proxyURL, err := traffic.ValidateProxyURL(raw)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	transport := &http.Transport{}
	switch proxyURL.Scheme {
	case "socks5", "socks5h":
		// SOCKS5는 x/net/proxy 다이얼에 맡김: http.Transport는 HTTP 프록시만 인식.
		transport.Proxy = nil
		transport.DialContext = func(c context.Context, network, addr string) (net.Conn, error) {
			return socksDial(c, proxyURL, addr)
		}
	default:
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	hc := &http.Client{Timeout: timeout, Transport: transport}
	qctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(qctx, http.MethodGet, target, nil)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	start := time.Now()
	resp, err := hc.Do(req)
	res.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	res.OK = resp.StatusCode >= 200 && resp.StatusCode < 400
	if !res.OK {
		res.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return res
	}
	res.ExitIP = extractIP(string(body))
	return res
}

// socksDial은 SOCKS5 프록시를 통해 addr로 연결을 만든다.
func socksDial(ctx context.Context, proxyURL *url.URL, addr string) (net.Conn, error) {
	var auth *proxy.Auth
	if proxyURL.User != nil {
		pass, _ := proxyURL.User.Password()
		auth = &proxy.Auth{User: proxyURL.User.Username(), Password: pass}
	}
	dialer, err := proxy.SOCKS5("tcp", proxyURL.Host, auth, proxy.Direct)
	if err != nil {
		return nil, err
	}
	if cd, ok := dialer.(proxy.ContextDialer); ok {
		return cd.DialContext(ctx, "tcp", addr)
	}
	return dialer.Dial("tcp", addr)
}

// extractIP는 탐지 응답에서 출구 IP를 뽑음(못 뽑으면 비워 두며 사용 가능 판정에 영향 없음).
func extractIP(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	for _, key := range []string{`"ip"`, `"origin"`, `"query"`} {
		if i := strings.Index(s, key); i >= 0 {
			rest := s[i+len(key):]
			if j := strings.IndexAny(rest, "\"'"); j >= 0 {
				rest = rest[j+1:]
			}
			if k := strings.IndexAny(rest, "\"'} \n"); k >= 0 {
				rest = rest[:k]
			}
			if looksLikeIP(rest) {
				return rest
			}
		}
	}
	if looksLikeIP(s) {
		return s
	}
	return ""
}

func looksLikeIP(v string) bool {
	v = strings.Trim(v, " \t\r\n\"'[]{}")
	if v == "" {
		return false
	}
	return net.ParseIP(v) != nil
}

// maskProxy는 자격 증명을 숨기며 표시 전용(사용자 이름 유지, 비밀번호는 ****로 교체).
func maskProxy(raw string) string {
	u, err := traffic.ValidateProxyURL(raw)
	if err != nil {
		return raw
	}
	if u.User != nil {
		if _, has := u.User.Password(); has {
			u.User = url.UserPassword(u.User.Username(), "****")
		}
	}
	return u.String()
}
