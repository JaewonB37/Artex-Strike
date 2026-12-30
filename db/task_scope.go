package db

import (
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// ErrTaskScopeNotPending은 승인 동작이 pending이 아닌 행(승인됨/거부됨/없음)에 적용됐음을 뜻한다.
var ErrTaskScopeNotPending = errors.New("scope row is not pending")

// TaskScope is one row of a task's test scope — the coverage denominator and the
// per-task authorization edge. Rows come either from insertAssets (source='auto',
// conservative, one per explicitly-inserted asset) or from the add_task_scope tool
// (source='agent', for company / domain / network / ICP / keyword scope).
const (
	StateScopeApproved = "approved"
	StateScopePending  = "pending"
	StateScopeCoverage = "coverage"
	StateScopeRejected = "rejected"
)

// scope_auto_approve 정책(내부판 v0.12.50에서 이관): agent가 범위를 추가할 때의 자동 승인 기준.
//   - off     : 모두 pending(S1 수동 승인 의미. 공개판의 과거 동작)
//   - covered : 후보가 「승인된 작업 범위 / 승인된 기업 범위」에 이미 덮이면 자동 승인
//   - all     : 모두 자동 승인(위험 범위 검사는 유지: 공용 접미사/지나치게 넓은 대역은 거부)
const (
	ScopeAutoApproveOff     = "off"
	ScopeAutoApproveCovered = "covered"
	ScopeAutoApproveAll     = "all"
)

// NormalizeScopeAutoApprove는 설정 값을 세 정책으로 정규화하며 모르는 값은 covered로 처리한다
// (강한 귀속이 덮으면 자동 승인하는 것이 보수적 기본값이며 전면 허용이 아니다). 공개판 기본값은
// server 계층이 all을 주며(내부판과 일치), 운영자가 설정 페이지에서 off/covered로 되돌릴 수 있다.
func NormalizeScopeAutoApprove(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case ScopeAutoApproveOff, "none", "false":
		return ScopeAutoApproveOff
	case ScopeAutoApproveAll, "always", "true", "on":
		return ScopeAutoApproveAll
	default:
		return ScopeAutoApproveCovered
	}
}

// scopeAutoApproveMode는 조립 때 주입한 정책을 읽는다. 주입이 없으면(테스트/라이브러리 직접 사용) off.
func (s *AssetStore) scopeAutoApproveMode() string {
	if s.scopeAutoApprove == nil {
		return ScopeAutoApproveOff
	}
	return NormalizeScopeAutoApprove(s.scopeAutoApprove())
}

// autoApproveDecision은 현재 정책으로 agent 신청 하나를 자동 승인할지 판단하고 reason에 쓸 감사 설명을
// 반환한다. 수동(operator) 신청은 여기를 거치지 않는다 — 그 자체가 승인 동작이다.
func (s *AssetStore) autoApproveDecision(taskID int64, cand TaskScope, source string) (bool, string) {
	if source != "agent" {
		return false, ""
	}
	switch s.scopeAutoApproveMode() {
	case ScopeAutoApproveAll:
		return true, "[자동 승인] scope_auto_approve=all(전체 허용, 위험 범위 검사는 여전히 적용)"
	case ScopeAutoApproveCovered:
		if covered, evidence := s.scopeCandidateCovered(s.loadScopeCoverage(taskID), cand); covered {
			return true, "[자동 승인] 승인된 귀속과 일치: " + evidence
		}
	}
	return false, ""
}

// appendScopeNote는 reason 끝에 감사 설명을 덧붙이며 운영자/모델의 원래 근거는 남긴다.
func appendScopeNote(reason, note string) string {
	reason = strings.TrimSpace(reason)
	if note == "" {
		return reason
	}
	if reason == "" {
		return note
	}
	return reason + "\n" + note
}

// scopeCoverage는 한 번에 읽은 「승인된 귀속」 스냅샷이며 후보 범위 덮임 판정에 재사용해,
// 후보마다 DB를 조회하지 않는다(Reconcile은 한 번에 pending 수십 행을 평가).
type scopeCoverage struct {
	domains        []string
	nets           []*net.IPNet
	companyDomains []string
	companyNets    []*net.IPNet
	// companyIDs는 작업에 연결된 기업이며, 「기업 자산으로 등록됨」이라는 강한 귀속 증거를 찾는 데 쓴다
	// (자체 APK 도메인, app 자산의 명시적 company_id 등. company_scope에 먼저 넣을 필요 없음).
	companyIDs []int64
}

// loadScopeCoverage는 작업의 승인 범위 + 작업 연결 기업의 승인 범위를 읽는다.
// 작업 연결 기업 = 승인된 kind=company 범위 행 ∪ 작업에 붙은 자산의 company_id.
func (s *AssetStore) loadScopeCoverage(taskID int64) scopeCoverage {
	var cov scopeCoverage
	rows, err := s.db.Query(`SELECT kind, COALESCE(domain,''), COALESCE(net::text,'')
FROM task_scope
WHERE task_id=$1 AND state='approved' AND source <> 'auto'`, taskID)
	if err == nil {
		for rows.Next() {
			var kind, domain, netText string
			if rows.Scan(&kind, &domain, &netText) != nil {
				continue
			}
			switch kind {
			case "ip", "cidr":
				if _, n, e := net.ParseCIDR(netText); e == nil {
					cov.nets = append(cov.nets, n)
				}
			default:
				if d := DomainKey(domain); d != "" {
					cov.domains = append(cov.domains, d)
				}
			}
		}
		rows.Close()
	}
	companyIDs := s.taskCompanyIDs(taskID)
	cov.companyIDs = companyIDs
	if len(companyIDs) == 0 {
		return cov
	}
	rows, err = s.db.Query(`SELECT kind, COALESCE(domain,''), COALESCE(net::text,'')
FROM company_scope WHERE state='approved' AND company_id = ANY($1::bigint[])`, companyIDs)
	if err != nil {
		return cov
	}
	defer rows.Close()
	for rows.Next() {
		var kind, domain, netText string
		if rows.Scan(&kind, &domain, &netText) != nil {
			continue
		}
		switch kind {
		case "ip", "cidr":
			if _, n, e := net.ParseCIDR(netText); e == nil {
				cov.companyNets = append(cov.companyNets, n)
			}
		case "domain":
			if d := DomainKey(domain); d != "" {
				cov.companyDomains = append(cov.companyDomains, d)
			}
		}
	}
	return cov
}

// taskCompanyIDs는 작업과 연결된 기업을 반환한다: 승인된 company 범위 행과 작업 자산에 등록된
// company_id(자산이 작업에 붙었다면 이미 승인 범위 안이다).
func (s *AssetStore) taskCompanyIDs(taskID int64) []int64 {
	rows, err := s.db.Query(`SELECT DISTINCT company_id FROM (
  SELECT company_id FROM task_scope
   WHERE task_id=$1 AND kind='company' AND state='approved' AND company_id IS NOT NULL
  UNION
  SELECT company_id FROM assets
   WHERE $1 = ANY(task_ids) AND company_id IS NOT NULL
) x`, taskID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

// coversDomain reports whether host is the approved domain or one of its
// subdomains. Evidence names the approved row so the audit trail says why.
func (c scopeCoverage) coversDomain(host string) (bool, string) {
	for _, d := range c.domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true, "작업 승인 범위 " + d
		}
	}
	for _, d := range c.companyDomains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true, "기업 승인 범위 " + d
		}
	}
	return false, ""
}

// coversNet reports whether candidate is equal to or a subnet of an approved
// network. A broader candidate (e.g. /16 over an approved /24) is NOT covered.
func (c scopeCoverage) coversNet(candidate *net.IPNet) (bool, string) {
	ones, _ := candidate.Mask.Size()
	for _, n := range c.nets {
		if a, _ := n.Mask.Size(); ones >= a && n.Contains(candidate.IP) {
			return true, "작업 승인 대역 " + n.String()
		}
	}
	for _, n := range c.companyNets {
		if a, _ := n.Mask.Size(); ones >= a && n.Contains(candidate.IP) {
			return true, "기업 승인 대역 " + n.String()
		}
	}
	return false, ""
}

