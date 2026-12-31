package vulnintel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// NVD 페이지 2000건은 약 8-10 MB. 네트워크 지연/프록시 환경에서 타임아웃을 방지하기 위해 여유 있게 180초로 설정.
	nvdRequestTimeout = 180 * time.Second
	// 프록시 경로 실패 또는 직접 연결 재시도의 예산.
	nvdDirectRetryTimeout = 180 * time.Second
)

// NvdClient talks to the NVD CVE API 2.0. Anonymous access is rate limited to
// ~5 requests / 30s (the client honors 429 Retry-After); an apiKey lifts it to
// 50 / 30s and is optional — configured in the UI, never logged.
type NvdClient struct {
	Base   string // override for tests; default services.nvd.nist.gov
	APIKey string
	HTTP   *http.Client // primary client (configured proxy, with header-level direct fallback)
	// Direct는 프록시가 설정됐을 때만 비어 있지 않음: 페이지 전체(응답 body 읽기/디코드 포함)가 프록시 경로에서 타임아웃되거나
	// 중간에 잘리면 같은 조회를 직접 연결로 한 번 재시도. Transport 계층 폴백만으로는 부족 —
	// 프록시가 흔히 200 응답 헤더를 먼저 주고 큰 body 전송에서 멈추거나 타임아웃하는데 이때 RoundTrip은
	// 이미 반환돼 body 읽기 오류는 여기서만 받칠 수 있음.
	Direct *http.Client
}

func NewNvdClient(apiKey string, proxyURL string) (*NvdClient, error) {
	// 프록시 전송 계층 실패 때 자동으로 직접 연결로 폴백 — 프록시가 어떤 소스에 안 통해도 라운드 전체가 실패하면 안 됨.
	transport, err := newFallbackTransport(proxyURL)
	if err != nil {
		return nil, err
	}
	return &NvdClient{
		Base:   "https://services.nvd.nist.gov",
		APIKey: strings.TrimSpace(apiKey),
		HTTP:   &http.Client{Timeout: nvdRequestTimeout, Transport: transport},
		Direct: newNvdDirectClient(proxyURL),
	}, nil
}

// newNvdDirectClient는 프록시를 우회하는 직접 연결 클라이언트를 반환. 프록시가 설정됐을 때만 필요하며
// 설정 안 하면 HTTP 자체가 직접 연결이라 한 층을 중복 안 함.
func newNvdDirectClient(proxyURL string) *http.Client {
	if strings.TrimSpace(proxyURL) == "" {
		return nil
	}
	tr, err := newFallbackTransport("")
	if err != nil {
		return nil
	}
	return &http.Client{Timeout: nvdDirectRetryTimeout, Transport: tr}
}

// nvdResponse is the subset of the CVE API 2.0 envelope we consume.
type nvdResponse struct {
	ResultsPerPage  int          `json:"resultsPerPage"`
	StartIndex      int          `json:"startIndex"`
	TotalResults    int          `json:"totalResults"`
	Vulnerabilities []nvdWrapper `json:"vulnerabilities"`
}

type nvdWrapper struct {
	CVE nvdCVE `json:"cve"`
}

type nvdCVE struct {
	ID               string                     `json:"id"`
	SourceIdentifier string                     `json:"sourceIdentifier"`
	Published        string                     `json:"published"`
	LastModified     string                     `json:"lastModified"`
	Descriptions     []nvdDescription           `json:"descriptions"`
	Metrics          map[string]json.RawMessage `json:"metrics"`
	Weaknesses       []nvdWeakness              `json:"weaknesses"`
	Configurations   []nvdConfiguration         `json:"configurations"`
	References       []nvdReference             `json:"references"`
}

type nvdDescription struct {
	Lang  string `json:"lang"`
	Value string `json:"value"`
}

type nvdMetric struct {
	Source   string `json:"source"`
	Type     string `json:"type"`
	CVSSData struct {
		BaseScore    float64 `json:"baseScore"`
		BaseSeverity string  `json:"baseSeverity"`
		VectorString string  `json:"vectorString"`
	} `json:"cvssData"`
}

