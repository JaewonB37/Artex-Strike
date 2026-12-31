package pocrunner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRawSourceURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"https://github.com/u/r/blob/main/poc/exploit.py",
			"https://raw.githubusercontent.com/u/r/main/poc/exploit.py", true},
		{"https://github.com/u/r/raw/v1.0/t.yaml",
			"https://raw.githubusercontent.com/u/r/v1.0/t.yaml", true},
		{"https://raw.githubusercontent.com/u/r/main/x.yaml",
			"https://raw.githubusercontent.com/u/r/main/x.yaml", true},
		{"https://www.exploit-db.com/exploits/51234",
			"https://www.exploit-db.com/download/51234", true},
		{"https://www.exploit-db.com/exploits/51234?utm=x",
			"https://www.exploit-db.com/download/51234", true},
		{"https://example.test/poc/run.sh", "https://example.test/poc/run.sh", true},
		{"https://github.com/u/r", "", false},           // 저장소 루트 — 단일 파일 아님
		{"https://github.com/u/r/tree/main", "", false}, // 트리
		{"https://pastebin.com/abcd", "", false},        // 확장자 없음
		{"ftp://x/evil.py", "", false},                  // 비 http(s)
	}
	for _, tc := range cases {
		got, ok := rawSourceURL(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("rawSourceURL(%q)=(%q,%v), 기대 (%q,%v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestFetchBodyDownloadsAndHashes(t *testing.T) {
	payload := "id: CVE-2024-0001\n# nuclei template body\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "pocrunner" {
			t.Errorf("일반 User-Agent여야 한다: %q", r.Header.Get("User-Agent"))
		}
		w.Header().Set("Content-Type", "text/yaml")
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	f := Fetcher{Client: srv.Client()}
	// httptest URL은 확장자가 없으니 raw 해석을 통과하도록 .yaml 경로를 붙인다.
	res, err := f.FetchBody(context.Background(), srv.URL+"/t.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Resolved || res.Body != payload || res.Bytes != len(payload) {
		t.Fatalf("본문 불일치: %+v", res)
	}
	sum := sha256.Sum256([]byte(payload))
	if res.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("sha256 불일치: %s", res.SHA256)
	}
}

func TestFetchBodyUnresolvedIsNotError(t *testing.T) {
	f := Fetcher{Client: http.DefaultClient}
	res, err := f.FetchBody(context.Background(), "https://github.com/u/r")
	if err != nil {
		t.Fatalf("해석 불가는 error가 아니어야 한다: %v", err)
	}
	if res.Resolved {
		t.Fatal("저장소 루트는 Resolved=false여야 한다")
	}
}

func TestFetchBodyRespectsMaxBytes(t *testing.T) {
	big := strings.Repeat("A", 5000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(big))
	}))
	defer srv.Close()
	f := Fetcher{Client: srv.Client(), MaxBytes: 1000}
	res, err := f.FetchBody(context.Background(), srv.URL+"/x.txt")
	if err != nil {
		t.Fatal(err)
	}
	if res.Bytes != 1000 {
		t.Fatalf("크기 상한 1000이 적용돼야 한다: %d", res.Bytes)
	}
}

