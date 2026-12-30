package vulnintel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// NVD 클라이언트의 새 조회 차원: CVE ID 정확한 조회, publishedDate 기반 「최근 공개」 조회.
//
// 필요한 이유(2026-10-22 실측):
//
//  1. **ID 조회**: 기존 FetchPage는 lastModifiedDate 윈도만 잡을 수 있어 특정 CVE 존재 여부를 확인하려면
//     수백 일 윈도를 훑어야 했다(실측 200일 스캔이 40분 돌고도 프록시 TLS 흔들림으로 중단됨).
//     cveId 파라미터는 단일 정밀 조회라 비용이 윈도 조회의 극히 일부다.
//
//  2. **publishedDate 조회**: 「막 공개된 고위험 취약점」은 lastModified가 아니라 **공개 시각**이 필요하다.
//     전자는 오래된 CVE의 메타데이터 갱신까지 포함하고 lastModified 윈도 폭이 120일이라 커서로 한 라운드에 못 돈다.
//     최근 패스트 레인에는 작은 윈도와 좁은 차원의 조회가 필요하다.
//
//  3. **CVSS 문턱**: 패스트 레인은 고위험(CVSS≥9.0 또는 KEV)만 남겨 수만 건의 중저위험을
//     끌어오지 않게 한다. NVD API는 점수 필터를 지원하지 않아 받아온 뒤 직접 걸러야 하므로
//     FetchPublished 결과에서 점수를 꺼낼 수 있어야 한다.

// nvdStub은 가짜 NVD를 띄워 수신한 쿼리 파라미터를 기록한다.
func nvdStub(t *testing.T, body string, gotQuery map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k, v := range r.URL.Query() {
			gotQuery[k] = v[0]
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// ID 조회는 cveId를 API에 전달하고 해당 ID의 레코드만 반환해야 한다.
func TestFetchByCVEIDPassesIDAndReturnsRecord(t *testing.T) {
	body := `{"totalResults":1,"vulnerabilities":[{"cve":{"id":"CVE-2026-109618",
		"published":"2026-10-01T00:00:00.000","descriptions":[{"lang":"en","value":"test vuln"}],
		"metrics":{}}}]}`
	q := map[string]string{}
	srv := nvdStub(t, body, q)
	c := &NvdClient{Base: srv.URL, HTTP: srv.Client()}

	got, err := c.FetchByCVEID(context.Background(), "CVE-2026-109618")
	if err != nil {
		t.Fatal(err)
	}
	if q["cveId"] != "CVE-2026-109618" {
		t.Errorf("cveId 参数=%q，应为 CVE-2026-109618", q["cveId"])
	}
	if len(got.Vulnerabilities) != 1 {
		t.Fatalf("返回 %d 条，应为 1 条", len(got.Vulnerabilities))
	}
	if got.Vulnerabilities[0].CVE.ID != "CVE-2026-109618" {
		t.Errorf("返回的 ID=%q", got.Vulnerabilities[0].CVE.ID)
	}
}

// ID 조회로 없는 CVE를 찾으면 오류가 아니라 0건이다.
func TestFetchByCVEIDNotFoundReturnsEmpty(t *testing.T) {
	q := map[string]string{}
	srv := nvdStub(t, `{"totalResults":0,"vulnerabilities":[]}`, q)
	c := &NvdClient{Base: srv.URL, HTTP: srv.Client()}

	got, err := c.FetchByCVEID(context.Background(), "CVE-2020-00000")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Vulnerabilities) != 0 {
		t.Errorf("不存在的 CVE 应返回 0 条，实际 %d 条", len(got.Vulnerabilities))
	}
}

// 빈 ID는 API를 호출하지 않고 바로 오류를 반환한다.
func TestFetchByCVEIDRejectsEmpty(t *testing.T) {
	c := &NvdClient{Base: "http://127.0.0.1:1", HTTP: http.DefaultClient}
	if _, err := c.FetchByCVEID(context.Background(), "  "); err == nil {
		t.Error("空 CVE ID 应报错")
	}
}

// 공개 시각 조회는 lastMod*가 아니라 pubStartDate/pubEndDate를 써야 한다.
func TestFetchPublishedUsesPublishDateParams(t *testing.T) {
	q := map[string]string{}
	srv := nvdStub(t, `{"totalResults":0,"vulnerabilities":[]}`, q)
	c := &NvdClient{Base: srv.URL, HTTP: srv.Client()}

	start := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC)
	if _, err := c.FetchPublished(context.Background(), 0, 2000, start, end); err != nil {
		t.Fatal(err)
	}
	if q["pubStartDate"] == "" || q["pubEndDate"] == "" {
		t.Errorf("未传 pubStartDate/pubEndDate，实际参数=%v", q)
	}
	if q["lastModStartDate"] != "" || q["lastModEndDate"] != "" {
		t.Errorf("不应传 lastMod* 参数（那是另一个维度），实际参数=%v", q)
	}
	if !strings.HasPrefix(q["pubStartDate"], "2026-10-15") {
		t.Errorf("pubStartDate=%q，应以 2026-10-15 开头", q["pubStartDate"])
	}
}

