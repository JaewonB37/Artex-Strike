package pocrunner

import (
	"context"
	"testing"
)

func TestClassifyStatic(t *testing.T) {
	cases := []struct {
		name               string
		source, kind, url  string
		want               Risk
	}{
		{"nuclei 템플릿은 safe", "nuclei", "template", "https://raw.githubusercontent.com/x/t.yaml", RiskSafe},
		{"github 스크립트는 suspicious", "github", "poc", "https://github.com/u/repo", RiskSuspicious},
		{"exploit-db는 suspicious", "exploit-db", "exploit", "https://www.exploit-db.com/exploits/123", RiskSuspicious},
		{"비정상 스킴은 blocked", "github", "poc", "ftp://x/evil", RiskBlocked},
		{"빈 URL은 blocked", "github", "poc", "", RiskBlocked},
		{"경로에 github.com 넣은 우회는 suspicious 아님", "pastebin", "poc", "https://evil.test/github.com/x", RiskUnknown},
		{"알 수 없는 호스트는 unknown", "pastebin", "poc", "https://pastebin.com/raw/x", RiskUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.source, tc.kind, tc.url, ""); got != tc.want {
				t.Fatalf("Classify=%s, 기대=%s", got, tc.want)
			}
		})
	}
}

func TestRunnerForPoC(t *testing.T) {
	if RunnerForPoC("nuclei", "template") != RunnerNuclei {
		t.Error("nuclei는 RunnerNuclei여야 한다")
	}
	if RunnerForPoC("github", "poc") != RunnerScript {
		t.Error("github poc는 RunnerScript여야 한다")
	}
}

func TestCollectFromPoCsEnqueues(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	col := NewCollector(st)

	// 고유 url로 vuln_pocs 2건을 심는다(nuclei 1 + github 1).
	seed := []struct{ cve, source, url, kind string }{
		{"CVE-2099-7001", "nuclei", "https://raw.githubusercontent.com/x/" + t.Name() + "-a.yaml", "template"},
		{"CVE-2099-7002", "github", "https://github.com/u/" + t.Name() + "-b", "poc"},
	}
	cleanup := func() {
		for _, s := range seed {
			_, _ = st.DB.ExecContext(ctx, `DELETE FROM poc_validation_candidates WHERE source=$1 AND url=$2 AND cve_id=$3`, s.source, s.url, s.cve)
			_, _ = st.DB.ExecContext(ctx, `DELETE FROM vuln_pocs WHERE source=$1 AND url=$2`, s.source, s.url)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	for _, s := range seed {
		if _, err := st.DB.ExecContext(ctx,
			`INSERT INTO vuln_pocs (cve_id, source, url, title, kind) VALUES ($1,$2,$3,'t',$4)`,
			s.cve, s.source, s.url, s.kind); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := col.CollectFromPoCs(ctx, 500); err != nil {
		t.Fatal(err)
	}

	// 두 후보가 큐에 들어갔고, 러너/위험도가 분류돼 있어야 한다.
	check := func(cve, url string, wantRunner Runner, wantRisk Risk) {
		var runner, risk string
		err := st.DB.QueryRowContext(ctx,
			`SELECT runner, risk FROM poc_validation_candidates WHERE cve_id=$1 AND url=$2`, cve, url).Scan(&runner, &risk)
		if err != nil {
			t.Fatalf("후보 %s 미적재: %v", cve, err)
		}
		if Runner(runner) != wantRunner || Risk(risk) != wantRisk {
			t.Fatalf("%s: runner=%s risk=%s, 기대 runner=%s risk=%s", cve, runner, risk, wantRunner, wantRisk)
		}
	}
	check(seed[0].cve, seed[0].url, RunnerNuclei, RiskSafe)
	check(seed[1].cve, seed[1].url, RunnerScript, RiskSuspicious)

	// 재수집은 중복을 만들지 않아야 한다(NOT EXISTS 가드).
	n2, err := col.CollectFromPoCs(ctx, 500)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range seed {
		var cnt int
		if err := st.DB.QueryRowContext(ctx,
			`SELECT count(*) FROM poc_validation_candidates WHERE source=$1 AND url=$2 AND cve_id=$3`,
			s.source, s.url, s.cve).Scan(&cnt); err != nil {
			t.Fatal(err)
		}
		if cnt != 1 {
			t.Fatalf("%s 후보가 %d건(중복). 재수집이 중복을 만들면 안 된다", s.cve, cnt)
		}
	}
	_ = n2
}