// ownedAssetDomainEvidence는 「기업 자산으로 등록됨」의 강한 귀속 증거를 찾는다: 후보 도메인이 어떤
// 기업 자산의 domain/root_domain과 같거나 그 root_domain 아래에 있다.
func (s *AssetStore) ownedAssetDomainEvidence(companyIDs []int64, host string) (bool, string) {
	if len(companyIDs) == 0 || host == "" {
		return false, ""
	}
	var hit bool
	err := s.db.QueryRow(`SELECT EXISTS(
  SELECT 1 FROM assets
  WHERE company_id = ANY($1::bigint[])
    AND (lower(COALESCE(domain,''))=$2
      OR lower(COALESCE(root_domain,''))=$2
      OR $2 LIKE '%.'||lower(COALESCE(root_domain,'')))
)`, companyIDs, host).Scan(&hit)
	if err != nil || !hit {
		return false, ""
	}
	return true, "기업 자산에 등록된 도메인 " + host
}

// ownedAssetIPEvidence는 단일 호스트 IP가 기업의 등록 자산과 완전히 같을 때만 인정한다. 후보 대역은
// 자산 IP 하나로 덮임을 추론하지 않는다.
func (s *AssetStore) ownedAssetIPEvidence(companyIDs []int64, n *net.IPNet) (bool, string) {
	if len(companyIDs) == 0 || n == nil {
		return false, ""
	}
	ones, bits := n.Mask.Size()
	if ones != bits {
		return false, ""
	}
	ip := n.IP.String()
	var hit bool
	err := s.db.QueryRow(`SELECT EXISTS(
  SELECT 1 FROM assets WHERE company_id = ANY($1::bigint[]) AND COALESCE(ip,'')=$2
)`, companyIDs, ip).Scan(&hit)
	if err != nil || !hit {
		return false, ""
	}
	return true, "기업 자산에 등록된 IP " + ip
}

// scopeCandidateCovered는 후보 범위 하나가 승인된 귀속 증거에 이미 덮이는지 판단한다.
// company / icp / keyword는 넓은 인가 또는 호스트가 아닌 기준이라 covered 모드에서는 pending을 유지하고
// all 모드에서만 자동 승인한다.
func (s *AssetStore) scopeCandidateCovered(cov scopeCoverage, cand TaskScope) (bool, string) {
	switch cand.Kind {
	case "root_domain", "subdomain", "domain":
		host := DomainKey(cand.Domain)
		if host == "" {
			host = DomainKey(cand.Value)
		}
		if host == "" || net.ParseIP(host) != nil || IsAutoScopeInfraHost(host) {
			return false, ""
		}
		if covered, evidence := cov.coversDomain(host); covered {
			return true, evidence
		}
		return s.ownedAssetDomainEvidence(cov.companyIDs, host)
	case "ip", "cidr":
		netText := strings.TrimSpace(cand.Net)
		if netText == "" {
			netText = strings.TrimSpace(cand.Value)
		}
		_, n, err := net.ParseCIDR(netText)
		if err != nil {
			return false, ""
		}
		if covered, evidence := cov.coversNet(n); covered {
			return true, evidence
		}
		return s.ownedAssetIPEvidence(cov.companyIDs, n)
	}
	return false, ""
}


