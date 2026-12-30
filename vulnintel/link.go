package vulnintel

// 자산 그래프 연동: 동기화한 CVE를 자산(service 유형 technologies 지문)에 역매칭해
// 적중 목록을 만들고 호출 측(server)이 관련 작업에 hint를 건다. 이 파일은 일부러
// agent 패키지에 의존하지 않음(pkg 순환 방지): hint 저장은 server 쪽 콜백이 수행.
//
// 매칭은 일부러 넓게: technologies("Apache httpd 2.4.49")와 CPE product
// （"http_server")의 이름 차이는 토큰 정규화(소문자/버전 제거/단어 분리/연결형)의 교집합으로 해결.
// planner가 판독하게 많이 알리는 편이 조용히 빠뜨리는 것보다 낫다. 작업×컴포넌트로 일괄 집계해 hint 폭풍 방지.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"
)

// AssetVulnMatch는 자산-CVE 적중 하나를 기록.
type AssetVulnMatch struct {
	CVEID    string   `json:"cve_id"`
	AssetID  int64    `json:"asset_id"`
	TaskID   int64    `json:"task_id"`
	Severity string   `json:"severity"`
	KEV      bool     `json:"kev"`
	Score    *float64 `json:"cvss_score,omitempty"`
	Product  string   `json:"product"`
}

// AssetLinkResult는 연동 한 번의 통계.
type AssetLinkResult struct {
	ScannedAssets int
	MatchedAssets int
	Matches       []AssetVulnMatch
}

