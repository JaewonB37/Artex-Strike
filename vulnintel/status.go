package vulnintel

// StatusSnapshot은 상태 페이지에 필요한 데이터를 모음: 소스별 동기화 수위 + DB 건수.
// 조회 한 번이면 되며 프런트가 여러 요청을 조립할 필요 없음.
import (
	"context"
	"strings"
	"time"
)

func (s *Store) StatusSnapshot(ctx context.Context) map[string]any {
	sources := []SyncState{}
	rows, err := s.db.QueryContext(ctx, `SELECT source,
		COALESCE(to_char(last_sync_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),''),
		cursor, total_synced, last_error, enabled FROM vuln_sync_state ORDER BY source`)
	if err == nil {
		for rows.Next() {
			var st SyncState
			var last string
			if err := rows.Scan(&st.Source, &last, &st.Cursor, &st.TotalSynced, &st.LastError, &st.Enabled); err == nil {
				if t, e := time.Parse(time.RFC3339, last); e == nil {
					st.LastSyncAt = &t
				}
				sources = append(sources, st)
			}
		}
		rows.Close()
	}
	counts := map[string]int64{}
	for table, q := range map[string]string{
		"cves": `SELECT count(*) FROM vuln_cves`,
		"kve":  `SELECT count(*) FROM vuln_cves WHERE source='knvd' OR cve_id LIKE 'KVE-%' OR description LIKE '[KISA KNVD]%' OR refs::text LIKE '%knvd.krcert.or.kr%'`,
		"kev":  `SELECT count(*) FROM vuln_cves WHERE kev`,
		"pocs": `SELECT count(*) FROM vuln_pocs`,
		"ghsa": `SELECT count(*) FROM vuln_cves WHERE source='ghsa'`,
		"epss": `SELECT count(*) FROM vuln_cves WHERE epss IS NOT NULL`,
	} {
		var n int64
		_ = s.db.QueryRowContext(ctx, q).Scan(&n)
		counts[table] = n
	}
	// EPSS 커버리지: 상태 페이지는 「점수를 얼마나 채웠나」에 답해야 하는데 건수만 보면 비율을 모름.
	// 기존 CVE만 갱신하는 설계에서 scored/total이 유일하게 믿을 진행 지표.
	var total, scored int64
	_ = s.db.QueryRowContext(ctx, `SELECT count(*), count(epss) FROM vuln_cves`).Scan(&total, &scored)
	pct := 0.0
	if total > 0 {
		pct = float64(scored) * 100 / float64(total)
	}
	return map[string]any{
		"sources": sources,
		"counts":  counts,
		"coverage": map[string]any{
			"epss": map[string]any{
				"scored": scored,
				"total":  total,
				"pct":    pct,
			},
		},
	}
}

// EgressHint는 사용자가 설정한 콜백 도달 주소 설명(settings.egress_hint)을 읽음.
func (s *Store) EgressHint(ctx context.Context) string {
	var v string
	_ = s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key='egress_hint'`).Scan(&v)
	return strings.TrimSpace(v)
}

// EgressPortMap은 포트 매핑 설명(settings.egress_port_map)을 읽음("4444-4450:4444-4450" 등).
func (s *Store) EgressPortMap(ctx context.Context) string {
	var v string
	_ = s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key='egress_port_map'`).Scan(&v)
	return strings.TrimSpace(v)
}