type nvdConfiguration struct {
	Nodes []struct {
		CPEMatch []struct {
			Vulnerable            bool   `json:"vulnerable"`
			Criteria              string `json:"criteria"`
			VersionStartIncluding string `json:"versionStartIncluding"`
			VersionStartExcluding string `json:"versionStartExcluding"`
			VersionEndIncluding   string `json:"versionEndIncluding"`
			VersionEndExcluding   string `json:"versionEndExcluding"`
		} `json:"cpeMatch"`
	} `json:"nodes"`
}

type nvdReference struct {
	URL    string `json:"url"`
	Source string `json:"source"`
}

// nvdWeakness는 weaknesses 배열의 항목(lang=en의 value가 "CWE-79" 형태).
type nvdWeakness struct {
	Description []nvdDescription `json:"description"`
}

// nvdTime parses NVD timestamps ("2024-01-02T03:04:05.678").
func nvdTime(s string) time.Time {
	t, _ := time.Parse("2006-01-02T15:04:05.000", s)
	if t.IsZero() {
		t, _ = time.Parse(time.RFC3339, s)
	}
	return t
}

// FetchPage fetches one page. modStart/modEnd bound the lastModified window
// (≤120 days per API contract, enforced by the caller); both empty = unfiltered.
func (c *NvdClient) FetchPage(ctx context.Context, startIndex, resultsPerPage int, modStart, modEnd time.Time) (*nvdResponse, error) {
	q := url.Values{}
	q.Set("startIndex", strconv.Itoa(startIndex))
	q.Set("resultsPerPage", strconv.Itoa(resultsPerPage))
	if !modStart.IsZero() {
		q.Set("lastModStartDate", modStart.UTC().Format("2006-01-02T15:04:05.000"))
	}
	if !modEnd.IsZero() {
		q.Set("lastModEndDate", modEnd.UTC().Format("2006-01-02T15:04:05.000"))
	}
	return c.fetch(ctx, q)
}

// FetchByCVEID fetches one CVE by its exact ID.
//
// 필요한 이유(2026-10-22 실측): FetchPage는 lastModifiedDate로만 창을 나눠
// 특정 CVE의 존재를 확인하려면 수백 일 창을 훑어야 함 — 실측 200일 스캔이 40분 걸리고
// 프록시 TLS 흔들림으로 중단. cveId 인자는 정확 조회 한 번이며 비용이 창 조회의 극히 일부.
//
// 없는 CVE는 오류가 아니라 0건 반환(NVD는 모르는 ID에 totalResults=0).
func (c *NvdClient) FetchByCVEID(ctx context.Context, cveID string) (*nvdResponse, error) {
	id := strings.TrimSpace(cveID)
	if id == "" {
		return nil, fmt.Errorf("cve id는 비어 있을 수 없습니다")
	}
	return c.fetch(ctx, url.Values{"cveId": {id}})
}

// FetchPublished fetches one page of CVEs **by publication date**.
//
// FetchPage와의 차이: FetchPage는 lastModifiedDate로 창을 나눠(≤120일)
// 그 길에서는 「옛 CVE의 메타데이터 갱신」도 포함되고 커서가 120일 창 단위로 진행해
// 한 라운드 MaxRuntime에 다 못 훑음 — 그래서 「막 공개된 고위험」이 늦게 들어옴.
//
// 공개 시각으로 나누면 작은 창에 「새로 공개된」 것만 있음 — 최근 고속 차선이 원하는 것.
//
// 실측(2026-10-22): 7일 창 24513건을 17초에 당김. 오히려 1~3일 창은
// 타임아웃(NVD가 갓 공개한 기록을 아직 색인 중이라 느림). 그래서 고속 차선 창은
// 7일 미만이면 안 됨.
func (c *NvdClient) FetchPublished(ctx context.Context, startIndex, resultsPerPage int, pubStart, pubEnd time.Time) (*nvdResponse, error) {
	q := url.Values{}
	q.Set("startIndex", strconv.Itoa(startIndex))
	q.Set("resultsPerPage", strconv.Itoa(resultsPerPage))
	if !pubStart.IsZero() {
		q.Set("pubStartDate", pubStart.UTC().Format("2006-01-02T15:04:05.000"))
	}
	if !pubEnd.IsZero() {
		q.Set("pubEndDate", pubEnd.UTC().Format("2006-01-02T15:04:05.000"))
	}
	return c.fetch(ctx, q)
}

