package vulnintel

import (
	"context"
	"testing"
)

// TestKVEAggregateIncludesKISARefs는 집계 확장 회귀 테스트다: KISA 발급 CVE가 refs에
// krcert.or.kr / boho.or.kr 만 달고 있어도(= KVE- 번호가 아니어도) KVE 집계에 포함돼야 한다.
// 이전에는 '%knvd.krcert.or.kr%'만 세어 이런 레코드가 누락됐다.
func TestKVEAggregateIncludesKISARefs(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()

	kveCount := func() int64 {
		var n int64
		if err := st.db.QueryRowContext(ctx,
			`SELECT count(*) FROM vuln_cves WHERE `+kisaKVEPredicate).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	before := kveCount()

	// KISA 관련으로 집계돼야 하는 3건(서로 다른 ref 형태) + 집계에서 빠져야 하는 대조군 1건.
	kisa := []struct{ id, ref string }{
		{"CVE-2099-900001", "https://knvd.krcert.or.kr/detail/1"}, // knvd (기존에도 집계됨)
		{"CVE-2099-900002", "https://www.krcert.or.kr/data/secNoticeView.do?bulletin=9"}, // 비-knvd krcert (기존 누락)
		{"CVE-2099-900003", "https://www.boho.or.kr/kr/bbs/view.do?seq=9"},               // 구 KISA 도메인 (기존 누락)
	}
	control := struct{ id, ref string }{"CVE-2099-900099", "https://example.test/not-kisa"}

	cleanup := func() {
		for _, k := range kisa {
			_, _ = st.db.ExecContext(ctx, `DELETE FROM vuln_cves WHERE cve_id=$1`, k.id)
		}
		_, _ = st.db.ExecContext(ctx, `DELETE FROM vuln_cves WHERE cve_id=$1`, control.id)
	}
	cleanup()
	t.Cleanup(cleanup)

	ins := func(id, ref string) {
		_, err := st.db.ExecContext(ctx,
			`INSERT INTO vuln_cves (cve_id, source, title, refs) VALUES ($1,'nvd',$2,$3::jsonb)`,
			id, "aggregate test "+id, `["`+ref+`"]`)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, k := range kisa {
		ins(k.id, k.ref)
	}
	ins(control.id, control.ref)

	after := kveCount()
	if got := after - before; got != int64(len(kisa)) {
		t.Fatalf("KVE 집계 증가분=%d, 기대=%d (krcert/boho ref가 집계에 포함돼야 함)", got, len(kisa))
	}
}
