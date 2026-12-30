package db

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// 자산 차단 규칙의 매칭/집행 계층. asset_intercept.go는 규칙 저장만 맡고, 여기서는
// 「대상 자산」의 도메인/IP/URL을 활성 규칙과 매칭한다. agent 도구(add_intent,
// insert_assets)가 인텐트를 내리거나 자산을 넣기 전에 호출하며, 걸리면 거부한다.

// AssetInterceptKindLabel은 agent에게 주는 안내 메시지에 쓸 kind의 표시 라벨을 반환한다.
func AssetInterceptKindLabel(kind string) string {
	switch kind {
	case "exact_domain":
		return "도메인(완전 일치)"
	case "exact_ip":
		return "IP(완전 일치)"
	case "exact_url":
		return "URL(완전 일치)"
	case "fuzzy_domain":
		return "도메인(퍼지)"
	case "fuzzy_ip":
		return "IP(퍼지)"
	case "fuzzy_url":
		return "URL(퍼지)"
	case "cidr":
		return "CIDR 대역"
	}
	return kind
}

// Reason은 읽기 쉬운 적중 사유를 반환한다. 형태: 자산 차단 규칙 적중 [도메인(퍼지): .gov.cn](비고).
func (r AssetInterceptRule) Reason() string {
	s := fmt.Sprintf("자산 인터셉트 규칙 적중 [%s: %s]", AssetInterceptKindLabel(r.Kind), r.Pattern)
	if note := strings.TrimSpace(r.Note); note != "" {
		s += "（" + note + "）"
	}
	return s
}

// matchOne은 활성 규칙 하나가 주어진 도메인/IP/URL 후보 문자열에 걸리는지 판단하고 걸린 구체 값을 반환한다.
func matchOne(r AssetInterceptRule, domains, ips, urls []string) (string, bool) {
	p := strings.TrimSpace(r.Pattern)
	if p == "" {
		return "", false
	}
	switch r.Kind {
	case "exact_domain":
		for _, d := range domains {
			if strings.EqualFold(strings.TrimSpace(d), p) {
				return d, true
			}
		}
	case "exact_ip":
		for _, ip := range ips {
			if strings.TrimSpace(ip) == p {
				return ip, true
			}
		}
	case "exact_url":
		for _, u := range urls {
			if strings.TrimSpace(u) == p {
				return u, true
			}
		}
	case "fuzzy_domain":
		lp := strings.ToLower(p)
		for _, d := range domains {
			if d != "" && strings.Contains(strings.ToLower(d), lp) {
				return d, true
			}
		}
	case "fuzzy_ip":
		for _, ip := range ips {
			if ip != "" && strings.Contains(ip, p) {
				return ip, true
			}
		}
	case "fuzzy_url":
		lp := strings.ToLower(p)
		for _, u := range urls {
			if u != "" && strings.Contains(strings.ToLower(u), lp) {
				return u, true
			}
		}
	case "cidr":
		_, ipnet, err := net.ParseCIDR(p)
		if err != nil {
			return "", false
		}
		for _, ip := range ips {
			if pip := net.ParseIP(strings.TrimSpace(ip)); pip != nil && ipnet.Contains(pip) {
				return ip, true
			}
		}
	}
	return "", false
}

// MatchAssetInterceptRules는 주어진 도메인/IP/URL 후보에 처음 걸리는 활성 규칙과 걸린 구체 값을 반환한다.
// insert_assets가 원본 입력(아직 DB에 없는 assetInputItem)을 매칭할 때 쓴다.
func MatchAssetInterceptRules(rules []AssetInterceptRule, domains, ips, urls []string) (AssetInterceptRule, string, bool) {
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		if v, ok := matchOne(r, domains, ips, urls); ok {
			return r, v, true
		}
	}
	return AssetInterceptRule{}, "", false
}

// interceptCandidates는 이미 DB에 있는 자산에서 차단 매칭에 쓸 도메인/IP/URL 후보를 뽑는다.
// URL의 host는 분리해 분류하므로 「URL만 있는」 서비스 자산도 도메인/IP 규칙에 걸린다.
func (a *Asset) interceptCandidates() (domains, ips, urls []string) {
	add := func(dst *[]string, s string) {
		if s = strings.TrimSpace(s); s != "" {
			*dst = append(*dst, s)
		}
	}
	add(&domains, a.Domain)
	add(&domains, a.RootDomain)
	for _, d := range a.BoundDomains {
		add(&domains, d)
	}
	add(&ips, a.IP)
	add(&urls, a.URL)
	if a.URL != "" {
		if u, err := url.Parse(a.URL); err == nil {
			if h := u.Hostname(); h != "" {
				if net.ParseIP(h) != nil {
					add(&ips, h)
				} else {
					add(&domains, h)
				}
			}
		}
	}
	return domains, ips, urls
}

// InterceptLabel은 agent에게 주는 안내 메시지용 자산의 짧은 식별자를 반환한다.
func (a *Asset) InterceptLabel() string {
	var target string
	switch {
	case a.Domain != "":
		target = a.Domain
	case a.URL != "":
		target = a.URL
	case a.IP != "":
		target = a.IP
	default:
		target = fmt.Sprintf("#%d", a.ID)
	}
	return fmt.Sprintf("자산#%d[%s] %s", a.ID, a.Type, target)
}

// hasEnabledRule은 규칙 집합에 활성 규칙이 하나라도 있는지 판단한다.
func hasEnabledRule(rules []AssetInterceptRule) bool {
	for _, r := range rules {
		if r.Enabled {
			return true
		}
	}
	return false
}