type TaskScope struct {
	ID        int64  `json:"id"`
	TaskID    int64  `json:"task_id"`
	Kind      string `json:"kind"` // company|root_domain|subdomain|ip|cidr|icp|keyword
	CompanyID *int64 `json:"company_id,omitempty"`
	// CompanyName is resolved for kind=company so callers can label a scope row
	// without a second lookup. Empty when the row is not a company reference.
	CompanyName string `json:"company_name,omitempty"`
	Domain      string `json:"domain,omitempty"`
	Net         string `json:"net,omitempty"`
	Value       string `json:"value,omitempty"`
	Source      string `json:"source"`
	// State는 S1 승인 상태다: approved만 인가 화이트리스트에 든다. pending은 운영자를 기다리고,
	// coverage는 커버리지 통계에만 쓰며, rejected는 더 허용하지 않는다.
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// stripHostPort drops a trailing :port from a host:port / ip:port / [ipv6]:port
// value, returning the bare host. Bare hosts, bare IPs (v4 or v6, whose colons make
// them ambiguous), and anything not in host:port form are returned unchanged. Scope
// is host/net based, so the port from a target like "10.0.188.136:3000" or
// "api.example.com:8080" is simply discarded rather than baked into the key.
func stripHostPort(v string) string {
	v = strings.TrimSpace(v)
	if host, _, err := net.SplitHostPort(v); err == nil {
		return host
	}
	return v
}

// ipToHostCIDR turns a bare IP into its single-host CIDR (/32 or /128). "" if invalid.
func ipToHostCIDR(ip string) string {
	ip = strings.TrimSpace(ip)
	p := net.ParseIP(ip)
	if p == nil {
		return ""
	}
	if p.To4() != nil {
		return ip + "/32"
	}
	return ip + "/128"
}

// upsertTaskScope inserts one scope row idempotently (uq_task_scope). A duplicate is
// silently ignored. taskID<=0 or empty kind → no-op.
func (s *AssetStore) upsertTaskScopeResult(ts TaskScope) (bool, error) {
	if ts.TaskID <= 0 || ts.Kind == "" {
		return false, nil
	}
	var domainVal, netVal, companyVal, valueVal any
	if ts.Domain != "" {
		domainVal = ts.Domain
	}
	if ts.Net != "" {
		netVal = ts.Net
	}
	if ts.CompanyID != nil && *ts.CompanyID > 0 {
		companyVal = *ts.CompanyID
	}
	if ts.Value != "" {
		valueVal = ts.Value
	}
	src := ts.Source
	if src == "" {
		src = "auto"
	}
	state := ts.State
	switch state {
	case StateScopeApproved, StateScopePending, StateScopeCoverage, StateScopeRejected:
	default:
		state = StateScopeApproved
	}
	query := `
INSERT INTO task_scope(task_id, kind, company_id, domain, net, value, source, state, reason)
VALUES ($1,$2,$3,$4,$5::cidr,$6,$7,$8,NULLIF($9,''))
ON CONFLICT DO NOTHING`
	var (
		result sql.Result
		err    error
	)
	if s.tx != nil {
		result, err = s.tx.Exec(query, ts.TaskID, ts.Kind, companyVal, domainVal, netVal, valueVal, src, state, ts.Reason)
	} else {
		result, err = s.db.Exec(query, ts.TaskID, ts.Kind, companyVal, domainVal, netVal, valueVal, src, state, ts.Reason)
	}
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

func (s *AssetStore) upsertTaskScope(ts TaskScope) error {
	_, err := s.upsertTaskScopeResult(ts)
	return err
}

// AddAutoScope records the conservative task scope implied by ONE explicitly-inserted
// asset item (source='auto'). MUST be called only from insertAssets' top-level loop —
// never from a db-layer side effect (linkHostAssets), so派生资产不会盲目扩大范围。
// Rule: scope granularity follows the asset's own type. taskID<=0 → no-op.
func (s *AssetStore) AddAutoScope(taskID int64, assetType, domain, rawURL, ip string) error {
	if taskID <= 0 {
		return nil
	}
	// 귀속 관문(v0.4.71 이관 v0.9.14): 자동 범위 편입은 작업 기준선에 속해야 한다 — 같은 루트 도메인,
	// 기준선 대역 안의 IP, 또는 작업이 company 범위를 선언. 공용 인프라/CDN은 일절 받지 않는다.
	// 기준선이 없는 옛 작업은 기존 동작(자동 확장 허용)을 유지해 기존 작업 흐름을 오탐하지 않는다.
	if !s.autoScopeAllowed(taskID, assetType, domain, rawURL, ip) {
		return nil
	}
	switch assetType {
	case "root_domain":
		if d := DomainKey(domain); d != "" {
			return s.upsertTaskScope(TaskScope{TaskID: taskID, Source: "auto", State: StateScopeCoverage, Kind: "root_domain", Domain: d})
		}
	case "subdomain":
		if d := DomainKey(domain); d != "" {
			return s.upsertTaskScope(TaskScope{TaskID: taskID, Source: "auto", State: StateScopeCoverage, Kind: "subdomain", Domain: d})
		}
	case "service", "endpoint":
		host := domain
		if host == "" && rawURL != "" {
			host, _, _ = parseURL(normalizeURL(rawURL))
		}
		host = DomainKey(host)
		if host != "" && net.ParseIP(host) == nil {
			return s.upsertTaskScope(TaskScope{TaskID: taskID, Source: "auto", State: StateScopeCoverage, Kind: "subdomain", Domain: host})
		}
		// IP-literal host or no host → fall back to ip scope if we have one.
		if c := ipToHostCIDR(ip); c != "" {
			return s.upsertTaskScope(TaskScope{TaskID: taskID, Source: "auto", State: StateScopeCoverage, Kind: "ip", Net: c})
		}
	case "ip":
		if c := ipToHostCIDR(ip); c != "" {
			return s.upsertTaskScope(TaskScope{TaskID: taskID, Source: "auto", State: StateScopeCoverage, Kind: "ip", Net: c})
		}
	}
	return nil
}

// AddAgentScope parses a (kind,value) pair and records it as task scope.
// source is "agent" when called from an LLM tool, "manual" from the UI.
// company: value = company name or id (must already exist). root_domain/subdomain:
// value = a domain. ip/cidr: value = an IP or CIDR (bare IP → /32,/128).
func (s *AssetStore) AddAgentScope(taskID int64, kind, value, reason, source string) (TaskScope, error) {
	if source == "" {
		source = "agent"
	}
	state := StateScopeApproved
	if source == "agent" {
		state = StateScopePending
	}
	ts := TaskScope{TaskID: taskID, Kind: kind, Source: source, State: state, Reason: reason}
	if taskID <= 0 {
		return ts, fmt.Errorf("task_id가 필요합니다")
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return ts, fmt.Errorf("value는 비어 있을 수 없습니다")
	}
	switch kind {
	case "company":
		if s.company == nil {
			return ts, fmt.Errorf("company store가 활성화되지 않았습니다")
		}
		var comp *Company
		var err error
		if id, e := strconv.ParseInt(value, 10, 64); e == nil {
			comp, err = s.company.GetCompany(id)
		} else {
			comp, err = s.company.GetCompanyByName(value)
		}
		if err != nil {
			return ts, err
		}
		if comp == nil {
			return ts, fmt.Errorf("company가 없습니다: %s(먼저 list_companies로 확인하거나 기업을 만드세요)", value)
		}
		ts.CompanyID = &comp.ID
	case "root_domain":
		d := DomainKey(stripHostPort(value))
		if d == "" {
			return ts, fmt.Errorf("무효 루트 도메인: %s", value)
		}
		if suf, _ := publicsuffix.PublicSuffix(d); suf == d {
			return ts, fmt.Errorf("공용 접미사를 범위로 쓸 수 없습니다: %s", value)
		}
		root, _ := RootDomain(d)
		if root == "" {
			root = d
		}
		ts.Domain = root
	case "subdomain":
		d := DomainKey(stripHostPort(value))
		if d == "" {
			return ts, fmt.Errorf("무효 서브도메인: %s", value)
		}
		if suf, _ := publicsuffix.PublicSuffix(d); suf == d {
			return ts, fmt.Errorf("공용 접미사를 범위로 쓸 수 없습니다: %s", value)
		}
		ts.Domain = d
	case "ip", "cidr":
		v := value
		if !strings.Contains(v, "/") {
			v = ipToHostCIDR(stripHostPort(v))
			ts.Kind = "ip"
		} else {
			ts.Kind = "cidr"
		}
		if v == "" {
			return ts, fmt.Errorf("무효 ip/cidr: %s", value)
		}
		ip, ipnet, err := net.ParseCIDR(v)
		if err != nil {
			return ts, fmt.Errorf("무효 ip/cidr: %s", value)
		}
		ones, bits := ipnet.Mask.Size()
		if bits == 32 {
			// 공인 IPv4는 최소 /16, 사설망은 /8까지 허용(S0, 0.0.0.0/0 일괄 지정 방지).
			if ip.IsPrivate() {
				if ones < 8 {
					return ts, fmt.Errorf("사설망 대역이 너무 넓습니다(>= /8 필요): %s", value)
				}
			} else if ones < 16 {
				return ts, fmt.Errorf("공인망 대역이 너무 넓습니다(>= /16 필요): %s", value)
			}
		} else if bits == 128 && ones < 32 {
			return ts, fmt.Errorf("IPv6 대역이 너무 넓습니다(>= /32 필요): %s", value)
		}
		ts.Net = ipnet.String()
	case "icp", "keyword":
		parsed, err := ParseScopeInput(ScopeInput{Kind: kind, Value: value})
		if err != nil {
			return ts, err
		}
		ts.Value = parsed.Value
	default:
		return ts, fmt.Errorf("지원되지 않는 kind: %s(company/root_domain/subdomain/ip/cidr/icp/keyword)", kind)
	}
	// agent 신청은 쓰기 전에 정책으로 판정한다: covered는 승인된 귀속에 맞아야 자동 승인,
	// all은 전부 허용, 나머지는 pending 승인을 탄다. 감사 설명은 원래 reason 뒤에 붙인다.
	if source == "agent" {
		if ok, note := s.autoApproveDecision(taskID, ts, source); ok {
			ts.State = StateScopeApproved
			ts.Reason = appendScopeNote(ts.Reason, note)
		}
		// 같은 작업의 기존 pending 행도 현재 정책으로 정리한다(정책을 넓힌 뒤 하나씩 누를 필요 없음).
		_, _ = s.reconcileAutoApprovableScopes(taskID)
	}
	if err := s.upsertTaskScope(ts); err != nil {
		return ts, err
	}
	// 충돌(같은 범위가 이미 있음) 때는 DB의 현재 상태를 따른다: 승인됨은 승인 유지, 대기는 대기 유지,
	// 거부된 것을 다시 신청하면 모델에 그대로 알린다(rejected를 몰래 pending으로 되돌리지 않는다).
	if id, state, existingReason, err := s.lookupTaskScope(ts); err == nil && id > 0 {
		ts.ID, ts.State = id, state
		if existingReason != "" {
			ts.Reason = existingReason
		}
		// 자동 발견은 coverage로만 친다: 같은 범위를 명시적으로 신청하면 승격하며, 그러지 않으면 신청이
		// ON CONFLICT에 조용히 삼켜진다. 승격한 상태는 현재 정책으로 다시 판정해야 한다. 아니면
		// covered/all의 자동 승인이 이 단계에서 무조건 pending으로 되돌아간다(agent가 insert_assets 후
		// add_task_scope하는 흔한 경로).
		if state == StateScopeCoverage {
			nextState := StateScopePending
			extra := ""
			if ok, note := s.autoApproveDecision(taskID, ts, source); ok {
				nextState = StateScopeApproved
				extra = "\n" + note
			} else if source != "agent" {
				// 운영자가 화면에서 직접 추가: 본래 승인 동작이라 2차 승인을 요구하지 않는다.
				nextState = StateScopeApproved
			}
			note := "\n[신청] " + strings.TrimSpace(reason)
			q := `UPDATE task_scope SET state=$3, reason=COALESCE(reason,'')||$2||$4
WHERE id=$1 AND state='coverage'`
			var uerr error
			if s.tx != nil {
				_, uerr = s.tx.Exec(q, id, note, nextState, extra)
			} else {
				_, uerr = s.db.Exec(q, id, note, nextState, extra)
			}
			if uerr == nil {
				ts.State = nextState
				ts.Reason = strings.TrimSpace(ts.Reason + note + extra)
			}
		}
	}
	if ts.State == StateScopeRejected {
		return ts, fmt.Errorf("이 범위는 운영자에게 거부되었습니다(%s); 정말 대상에 속하면 운영자가 작업 범위에 수동으로 추가하게 하고 중복 신청하지 마세요", ts.Reason)
	}
	return ts, nil
}

// lookupTaskScope resolves the row id/state for a scope key after an idempotent
// upsert. Empty id means the row is not visible (DB error / transaction issue).
func (s *AssetStore) lookupTaskScope(ts TaskScope) (int64, string, string, error) {
	companyID := int64(0)
	if ts.CompanyID != nil {
		companyID = *ts.CompanyID
	}
	q := `SELECT id, COALESCE(state,'approved'), COALESCE(reason,'')
FROM task_scope
WHERE task_id=$1 AND kind=$2 AND COALESCE(domain,'')=$3
  AND COALESCE(net::text,'')=$4 AND COALESCE(company_id,0)=$5 AND COALESCE(value,'')=$6
ORDER BY id LIMIT 1`
	var id int64
	var state, reason string
	var err error
	if s.tx != nil {
		err = s.tx.QueryRow(q, ts.TaskID, ts.Kind, ts.Domain, ts.Net, companyID, ts.Value).Scan(&id, &state, &reason)
	} else {
		err = s.db.QueryRow(q, ts.TaskID, ts.Kind, ts.Domain, ts.Net, companyID, ts.Value).Scan(&id, &state, &reason)
	}
	return id, state, reason, err
}

// SetTaskScopeState approves/rejects one pending scope row. Only pending rows can
// transition; an already-approved/rejected or missing row returns
// ErrTaskScopeNotPending so the API can answer 409/404 instead of pretending success.
func (s *AssetStore) SetTaskScopeState(taskID, scopeID int64, state, actor string) (TaskScope, error) {
	if state != StateScopeApproved && state != StateScopeRejected {
		return TaskScope{}, fmt.Errorf("unsupported scope state %q", state)
	}
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "operator"
	}
	note := "\n[승인] 승인됨(" + actor + "）"
	if state == StateScopeRejected {
		note = "\n[승인] 거부됨(" + actor + "）"
	}
	res, err := s.db.Exec(`UPDATE task_scope
SET state=$3, reason=COALESCE(reason,'')||$4
WHERE id=$1 AND task_id=$2 AND state='pending'`, scopeID, taskID, state, note)
	if err != nil {
		return TaskScope{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return TaskScope{}, ErrTaskScopeNotPending
	}
	return s.getTaskScopeByID(taskID, scopeID)
}

// TaskScopeExists reports whether a scope row belongs to the task (used to map
// approval conflicts to 404 vs 409).
func (s *AssetStore) TaskScopeExists(taskID, scopeID int64) (bool, error) {
	var ok bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM task_scope WHERE id=$1 AND task_id=$2)`, scopeID, taskID).Scan(&ok)
	return ok, err
}

// ReconcileAutoApprovableScopes는 현재 scope_auto_approve 정책에 따라 작업에서 자동 승인할 수 있는
// (all 모드는 전부) pending 행을 approved로 바꾸고 처리 건수를 반환한다. 정책 off면 0.
// 작업 범위 목록, 작업 시작, 도구 쓰기 때 호출한다: 정책을 넓힌 뒤 기존 pending을 하나씩 누를 필요가 없다.
func (s *AssetStore) ReconcileAutoApprovableScopes(taskID int64) (int, error) {
	if taskID <= 0 {
		return 0, nil
	}
	return s.reconcileAutoApprovableScopes(taskID)
}

func (s *AssetStore) reconcileAutoApprovableScopes(taskID int64) (int, error) {
	mode := s.scopeAutoApproveMode()
	if mode == ScopeAutoApproveOff {
		return 0, nil
	}
	rows, err := s.db.Query(`SELECT id, kind, COALESCE(domain,''), COALESCE(net::text,''), COALESCE(value,'')
FROM task_scope WHERE task_id=$1 AND state='pending' ORDER BY id`, taskID)
	if err != nil {
		return 0, err
	}
	type pendingScope struct {
		id   int64
		cand TaskScope
	}
	var list []pendingScope
	for rows.Next() {
		var p pendingScope
		if rows.Scan(&p.id, &p.cand.Kind, &p.cand.Domain, &p.cand.Net, &p.cand.Value) == nil {
			list = append(list, p)
		}
	}
	rows.Close()
	if len(list) == 0 {
		return 0, nil
	}
	var cov scopeCoverage
	if mode == ScopeAutoApproveCovered {
		cov = s.loadScopeCoverage(taskID)
	}
	approved := 0
	var firstErr error
	for _, p := range list {
		evidence := "scope_auto_approve=all(전량 허용)"
		if mode == ScopeAutoApproveCovered {
			var ok bool
			if ok, evidence = s.scopeCandidateCovered(cov, p.cand); !ok {
				continue
			}
		} else if IsAutoScopeInfraHost(p.cand.Domain) {
			// all 모드도 공용 인프라 도메인은 편입하지 않는다(autoScopeInfra 주석 참조).
			continue
		}
		q := `UPDATE task_scope SET state='approved',
reason=COALESCE(reason,'')||$2
WHERE id=$1 AND state='pending'`
		var res sql.Result
		if s.tx != nil {
			res, err = s.tx.Exec(q, p.id, "\n"+evidence)
		} else {
			res, err = s.db.Exec(q, p.id, "\n"+evidence)
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if n, _ := res.RowsAffected(); n > 0 {
			approved++
		}
	}
	return approved, firstErr
}

func (s *AssetStore) getTaskScopeByID(taskID, scopeID int64) (TaskScope, error) {
	var t TaskScope
	var cid int64
	err := s.db.QueryRow(`
SELECT ts.id, ts.task_id, ts.kind, COALESCE(ts.company_id,0), COALESCE(c.name,''), COALESCE(ts.domain,''),
       COALESCE(ts.net::text,''), COALESCE(ts.value,''), ts.source, ts.state, COALESCE(ts.reason,'')
FROM task_scope ts
LEFT JOIN companies c ON c.id=ts.company_id
WHERE ts.task_id=$1 AND ts.id=$2`, taskID, scopeID).
		Scan(&t.ID, &t.TaskID, &t.Kind, &cid, &t.CompanyName, &t.Domain, &t.Net, &t.Value, &t.Source, &t.State, &t.Reason)
	if err != nil {
		return TaskScope{}, err
	}
	if cid > 0 {
		t.CompanyID = &cid
	}
	return t, nil
}

// DeleteTaskScope removes a single scope row by id, scoped to the given task.
// Returns whether a row was actually deleted.
func (s *AssetStore) DeleteTaskScope(taskID, scopeID int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM task_scope WHERE id=$1 AND task_id=$2`, scopeID, taskID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ListTaskScope returns all scope rows for a task.
func (s *AssetStore) ListTaskScope(taskID int64) ([]TaskScope, error) {
	rows, err := s.db.Query(`
SELECT ts.id, ts.kind, COALESCE(ts.company_id,0), COALESCE(c.name,''), COALESCE(ts.domain,''),
       COALESCE(ts.net::text,''), COALESCE(ts.value,''), ts.source, ts.state, COALESCE(ts.reason,'')
FROM task_scope ts
LEFT JOIN companies c ON c.id=ts.company_id
WHERE ts.task_id=$1 ORDER BY ts.id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskScope{}
	for rows.Next() {
		var t TaskScope
		var cid int64
		if err := rows.Scan(&t.ID, &t.Kind, &cid, &t.CompanyName, &t.Domain, &t.Net, &t.Value, &t.Source, &t.State, &t.Reason); err != nil {
			return nil, err
		}
		t.TaskID = taskID
		if cid > 0 {
			t.CompanyID = &cid
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// CoverageAsset is one in-scope asset (used for the untested backlog sample).
type CoverageAsset struct {
	ID    int64  `json:"id"`
	Type  string `json:"type"`
	Label string `json:"label"`
	// Tested는 이 자산이 사실 앵커로 덮였음을 뜻한다(커버리지 행렬용. 옛 조회는 이 열을 읽지 않는다).
	Tested bool `json:"tested,omitempty"`
}

// CoverageByType is per-asset-type coverage: total in scope vs tested.
type CoverageByType struct {
	Type   string `json:"type"`
	Total  int    `json:"total"`
	Tested int    `json:"tested"`
}

// Coverage is a task's rough asset test coverage — a reference figure for the agent,
// NOT a precise metric. Denominator = assets matching any active task_scope row;
// Tested = those anchored to at least one fact node in the exploration.
type Coverage struct {
	Enabled     bool             `json:"enabled"`     // 자산 커버리지 기능 활성 여부. false면 나머지 필드는 영값
	ScopeRows   int              `json:"scope_rows"`  // 0 → 범위 미확정
	Denominator int              `json:"denominator"` // 범위 안 자산 수
	Tested      int              `json:"tested"`      // 테스트됨(근사)
	Pct         *float64         `json:"pct"`         // 커버리지. 분모 0이면 null
	ByType      []CoverageByType `json:"by_type"`     // 자산 유형별 전체/테스트됨
}

// CoverageEnabled reports whether a task has the asset-coverage feature turned on
// (tasks.coverage_enabled). Missing row / error → true (fail open to the default),
// so unknown/legacy tasks keep the historical behavior. taskID<=0 → true.
func (s *AssetStore) CoverageEnabled(taskID int64) bool {
	if taskID <= 0 {
		return true
	}
	var enabled bool
	if err := s.db.QueryRow(`SELECT COALESCE(coverage_enabled,true) FROM tasks WHERE id=$1`, taskID).Scan(&enabled); err != nil {
		return true
	}
	return enabled
}

// task_scope→assets match predicate, reused by the count / by-type / untested queries. $1=taskID.
const covTargetCTE = `
target AS (
  SELECT DISTINCT a.id, a.type,
         COALESCE(a.url, a.domain, a.ip, a.app_name, a.root_domain, '') AS label
  FROM assets a
  JOIN task_scope ts ON ts.task_id = $1 AND ts.state='approved' AND ts.source <> 'auto' AND (
       (ts.kind='company'     AND a.company_id = ts.company_id)
    OR (ts.kind='root_domain' AND a.root_domain = ts.domain)
    OR (ts.kind='subdomain'   AND a.domain = ts.domain)
    OR (ts.kind IN ('ip','cidr') AND ts.net >>= try_inet(a.ip))
    OR (ts.kind='icp' AND (
         lower(regexp_replace(COALESCE(a.icp,''), '[[:space:]]+', '', 'g')) = ts.value
         OR lower(regexp_replace(COALESCE(a.app_icp,''), '[[:space:]]+', '', 'g')) = ts.value
       ))
  )
),
tested AS (
  SELECT DISTINCT ea.asset_id
  FROM exploration_anchors ea
  JOIN exploration_nodes en ON en.id = ea.node_id
  WHERE en.exploration_id = $2 AND en.kind = 'fact'
)`

// TaskCoverage computes rough per-type coverage for a task. taskID indexes
// task_scope + assets; expID indexes the fact anchors. Reference figure only.
func (s *AssetStore) TaskCoverage(taskID, expID int64) (*Coverage, error) {
	cov := &Coverage{ByType: []CoverageByType{}}
	_ = s.db.QueryRow(`SELECT count(*) FROM task_scope WHERE task_id=$1 AND state='approved' AND source <> 'auto'`, taskID).Scan(&cov.ScopeRows)
	rows, err := s.db.Query(`WITH `+covTargetCTE+`
SELECT t.type, count(*) AS total,
       count(*) FILTER (WHERE t.id IN (SELECT asset_id FROM tested)) AS tested
FROM target t GROUP BY t.type ORDER BY t.type`, taskID, expID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var bt CoverageByType
		if err := rows.Scan(&bt.Type, &bt.Total, &bt.Tested); err != nil {
			return nil, err
		}
		cov.ByType = append(cov.ByType, bt)
		cov.Denominator += bt.Total
		cov.Tested += bt.Tested
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if cov.Denominator > 0 {
		p := float64(cov.Tested) / float64(cov.Denominator)
		cov.Pct = &p
	}
	return cov, nil
}

// ---------------------------------------------------------------------------
// Coverage graph — a force-directed view of a task's in-scope assets.
// ---------------------------------------------------------------------------

// CoverageGraphNode is one node of the asset coverage graph. Node identity is a
// string key: an asset row is "a:<id>", a company is "c:<id>", and a root domain
// with no asset row of its own is the synthetic "r:<domain>". Out-of-scope
// connector nodes (roots pulled in only to link subdomains, and the companies
// above them) carry InScope=false and are rendered gray.
type CoverageGraphNode struct {
	Key         string `json:"key"`
	Kind        string `json:"kind"` // company|root_domain|subdomain|ip|service|app|endpoint
	Label       string `json:"label"`
	Tested      bool   `json:"tested"`
	InScope     bool   `json:"in_scope"`
	AssetID     int64  `json:"asset_id,omitempty"` // 0 for company / synthetic root
	CompanyID   int64  `json:"company_id,omitempty"`
	Domain      string `json:"domain,omitempty"`
	RootDomain  string `json:"root_domain,omitempty"`
	IP          string `json:"ip,omitempty"`
	URL         string `json:"url,omitempty"`
	Port        int    `json:"port,omitempty"`
	ServiceType string `json:"service_type,omitempty"`
	AppName     string `json:"app_name,omitempty"`
	PageTitle   string `json:"page_title,omitempty"`
	StatusCode  int    `json:"status_code,omitempty"`
}

// CoverageGraphEdge is a child→parent containment link (endpoint→service→
// subdomain/ip→root_domain→company, app→company).
type CoverageGraphEdge struct {
	Src string `json:"src"`
	Dst string `json:"dst"`
}

// CoverageGraphData is the whole graph for one task.
type CoverageGraphData struct {
	Nodes []CoverageGraphNode `json:"nodes"`
	Edges []CoverageGraphEdge `json:"edges"`
}

func assetKey(id int64) string   { return "a:" + strconv.FormatInt(id, 10) }
func companyKey(id int64) string { return "c:" + strconv.FormatInt(id, 10) }

// hostPortOf returns the (host, port) a service / endpoint node hangs off — the
// domain if set, otherwise the URL host, otherwise the IP.
func hostPortOf(n *CoverageGraphNode) (string, int) {
	host, port := n.Domain, n.Port
	if host == "" && n.URL != "" {
		h, p, _ := parseURL(normalizeURL(n.URL))
		host = h
		if port == 0 {
			port = p
		}
	}
	if host == "" {
		host = n.IP
	}
	return host, port
}

// BuildCoverageGraph assembles the full coverage graph for a task and its direct
// read-only sources: every in-scope asset plus connector root domains/companies,
// with current-or-source fact anchors reflected in Tested. The legacy expID
// argument is retained for API compatibility; the task registry is authoritative.
func (s *AssetStore) BuildCoverageGraph(taskID, _ int64) (*CoverageGraphData, error) {
	g := &CoverageGraphData{Nodes: []CoverageGraphNode{}, Edges: []CoverageGraphEdge{}}
	if taskID <= 0 {
		return g, nil
	}
	rows, err := s.db.Query(`WITH `+contextCoverageCTE+`
SELECT a.id, a.type, COALESCE(a.company_id,0),
       COALESCE(a.domain,''), COALESCE(a.root_domain,''), COALESCE(a.ip,''),
       COALESCE(a.url,''), COALESCE(a.port,0), COALESCE(a.service_type,''),
       COALESCE(a.app_name,''), COALESCE(a.page_title,''), COALESCE(a.status_code,0),
       (a.id IN (SELECT asset_id FROM tested)) AS tested
FROM assets a JOIN target t ON t.id = a.id
ORDER BY a.id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byKey := map[string]*CoverageGraphNode{}
	rootByDomain := map[string]string{} // root domain → node key
	subByDomain := map[string]string{}  // subdomain    → node key
	ipByAddr := map[string]string{}     // ip literal   → node key
	svcByHostPort := map[string]string{}
	svcByHost := map[string]string{}
	companyIDs := map[int64]bool{} // referenced company ids (need a node)

	add := func(n CoverageGraphNode) *CoverageGraphNode {
		if _, ok := byKey[n.Key]; ok {
			return byKey[n.Key]
		}
		g.Nodes = append(g.Nodes, n)
		p := &g.Nodes[len(g.Nodes)-1]
		byKey[n.Key] = p
		return p
	}

	for rows.Next() {
		var n CoverageGraphNode
		var companyID int64
		if err := rows.Scan(&n.AssetID, &n.Kind, &companyID,
			&n.Domain, &n.RootDomain, &n.IP, &n.URL, &n.Port, &n.ServiceType,
			&n.AppName, &n.PageTitle, &n.StatusCode, &n.Tested); err != nil {
			return nil, err
		}
		n.Key = assetKey(n.AssetID)
		n.CompanyID = companyID
		n.InScope = true
		n.Label = coverageNodeLabel(&n)
		p := add(n)
		switch n.Kind {
		case "root_domain":
			if n.Domain != "" {
				rootByDomain[n.Domain] = p.Key
			}
		case "subdomain":
			if n.Domain != "" {
				subByDomain[n.Domain] = p.Key
			}
		case "ip":
			if n.IP != "" {
				ipByAddr[n.IP] = p.Key
			}
		case "service":
			host, port := hostPortOf(p)
			if host != "" {
				svcByHost[host] = p.Key
				svcByHostPort[host+"|"+strconv.Itoa(port)] = p.Key
			}
		}
		if companyID > 0 {
			companyIDs[companyID] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Connector root domains: any subdomain whose root domain is not itself an
	// in-scope node. Pull the real asset row if one exists (so the drawer shows
	// real detail), else synthesize a bare "r:<domain>" placeholder. Both gray.
	missingRoots := map[string]bool{}
	for _, n := range g.Nodes {
		if n.Kind == "subdomain" && n.RootDomain != "" {
			if _, ok := rootByDomain[n.RootDomain]; !ok {
				missingRoots[n.RootDomain] = true
			}
		}
	}
	for root := range missingRoots {
		var id, companyID int64
		err := s.db.QueryRow(`SELECT id, COALESCE(company_id,0) FROM assets
WHERE type='root_domain' AND domain=$1 LIMIT 1`, root).Scan(&id, &companyID)
		var node CoverageGraphNode
		if err == nil && id > 0 {
			node = CoverageGraphNode{Key: assetKey(id), Kind: "root_domain", AssetID: id,
				CompanyID: companyID, Domain: root, Label: root}
			if companyID > 0 {
				companyIDs[companyID] = true
			}
		} else {
			node = CoverageGraphNode{Key: "r:" + root, Kind: "root_domain", Domain: root, Label: root}
		}
		add(node)
		rootByDomain[root] = node.Key
	}

	// Company nodes for every referenced company id — always gray context.
	for id := range companyIDs {
		key := companyKey(id)
		if _, ok := byKey[key]; ok {
			continue
		}
		var name string
		if err := s.db.QueryRow(`SELECT name FROM companies WHERE id=$1`, id).Scan(&name); err != nil {
			continue
		}
		add(CoverageGraphNode{Key: key, Kind: "company", CompanyID: id,
			Label: name, AssetID: 0})
	}

	// Derived containment edges (only when the parent node exists).
	link := func(childKey, parentKey string) {
		if parentKey == "" || parentKey == childKey {
			return
		}
		if _, ok := byKey[parentKey]; !ok {
			return
		}
		g.Edges = append(g.Edges, CoverageGraphEdge{Src: childKey, Dst: parentKey})
	}
	firstOf := func(keys ...string) string {
		for _, k := range keys {
			if k != "" {
				if _, ok := byKey[k]; ok {
					return k
				}
			}
		}
		return ""
	}
	for i := range g.Nodes {
		n := &g.Nodes[i]
		switch n.Kind {
		case "subdomain":
			link(n.Key, rootByDomain[n.RootDomain])
		case "root_domain", "app", "ip":
			if n.CompanyID > 0 {
				link(n.Key, companyKey(n.CompanyID))
			}
		case "service":
			link(n.Key, firstOf(subByDomain[n.Domain], ipByAddr[n.IP], rootByDomain[n.RootDomain]))
		case "endpoint":
			host, port := hostPortOf(n)
			parent := firstOf(
				svcByHostPort[host+"|"+strconv.Itoa(port)], svcByHost[host],
				subByDomain[host], subByDomain[n.Domain], ipByAddr[host], ipByAddr[n.IP],
				rootByDomain[n.RootDomain])
			link(n.Key, parent)
		}
	}
	return g, nil
}

// coverageNodeLabel picks the human label for a coverage-graph node.
func coverageNodeLabel(n *CoverageGraphNode) string {
	switch n.Kind {
	case "endpoint", "service":
		if n.URL != "" {
			return n.URL
		}
	case "app":
		if n.AppName != "" {
			return n.AppName
		}
	}
	for _, v := range []string{n.URL, n.Domain, n.IP, n.AppName, n.RootDomain} {
		if v != "" {
			return v
		}
	}
	return n.Key
}

// ListUntestedAssets returns a task's in-scope, not-yet-tested assets, optionally
// filtered by asset type, paginated. Returns the page + the total count. limit<=0 → 10.
func (s *AssetStore) ListUntestedAssets(taskID, expID int64, typ string, limit, offset int) ([]CoverageAsset, int, error) {
	if limit <= 0 {
		limit = 10
	}
	if offset < 0 {
		offset = 0
	}
	typeFilter := ""
	args := []any{taskID, expID}
	if typ != "" {
		typeFilter = " AND t.type = $3"
		args = append(args, typ)
	}
	var total int
	_ = s.db.QueryRow(`WITH `+covTargetCTE+`
SELECT count(*) FROM target t WHERE t.id NOT IN (SELECT asset_id FROM tested)`+typeFilter, args...).Scan(&total)
	pageArgs := append(append([]any{}, args...), limit, offset)
	limPos := strconv.Itoa(len(args) + 1)
	offPos := strconv.Itoa(len(args) + 2)
	rows, err := s.db.Query(`WITH `+covTargetCTE+`
SELECT t.id, t.type, t.label FROM target t
WHERE t.id NOT IN (SELECT asset_id FROM tested)`+typeFilter+`
ORDER BY t.id LIMIT $`+limPos+` OFFSET $`+offPos, pageArgs...)
	if err != nil {
		return nil, total, err
	}
	defer rows.Close()
	out := []CoverageAsset{}
	for rows.Next() {
		var a CoverageAsset
		if err := rows.Scan(&a.ID, &a.Type, &a.Label); err != nil {
			return nil, total, err
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

// ScopeCompanyDistribution은 작업의 현재(company 유형이 아닌) 범위 자산의 회사 귀속 분포를 집계하며,
// 작업 시작 시 「회사 자동 귀속」 판단에 쓴다.
func (d *DB) ScopeCompanyDistribution(taskID int64) (map[int64]int, int, error) {
	rows, err := d.Query(`
WITH target AS (
  SELECT DISTINCT a.id, a.company_id
  FROM assets a
  JOIN task_scope ts ON (
       (ts.kind='root_domain' AND a.root_domain = ts.domain)
    OR (ts.kind='subdomain'   AND a.domain = ts.domain)
    OR (ts.kind IN ('ip','cidr') AND ts.net >>= try_inet(a.ip))
  )
  JOIN tasks t ON t.id=ts.task_id
  WHERE ts.task_id=$1 AND ts.kind<>'company' AND ts.state IN ('approved','coverage')
)
SELECT COALESCE(company_id,0), count(*) FROM target GROUP BY company_id`, taskID)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	dist := map[int64]int{}
	total := 0
	for rows.Next() {
		var cid int64
		var n int
		if err := rows.Scan(&cid, &n); err != nil {
			return nil, 0, err
		}
		dist[cid] = n
		total += n
	}
	return dist, total, rows.Err()
}

// CompanyScopeAssetCount는 어떤 회사의 현재 자산 총수(작업에 없는 것 포함)를 반환한다.
func (d *DB) CompanyScopeAssetCount(companyID int64) (int, error) {
	var n int
	err := d.QueryRow(`SELECT count(*) FROM assets WHERE company_id=$1`, companyID).Scan(&n)
	return n, err
}

// AddCompanyScopeAuto는 작업을 어떤 회사에 자동 귀속한다: task_scope(kind=company, source=auto)를
// 쓰고 그 회사의 기존 자산 스냅샷을 작업에 넣는다(생성 때 기업을 연결하는 것과 같은 의미).
func (d *DB) AddCompanyScopeAuto(taskID, companyID int64, reason string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`
INSERT INTO task_scope(task_id, kind, company_id, source, reason)
VALUES ($1, 'company', $2, 'auto', $3)
ON CONFLICT DO NOTHING`, taskID, companyID, reason); err != nil {
		return err
	}
	if _, err := tx.Exec(`
UPDATE assets
SET task_ids=CASE WHEN $1=ANY(task_ids) THEN task_ids ELSE array_append(task_ids,$1) END
WHERE company_id=$2`, taskID, companyID); err != nil {
		return err
	}
	if _, err := tx.Exec(`
INSERT INTO task_asset_links(task_id, asset_id, source, source_summary)
SELECT $1, a.id, 'auto', $3
FROM assets a WHERE a.company_id=$2 AND $1=ANY(a.task_ids)
ON CONFLICT (task_id, asset_id) DO UPDATE
SET source=EXCLUDED.source, source_summary=EXCLUDED.source_summary, source_node_id=NULL`, taskID, companyID, reason); err != nil {
		return err
	}
	return tx.Commit()
}

// HasCompanyScope는 작업에 이미 연결 기업 범위가 있는지 알려준다.
func (d *DB) HasCompanyScope(taskID int64) (bool, error) {
	var exists bool
	err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM task_scope WHERE task_id=$1 AND kind='company')`, taskID).Scan(&exists)
	return exists, err
}

var autoScopeInfra = []string{
	"min.io", "github.com", "githubusercontent.com", "githubassets.com",
	"cloudflare.com", "cdnjs.cloudflare.com", "jsdelivr.net", "unpkg.com",
	"googleapis.com", "gstatic.com", "google.com", "googletagmanager.com",
	"bootstrapcdn.com", "fontawesome.com", "jquery.com", "w3.org", "schema.org",
	"mozilla.org", "mozilla.net", "apache.org", "nginx.org", "openssl.org",
	"microsoft.com", "windows.net", "amazonaws.com", "cloudfront.net",
	"aliyuncs.com", "alicdn.com", "bdstatic.com", "qhimg.com", "gtimg.com",
	"byteimg.com", "volccdn.com", "tencent-cloud.com", "huaweicloud.com",
	// 프록시 출구 검사/에코류 서비스: 작업 목표의 「출구 IP 확인」 예시에 자주 나오며 대상이 아니다.
	"ifconfig.me", "ifconfig.co", "ipinfo.io", "ip.sb", "ipapi.co", "ip-api.com",
}

// IsAutoScopeInfraHost reports whether host falls under a public-infrastructure
// root domain that must never be auto-approved into a task's scope (auto-scope
// hook 与 scope_auto_approve 共用这份黑名单)。
func IsAutoScopeInfraHost(host string) bool {
	host = DomainKey(host)
	if host == "" {
		return false
	}
	root, _ := RootDomain(host)
	for _, bad := range autoScopeInfra {
		if root == bad || strings.HasSuffix(root, "."+bad) || strings.HasSuffix(host, "."+bad) {
			return true
		}
	}
	return false
}

type scopeBaseline struct {
	domains    []string
	nets       []*net.IPNet
	hasCompany bool
}

// loadScopeBaseline은 작업의 「기준선 범위」를 읽는다: approved 행만 인가로 친다.
// agent의 새 신청은 먼저 pending, 자동 발견은 coverage로 저장되며 둘 다 연결을 허용하지 않는다.
func (s *AssetStore) loadScopeBaseline(taskID int64) scopeBaseline {
	var b scopeBaseline
	rows, err := s.db.Query(`SELECT kind, COALESCE(domain,''), COALESCE(net::text,'') FROM task_scope
WHERE task_id=$1 AND state='approved' AND source <> 'auto'`, taskID)
	if err != nil {
		return b
	}
	defer rows.Close()
	for rows.Next() {
		var kind, domain, netText string
		if err := rows.Scan(&kind, &domain, &netText); err != nil {
			continue
		}
		switch kind {
		case "company":
			b.hasCompany = true
		case "ip", "cidr":
			if _, n, err := net.ParseCIDR(netText); err == nil {
				b.nets = append(b.nets, n)
			}
		default:
			if domain != "" {
				b.domains = append(b.domains, domain)
			}
		}
	}
	return b
}

// allowsDomain: 운영자가 승인/가져온 도메인 범위만 자동 발견을 허용한다. company 행은
// 「자산 발견」의 입구일 뿐 도메인 인가가 아니며, 운영자가 해석된 루트 도메인을 명시 행으로 승인해야 한다.
// 도메인 기준선이 없으면 일절 허용하지 않는다(빈 범위는 전부 거부).
func (b scopeBaseline) allowsDomain(host string) bool {
	if len(b.domains) == 0 {
		return false
	}
	root, _ := RootDomain(host)
	for _, d := range b.domains {
		if rd, _ := RootDomain(d); rd == root {
			return true
		}
	}
	return false
}

// allowsIP: 운영자가 승인/가져온 대역만 허용한다. 대역 기준선이 없으면 false이며,
// IP가 필요한 작업은 운영자가 대역을 명시적으로 추가해야 한다(S0).
func (b scopeBaseline) allowsIP(ipText string) bool {
	p := net.ParseIP(strings.TrimSpace(ipText))
	if p == nil || len(b.nets) == 0 {
		return false
	}
	for _, n := range b.nets {
		if n.Contains(p) {
			return true
		}
	}
	return false
}

// autoScopeAllowed는 자동 발견 하나가 작업 기준선 범위에 속하는지 판단한다.
func (s *AssetStore) autoScopeAllowed(taskID int64, assetType, domain, rawURL, ipText string) bool {
	host := DomainKey(domain)
	if host == "" && rawURL != "" {
		host, _, _ = parseURL(normalizeURL(rawURL))
		host = DomainKey(host)
	}
	isIP := host != "" && net.ParseIP(host) != nil
	if assetType == "ip" || isIP {
		if isIP {
			ipText = host
		}
		if h := strings.TrimSpace(ipText); h != "" {
			return s.loadScopeBaseline(taskID).allowsIP(h)
		}
		// IP만 있는 service/endpoint(domain/url 모두 빔): 운영자 기준선에 대역이 있고 맞을 때만
		// 자동 편입한다. 대역 기준선이 없으면 거부(S0).
		return s.loadScopeBaseline(taskID).allowsIP(ipText)
	}
	if host == "" {
		// 도메인/IP가 모두 비면: 명시적 IP가 있으면 대역 판정을 타고(service/endpoint의 흔한 형태),
		// 아니면 거부한다(아무것도 모르는 자산은 범위에 넣지 않는다).
		return s.loadScopeBaseline(taskID).allowsIP(ipText)
	}
	// 블랙리스트는 등록 가능 도메인 기준으로 매칭한다: play.min.io는 min.io에 걸린다.
	root, _ := RootDomain(host)
	for _, bad := range autoScopeInfra {
		if root == bad || strings.HasSuffix(root, "."+bad) || strings.HasSuffix(DomainKey(host), "."+bad) {
			return false
		}
	}
	return s.loadScopeBaseline(taskID).allowsDomain(host)
}

// AutoScopeAudit는 「기존 자동 범위 감사」 결과 한 행이다(읽기 전용, 데이터를 지우지 않음).
type AutoScopeAudit struct {
	TaskID  int64  `json:"task_id"`
	Kind    string `json:"kind"`
	Domain  string `json:"domain,omitempty"`
	Net     string `json:"net,omitempty"`
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"` // ok / infra-blacklist / outside-baseline / no-baseline
}

// AuditAutoScope는 v0.9.14의 귀속 규칙으로 source=auto인 모든 범위 행을 재생해 「새 규칙상
// 유지해야 할 것 / 정리해야 할 것」 목록을 낸다. 읽기 전용이며 삭제는 백업 후 사람이 확인해야 한다.
func (s *AssetStore) AuditAutoScope() ([]AutoScopeAudit, error) {
	rows, err := s.db.Query(`SELECT task_id, kind, COALESCE(domain,''), COALESCE(net::text,'') FROM task_scope WHERE source='auto' ORDER BY task_id, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	baselines := map[int64]scopeBaseline{}
	out := make([]AutoScopeAudit, 0)
	for rows.Next() {
		var (
			item    AutoScopeAudit
			domain  string
			netText string
		)
		if err := rows.Scan(&item.TaskID, &item.Kind, &domain, &netText); err != nil {
			return nil, err
		}
		item.Domain = domain
		item.Net = netText
		b, ok := baselines[item.TaskID]
		if !ok {
			b = s.loadScopeBaseline(item.TaskID)
			baselines[item.TaskID] = b
		}
		noBaseline := len(b.domains) == 0 && len(b.nets) == 0 && !b.hasCompany
		if noBaseline {
			item.Allowed = true
			item.Reason = "no-baseline"
			out = append(out, item)
			continue
		}
		switch item.Kind {
		case "ip", "cidr", "company":
			host := netText
			if i := strings.IndexByte(host, '/'); i > 0 {
				host = host[:i]
			}
			if item.Kind == "company" || b.allowsIP(host) {
				item.Allowed = true
				item.Reason = "ok"
			} else {
				item.Reason = "outside-baseline"
			}
		default:
			root, _ := RootDomain(domain)
			bad := false
			for _, infra := range autoScopeInfra {
				if root == infra || strings.HasSuffix(root, "."+infra) {
					bad = true
					break
				}
			}
			if bad {
				item.Reason = "infra-blacklist"
			} else if b.allowsDomain(domain) {
				item.Allowed = true
				item.Reason = "ok"
			} else {
				item.Reason = "outside-baseline"
			}
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ScopeAllowsHost는 host가 작업의 명시 범위 안인지 판단한다(실행 도구의 전송 전 강한 검사).
// hasScope=false는 「미설정」 호환 기준이다: 작업에 coverage/auto 행만 있으면(명시 인가나 신청이 한 번도
// 없음) 허용해, 업그레이드 때 진행 중 작업이 전부 거부되지 않게 한다. 승인 행이나 pending/rejected 신청
// 행이 하나라도 있으면 강제 모드: 범위 밖은 모두 거부(fail-closed), pending은 인가하지 않는다.
// domain/root_domain/ip/cidr와 company 연결 자산만 인정하며, keyword/icp는 host로 판정할 수 없다.
func (s *AssetStore) ScopeAllowsHost(taskID int64, host string) (allowed bool, hasScope bool, err error) {
	host = strings.ToLower(strings.TrimSuffix(stripHostPort(host), "."))
	if host == "" {
		return true, false, nil
	}
	rows, err := s.ListTaskScope(taskID)
	if err != nil {
		return true, false, err
	}
	if len(rows) == 0 {
		return true, false, nil
	}
	ip := net.ParseIP(host)
	hasApproved := false
	hasExplicit := false // pending/rejected 행은 작업이 명시 인가 흐름에 들어갔음을 뜻한다
	for _, r := range rows {
		if r.State == StateScopePending || r.State == StateScopeRejected {
			hasExplicit = true
		}
		if (r.State != "" && r.State != StateScopeApproved) || r.Source == "auto" {
			continue // pending/coverage/rejected와 자동 발견은 어떤 연결도 허용하지 않는다
		}
		hasApproved = true
		switch r.Kind {
		case "root_domain", "subdomain", "domain":
			d := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(r.Domain), "."))
			if d != "" && (host == d || strings.HasSuffix(host, "."+d)) {
				return true, true, nil
			}
			v := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(r.Value), "."))
			if v != "" && (host == v || strings.HasSuffix(host, "."+v)) {
				return true, true, nil
			}
		case "ip":
			if ip != nil {
				// ip 행은 주소가 value/domain/net 중 어느 열에도 있을 수 있다(진입점마다 쓰기 경로가 다르다).
				// value/domain만 보면 「IP 범위를 추가했는데도」 범위 밖으로 보고한다(A5 실측).
				for _, raw := range []string{r.Value, r.Domain, r.Net} {
					raw = strings.TrimSpace(raw)
					if p := net.ParseIP(raw); p != nil && p.Equal(ip) {
						return true, true, nil
					}
					// net 열은 cidr 타입이라 cidr::text가 /32(또는 /128)를 붙인다. 전체 호스트 마스크일 때만 같은
					// IP 범위로 치며, 대역을 단일 IP로 허용해서는 안 된다.
					if _, n, perr := net.ParseCIDR(raw); perr == nil && n.IP.Equal(ip) {
						if ones, bits := n.Mask.Size(); ones == bits {
							return true, true, nil
						}
					}
				}
			}
		case "cidr":
			if ip != nil {
				netText := strings.TrimSpace(r.Net)
				if netText == "" {
					netText = strings.TrimSpace(r.Value)
				}
				if _, n, perr := net.ParseCIDR(netText); perr == nil && n.Contains(ip) {
					return true, true, nil
				}
			}
		case "company":
			if r.CompanyID != nil {
				var hit int
				qerr := s.db.QueryRow(`SELECT COUNT(*) FROM assets
WHERE company_id=$1 AND (lower(domain)=$2 OR ip=$2 OR lower(root_domain)=$2 OR $2 LIKE '%.'||lower(root_domain))`,
					*r.CompanyID, host).Scan(&hit)
				if qerr != nil {
					return true, true, qerr
				}
				if hit > 0 {
					return true, true, nil
				}
			}
		}
	}
	// 호환 기준: 명시 범위 행이 한 번도 없던(pending/coverage/auto만 있는 기존) 작업은 미설정으로
	// 처리해 업그레이드가 진행 중 작업의 원래 대상을 모두 막지 않게 한다. pending/rejected 행이 생기면
	// 작업이 명시 인가 흐름에 들어간 것이므로 강제 모드로 거부한다(pending은 인가 아님).
	if !hasApproved && !hasExplicit {
		return true, false, nil
	}
	return false, true, nil
}
