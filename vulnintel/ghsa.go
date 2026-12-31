package vulnintel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// GitHub Advisory Database 클라이언트.
//
// ## 두 번째 소스가 필요한 이유
//
// NVD는 **새로 공개한** CVE에 버전 구간을 흔히 안 채움 — 실측 2026-10-22 PHP
// CVE-2026-109618/109619에서 NVD의 CPE는 `cpe:2.3:a:php:php:*:*:*:*:*:*:*:*`,
// 버전 자리가 `*`. 「버전 미정」 표시만 가능(fastlane.go의
// VersionRangeUndetermined 참조) — **지혈이지 해법이 아님**.
//
// GitHub Advisory Database는 다른 입력 경로(유지보수자가 advisory를 직접 내거나
// GitHub 보안팀이 수록)이며 **버전 구간이 필수**고
// `first_patched_version`(수정 버전)도 있음 — 바로 NVD에 빠진 부분.
//
// ## 커버리지 경계(중요, 과대평가 금지)
//
// GHSA는 **패키지 생태계가 있는 컴포넌트**를 덮음: composer(PHP 애플리케이션 계층 프레임워크), npm, pip,
// maven, nuget, go, rust…
//
// **PHP 코어 자체의 CVE는 GHSA에 없음** — 실측 CVE-2026-109618/109619는
// GHSA API에서 빈 배열. 그래서 GHSA는 **대체가 아닌 보충**: 「패키지 생태계가 있는 컴포넌트」
// （우리 자산의 대부분)를 보충하며 핵심 언어 CVE는 여전히 NVD +
// 업체 advisory에 의존.
//
// 이 파일에 「GHSA가 PHP 두 CVE를 해결」 같은 약속이 없는 이유.

// GhsaClient  talks to the GitHub Advisory Database REST API.
//
// token 없이 공개 advisory 읽기 가능(속도 제한 느슨). token을 설정하면 더 넓음.
// token은 설정에만 쓰며 로그와 보고서에 안 들어감.
type GhsaClient struct {
	Base   string // override for tests; default api.github.com
	Token  string
	HTTP   *http.Client
	PerPag int
}

// NewGhsaClient는 GHSA 클라이언트를 만듦.
func NewGhsaClient(token string, proxyURL string) (*GhsaClient, error) {
	transport, err := newFallbackTransport(proxyURL)
	if err != nil {
		return nil, err
	}
	return &GhsaClient{
		Base:   "https://api.github.com",
		Token:  strings.TrimSpace(token),
		HTTP:   &http.Client{Timeout: 60 * time.Second, Transport: transport},
		PerPag: 100,
	}, nil
}

// GhsaAdvisory는 GHSA API가 반환하는 advisory의 부분 집합.
type GhsaAdvisory struct {
	GHSID      string   `json:"ghsa_id"`
	CVEID      string   `json:"cve_id"`
	URL        string   `json:"html_url"`
	Summary    string   `json:"summary"`
	Description string  `json:"description"`
	Severity   string   `json:"severity"`
	CVSS       *GhsaCVSS `json:"cvss"`
	CVSSSeverity *GhsaCVSSSeverity `json:"cvss_severity"`
	Published  string   `json:"published_at"`
	Updated    string   `json:"updated_at"`
	Withdrawn  string   `json:"withdrawn_at"`
	// Vulnerabilities는 영향받는 패키지와 버전 구간.
	Vulnerabilities []GhsaVulnerability `json:"vulnerabilities"`
	// References는 업체 공지 등 외부 링크 — 모델이 영향 범위 확인에 사용.
	//
	// 실측 GitHub API는 **문자열 배열**("https://...")을 반환하며
	// 객체 배열이 아님. json.RawMessage로 두 형태 모두 받음.
	References []json.RawMessage `json:"references"`
	// Cwes는 약점 분류.
	Cwes []GhsaCWE `json:"cwes"`
}

// GhsaCVSS는 advisory의 CVSS 벡터(벡터 없는 advisory도 severity 텍스트는 있음).
type GhsaCVSS struct {
	VectorString string  `json:"vector_string"`
	Score        float64 `json:"score"`
}

// GhsaCVSSSeverity는 CVSS v3/v4의 항목.
type GhsaCVSSSeverity struct {
	Score    float64 `json:"score"`
	Severity string  `json:"severity"`
}

