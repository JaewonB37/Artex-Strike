package vulnintel

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// GHSA 항목 저장.
//
// ## 어느 테이블에
//
// `vuln_cves` + `vuln_cpe_products` 재사용 — **새 테이블 안 만듦**.
//
// 이유: search_vulns의 검색과 버전 판정(VersionInRange)이 이미 두 테이블 위에 있어
// 새 테이블이면 두 번째 조회, 두 번째 버전 판정, 두 번째 UI 표시를 써야 하고
// 두 로직이 어긋남(이번에 밟은 함정이 바로 이것: 두 구현의 비동기화).
//
// `vuln_cves.source` 열은 원래 「후속 OSV 등 두 번째 소스 병합」용으로 예약(db/schema.sql
// 주석 참조) — 이 열이 GHSA의 착지점.
//
// ## 충돌 처리
//
// 같은 CVE에 NVD 기록과 GHSA 기록이 함께 있을 수 있음. 주 키가 cve_id라
// **나중에 쓴 것이 먼저 것을 덮음**. 그래서:
//   - GHSA 동기화는 NVD 동기화 **뒤에**만 돌며 NVD가 안 쓴 CVE만 씀;
//   - 정말 병합이 필요할 때(GHSA에 NVD 없는 버전 구간)는 MergeGhsaVersion —
//     버전 구간만 보충하고 NVD의 제목/설명/점수는 안 덮음.

// GhsaSyncResult는 GHSA 동기화 한 라운드의 결과.
type GhsaSyncResult struct {
	// Fetched는 이번 라운드에 당긴 advisory 수.
	Fetched int `json:"fetched"`
	// Upserted는 저장 성공 건수.
	Upserted int `json:"upserted"`
	// Skipped는 NVD에 그 CVE가 있어 건너뛴 건수.
	Skipped int `json:"skipped"`
	// Merged는 기존 CVE에 버전 구간을 보충한 건수.
	Merged int `json:"merged"`
	// Errors는 이번 라운드의 오류(소스별 집계, token 미포함).
	Errors []string `json:"errors,omitempty"`
}