// FetchBySource는 특정 채번기관(sourceIdentifier, 예: KISA=vuln@krcert.or.kr)이 발급한 CVE를
// 페이지 단위로 조회한다. 역대 KISA 발급 CVE 백필(syncKISACNA)에 쓴다.
func (c *NvdClient) FetchBySource(ctx context.Context, startIndex, resultsPerPage int, sourceIdentifier string) (*nvdResponse, error) {
	q := url.Values{}
	q.Set("startIndex", strconv.Itoa(startIndex))
	q.Set("resultsPerPage", strconv.Itoa(resultsPerPage))
	q.Set("sourceIdentifier", sourceIdentifier)
	return c.fetch(ctx, q)
}

// fetch는 NVD 조회 한 번을 실행해 디코드. 프록시가 설정됐으면 프록시 경로의 페이지 전체 요청
// （응답 body 읽기/디코드 포함)이 타임아웃되거나 잘리면 직접 연결로 한 번 재시도. HTTP 4xx/429는
// 재시도 안 함(소스의 답이라 길을 바꿔도 소용없고 익명 할당량만 더 씀).
func (c *NvdClient) fetch(ctx context.Context, q url.Values) (*nvdResponse, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		client := c.HTTP
		label := "1차"
		if attempt > 0 {
			if ctx.Err() != nil {
				return nil, lastErr
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(3 * time.Second):
			}
			if c.Direct != nil && c.Direct != c.HTTP {
				client = c.Direct
				label = "직연결"
			} else {
				label = "동일 경로"
			}
			log.Printf("[vulnintel] nvd 전체 페이지 요청 실패, %s 재시도(%d/2): %v", label, attempt, lastErr)
		}
		if err := c.waitNvdSlot(ctx); err != nil {
			return nil, err
		}
		out, err := c.fetchOnce(ctx, client, q)
		if err == nil {
			return out, nil
		}
		if ctx.Err() != nil {
			return nil, err
		}
		var rl *RateLimited
		if errors.As(err, &rl) {
			return nil, err // Retry-After 의미를 보존해 동기화 루프가 할당량대로 기다리게
		}
		if !isRetryableNVDFetchError(err) {
			return nil, err
		}
		lastErr = err
	}
	return nil, fmt.Errorf("NVD 요청 3회 실패: %w", lastErr)
}