// AssetGateDecision은 「먼저 차단, 다음 허용」 게이트가 후보 문자열 묶음에 내린 판정 결과다.
type AssetGateDecision struct {
	Allowed bool
	Reason  string // 거부 사유(자산 식별자 제외). Allowed=true이면 비어 있다
}

// EvaluateAssetGate는 작업 단위 게이트 판정을 수행한다:
//  1. 활성 blockRules에 하나라도 걸리면 → 거부(차단 사유).
//  2. 그렇지 않고 allowRules에 활성 항목이 있는데 모두 걸리지 않으면 → 거부(허용 범위 밖).
//  3. 그 외에는 통과.
//
// allowRules가 비었거나 활성 항목이 없으면 허용 게이트는 동작하지 않는다(화이트리스트를 켜지 않고 모두 통과).
// 「허용 규칙 미설정」 때문에 모든 자산이 막히는 것을 피한다.
func EvaluateAssetGate(blockRules, allowRules []AssetInterceptRule, domains, ips, urls []string) AssetGateDecision {
	if rule, _, ok := MatchAssetInterceptRules(blockRules, domains, ips, urls); ok {
		return AssetGateDecision{Allowed: false, Reason: rule.Reason()}
	}
	if hasEnabledRule(allowRules) {
		if _, _, ok := MatchAssetInterceptRules(allowRules, domains, ips, urls); !ok {
			return AssetGateDecision{Allowed: false, Reason: "작업 허용(화이트리스트) 범위에 없어 테스트가 허용되지 않습니다"}
		}
	}
	return AssetGateDecision{Allowed: true}
}

// AssetInterceptHit는 게이트에 거부된 자산(차단 적중 또는 허용 범위 밖)을 설명한다.
type AssetInterceptHit struct {
	Asset  *Asset
	Reason string // 읽기 쉬운 사유
}

// Describe는 읽기 쉬운 설명을 반환한다: 자산 정보 + 사유.
func (h AssetInterceptHit) Describe() string {
	return fmt.Sprintf("%s → %s", h.Asset.InterceptLabel(), h.Reason)
}

// ListAssetInterceptRules는 *DB의 같은 이름 메서드를 그대로 전달해, AssetStore만 가진 호출자
// (agent 도구 등)도 규칙을 읽을 수 있게 한다.
func (s *AssetStore) ListAssetInterceptRules() ([]AssetInterceptRule, error) {
	return s.db.ListAssetInterceptRules()
}

// gateRules assembles the effective rules for one task: global ∪ task block,
// and the task-level allow list. Both CheckAssetsIntercept (by id) and
// CheckAssetCandidatesIntercept (pre-insert coordinates) use this so the
// 「先拦截后允许」 semantics never diverge.
func (s *AssetStore) gateRules(taskID int64) (block, allow []AssetInterceptRule, err error) {
	blockRules, err := s.db.ListAssetInterceptRules()
	if err != nil {
		return nil, nil, err
	}
	if taskID > 0 {
		tb, ta, err := s.TaskInterceptRulesSplit(taskID)
		if err != nil {
			return nil, nil, err
		}
		blockRules = append(blockRules, tb...)
		allow = ta
	}
	return blockRules, allow, nil
}

// CheckAssetCandidatesIntercept는 자산이 DB에 들어가기 전에 좌표 기준으로 게이트를 판정하며,
// insert_assets / discovery_ingest처럼 「먼저 검증 후 기록」하는 진입점에서 쓴다.
func (s *AssetStore) CheckAssetCandidatesIntercept(taskID int64, domains, ips, urls []string) (bool, string, error) {
	blockRules, allowRules, err := s.gateRules(taskID)
	if err != nil {
		return false, "", err
	}
	if len(blockRules) == 0 && !hasEnabledRule(allowRules) {
		return true, "", nil // 차단 규칙도 없고 활성 허용 규칙도 없으면 → 모두 통과
	}
	d := EvaluateAssetGate(blockRules, allowRules, domains, ips, urls)
	return d.Allowed, d.Reason, nil
}

// CheckAssetsIntercept는 id로 자산을 읽어 「먼저 차단, 다음 허용」 게이트를 하나씩 적용하고 거부된
// 자산을 모두 반환한다. 차단 규칙 = 전역 ∪ 작업 단위 block, 허용 규칙 = 작업 단위 allow(해당 작업만).
// id가 없으면 바로 반환한다. 차단이 scope에 약해지지 않도록 전역 GetByIDs(작업 범위 필터 없음)를 쓴다.
func (s *AssetStore) CheckAssetsIntercept(taskID int64, ids []int64) ([]AssetInterceptHit, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	blockRules, allowRules, err := s.gateRules(taskID)
	if err != nil {
		return nil, err
	}
	// 차단 규칙도 없고 활성 허용 규칙도 없음 → 판정 불필요, 모두 통과.
	if len(blockRules) == 0 && !hasEnabledRule(allowRules) {
		return nil, nil
	}
	assets, err := s.GetByIDs(ids)
	if err != nil {
		return nil, err
	}
	var hits []AssetInterceptHit
	for _, a := range assets {
		domains, ips, urls := a.interceptCandidates()
		if d := EvaluateAssetGate(blockRules, allowRules, domains, ips, urls); !d.Allowed {
			hits = append(hits, AssetInterceptHit{Asset: a, Reason: d.Reason})
		}
	}
	return hits, nil
}
