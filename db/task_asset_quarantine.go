package db

import (
	"fmt"
	"net"
	"strings"
	"time"
)

// TaskAssetQuarantine은 S1b의 자산 격리 항목이다: 범위 밖 자산은 전역 자산으로는 등록하되
// 작업에 붙이지 않아 작업 자산/커버리지에 나타나지 않는다.
type TaskAssetQuarantine struct {
	ID         int64     `json:"id"`
	TaskID     int64     `json:"task_id"`
	AssetID    int64     `json:"asset_id"`
	AssetType  string    `json:"asset_type"`
	AssetLabel string    `json:"asset_label"`
	Tool       string    `json:"tool"`
	Reason     string    `json:"reason"`
	CreatedAt  time.Time `json:"created_at"`
}

func (s *AssetStore) AddAssetQuarantine(taskID, assetID int64, tool, reason string) error {
	if taskID <= 0 || assetID <= 0 {
		return nil
	}
	tool = strings.TrimSpace(tool)
	if tool == "" {
		tool = "unknown"
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "자산이 이 작업의 승인된 범위에 없습니다"
	}
	_, err := s.db.Exec(`
INSERT INTO task_asset_quarantine(task_id, asset_id, tool, reason)
VALUES ($1,$2,$3,$4)
ON CONFLICT (task_id, asset_id) DO UPDATE
SET tool=EXCLUDED.tool, reason=EXCLUDED.reason, created_at=now()`, taskID, assetID, tool, reason)
	return err
}

func (s *AssetStore) ListAssetQuarantine(taskID int64) ([]TaskAssetQuarantine, error) {
	rows, err := s.db.Query(`
SELECT q.id, q.task_id, q.asset_id, a.type,
       COALESCE(NULLIF(a.url,''), NULLIF(a.domain,''), NULLIF(a.ip,''), NULLIF(a.app_name,''), NULLIF(a.root_domain,''), '') AS label,
       q.tool, q.reason, q.created_at
FROM task_asset_quarantine q
JOIN assets a ON a.id=q.asset_id
WHERE q.task_id=$1
ORDER BY q.id DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskAssetQuarantine{}
	for rows.Next() {
		var q TaskAssetQuarantine
		if err := rows.Scan(&q.ID, &q.TaskID, &q.AssetID, &q.AssetType, &q.AssetLabel, &q.Tool, &q.Reason, &q.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (s *AssetStore) DeleteAssetQuarantine(taskID, id int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM task_asset_quarantine WHERE id=$1 AND task_id=$2`, id, taskID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// CandidatesInApprovedScope는 자산을 쓰기 전에 호스트/IP 기준으로 이 작업의 승인 범위 안인지 판정한다.
// hasScope=false는 승인된 범위 행이 하나도 없음을 뜻한다 — 호출 측은 호환 모드로 허용하고(옛 작업),
// 범위가 있으면 범위 밖은 모두 거부한다(S1b).
func (s *AssetStore) CandidatesInApprovedScope(taskID int64, domains, ips, urls []string, companyID int64) (allowed, hasScope bool, reason string, err error) {
	if taskID <= 0 {
		return true, false, "", nil
	}
	rows, err := s.db.Query(`SELECT kind, COALESCE(domain,''), COALESCE(net::text,''), COALESCE(company_id,0)
FROM task_scope WHERE task_id=$1 AND state='approved' AND source<>'auto'`, taskID)
	if err != nil {
		return false, false, "", err
	}
	defer rows.Close()
	var scopes []string
	var nets []*net.IPNet
	companies := map[int64]bool{}
	for rows.Next() {
		var kind, domain, netText string
		var cid int64
		if err := rows.Scan(&kind, &domain, &netText, &cid); err != nil {
			return false, false, "", err
		}
		hasScope = true
		switch kind {
		case "root_domain", "subdomain":
			if d := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), ".")); d != "" {
				scopes = append(scopes, kind+"|"+d)
			}
		case "ip", "cidr":
			if _, n, perr := net.ParseCIDR(netText); perr == nil {
				nets = append(nets, n)
			}
		case "company":
			if cid > 0 {
				companies[cid] = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return false, false, "", err
	}
	if !hasScope {
		return true, false, "", nil
	}
	if companyID > 0 && companies[companyID] {
		return true, true, "", nil
	}
	// URL의 host를 도메인/IP 후보에 합친다.
	for _, u := range urls {
		host, _, _ := parseURL(normalizeURL(u))
		host = DomainKey(host)
		if host == "" {
			continue
		}
		if net.ParseIP(host) != nil {
			ips = append(ips, host)
		} else {
			domains = append(domains, host)
		}
	}
	domainMatched, ipMatched := false, false
	for _, raw := range domains {
		host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
		host = DomainKey(host)
		if host == "" {
			continue
		}
		for _, sc := range scopes {
			kind, d, ok := strings.Cut(sc, "|")
			if !ok {
				continue
			}
			if kind == "root_domain" {
				if host == d || strings.HasSuffix(host, "."+d) {
					domainMatched = true
					break
				}
			} else if host == d {
				domainMatched = true
				break
			}
		}
		if domainMatched {
			break
		}
	}
	for _, raw := range ips {
		p := net.ParseIP(strings.Trim(strings.TrimSpace(raw), "[]"))
		if p == nil {
			continue
		}
		for _, n := range nets {
			if n.Contains(p) {
				ipMatched = true
				break
			}
		}
		if ipMatched {
			break
		}
	}
	// 도메인/URL이 주 식별자면 도메인 일치를 기준으로 한다(보조 IP는 CDN일 수 있어 오탐하면 안 된다).
	if len(domains) > 0 {
		if domainMatched {
			return true, true, "", nil
		}
		return false, true, "대상이 이 작업의 승인된 범위에 없습니다", nil
	}
	if len(ips) > 0 {
		if ipMatched {
			return true, true, "", nil
		}
		return false, true, "IP/대역이 이 작업의 승인된 범위에 없습니다", nil
	}
	return false, true, "자산에 판정 가능한 도메인이나 IP가 없어 범위 밖으로 처리합니다", nil
}

// AssetInApprovedScope는 등록된 자산이 이 작업의 승인 범위 안인지 판정한다. hasScope=false면
// 호출 측이 호환 모드로 허용한다.
func (s *AssetStore) AssetInApprovedScope(taskID, assetID int64) (allowed, hasScope bool, reason string, err error) {
	assets, err := s.GetByIDs([]int64{assetID})
	if err != nil {
		return false, false, "", err
	}
	if len(assets) == 0 || assets[0] == nil {
		return false, false, "자산이 없습니다", nil
	}
	a := assets[0]
	var domains, ips, urls []string
	if a.Domain != "" {
		domains = append(domains, a.Domain)
	}
	if a.RootDomain != "" {
		domains = append(domains, a.RootDomain)
	}
	if a.IP != "" {
		ips = append(ips, a.IP)
	}
	if a.URL != "" {
		urls = append(urls, a.URL)
	}
	var companyID int64
	if a.CompanyID != nil {
		companyID = *a.CompanyID
	}
	return s.CandidatesInApprovedScope(taskID, domains, ips, urls, companyID)
}

func (t TaskAssetQuarantine) Describe() string {
	return fmt.Sprintf("%s → %s", t.AssetLabel, t.Reason)
}
