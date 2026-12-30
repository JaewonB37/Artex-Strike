package db

import (
	"fmt"
	"strings"
)

// ═══ v0.4.63: 인가 경계 가드(작업 간 자산 혼입에 대한 4중 방어 중 ④층 강화) ═══
//
// 운영 회고(고객 환경, 작업 4): task 1/2/3은 dkfvtg.cn을, 새 작업 4는 aibuji.com을 테스트 중이었는데,
// worker가 병렬 작업 컨텍스트의 JeecgBoot 단서를 aibuji.com에 갖다 붙였고(fact #1901이
// observed/confirmed로 기록), planner가 검토되지 않은 이 사실로 연쇄 파견해, 마지막에 finding의
// asset_ids에 dkfvtg의 자산이 달렸다 — 인가 경계가 처음부터 끝까지 느슨한 제약이었다.
//
// 이 조회 묶음은 「자산이 어떤 작업과 무슨 관계인가」를 결정적 답으로 바꿔 쓰기 관문이 쓰게 한다:
//   own    —— 이 작업 자신의 task_scope에 맞거나, 자산이 원래 이 작업이 발견/등록(task_ids에 포함)
//   source —— 원천/상속 작업(task_relations)의 scope에만 맞거나 원천 작업만 등록
//   foreign—— 어느 쪽도 아님(완전히 범위 밖)
//
// 의미(쓰기 관문, server/asset_scope_guard.go 참조):
//   own    → 쓰기 가능;
//   source → 기본 거부(상속 범위는 읽기 전용이라는 이중 그래프의 일관된 기준. 정말 이 작업 인가면
//            add_task_scope로 명시 편입하거나 사용자가 scope_inherit_writes를 켠다);
//   foreign→ 모두 거부.

// ownScopeTargetCTE는 이 작업이 직접 선언한 scope만 본다(원천 작업 제외).
const ownScopeTargetCTE = `
own_scope_assets AS (
  SELECT DISTINCT a.id
  FROM assets a
  JOIN task_scope ts ON (
       (ts.kind='company'     AND a.company_id = ts.company_id)
    OR (ts.kind='root_domain' AND a.root_domain = ts.domain)
    OR (ts.kind='subdomain'   AND a.domain = ts.domain)
    OR (ts.kind IN ('ip','cidr') AND (ts.net >>= try_inet(a.ip) OR ts.net >>= try_inet(a.domain)))
    OR (ts.kind='icp' AND (
         lower(regexp_replace(COALESCE(a.icp,''), '[[:space:]]+', '', 'g')) = ts.value
         OR lower(regexp_replace(COALESCE(a.app_icp,''), '[[:space:]]+', '', 'g')) = ts.value
       ))
  ) AND ts.state='approved'
  WHERE ts.task_id=$1
)`

// sourceScopeTargetCTE는 원천/상속 작업(task_relations)이 선언한 scope만 본다.
const sourceScopeTargetCTE = `
source_scope_assets AS (
  SELECT DISTINCT a.id
  FROM assets a
  JOIN task_scope ts ON (
       (ts.kind='company'     AND a.company_id = ts.company_id)
    OR (ts.kind='root_domain' AND a.root_domain = ts.domain)
    OR (ts.kind='subdomain'   AND a.domain = ts.domain)
    OR (ts.kind IN ('ip','cidr') AND (ts.net >>= try_inet(a.ip) OR ts.net >>= try_inet(a.domain)))
    OR (ts.kind='icp' AND (
         lower(regexp_replace(COALESCE(a.icp,''), '[[:space:]]+', '', 'g')) = ts.value
         OR lower(regexp_replace(COALESCE(a.app_icp,''), '[[:space:]]+', '', 'g')) = ts.value
       ))
  ) AND ts.state='approved'
  JOIN task_relations relation ON relation.source_task_id = ts.task_id
  WHERE relation.task_id=$1
)`

// AssetScopeClass는 자산 하나의 작업에 대한 귀속 분류다.
type AssetScopeClass string

const (
	ScopeClassOwn     AssetScopeClass = "own"
	ScopeClassSource  AssetScopeClass = "source"
	ScopeClassForeign AssetScopeClass = "foreign"
)