// GhsaVulnerability는 영향받는 패키지 하나를 기술.
type GhsaVulnerability struct {
	Package struct {
		Ecosystem string `json:"ecosystem"`
		Name      string `json:"name"`
	} `json:"package"`
	// VulnerableVersionRange는 semver 구간 표현식("< 3.10.0",
	// ">= 1.0.0, <= 1.11.0" 등).
	VulnerableVersionRange string `json:"vulnerable_version_range"`
	// FirstPatchedVersion은 수정 버전.
	//
	// 실측 2026-10-22 GitHub API는 **문자열**("3.10.0")을 반환하지만
	// OSV 생태계에서는 같은 필드가 {"identifier": "..."} 객체일 때도 있음.
	// 여기서는 json.RawMessage로 두 형태 모두 받음.
	FirstPatchedVersion json.RawMessage `json:"first_patched_version"`
}

// patchedVersionFromRaw는 first_patched_version에서 버전 번호를 뽑음.
//
// 두 형태 호환: 문자열 "3.10.0"과 객체 {"identifier": "3.10.0"}.
func patchedVersionFromRaw(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var obj struct {
		Identifier string `json:"identifier"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		return strings.TrimSpace(obj.Identifier)
	}
	return ""
}

// referenceURL은 reference 하나에서 URL을 뽑음.
//
// GitHub API는 실제로 문자열을 반환하며 객체 형태({"url": "..."})도 받음 —
// 다른 소스(내부 미러 등)는 객체를 쓸 수 있음.
func referenceURL(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var obj struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		return strings.TrimSpace(obj.URL)
	}
	return ""
}

// GhsaCWE는 약점 번호.
type GhsaCWE struct {
	CWEID string `json:"cwe_id"`
	Name  string `json:"name"`
}

// GhsaAdvisory의 의미 해석 결과.
type GhsaFinding struct {
	// ID는 주 키: CVE 번호 우선(NVD와 병합 가능), 없으면 GHSA 번호.
	ID string
	// GHSID는 GHSA 자체 번호(항상 있음).
	GHSID string
	Title string
	// Severity는 정규화한 심각도(CRITICAL/HIGH/MEDIUM/LOW/NONE/UNKNOWN).
	Severity string
	// Score는 CVSS 점수(없으면 nil).
	Score *float64
	// Published / Updated는 시각.
	Published time.Time
	Updated   time.Time
	// Refs는 외부 참조.
	Refs []string
	// Packages는 영향받는 패키지와 버전 구간.
	Packages []GhsaPackage
	// Cwes는 약점 번호 목록.
	Cwes []string
}

// GhsaPackage는 영향받는 패키지 하나와 버전 구간.
type GhsaPackage struct {
	// Ecosystem은 GHSA의 생태계 이름(composer/npm/pip/…).
	Ecosystem string
	// Name은 패키지 이름("contao/core-bundle" 등).
	Name string
	// Range는 semver 구간 표현식 원문.
	Range string
	// PatchedVersion은 수정 버전(빈 값 = 아직 미수정).
	PatchedVersion string
}

// GhsaAffected는 「이 패키지의 이 버전이 영향받는지」의 판정 결과.
type GhsaAffected struct {
	Package GhsaPackage
	// Affected가 true면 대상 버전이 구간 안.
	Affected bool
	// Reason은 판정 근거(모델에게 보여줌).
	Reason string
}

// FetchAdvisories는 GHSA advisory 목록을 가져옴.
//
// 커서 의미: sort=updated&direction=desc면 updated_at 역순으로 반환하며
// 호출 측은 since로 updated_at > since를 걸러 증분.
func (c *GhsaClient) FetchAdvisories(ctx context.Context, since time.Time, page int) ([]GhsaAdvisory, error) {
	perPage := c.PerPag
	if perPage <= 0 || perPage > 100 {
		perPage = 100
	}
	q := url.Values{}
	q.Set("per_page", strconv.Itoa(perPage))
	q.Set("page", strconv.Itoa(page))
	q.Set("sort", "updated")
	q.Set("direction", "desc")

	u := c.Base + "/advisories?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	c.setHeaders(req)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ghsa: status %d: %s", resp.StatusCode, snippet(body))
	}
	var out []GhsaAdvisory
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("ghsa: decode: %w", err)
	}
	// 증분 필터: updated_at이 since 이후인 것만.
	if !since.IsZero() {
		kept := out[:0]
		for _, a := range out {
			if t, err := time.Parse(time.RFC3339, a.Updated); err == nil && t.After(since) {
				kept = append(kept, a)
			}
		}
		out = kept
	}
	return out, nil
}

// FetchByCVEID는 CVE 번호로 GHSA를 정확 조회.
//
// 용도: NVD가 동기화한 CVE의 버전 구간이 미정이면 GHSA에서 한 번 보충.
// GHSA에 수록이 없으면 빈 슬라이스(오류 아님) — 「못 찾음」은 흔함.
func (c *GhsaClient) FetchByCVEID(ctx context.Context, cveID string) ([]GhsaAdvisory, error) {
	q := url.Values{}
	q.Set("cve_id", cveID)
	q.Set("per_page", "10")
	u := c.Base + "/advisories?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	c.setHeaders(req)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ghsa: status %d: %s", resp.StatusCode, snippet(body))
	}
	var out []GhsaAdvisory
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("ghsa: decode: %w", err)
	}
	return out, nil
}

func (c *GhsaClient) setHeaders(req *http.Request) {
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "artex-strike-vulnintel")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
}

// snippet은 오류 본문을 자름(HTML 전체 페이지를 로그에 넣지 않게).
func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		return s[:200] + "…"
	}
	return s
}

// ParseGhsa는 advisory 하나를 Finding으로 해석.
//
// 핵심 판단: **CVE 번호 없는 advisory도 남김**(ID는 GHSA 번호) —
// 원하는 것은 버전 구간이라 「CVE에 매핑 안 됨」으로 버리면 안 됨.
func ParseGhsa(a GhsaAdvisory) GhsaFinding {
	f := GhsaFinding{
		GHSID: a.GHSID,
		Title: strings.TrimSpace(a.Summary),
		Refs:  []string{},
		Cwes:  []string{},
	}
	if f.Title == "" {
		f.Title = a.Description
	}
	if len(f.Title) > 300 {
		f.Title = f.Title[:300]
	}
	// 주 키: CVE 우선(NVD 기록과 하나로 병합 가능).
	f.ID = strings.TrimSpace(a.CVEID)
	if f.ID == "" {
		f.ID = a.GHSID
	}
	// 심각도: 먼저 CVSS 점수, 다음 텍스트.
	if a.CVSS != nil && a.CVSS.Score > 0 {
		s := a.CVSS.Score
		f.Score = &s
		f.Severity = severityFromScore(s)
	} else if a.CVSSSeverity != nil && a.CVSSSeverity.Score > 0 {
		s := a.CVSSSeverity.Score
		f.Score = &s
		f.Severity = severityFromScore(s)
	} else {
		f.Severity = severityFromText(a.Severity)
	}
	if t, err := time.Parse(time.RFC3339, a.Published); err == nil {
		f.Published = t
	}
	if t, err := time.Parse(time.RFC3339, a.Updated); err == nil {
		f.Updated = t
	}
	for _, r := range a.References {
		if u := referenceURL(r); u != "" {
			f.Refs = append(f.Refs, u)
		}
	}
	for _, cw := range a.Cwes {
		if cw.CWEID != "" {
			f.Cwes = append(f.Cwes, cw.CWEID)
		}
	}
	for _, v := range a.Vulnerabilities {
		p := GhsaPackage{
			Ecosystem: v.Package.Ecosystem,
			Name:      v.Package.Name,
			Range:     strings.TrimSpace(v.VulnerableVersionRange),
		}
		if p.Name == "" {
			continue
		}
		p.PatchedVersion = patchedVersionFromRaw(v.FirstPatchedVersion)
		f.Packages = append(f.Packages, p)
	}
	return f
}

// severityFromScore는 CVSS 점수로 심각도를 정규화.
func severityFromScore(score float64) string {
	switch {
	case score >= 9.0:
		return "CRITICAL"
	case score >= 7.0:
		return "HIGH"
	case score >= 4.0:
		return "MEDIUM"
	case score > 0:
		return "LOW"
	default:
		return "UNKNOWN"
	}
}

// severityFromText는 텍스트 심각도를 정규화(CVSS 점수 없을 때 사용).
func severityFromText(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "CRITICAL":
		return "CRITICAL"
	case "HIGH":
		return "HIGH"
	case "MODERATE", "MEDIUM":
		return "MEDIUM"
	case "LOW":
		return "LOW"
	default:
		return "UNKNOWN"
	}
}