// techTokens는 기술 지문 문자열을 어간으로 정규화: 버전 번호 제거, 공백과 흔한 구분자(슬래시/괄호/
// 밑줄, 단 하이픈은 먼저 유지) 분리, 하이픈 병합 형태 보충. "Apache httpd 2.4.49" →
// [apache httpd]; "nginx/1.24" → [nginx]; "http-server" → [http-server http server httpserver].
func techTokens(s string) []string {
	s = strings.ToLower(s)
	s = strings.NewReplacer("/", " ", "_", " ", "(", " ", ")", " ").Replace(s)
	raw := strings.Fields(s)
	toks := make([]string, 0, len(raw)*3)
	for _, f := range raw {
		f = strings.Trim(f, ".,:;!?")
		if len(f) < 2 || f == "v" || isVersionish(f) {
			continue
		}
		toks = append(toks, f)
	}
	// 하이픈 형태 3중 명명: 원형 + 공백(http server) + 병합(httpserver).
	for _, f := range append([]string{}, toks...) {
		if strings.Contains(f, "-") {
			if spaced := strings.ReplaceAll(f, "-", " "); len(strings.TrimSpace(spaced)) > 0 {
				toks = append(toks, spaced)
			}
			if alt := strings.ReplaceAll(f, "-", ""); len(alt) >= 2 {
				toks = append(toks, alt)
			}
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(toks))
	for _, t := range toks {
		for _, sub := range strings.Fields(t) { // spaced 별칭을 한 번 더 분할
			if !seen[sub] {
				seen[sub] = true
				out = append(out, sub)
			}
		}
	}
	// 별칭 표: tech 쪽 토큰마다 흔한 CPE product 형태도 함께 둠(밑줄 있는
	// product는 문자열 전체를 넣고 밑줄 없는 것은 단어로 분리).
	for _, tok := range append([]string{}, out...) {
		for _, alt := range techAliases[tok] {
			alts := []string{strings.ToLower(alt)}
			if !strings.Contains(alt, "_") {
				alts = strings.Fields(strings.ToLower(alt))
			}
			for _, sub := range alts {
				if !seen[sub] {
					seen[sub] = true
					out = append(out, sub)
				}
			}
		}
	}
	return out
}

// isVersionish: 숫자 둘 + 점 있음 또는 v 접두 → "1.24", "v12", "2.4.49".
func isVersionish(s string) bool {
	digits := 0
	for _, r := range s {
		if r >= '0' && r <= '9' {
			digits++
		}
	}
	return digits >= 2 && (strings.Contains(s, ".") || strings.HasPrefix(s, "v"))
}

// cpeTokens: product 구간 + 밑줄 병합 형태 + 흔한 약어 별칭.
// 약어 매핑은 필수: 실제 자산 지문은 "httpd"인데 CPE product는
// "http_server" — 순수 토큰 교집합은 영원히 빔. 실제 자산 목록에서 쌓아 증분 유지.
var techAliases = map[string][]string{
	"httpd":     {"http_server"},
	"http":      {"http_server"},
	"iis":       {"internet_information_services"},
	"exchange":  {"exchange_server"},
	"sqlserver": {"sql_server"},
	"activedirectory": {"active_directory"},
	"win":    {"windows"},
	"winserver": {"windows"},
	"cent":   {"centos"},
	"ubuntu": {"ubuntu_linux"},
	"debian": {"debian_linux"},
	"vmwareesxi": {"esxi"},
	"tomcat": {"apache_tomcat"},
	"struts": {"apache_struts"},
	"log4j":  {"apache_log4j"},
	"spring": {"vmware_Spring", "pivotal_Spring", "spring_framework"},
	"nginx":  {"nginx"},
}

// cpeTokens: product 구간 + 밑줄 병합 형태 + 흔한 약어 별칭.
func cpeTokens(product string) []string {
	product = strings.ToLower(product)
	toks := []string{product}
	if compact := strings.ReplaceAll(product, "_", ""); compact != product && len(compact) >= 2 {
		toks = append(toks, compact)
	}
	for _, alt := range techAliases[product] {
		toks = append(toks, strings.ToLower(alt))
	}
	// 역방향: product가 어떤 별칭의 value에 적중하면 key를 함께 담아("http_server" → "httpd"/"http")
	// tech 쪽의 "httpd"와 CPE 쪽의 "http_server"가 같게 적중하도록.
	for key, vals := range techAliases {
		for _, v := range vals {
			if v == product {
				toks = append(toks, key)
			}
		}
	}
	// 역방향: product의 첫 구간(_ 앞의 token)이 어떤 별칭의 value면 그 별칭 key를 담음
	// （"apache_tomcat" → "tomcat"). tech는 "tomcat", CPE는 "apache_tomcat"인 경우 대비.
	if head, _, ok := strings.Cut(product, "_"); ok {
		if alts, found := techAliases[head]; found {
			for _, alt := range alts {
				toks = append(toks, strings.ToLower(alt))
			}
			toks = append(toks, head)
		}
	}
	return toks
}

// LinkAssetsToVulns joins candidates against service assets' technologies and
// returns per-task matches. The caller (server) owns hint creation via its own
// exploration stores.
func (s *Store) LinkAssetsToVulns(ctx context.Context, since time.Time) (*AssetLinkResult, error) {
	// 후보 CVE: 새로 동기화한 것. KEV 우선, 점수 다음. 다 돌릴 수 있는 규모로 수를 고정.
	cveRows, err := s.db.QueryContext(ctx, `
SELECT c.cve_id, c.severity, c.cvss_score, c.kev, p.product
FROM vuln_cves c
JOIN vuln_cpe_products p ON p.cve_id = c.cve_id
WHERE c.kev = true OR c.modified_at > $1 OR c.kev_date_added > $1
ORDER BY c.kev DESC, COALESCE(c.cvss_score, 0) DESC
LIMIT 500`, since)
	if err != nil {
		return nil, fmt.Errorf("query candidate cves: %w", err)
	}
	type cveRow struct {
		CVEID, Severity string
		Score           *float64
		KEV             bool
		Product         string
	}
	cves := []cveRow{}
	for cveRows.Next() {
		var c cveRow
		if err := cveRows.Scan(&c.CVEID, &c.Severity, &c.Score, &c.KEV, &c.Product); err == nil {
			cves = append(cves, c)
		}
	}
	cveRows.Close()
	if len(cves) == 0 {
		return &AssetLinkResult{Matches: []AssetVulnMatch{}}, nil
	}

	// assets는 한 번에 가져옴(전체 service 행 수가 제한적이고 fingerprint match는 Go에서 함).
	type assetRow struct {
		ID    int64
		Techs []string
		Tasks []int64
	}
	aRows, err := s.db.QueryContext(ctx, `
SELECT a.id, COALESCE(array_to_json(a.technologies)::text, '[]'),
       COALESCE((SELECT array_to_json(array_agg(DISTINCT l.task_id)) FROM task_asset_links l WHERE l.asset_id = a.id), '[]')
FROM assets a WHERE a.type='service'`)
	if err != nil {
		return nil, fmt.Errorf("query assets: %w", err)
	}
	assets := []assetRow{}
	for aRows.Next() {
		var r assetRow
		var techs, tasks []byte
		if err := aRows.Scan(&r.ID, &techs, &tasks); err == nil {
			_ = json.Unmarshal(techs, &r.Techs)
			_ = json.Unmarshal(tasks, &r.Tasks)
			assets = append(assets, r)
		}
	}
	aRows.Close()

	res := &AssetLinkResult{ScannedAssets: len(assets), Matches: []AssetVulnMatch{}}
	// token → 그 token에 적중하는 CVE 행. 색인을 한 번 만들면 자산 매칭이 O(1) 조회.
	//
	// 전에는 여기가 O(자산 × tech × product) 3중 중첩 스캔이었고 cpeTokens(product)를
	// product마다 라운드마다 다시 계산했다. 실측 전체 자산 4966건에서 이 구간이 28초 걸리고
	// journal에 debug 로그 3.2만 줄을 써 agent의 로그 신호를 통째로 덮었다(
	// [[pojun-obs-loop]] 참조). 역색인으로 O(CVE × token + 자산 × token)로 낮춤.
	tokIndex := map[string][]cveRow{}
	for _, c := range cves {
		for _, pt := range cpeTokens(c.Product) {
			tokIndex[pt] = append(tokIndex[pt], c)
		}
	}
	// product 하나에 cpeToken이 여럿일 수 있어 같은 CVE가 여러 token으로 같은 자산에 적중 →
	// 자산별(CVEID별) 중복 제거. 아니면 res.Matches에 중복 행이 생겨 DB 쓰기를 낭비.
	// seenCVE는 반드시 【자산마다】 새로 만들어야 함: CVE는 「자산×CVE」 관계라
	// 자산 간 중복 제거를 하면 두 번째 자산이 같은 CVE에 못 맞음.
	for _, a := range assets {
		var hitCVEs []cveRow
		seenCVE := map[string]bool{}
		for _, tech := range a.Techs {
			for _, tok := range techTokens(tech) {
				for _, c := range tokIndex[tok] {
					if seenCVE[c.CVEID] {
						continue
					}
					seenCVE[c.CVEID] = true
					hitCVEs = append(hitCVEs, c)
				}
			}
		}
		if len(hitCVEs) == 0 {
			continue
		}
		res.MatchedAssets++
		for _, c := range hitCVEs {
			for _, taskID := range a.Tasks {
				res.Matches = append(res.Matches, AssetVulnMatch{
					CVEID: c.CVEID, AssetID: a.ID, TaskID: taskID,
					Severity: c.Severity, KEV: c.KEV, Score: c.Score, Product: c.Product,
				})
			}
		}
	}
	log.Printf("[vulnintel] asset link: scanned=%d matched=%d matches=%d cve=%d",
		res.ScannedAssets, res.MatchedAssets, len(res.Matches), len(cves))
	return res, nil
}

// FormatHint는 hint 텍스트 하나를 조립(같은 자산의 여러 CVE를 하나로 묶고 kev가 앞).
func FormatHint(m []AssetVulnMatch, assetID int64) string {
	// dedup cves(같은 자산에 cve 여러 개가 적중할 수 있음)
	seen := map[string]bool{}
	list := []AssetVulnMatch{}
	for _, x := range m {
		if !seen[x.CVEID] {
			seen[x.CVEID] = true
			list = append(list, x)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[인텔 연동] 자산(id=%d)의 구성 요소 지문이 알려진 취약점 %d건에 적중:", assetID, len(list))
	for i, x := range list {
		if i >= 8 { // 컨텍스트 예산: 더 많으면 planner가 search_vulns로 추적하게
			fmt.Fprintf(&b, " 외 %d건(나머지는 search_vulns(product)로 직접 조회)", len(list))
			break
		}
		if i > 0 {
			b.WriteString("; ")
		}
		fmt.Fprintf(&b, "%s(%s", x.CVEID, x.Severity)
		if x.Score != nil {
			fmt.Fprintf(&b, " %.1f", *x.Score)
		}
		if x.KEV {
			b.WriteString(", KEV 실환경 악용됨")
		}
		fmt.Fprintf(&b, ")")
	}
	b.WriteString(". get_vuln(cve_id)로 영향 구간을, get_poc(cve_id)로 기성 익스플로잇을 찾은 뒤 검증 의도를 보낼 가치가 있는지 결정하세요.")
	return b.String()
}