// ClassifyAssetsForTask는 ids를 own/source/foreign으로 분류한다. 조회 실패 때 오류를 반환하며
// 실패 정책은 호출 측이 정한다(관문은 정상 작업이 모두 멈추지 않도록 fail-open하되 로그를 남기길 권장).
func (s *AssetStore) ClassifyAssetsForTask(taskID int64, ids []int64) (own, source, foreign []int64, err error) {
	if len(ids) == 0 {
		return nil, nil, nil, nil
	}
	ph := make([]string, len(ids))
	args := make([]any, 0, len(ids)+1)
	args = append(args, taskID)
	for i, id := range ids {
		ph[i] = fmt.Sprintf("$%d", i+2)
		args = append(args, id)
	}
	q := `WITH ` + ownScopeTargetCTE + `, ` + sourceScopeTargetCTE + `
SELECT id,
  CASE
    WHEN id IN (SELECT id FROM own_scope_assets) OR $1::bigint = ANY(task_ids) THEN 'own'
    WHEN id IN (SELECT id FROM source_scope_assets)
      OR EXISTS (SELECT 1
                 FROM unnest(task_ids) u
                 JOIN tasks st ON st.id = u AND st.deleted_at IS NULL
                 JOIN task_relations relation ON relation.source_task_id = st.id
                 WHERE relation.task_id = $1)
      THEN 'source'
    ELSE 'foreign'
  END AS cls
FROM assets WHERE id IN (` + strings.Join(ph, ",") + `)`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var cls string
		if err := rows.Scan(&id, &cls); err != nil {
			return nil, nil, nil, err
		}
		switch AssetScopeClass(cls) {
		case ScopeClassOwn:
			own = append(own, id)
		case ScopeClassSource:
			source = append(source, id)
		default:
			foreign = append(foreign, id)
		}
	}
	return own, source, foreign, rows.Err()
}

// FindForeignAssetForTask는 「자산 삽입/인수」 전에 식별 필드(도메인/IP/URL 접두)로 역조회한다:
// 【이 작업에 속하지 않고】(task_ids에 없음) 【이 작업 자체 scope에도 없는】 기존 자산이 있는가.
// 맞으면 이번 삽입이 남의 자산을 조용히 이 작업으로 인수한다는 뜻(고객 환경 자산 혼입의 ④층 구멍)이며
// 그 자산의 id와 귀속 작업 ids를 반환한다. 없으면 nil.
func (s *AssetStore) FindForeignAssetForTask(taskID int64, domains, ips, urls []string) (id int64, ownerTasks string, err error) {
	if len(domains) == 0 && len(ips) == 0 && len(urls) == 0 {
		return 0, "", nil
	}
	if len(domains) > 16 {
		domains = domains[:16]
	}
	if len(ips) > 16 {
		ips = ips[:16]
	}
	if len(urls) > 16 {
		urls = urls[:16]
	}
	q := `WITH ` + ownScopeTargetCTE + `
SELECT a.id, COALESCE(array_to_string(a.task_ids, ','), '')
FROM assets a
WHERE NOT ($1::bigint = ANY(a.task_ids))
  AND a.id NOT IN (SELECT id FROM own_scope_assets)
  AND (
        COALESCE(a.domain,'') = ANY($2::text[])
     OR COALESCE(a.root_domain,'') = ANY($2::text[])
     OR (cardinality($3::text[]) > 0 AND COALESCE(a.ip,'') <> ''
         AND EXISTS (SELECT 1 FROM unnest($3::text[]) u WHERE try_inet(a.ip) = try_inet(u)))
     OR EXISTS (SELECT 1 FROM unnest($4::text[]) u
                WHERE u<>'' AND COALESCE(a.url,'')<>''
                  AND (left(a.url, length(u))=u OR left(u, length(a.url))=a.url))
  )
ORDER BY a.id LIMIT 1`
	err = s.db.QueryRow(q, taskID, domains, ips, urls).Scan(&id, &ownerTasks)
	if err != nil {
		return 0, "", nil // no row → 미적중, 오류로 보지 않음
	}
	return id, ownerTasks, nil
}
