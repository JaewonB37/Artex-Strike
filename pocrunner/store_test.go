package pocrunner

import (
	"context"
	"os"
	"testing"

	"github.com/JaewonB37/Artex-Strike/db"
)

// testStore는 다른 패키지의 testmain 패턴을 따른다: ARTEX_PG_DSN이 없으면 건너뛴다
// (테이블은 공유 멱등 스키마 db/schema.sql에 있다).
func testStore(t *testing.T) *DBStore {
	t.Helper()
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("requires ARTEX_PG_DSN")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.Close() })
	return NewDBStore(pg)
}

func TestDBStoreVerifyLifecycle(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()

	// 고정 이름 url. InsertCandidate(ON CONFLICT)는 state를 되돌리지 않으므로, 공유 DB에서
	// 반복 실행해도 매번 fresh pending이 되도록 선행 행을 지우고 시작한다.
	uniq := "https://example.test/poc/" + t.Name()
	cleanup := func() {
		_, _ = st.DB.ExecContext(ctx, `DELETE FROM verified_pocs WHERE url=$1`, uniq)
		_, _ = st.DB.ExecContext(ctx, `DELETE FROM poc_validation_candidates WHERE url=$1`, uniq)
	}
	cleanup()
	t.Cleanup(cleanup)
	cand := Candidate{
		CVEID: "CVE-2099-0001", Source: "nuclei", URL: uniq,
		Runner: RunnerNuclei, Payload: "cves/2099/CVE-2099-0001.yaml", Risk: RiskSafe,
	}
	if err := st.InsertCandidate(ctx, cand); err != nil {
		t.Fatal(err)
	}
	// 멱등: 재삽입해도 중복 행이 생기지 않아야 한다.
	if err := st.InsertCandidate(ctx, cand); err != nil {
		t.Fatal(err)
	}

	// NextPending은 가장 오래된 pending을 반환하므로, 공유 DB에 선행 pending이 있을 수 있다.
	// 우리 후보를 찾을 때까지 다른 것은 비켜 두고(MarkFailed) 드레인한다.
	var got Candidate
	found := false
	for i := 0; i < 1000; i++ {
		c, ok, err := st.NextPending(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		if c.URL == uniq {
			got = c
			found = true
			break
		}
		_ = st.MarkFailed(ctx, c, "lifecycle 테스트 드레인")
	}
	if !found {
		t.Fatal("삽입한 후보를 NextPending으로 찾지 못함")
	}
	if got.Runner != RunnerNuclei {
		t.Fatalf("되읽은 후보 runner 불일치: %s", got.Runner)
	}
	if got.Attempts != 1 {
		t.Fatalf("attempts가 1이어야 한다: %d", got.Attempts)
	}

	v := Verdict{Verified: true, Oracle: OracleMatcher, Confidence: Probable, Evidence: "matcher 적중"}
	if err := st.SaveVerified(ctx, got, v, RunResult{Stdout: "ok", MatcherHit: true}, "img@sha256:deadbeef"); err != nil {
		t.Fatal(err)
	}

	// verified 저장 확인.
	var oracle, conf, digest string
	if err := st.DB.QueryRowContext(ctx,
		`SELECT oracle, confidence, env_digest FROM verified_pocs WHERE cve_id=$1 AND source=$2 AND url=$3`,
		got.CVEID, got.Source, got.URL).Scan(&oracle, &conf, &digest); err != nil {
		t.Fatal(err)
	}
	if oracle != string(OracleMatcher) || conf != string(Probable) || digest != "img@sha256:deadbeef" {
		t.Fatalf("verified_pocs 내용 불일치: oracle=%s conf=%s digest=%s", oracle, conf, digest)
	}

	// 후보 상태가 verified로 전이됐는지 확인.
	var state string
	if err := st.DB.QueryRowContext(ctx,
		`SELECT state FROM poc_validation_candidates WHERE id=$1`, got.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "verified" {
		t.Fatalf("후보 상태가 verified여야 한다: %s", state)
	}
}

func TestDBStoreBlockedNotDequeued(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()

	blocked := Candidate{
		CVEID: "CVE-2099-0002", Source: "nuclei", URL: "https://example.test/poc/" + t.Name(),
		Runner: RunnerNuclei, Payload: "x.yaml", Risk: RiskBlocked,
	}
	if err := st.InsertCandidate(ctx, blocked); err != nil {
		t.Fatal(err)
	}
	// NextPending은 blocked를 절대 집지 않아야 한다. (다른 pending이 섞여 있을 수 있어
	// 정확 비교 대신, 되읽은 후보가 이 blocked가 아님만 보장한다.)
	for {
		got, ok, err := st.NextPending(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		if got.URL == blocked.URL {
			t.Fatal("blocked 후보가 큐에서 나왔다")
		}
		_ = st.MarkFailed(ctx, got, "테스트 정리")
	}
}