// TestLiveFetchIntoDB는 실제 인터넷에서 PoC 원문을 받아 DB에 저장되는지 검증하는 통합 테스트다.
// 네트워크가 필요하므로 CI(오프라인)에서는 돌지 않게 POCRUNNER_LIVE=1 일 때만 실행한다.
//
//	POCRUNNER_LIVE=1 POJUN_PG_DSN=... go test ./pocrunner/ -run TestLiveFetchIntoDB -v
func TestLiveFetchIntoDB(t *testing.T) {
	if os.Getenv("POCRUNNER_LIVE") != "1" {
		t.Skip("라이브 네트워크 테스트: POCRUNNER_LIVE=1 로 활성화")
	}
	st := testStore(t)
	ctx := context.Background()

	seed := []struct{ cve, url, kind string }{
		{"CVE-2021-44228", "https://raw.githubusercontent.com/projectdiscovery/nuclei-templates/main/http/cves/2021/CVE-2021-44228.yaml", "template"},
		{"CVE-2017-5638", "https://github.com/projectdiscovery/nuclei-templates/blob/main/http/cves/2017/CVE-2017-5638.yaml", "template"},
	}
	cleanup := func() {
		for _, s := range seed {
			_, _ = st.DB.ExecContext(ctx, `DELETE FROM poc_validation_candidates WHERE url=$1`, s.url)
			_, _ = st.DB.ExecContext(ctx, `DELETE FROM vuln_pocs WHERE url=$1`, s.url)
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	for _, s := range seed {
		if _, err := st.DB.ExecContext(ctx,
			`INSERT INTO vuln_pocs (cve_id, source, url, title, kind) VALUES ($1,'nuclei',$2,'live',$3)`,
			s.cve, s.url, s.kind); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := NewCollector(st).CollectFromPoCs(ctx, 500); err != nil {
		t.Fatal(err)
	}
	f := Fetcher{Client: &http.Client{Timeout: 30 * time.Second}}
	n, err := f.FetchPending(ctx, st, 500)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("본문 저장 건수=%d", n)

	for _, s := range seed {
		var bytes int
		var body string
		if err := st.DB.QueryRowContext(ctx,
			`SELECT body_bytes, body FROM poc_validation_candidates WHERE url=$1`, s.url).Scan(&bytes, &body); err != nil {
			t.Fatalf("%s 조회 실패: %v", s.cve, err)
		}
		if bytes <= 0 || !strings.Contains(body, "id:") {
			t.Fatalf("%s 본문 미저장/비정상: bytes=%d head=%q", s.cve, bytes, body[:min(60, len(body))])
		}
		t.Logf("%s: %d bytes 저장됨", s.cve, bytes)
	}
}

func TestFetchPendingStoresBody(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()

	body := "#!/bin/sh\necho CVE-2099-8001 poc\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	url := srv.URL + "/" + t.Name() + "/poc.sh"
	cand := Candidate{CVEID: "CVE-2099-8001", Source: "github", URL: url, Runner: RunnerScript, Risk: RiskSuspicious}
	cleanup := func() {
		_, _ = st.DB.ExecContext(ctx, `DELETE FROM poc_validation_candidates WHERE url=$1`, url)
	}
	cleanup()
	t.Cleanup(cleanup)
	if err := st.InsertCandidate(ctx, cand); err != nil {
		t.Fatal(err)
	}

	f := Fetcher{Client: srv.Client()}
	n, err := f.FetchPending(ctx, st, 100)
	if err != nil {
		t.Fatal(err)
	}
	if n < 1 {
		t.Fatalf("최소 1건 저장돼야 한다: %d", n)
	}

	// body와 payload(script라 본문 복사) 저장 확인.
	var gotBody, gotPayload, gotSha string
	var gotBytes int
	err = st.DB.QueryRowContext(ctx,
		`SELECT body, payload, body_sha256, body_bytes FROM poc_validation_candidates WHERE url=$1`, url).
		Scan(&gotBody, &gotPayload, &gotSha, &gotBytes)
	if err != nil {
		t.Fatal(err)
	}
	if gotBody != body || gotPayload != body || gotBytes != len(body) {
		t.Fatalf("저장 불일치: body=%q payload=%q bytes=%d", gotBody, gotPayload, gotBytes)
	}
	sum := sha256.Sum256([]byte(body))
	if gotSha != hex.EncodeToString(sum[:]) {
		t.Fatalf("sha256 불일치: %s", gotSha)
	}

	// 재실행은 이미 본문이 있으므로 이 후보를 다시 받지 않아야 한다(body<>'' 필터).
	var fetchedAtNull bool
	_ = st.DB.QueryRowContext(ctx, `SELECT fetched_at IS NOT NULL FROM poc_validation_candidates WHERE url=$1`, url).Scan(&fetchedAtNull)
	if !fetchedAtNull {
		t.Fatal("fetched_at이 설정돼야 한다")
	}
}