// 공개 시각 조회도 페이지네이션(startIndex / resultsPerPage)이 되어야 한다.
func TestFetchPublishedPaginates(t *testing.T) {
	q := map[string]string{}
	srv := nvdStub(t, `{"totalResults":0,"vulnerabilities":[]}`, q)
	c := &NvdClient{Base: srv.URL, HTTP: srv.Client()}

	if _, err := c.FetchPublished(context.Background(), 4000, 500, time.Now().AddDate(0, 0, -7), time.Now()); err != nil {
		t.Fatal(err)
	}
	if q["startIndex"] != "4000" {
		t.Errorf("startIndex=%q，应为 4000", q["startIndex"])
	}
	if q["resultsPerPage"] != "500" {
		t.Errorf("resultsPerPage=%q，应为 500", q["resultsPerPage"])
	}
}

// RecentCritical은 「고위험」(CVSS≥9.0 또는 KEV)만 남긴다.
//
// 용도는 최근 패스트 레인이다: NVD API가 점수 필터를 지원하지 않아 받아온 뒤 직접 걸러야 하며,
// 거르지 않으면 매일 수만 건의 중저위험이 DB와 hint를 덮어버린다.
func TestRecentCriticalFiltersBySeverityAndKEV(t *testing.T) {
	mk := func(id, sev string, score float64, kev bool) map[string]any {
		return map[string]any{
			"id":      id,
			"metrics": map[string]any{"cvssMetricV31": []any{map[string]any{"cvssData": map[string]any{"baseScore": score, "baseSeverity": sev}}}},
			"kev":     kev,
		}
	}
	_ = mk
	// 필터 함수 자체를 직접 테스트한다. severity 문자열은 의도적으로 판정 기준에서 뺀다
	// (점수 없이 "CRITICAL"만 있는 것은 데이터 이상이므로 통과시키면 안 된다).
	cases := []struct {
		score  *float64
		kev    bool
		wantOK bool
	}{
		{f64(9.8), false, true},
		{f64(9.0), false, true},
		{f64(8.9), false, false},
		{f64(7.5), true, true}, // KEV 우선: 이미 야생에서 악용 중
		{f64(5.0), false, false},
		{f64(8.5), false, false}, // 점수 부족
	}
	for _, c := range cases {
		if got := isRecentCritical(c.score, c.kev); got != c.wantOK {
			t.Errorf("isRecentCritical(score=%v kev=%v)=%v，应为 %v",
				c.score, c.kev, got, c.wantOK)
		}
	}
}

// 점수가 없을 때(metrics 비어 있음) 고위험으로 오판하면 안 된다.
func TestIsRecentCriticalHandlesMissingScore(t *testing.T) {
	if isRecentCritical(nil, false) {
		t.Error("无分数无 KEV 时不应判为高危")
	}
}

// isRecentCritical의 반환값은 「반드시 심각함」이 아니라 「패스트 레인 진입 가능」이어야 한다.
func TestRecentCriticalThresholdIsDocumented(t *testing.T) {
	if recentCriticalScoreThreshold != 9.0 {
		t.Errorf("快通道的分数门槛=%v，应为 9.0", recentCriticalScoreThreshold)
	}
}

// 컴파일 타임에 nvdResponse의 JSON 태그가 깨지지 않았는지 확인한다.
func TestNVDResponseTagsUnchanged(t *testing.T) {
	b, err := json.Marshal(nvdResponse{TotalResults: 7})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"totalResults":7`) {
		t.Errorf("nvdResponse 的 JSON 标签变了: %s", b)
	}
}