// fetchOnce는 지정 client로 완전한 요청 한 번을 실행해 디코드. 클라이언트 타임아웃이 응답 body
// 읽기 끝까지 덮어 「응답 헤더는 왔는데 프록시가 큰 패킷 전송에서 멈춤」 상황을 잡음.
func (c *NvdClient) fetchOnce(ctx context.Context, hc *http.Client, q url.Values) (*nvdResponse, error) {
	base := c.Base
	if base == "" {
		base = "https://services.nvd.nist.gov"
	}
	if hc == nil {
		hc = c.HTTP
	}
	if hc == nil {
		return nil, errors.New("nvd client: nil http client")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/rest/json/cves/2.0?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if c.APIKey != "" {
		req.Header.Set("apiKey", c.APIKey)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		// Honor Retry-After when present; the sync loop re-calls at its own pace.
		ra := resp.Header.Get("Retry-After")
		return nil, &RateLimited{RetryAfter: parseSeconds(ra)}
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("nvd api status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out nvdResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("nvd api decode: %w", err)
	}
	return &out, nil
}

// isRetryableNVDFetchError는 페이지 전체 요청을 직접 연결로 바꿔 한 번 더 시도할 가치가 있는지 판단: 타임아웃,
// 연결 리셋/잘림/EOF, 상위 5xx. 4xx는 재시도 안 함.
func isRetryableNVDFetchError(err error) bool {
	if err == nil {
		return false
	}
	if isTransportFailure(err) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "context deadline exceeded") ||
		strings.Contains(msg, "client.timeout") {
		return true
	}
	if strings.HasPrefix(msg, "nvd api status 5") {
		return true
	}
	return false
}

// recentCriticalScoreThreshold는 최근 고속 차선의 CVSS 점수 문턱.
//
// 9.0: NVD의 CRITICAL 등급 시작점. 그 아래는 고속 차선에 안 들어감 — 매일 새 공개 CVE가
// 만 건 넘어 거르지 않으면 DB와 hint가 중저위험에 묻혀 worker도 실제로 안 본다.
const recentCriticalScoreThreshold = 9.0

// isRecentCritical은 CVE가 「최근 고속 차선」에 들 자격이 있는지 판단.
//
// 기준: CVSS≥9.0, **또는** CISA KEV 표시(이미 실전 악용 — 점수는 높지 않을 수 있어도 위해가
// 극대하며 KEV가 점수보다 우선).
//
// score가 nil(metrics가 비었거나 해석 불가)일 때 severity 문자열이 CRITICAL이라고
// 통과시키지 **않음**: severity는 NVD가 점수에서 매핑한 것인데 점수 없이
// CRITICAL이면 데이터 이상. 「확신 없으면 통과 안 함」이 안전(늦게 들어오더라도
// 한 묶음을 잘못 표시하지 않게).
func isRecentCritical(score *float64, kev bool) bool {
	if kev {
		return true
	}
	return score != nil && *score >= recentCriticalScoreThreshold
}

// RateLimited signals a 429 so the sync loop can back off without treating it
// as a source failure.
type RateLimited struct{ RetryAfter time.Duration }

func (e *RateLimited) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("nvd rate limited, retry after %s", e.RetryAfter)
	}
	return "nvd rate limited"
}

func parseSeconds(s string) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 {
		return 0
	}
	return time.Duration(n) * time.Second
}

// parseNVDCWEs는 weaknesses의 CWE 번호(lang=en)를 뽑아 중복 제거하고
// "CWE-79" 대문자 형태로 정규화하며 10개로 상한. NVD는 같은 CWE를 흔히 여러 건(다른 source) 주므로
// 중복 제거 안 하면 cwes 배열이 중복 값 십수 개로 부푼다.
func parseNVDCWEs(ws []nvdWeakness) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, w := range ws {
		for _, d := range w.Description {
			if d.Lang != "en" {
				continue
			}
			id := strings.ToUpper(strings.TrimSpace(d.Value))
			if id == "" || seen[id] {
				continue
			}
			// 표준 번호 형태만 받음. NVD의 내부 자리표시(NVD-CWE-OTHER / NVD-CWE-NOINFO /
			// CWE-OTHER 등)는 안 넣음.
			if !strings.HasPrefix(id, "CWE-") ||
				strings.Contains(id, "NVD-CWE") ||
				id == "CWE-OTHER" {
				continue
			}
			seen[id] = true
			out = append(out, id)
			if len(out) >= 10 {
				return out
			}
		}
	}
	return out
}

