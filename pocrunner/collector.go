package pocrunner

import (
	"context"
	"fmt"
	"strings"
)

// Collector는 수집 단계다: 이미 DB에 있는 PoC 참조(vuln_pocs)를 읽어 정적 분류 라벨을 붙이고
// 검증 큐(poc_validation_candidates)에 적재한다.
//
// MVP 범위: 메타데이터(출처/종류/URL/제목) 기반 정적 분류 + 큐 적재까지. 본문 다운로드,
// nuclei 템플릿의 로컬 경로 해석, 대상 카탈로그(Vulhub류) 연결은 다음 단계에서 강화한다.
// (설계: docs/poc-validation-system-2026-12-31.md)
type Collector struct {
	Store *DBStore
}

// NewCollector wraps a DB-backed store.
func NewCollector(s *DBStore) *Collector { return &Collector{Store: s} }

// CollectFromPoCs는 아직 후보가 아닌 vuln_pocs 행을 최대 limit건 읽어 분류 후 큐에 넣는다.
// 반환: 새로 적재한 후보 수.
func (c *Collector) CollectFromPoCs(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := c.Store.DB.QueryContext(ctx, `
		SELECT p.cve_id, p.source, p.url, p.kind, p.title
		FROM vuln_pocs p
		WHERE NOT EXISTS (
		  SELECT 1 FROM poc_validation_candidates c
		  WHERE c.source=p.source AND c.url=p.url AND c.cve_id=p.cve_id)
		ORDER BY p.synced_at DESC
		LIMIT $1`, limit)
	if err != nil {
		return 0, fmt.Errorf("collect: scan vuln_pocs: %w", err)
	}
	defer rows.Close()

	type row struct{ cve, source, url, kind, title string }
	var batch []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.cve, &r.source, &r.url, &r.kind, &r.title); err != nil {
			return 0, err
		}
		batch = append(batch, r)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	enqueued := 0
	for _, r := range batch {
		runner := RunnerForPoC(r.source, r.kind)
		cand := Candidate{
			CVEID:   r.cve,
			Source:  r.source,
			URL:     r.url,
			Runner:  runner,
			Payload: payloadForPoC(runner, r.url),
			Risk:    Classify(r.source, r.kind, r.url, r.title),
		}
		if err := c.Store.InsertCandidate(ctx, cand); err != nil {
			return enqueued, err
		}
		enqueued++
	}
	return enqueued, nil
}

// RunnerForPoC는 PoC 출처/종류를 실행 러너로 매핑한다.
//   - nuclei 템플릿: 선언형(declarative)이라 임의 코드 실행이 아님 → RunnerNuclei.
//   - 그 외(github/exploit-db 스크립트): 임의 코드 → RunnerScript.
func RunnerForPoC(source, kind string) Runner {
	if strings.EqualFold(source, "nuclei") || strings.EqualFold(kind, "template") {
		return RunnerNuclei
	}
	return RunnerScript
}

// payloadForPoC는 러너별 payload 초깃값을 만든다. nuclei는 템플릿 식별자(URL/경로),
// script는 본문을 담지만 MVP 수집 단계에서는 본문을 아직 내려받지 않으므로 URL만 보관한다
// (본문 다운로드는 다음 단계; 그 전까지 script 후보는 실행 전 샌드박스에서 fetch하도록 설계).
func payloadForPoC(runner Runner, url string) string {
	return url
}

// Classify는 실행 전 정적 위험도 분류다(순수 함수, 부작용 없음).
//
// MVP는 본문을 아직 보지 않으므로 메타데이터로만 판단한다:
//   - nuclei 템플릿: safe(선언형, 네트워크 매칭 위주).
//   - 신뢰 호스트(github.com/exploit-db.com)의 스크립트 PoC: suspicious(임의 코드, 실행은 격리에서).
//   - URL이 비정상이거나 스킴이 http(s)가 아니면: blocked(실행 큐 제외).
//   - 그 외: unknown.
//
// blocked는 샌드박스 격리가 있어도 "굳이 실행하지 않는다"는 선제 차단이다(출처 불명/비정상 링크).
func Classify(source, kind, url, title string) Risk {
	u := strings.TrimSpace(strings.ToLower(url))
	if u == "" || !(strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")) {
		return RiskBlocked
	}
	if RunnerForPoC(source, kind) == RunnerNuclei {
		return RiskSafe
	}
	if hostContains(u, "github.com") || hostContains(u, "exploit-db.com") || hostContains(u, "gitlab.com") {
		return RiskSuspicious
	}
	return RiskUnknown
}

// hostContains는 URL의 호스트부에 needle이 포함되는지 본다(경로/쿼리의 우회 문자열에 속지 않게).
func hostContains(lowerURL, needle string) bool {
	rest := lowerURL
	if i := strings.Index(rest, "://"); i >= 0 {
		rest = rest[i+3:]
	}
	// authority = host[:port] until first '/', '?' or '#'
	end := len(rest)
	for _, sep := range []byte{'/', '?', '#'} {
		if i := strings.IndexByte(rest, sep); i >= 0 && i < end {
			end = i
		}
	}
	host := rest[:end]
	// strip userinfo if any
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		host = host[i+1:]
	}
	return strings.Contains(host, needle)
}