// UpsertGhsa는 GHSA finding 하나를 DB에 씀.
//
// "merged" 반환은 그 CVE가 이미 DB에 있음(NVD가 씀)이며 이번에는 버전 구간만 보충.
func (s *Store) UpsertGhsa(ctx context.Context, f GhsaFinding) (string, error) {
	if f.ID == "" {
		return "", fmt.Errorf("vulnintel: empty ghsa id")
	}
	exists, err := s.cveExists(ctx, f.ID)
	if err != nil {
		return "", err
	}
	if exists {
		// NVD가 이 CVE를 이미 씀 — GHSA의 버전 구간만 보충하고 NVD 내용은 안 덮음.
		// NVD의 설명/점수/제목이 품질이 높아 GHSA 요약이 덮으면 안 됨.
		if err := s.mergeGhsaVersion(ctx, f); err != nil {
			return "", err
		}
		// CWE도 보충 의미: NVD weaknesses는 흔히 빠지며(특히 새 공개) GHSA의
		// cwes를 합쳐 skill 연동에 씀. 기존 값은 안 지움.
		if err := s.mergeGhsaCWEs(ctx, f); err != nil {
			return "", err
		}
		return "merged", nil
	}

	// cpe_criteria에는 GHSA의 패키지+구간 설명(CPE 문자열 아님) — 표시용.
	criteria := ghsaCriteria(f)
	refs := marshalJSONB(f.Refs)
	cwes := marshalTextArray(f.Cwes)
	published := nullTime(f.Published)
	modified := nullTime(f.Updated)

	if _, err := s.db.ExecContext(ctx, `INSERT INTO vuln_cves
		(cve_id, source, title, description, severity, cvss_score, cvss_vector,
		 published_at, modified_at, cpe_criteria, refs, cwes, synced_at)
		VALUES ($1,'ghsa',$2,$3,$4,$5,'',$6,$7,$8,$9,$10::text[],now())
		ON CONFLICT (cve_id) DO UPDATE SET
		  source='ghsa',
		  title=EXCLUDED.title, description=EXCLUDED.description,
		  severity=EXCLUDED.severity, cvss_score=EXCLUDED.cvss_score,
		  published_at=EXCLUDED.published_at, modified_at=EXCLUDED.modified_at,
		  cpe_criteria=EXCLUDED.cpe_criteria, refs=EXCLUDED.refs,
		  cwes=(SELECT ARRAY(SELECT DISTINCT unnest(vuln_cves.cwes || EXCLUDED.cwes))),
		  synced_at=now()`,
		f.ID, f.Title, "", f.Severity, f.Score, published, modified, criteria, refs, cwes); err != nil {
		return "", fmt.Errorf("upsert ghsa %s: %w", f.ID, err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM vuln_cpe_products WHERE cve_id=$1`, f.ID); err != nil {
		return "", fmt.Errorf("clear ghsa index %s: %w", f.ID, err)
	}
	for _, p := range f.Packages {
		for _, idx := range ghsaIndexRows(p) {
			r := ghsaRangeToCPERange(p.Range)
			if _, err := s.db.ExecContext(ctx, `INSERT INTO vuln_cpe_products
				(cve_id, vendor, product, version_start_incl, version_start_excl, version_end_incl, version_end_excl)
				VALUES ($1,$2,$3,NULLIF($4,''),NULLIF($5,''),NULLIF($6,''),NULLIF($7,''))
				ON CONFLICT (cve_id, vendor, product) DO UPDATE SET
				  version_start_incl = COALESCE(vuln_cpe_products.version_start_incl, NULLIF($4,'')),
				  version_start_excl = COALESCE(vuln_cpe_products.version_start_excl, NULLIF($5,'')),
				  version_end_incl   = COALESCE(vuln_cpe_products.version_end_incl,   NULLIF($6,'')),
				  version_end_excl   = COALESCE(vuln_cpe_products.version_end_excl,   NULLIF($7,''))`,
				f.ID, idx.vendor, idx.product, r.StartIncluding, r.StartExcluding,
				r.EndIncluding, r.EndExcluding); err != nil {
				return "", fmt.Errorf("index ghsa %s: %w", f.ID, err)
			}
		}
	}
	return "upserted", nil
}

// mergeGhsaVersion은 기존 CVE에 GHSA의 버전 구간을 보충.
//
// `vuln_cpe_products`의 구간 열만 보충 — **vuln_cves 내용은 안 건드림**.
// 같은 product 행의 구간 열이 이미 채워졌으면 안 덮음(NVD 구간이 더 신뢰).
func (s *Store) mergeGhsaVersion(ctx context.Context, f GhsaFinding) error {
	for _, p := range f.Packages {
		r := ghsaRangeToCPERange(p.Range)
		for _, idx := range ghsaIndexRows(p) {
			if _, err := s.db.ExecContext(ctx, `INSERT INTO vuln_cpe_products
				(cve_id, vendor, product, version_start_incl, version_start_excl, version_end_incl, version_end_excl)
				VALUES ($1,$2,$3,NULLIF($4,''),NULLIF($5,''),NULLIF($6,''),NULLIF($7,''))
				ON CONFLICT (cve_id, vendor, product) DO UPDATE SET
				  version_start_incl = COALESCE(vuln_cpe_products.version_start_incl, NULLIF($4,'')),
				  version_start_excl = COALESCE(vuln_cpe_products.version_start_excl, NULLIF($5,'')),
				  version_end_incl   = COALESCE(vuln_cpe_products.version_end_incl,   NULLIF($6,'')),
				  version_end_excl   = COALESCE(vuln_cpe_products.version_end_excl,   NULLIF($7,''))`,
				f.ID, idx.vendor, idx.product, r.StartIncluding, r.StartExcluding,
				r.EndIncluding, r.EndExcluding); err != nil {
				return fmt.Errorf("merge ghsa %s: %w", f.ID, err)
			}
		}
	}
	return nil
}

// mergeGhsaCWEs는 GHSA의 약점 번호를 기존 행의 cwes 배열에 병합(합집합 중복 제거).
// GHSA가 CWE를 안 주면 행을 안 건드림.
func (s *Store) mergeGhsaCWEs(ctx context.Context, f GhsaFinding) error {
	if len(f.Cwes) == 0 {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE vuln_cves SET
		cwes=(SELECT ARRAY(SELECT DISTINCT unnest(cwes || $1::text[])))
		WHERE cve_id=$2`,
		marshalTextArray(f.Cwes), f.ID); err != nil {
		return fmt.Errorf("merge ghsa cwes %s: %w", f.ID, err)
	}
	return nil
}

// cveExists는 CVE가 이미 DB에 있는지 판단.
func (s *Store) cveExists(ctx context.Context, cveID string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM vuln_cves WHERE cve_id=$1`, cveID).Scan(&one)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return false, nil
		}
		return false, fmt.Errorf("check cve %s: %w", cveID, err)
	}
	return true, nil
}

// ghsaProductIndex는 역색인에서 GHSA 패키지의 (vendor, product) 형태 하나.
type ghsaIdxRow struct {
	vendor  string
	product string
}

// ghsaProductIndex는 GHSA 패키지를 역색인의 후보 형태로 변환.
//
// 문제: GHSA 패키지 이름은 `vendor/package`(composer) 형태인데 CPE product는
// 한 토막(`contao`, `core_bundle`). 자산의 기술 지문은 `Contao 5.3`
// 형태. `contao/core-bundle`을 그대로 저장하면 영영 안 맞음.
//
// 절충: **두** 형태 저장 —
//  1. vendor=슬래시 앞, product=슬래시 뒤(`contao` / `core_bundle`)
//  2. vendor=빈 값, product=슬래시 뒤에서 하이픈 제거(`corebundle`)
//
// 형태 2는 「업체 이름과 기술 지문이 다른」 경우를 덮음(패키지 `symfony/http-kernel`이
// 기술 지문 `Symfony`에 대응 — symfony 부분은 사실 형태 1의 vendor에 있음).
func ghsaIndexRows(p GhsaPackage) []ghsaIdxRow {
	name := strings.ToLower(strings.TrimSpace(p.Name))
	if name == "" {
		return nil
	}
	out := []ghsaIdxRow{}
	vendor, product := "", name
	if i := strings.Index(name, "/"); i >= 0 {
		vendor = name[:i]
		product = name[i+1:]
	}
	// 하이픈 → 밑줄: GHSA 패키지 이름은 `core-bundle`, CPE product는 `core_bundle`.
	// 안 바꾸면 이 색인이 자산 기술 지문과 영영 안 맞음.
	underscored := strings.ReplaceAll(product, "-", "_")
	if underscored != "" {
		out = append(out, ghsaIdxRow{vendor: vendor, product: underscored})
	}
	if underscored != product && len(underscored) >= 2 {
		// 하이픈 제거 형태: core_bundle → corebundle.
		out = append(out, ghsaIdxRow{vendor: "", product: strings.ReplaceAll(product, "-", "")})
	}
	// 전체 패키지 이름도 하나 저장(vendor/package 형태의 정확 일치).
	if vendor != "" {
		out = append(out, ghsaIdxRow{vendor: vendor, product: name})
		// **vendor 구간을 product로 한 행 더 저장**.
		//
		// 이유: composer 패키지 `contao/core-bundle`에서 자산 기술 지문은
		// "Contao" — vendor 구간만 맞음(package 구간은 bundle/component라
		// 지문에 안 나옴). 이 행이 있어야 GHSA가 「Contao 5.3」류 자산에 맞음.
		if len(vendor) >= 2 {
			out = append(out, ghsaIdxRow{vendor: "", product: vendor})
		}
	}
	return out
}

// ghsaRangeToCPERange는 GHSA의 semver 구간을 기존 CPE 구간 열로 변환.
//
// 매핑: `< X` → end_excl=X; `<= X` → end_incl=X; `> X` → start_excl=X;
// `>= X` → start_incl=X; `= X` → 양끝을 X로(닫힌 구간 한 점).
//
// 복합 구간(AND)은 **가장 조인 하계와 가장 조인 상계**만 취함 — 여러 조건의 교집합이며
// 교집합의 상하계는 각 조건 중 가장 엄격한 것. 못 취하면 비워 둠.
func ghsaRangeToCPERange(expr string) CPERange {
	conds, unknown := ParseGhsaRange(expr)
	if len(conds) == 0 || len(unknown) > 0 {
		// 해석 못 하는 조각이 있음 → 구간 전체를 신뢰 못 해 경계를 안 둠(상위가 「비교 불가」 판정).
		return CPERange{}
	}
	var r CPERange
	setStart := func(incl, excl string) {
		if incl != "" {
			if r.StartIncluding == "" || cmpVersions(incl, r.StartIncluding) > 0 {
				r.StartIncluding = incl
			}
			if r.StartExcluding != "" {
				if cmpVersions(incl, r.StartExcluding) >= 0 {
					r.StartIncluding, r.StartExcluding = incl, ""
				}
			}
		}
		if excl != "" {
			if r.StartExcluding == "" || cmpVersions(excl, r.StartExcluding) > 0 {
				r.StartExcluding = excl
			}
			if r.StartIncluding != "" {
				if cmpVersions(excl, r.StartIncluding) <= 0 {
					r.StartExcluding, r.StartIncluding = excl, ""
				}
			}
		}
	}
	setEnd := func(incl, excl string) {
		if incl != "" {
			if r.EndIncluding == "" || cmpVersions(incl, r.EndIncluding) < 0 {
				r.EndIncluding = incl
			}
			if r.EndExcluding != "" {
				if cmpVersions(incl, r.EndExcluding) <= 0 {
					r.EndIncluding, r.EndExcluding = incl, ""
				}
			}
		}
		if excl != "" {
			if r.EndExcluding == "" || cmpVersions(excl, r.EndExcluding) < 0 {
				r.EndExcluding = excl
			}
			if r.EndIncluding != "" {
				if cmpVersions(excl, r.EndIncluding) >= 0 {
					r.EndExcluding, r.EndIncluding = excl, ""
				}
			}
		}
	}
	for _, c := range conds {
		v := c.Ver
		switch c.Op {
		case ">":
			setStart("", v.String())
		case ">=":
			setStart(v.String(), "")
		case "<":
			setEnd("", v.String())
		case "<=":
			setEnd(v.String(), "")
		case "=":
			setStart(v.String(), "")
			setEnd(v.String(), "")
		}
	}
	return r
}

// ghsaCriteria는 GHSA 항목의 cpe_criteria 설명을 만듦(표시용, 진짜 CPE 아님).
func ghsaCriteria(f GhsaFinding) any {
	out := make([]string, 0, len(f.Packages))
	for _, p := range f.Packages {
		s := fmt.Sprintf("ghsa:%s/%s %s", p.Ecosystem, p.Name, p.Range)
		if p.PatchedVersion != "" {
			s += " (patched: " + p.PatchedVersion + ")"
		}
		out = append(out, s)
	}
	return marshalJSONB(out)
}

// SyncGhsa는 GHSA 동기화 한 라운드를 실행.
//
// 증분: since 이후 updated된 advisory. since가 영값이면 첫 페이지만 당김
// （전량 여부는 호출 측 결정).
func (s *Store) SyncGhsa(ctx context.Context, c *GhsaClient, since time.Time, maxPages int) (*GhsaSyncResult, error) {
	if c == nil {
		return nil, fmt.Errorf("vulnintel: nil ghsa client")
	}
	if maxPages <= 0 {
		maxPages = 3
	}
	res := &GhsaSyncResult{}
	for page := 1; page <= maxPages; page++ {
		advs, err := c.FetchAdvisories(ctx, since, page)
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("ghsa page %d: %v", page, err))
			break
		}
		res.Fetched += len(advs)
		if len(advs) == 0 {
			break
		}
		for _, a := range advs {
			f := ParseGhsa(a)
			outcome, err := s.UpsertGhsa(ctx, f)
			if err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", f.ID, err))
				continue
			}
			switch outcome {
			case "merged":
				res.Merged++
			default:
				res.Upserted++
			}
		}
	}
	return res, nil
}

// GhsaVersionNote는 GHSA가 버전 정보를 보충한 뒤의 안내 문구.
//
// 「GHSA가 NVD에 없는 영향 버전 구간을 보충했음」을 모델에게 알리는 용도.
func GhsaVersionNote(f GhsaFinding) string {
	if len(f.Packages) == 0 {
		return ""
	}
	parts := make([]string, 0, len(f.Packages))
	for _, p := range f.Packages {
		s := p.Name
		if p.Range != "" {
			s += " " + p.Range
		}
		if p.PatchedVersion != "" {
			s += "(수정됨: " + p.PatchedVersion + "）"
		}
		parts = append(parts, s)
	}
	return fmt.Sprintf("GitHub Advisory Database가 보충한 영향받는 버전: %s(GHSA %s)",
		strings.Join(parts, "；"), f.GHSID)
}