// ToCVE converts an API record into the store shape. Scoring picks the first
// Primary V31, then any V31, then V30, then V2 — mirroring NVD's own precedence.
func ToCVE(w nvdWrapper) (CVE, bool) {
	c := w.CVE
	if c.ID == "" {
		return CVE{}, false
	}
	out := CVE{
		ID:        c.ID,
		CNA:       c.SourceIdentifier,
		Published: nvdTime(c.Published),
		Modified:  nvdTime(c.LastModified),
	}
	for _, d := range c.Descriptions {
		if d.Lang == "en" && d.Value != "" {
			out.Description = d.Value
			break
		}
	}
	out.Title = firstSentence(out.Description)
	score, vector, severity := pickScore(c.Metrics)
	out.Score, out.Vector, out.Severity = score, vector, severity
	out.Cwes = parseNVDCWEs(c.Weaknesses)
	seen := map[string]bool{}
	for _, cfg := range c.Configurations {
		for _, node := range cfg.Nodes {
			for _, m := range node.CPEMatch {
				if !m.Vulnerable || m.Criteria == "" || seen[m.Criteria] {
					continue
				}
				seen[m.Criteria] = true
				out.Criteria = append(out.Criteria, m.Criteria)
				if m.VersionStartIncluding != "" || m.VersionStartExcluding != "" ||
					m.VersionEndIncluding != "" || m.VersionEndExcluding != "" {
					out.Ranges = append(out.Ranges, CPERange{
						Criteria:       m.Criteria,
						StartIncluding: m.VersionStartIncluding,
						StartExcluding: m.VersionStartExcluding,
						EndIncluding:   m.VersionEndIncluding,
						EndExcluding:   m.VersionEndExcluding,
					})
				}
			}
		}
	}
	for _, r := range c.References {
		if r.URL != "" {
			out.Refs = append(out.Refs, r.URL)
		}
	}
	return out, true
}

// pickScore mirrors NVD precedence: Primary V31 > any V31 > V30 > V2.
func pickScore(metrics map[string]json.RawMessage) (score *float64, vector, severity string) {
	if metrics == nil {
		return nil, "", "UNKNOWN"
	}
	primary, anyHit := pickFromMetricList(metrics["cvssMetricV31"], "Primary")
	if anyHit {
		return primary.score, primary.vector, primary.severity
	}
	primary, anyHit = pickFromMetricList(metrics["cvssMetricV30"], "Primary")
	if anyHit {
		return primary.score, primary.vector, primary.severity
	}
	primary, anyHit = pickFromMetricList(metrics["cvssMetricV2"], "Primary")
	if anyHit {
		return primary.score, primary.vector, primary.severity
	}
	return nil, "", "UNKNOWN"
}

type picked struct {
	score    *float64
	vector   string
	severity string
}

func pickFromMetricList(raw json.RawMessage, wantType string) (picked, bool) {
	if len(raw) == 0 {
		return picked{}, false
	}
	var list []nvdMetric
	if json.Unmarshal(raw, &list) != nil {
		return picked{}, false
	}
	var fallback *nvdMetric
	for i := range list {
		m := list[i]
		if m.CVSSData.BaseScore == 0 && m.CVSSData.VectorString == "" {
			continue
		}
		if m.Type == wantType {
			return toPicked(m), true
		}
		if fallback == nil {
			fallback = &list[i]
		}
	}
	if fallback != nil {
		return toPicked(*fallback), true
	}
	return picked{}, false
}

func toPicked(m nvdMetric) picked {
	s := m.CVSSData.BaseScore
	p := picked{score: &s, vector: m.CVSSData.VectorString, severity: m.CVSSData.BaseSeverity}
	if p.severity == "" {
		p.severity = mapScoreToSeverity(m.CVSSData.BaseScore)
	}
	return p
}

// mapScoreToSeverity maps a numeric base score onto the v3 severity ladder.
// Used as fallback when the source doesn't carry a textual severity; the legacy
// v2 term set is intentionally folded onto this same ladder.
func mapScoreToSeverity(score float64) string {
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

// firstSentence trims the description to a one-line title: up to the first
// period followed by a space, capped at 160 runes.
func firstSentence(s string) string {
	if i := strings.Index(s, ". "); i > 0 && i < 200 {
		s = s[:i+1]
	}
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > 160 {
		return string(r[:157]) + "..."
	}
	return s
}
