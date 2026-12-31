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
		{"CVE-2099-900001", "https://knvd.krcert.or.kr/detail/1"},                        // knvd (기존에도 집계됨)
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

// TestToCVEMapsCNA는 NVD sourceIdentifier가 CVE.CNA로 매핑되는지 본다(순수, DB 불요).
func TestToCVEMapsCNA(t *testing.T) {
	w := nvdWrapper{CVE: nvdCVE{
		ID:               "CVE-2024-12345",
		SourceIdentifier: kisaCNASource,
		Descriptions:     []nvdDescription{{Lang: "en", Value: "test."}},
	}}
	c, ok := ToCVE(w)
	if !ok || c.CNA != kisaCNASource {
		t.Fatalf("CNA 매핑 실패: ok=%v cna=%q", ok, c.CNA)
	}
}

// TestKISACNATaggingCountsAsKVE는 KISA가 발급한 CVE(번호는 CVE-, refs에 krcert 없음)가
// cna 태그만으로 KVE 집계에 포함되는지 검증한다.
func TestKISACNATaggingCountsAsKVE(t *testing.T) {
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

	id := "CVE-2099-910001"
	_, _ = st.db.ExecContext(ctx, `DELETE FROM vuln_cves WHERE cve_id=$1`, id)
	t.Cleanup(func() { _, _ = st.db.ExecContext(ctx, `DELETE FROM vuln_cves WHERE cve_id=$1`, id) })

	before := kveCount()
	if err := st.UpsertCVE(ctx, CVE{ID: id, Title: "kisa cna test", CNA: kisaCNASource}); err != nil {
		t.Fatal(err)
	}
	if got := kveCount() - before; got != 1 {
		t.Fatalf("cna 태그 CVE가 KVE로 집계되지 않음: 증가분=%d", got)
	}
}
