package vulnintel

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"
)

// 「최근 고위험 고속 차선」: **막 공개된 고위험 취약점**을 가장 빨리 인텔 DB에 넣는 전용 경로.
//
// ## 필요한 이유
//
// 주 동기화는 NVD의 lastModifiedDate 창(≤120일)을 타고 커서가 창 단위로 진행해 한 라운드
// MaxRuntime에 다 못 훑음. 이 구조는 「과거 목록 채우기」에는 맞고 「막 터진
// 취약점」에는 틀렸다 — 어제 공개된 CRITICAL은 주 동기화 커서가 그 창까지 기어올라야
// DB에 들어온다.
//
// 2026-10-22 실측이 이를 확인하고 두 번째 문제도 드러냄:
//
//	CVE-2026-109618(2026-10-21 공개, CRITICAL, PHP → RCE)
//	CVE-2026-109619(2026-10-21 공개, CRITICAL, PHP → RCE)
//
// 둘 다 **어제** 공개됐고 NVD에 완전한 기록이 있음(설명, 참고 링크, GHSA advisory,
// Wiz의 분석 블로그까지). 하지만 주 동기화가 아직 그 창에 못 가 DB에 없음. 게다가
// **영향 버전 구간이 비어 있음**(cpe:2.3:a:php:php:*:*:*:*:*:*:*:*:*) — NVD가 아직 안
// 채워 동기화해도 대상 PHP 버전의 영향 여부를 판단 못 함.
//
// 고속 차선이 해결하는 둘:
//  1. **적시성**: publishedDate 작은 창으로 「막 공개된」 것을 당겨 CVSS≥9.0 또는
//     CISA KEV만 남겨 수십 분 안에 DB에;
//  2. **버전 미정 가시화**: 버전 구간이 없으면 **「영향 없음」으로 판정하면 안 됨** — 「버전 미정」을
//     명시해 모델이 그 컴포넌트를 시도해 볼 가치를 알게 함(VersionRangeUndetermined 참조).
//
// ## 주 동기화와의 관계
//
// - **vuln_cves 테이블 공유**: agent는 같은 DB를 조회하며 두 번째 조회 입구가 불필요.
// - **커서 독립**(fastLaneSyncSource ≠ "nvd"): 고속 차선이 미는 것은 publishedDate
//   커서라 주 동기화의 lastModified 커서를 밀어내면 안 됨.
// - **창 겹침**(fastLaneOverlapHours): NVD의 새 기록 색인에 지연이 있어 안 겹치면
//   누락.
// - **페이지 상한**: 한 라운드에 다 못 당기면 다음 라운드가 이어(커서가 창 단위로 진행), 무리 안 함.

const (
	// fastLaneSyncSource는 고속 차선의 커서 key(vuln_sync_state.source에 저장).
	//
	// 독립 값이어야 함: 주 동기화는 "nvd"로 lastModified 커서를 기록하며 둘의 의미가 다름
	// （하나는 「언제 수정됐나」, 하나는 「언제 공개됐나」). 커서를 공유하면 한쪽 진행이 흐트러짐.
	fastLaneSyncSource = "nvd_fastlane"

	// fastLaneMinWindowDays는 고속 차선 창의 하한(일).
	//
	// 7은 감이 아님: 실측(2026-10-22, 프록시 경유) **1~3일 publishedDate 창은
	// 타임아웃**(NVD가 갓 공개한 기록을 아직 색인 중이라 조회가 느림), 7일 창은 24513건을
	// 17초에 다 당김. 창이 더 작으면 → 못 당김. 더 크면 → 느리고 데이터 중복.
	fastLaneMinWindowDays = 7

	// fastLaneOverlapHours는 인접 두 라운드 창의 겹침 시간 수.
	//
	// NVD는 갓 공개한 기록의 색인 지연이 있음 — 막 공개된 CVE는 첫 조회 때 아직 안 나올 수 있음.
	// 겹침 24시간은 실측에서 NVD 자체의 lastModified 증분 창이 쓰는 값이며
	// 여기서는 그 하한 12시간을 사용: CRITICAL 하나를 놓치는 대가가 조금 더 당기는 것보다 훨씬 크다.
	fastLaneOverlapHours = 12

	// fastLanePageSize는 고속 차선의 페이지당 건수.
	//
	// 실측: publishedDate 차원에서 페이지당 2000건은 타임아웃(60s 클라이언트 타임아웃),
	// 1000이 더 안정. 주 동기화가 2000을 쓰는 것은 lastModified 창이라 데이터 분포가 다르기 때문.
	fastLanePageSize = 1000

	// fastLaneMaxPagesPerRun은 한 라운드의 최대 페이지 수.
	//
	// 상한은 「한 라운드를 다 안 차지하기」용: 고속 차선의 가치는 적시성이며 주 동기화와 시간
	// 예산을 다투면 안 됨. 못 당기면 커서를 남겨 다음 라운드가 이어감.
	fastLaneMaxPagesPerRun = 20
)

// VersionRangeUndetermined는 CVE의 영향 버전 구간이 「미확인」인지 판단.
//
// 현상(2026-10-22 실측): 새로 공개된 CVE는 NVD가 흔히
// `cpe:2.3:a:php:php:*:*:*:*:*:*:*:*`만 줌 — 버전 자리가 `*`이며
// versionStart/versionEnd 필드도 없음. 이때 「대상 버전이 영향 없음」으로 **판정하면 안 됨**.
//
// 「확인됨」의 두 형태:
//  1. criteria의 버전 자리가 구체 버전(고정 버전 제품, 1.2.3 등);
//  2. Ranges에 명확한 시작/끝 경계(2.4.49 ~ <2.4.50 등).
func VersionRangeUndetermined(c CVE) bool {
	// 구조화 구간 있음 → 확인됨.
	for _, r := range c.Ranges {
		if r.StartIncluding != "" || r.StartExcluding != "" ||
			r.EndIncluding != "" || r.EndExcluding != "" {
			return false
		}
	}
	// criteria에 *가 아닌 버전 자리 → 확인됨(고정 버전).
	for _, crit := range c.Criteria {
		if cpeVersionPinned(crit) {
			return false
		}
	}
	// criteria가 전혀 없음 → 영향 범위도 모름.
	if len(c.Criteria) == 0 {
		return true
	}
	return true
}

// cpeVersionPinned는 CPE의 버전 자리가 구체 버전인지(* 또는 - 아님) 판단.
func cpeVersionPinned(criteria string) bool {
	if !strings.HasPrefix(criteria, "cpe:2.3:") {
		return false
	}
	parts := splitUnescapedColons(criteria)
	// cpe:2.3:<part>:<vendor>:<product>:<version>:...
	// 분할 후: parts[0]=cpe, [1]=2.3, [2]=part, [3]=vendor, [4]=product,
	// [5]=version(cpeVendorProduct의 인덱스 약속과 일치).
	if len(parts) < 6 {
		return false
	}
	v := parts[5]
	return v != "" && v != "*" && v != "-"
}

// VersionUndeterminedNote는 「버전 미정」일 때의 안내 문구.
//
// 표현이 중요: 「**영향 없음을 뜻하지 않음**」을 분명히 해야 함. 아니면 모델이 「버전 구간 알 수 없음」을
// 「버전이 영향 범위 밖」으로 읽고 바로 건너뜀 — 이것이 새 공개 CVE를 가장 잃기 쉬운 지점.
func VersionUndeterminedNote() string {
	return "영향받는 버전 구간 미확인(NVD가 아직 입력하지 않음): 이것은 대상 버전이 영향받지 않는다는 뜻이 아닙니다." +
		"「이 컴포넌트에 최근 고위험 취약점이 있음」으로 처리하세요 — 벤더 advisory(refs의 GHSA/" +
		"보안 공지)로 영향받는 버전과 수정 버전을 확인한 뒤 검증 여부를 결정하세요."
}

// FastLaneConfig는 고속 차선 설정.
type FastLaneConfig struct {
	// ProxyURL은 외부 프록시(빈 값 = 직접 연결).
	ProxyURL string
	// NvdAPIKey는 NVD 속도 제한 한도를 올림(선택).
	NvdAPIKey string
	// WindowDays는 소급 창(일). fastLaneMinWindowDays보다 작으면 하한으로 올림.
	WindowDays int
	// MaxRuntime은 한 라운드의 벽시계 상한.
	MaxRuntime time.Duration
	// PageDelay는 페이지 간격(NVD 익명 접근 속도 제한 약 5회/30s).
	PageDelay time.Duration
}

// FastLaneResult는 고속 차선 한 라운드의 결과.
type FastLaneResult struct {
	// Scanned는 이번 라운드가 훑은 기록 수(저장한 것만이 아니라 당긴 전부).
	Scanned int
	// Stored는 이번 라운드에 저장한 건수(고위험 판정 통과).
	Stored int
	// KEVStored는 그중 CISA KEV 건수.
	KEVStored int
	// VersionUndetermined는 저장 기록 중 「버전 미정」 건수.
	VersionUndetermined int
	// Cursor는 이번 라운드 종료 때의 커서(다음에 여기서 이어감).
	Cursor string
	// Truncated가 true면 페이지 수/시간 상한으로 다 못 당김(커서는 보존).
	Truncated bool
}

// RunFastLane pulls recently-published critical CVEs and stores them.
//
// 절차: publishedDate 작은 창으로 페이지 조회 → 고위험 필터 → 저장(UpsertCVE 재사용,
// 같은 테이블과 같은 CPE 색인) → 커서 진행.
//
// 주 동기화와의 차이는 둘뿐: 조회 차원(publishedDate vs lastModifiedDate)과
// 필터(고위험만 vs 전부). **테이블도 agent 도구 입구도 새로 안 만듦** — agent 쪽은
// 같은 DB를 조회하며 「최근 고위험」 조회 하나만 더함.
func RunFastLane(ctx context.Context, st *Store, cfg FastLaneConfig) (FastLaneResult, error) {
	var res FastLaneResult
	client, err := NewNvdClient(cfg.NvdAPIKey, cfg.ProxyURL)
	if err != nil {
		return res, err
	}
	state, err := st.GetSyncState(ctx, fastLaneSyncSource)
	if err != nil {
		return res, err
	}

	now := time.Now()
	windowDays := cfg.WindowDays
	if windowDays < fastLaneMinWindowDays {
		windowDays = fastLaneMinWindowDays
	}
	// 커서는 「지난번에 어디까지 당겼나」. 커서 없음 → windowDays 전부터 시작. 커서 있음 → 커서에서
	// overlap 시간만큼 앞으로(겹침, NVD 색인 지연의 누락 방지).
	from := now.AddDate(0, 0, -windowDays)
	if state.Cursor != "" {
		if t, e := time.Parse(time.RFC3339, state.Cursor); e == nil {
			from = t.Add(-time.Duration(fastLaneOverlapHours) * time.Hour)
		}
	}

	deadline := time.Now().Add(cfg.MaxRuntime)
	pages := 0
	for winStart := from; winStart.Before(now); {
		winEnd := winStart.AddDate(0, 0, windowDays)
		if winEnd.After(now) {
			winEnd = now
		}
		startIndex := 0
		for {
			if pages >= fastLaneMaxPagesPerRun {
				res.Truncated = true
				break
			}
			if !deadline.IsZero() && time.Now().After(deadline) {
				res.Truncated = true
				break
			}
			page, err := client.FetchPublished(ctx, startIndex, fastLanePageSize, winStart, winEnd)
			if err != nil {
				// 창 조회 실패(NVD 측 간헐적 타임아웃/속도 제한/네트워크 단절):
				// 커서를 전진시키지 않고 성공으로도 표시하지 않음 — 오류를 last_error에 기록하고
				// 이전 커서를 유지해 다음 라운드에서 원래 창(overlap 포함)부터 재시도한다.
				log.Printf("[vulnintel] 빠른 채널 창 %s %d페이지 실패: %v",
					winStart.Format("2006-01-02"), startIndex, err)
				res.Truncated = true
				res.Cursor = state.Cursor
				state.LastError = fmt.Sprintf("빠른 채널 창 %s %d페이지 실패: %v",
					winStart.Format("2006-01-02"), startIndex, err)
				if serr := st.SaveSyncState(ctx, state); serr != nil {
					return res, serr
				}
				return res, nil
			}
			if len(page.Vulnerabilities) == 0 {
				break
			}
			pages++
			for _, w := range page.Vulnerabilities {
				res.Scanned++
				c, ok := ToCVE(w)
				if !ok {
					continue
				}
				score, _, _ := pickScore(w.CVE.Metrics)
				// KEV 표시는 이번 라운드에 조회 안 함(KEV는 독립 동기화 소스), 점수만 봄.
				if !isRecentCritical(score, false) {
					continue
				}
				if err := st.UpsertCVE(ctx, c); err != nil {
					log.Printf("[vulnintel] 빠른 채널 저장 %s 실패: %v", c.ID, err)
					continue
				}
				res.Stored++
				// 「버전 미정」은 **두 소스 병합**으로 판정: NVD가 구간을 안 채웠어도
				// GHSA가 이미 구간을 보충했으면 미정이 아님(HasVersionRange는 저장 후
				// 실제 상태를 조회하며 GHSA 보충분 포함). 그 건의 버전 범위는 알려진 것.
				//
				// NVD의 VersionRangeUndetermined(c)만 보면 「GHSA가 이미
				// 구간을 보충」한 취약점도 미정으로 침 — 바로 M10이 고치려는 병.
				if VersionRangeUndetermined(c) && !st.HasVersionRange(ctx, c.ID) {
					res.VersionUndetermined++
				}
			}
			startIndex += fastLanePageSize
			if startIndex >= page.TotalResults {
				break
			}
			// 페이지 간격은 여기서 안 기다림 — NvdClient.fetch의 **공유 속도 제한 게이트**가 이미
			// 통일 제어(주 동기화와 고속 차선이 할당량 공유, ratelimit.go 참조). 여기서 또
			// 기다리면 속도를 반으로 깎음.
		}
		if res.Truncated {
			break
		}
		// 창 완료 → 커서를 창 끝으로 진행.
		state.Cursor = winEnd.UTC().Format(time.RFC3339)
		state.TotalSynced += int64(res.Stored)
		state.LastError = ""
		if err := st.SaveSyncState(ctx, state); err != nil {
			return res, err
		}
		res.Cursor = state.Cursor
		winStart = winEnd
	}
	if res.Cursor == "" {
		res.Cursor = state.Cursor
	}
	if res.Truncated {
		// 다 못 당김: 커서를 현재 창 시작에 남겨 다음 라운드가 거기서 이어감(겹침 추가).
		state.Cursor = from.UTC().Format(time.RFC3339)
		state.LastError = "빠른 채널 이번 라운드 미완(페이지 수 또는 시간 상한), 커서 보존됨"
		if err := st.SaveSyncState(ctx, state); err != nil {
			return res, err
		}
		res.Cursor = state.Cursor
	} else {
		// 모든 창을 따라잡아야 이번 동기화 성공이며 상태 페이지의 「최근 동기화」가 이때 갱신.
		// LastError는 완료 창마다 이미 비웠고 여기서는 성공 시각만 보충해 저장.
		state.LastSyncAt = nowPtr()
		state.LastError = ""
		if err := st.SaveSyncState(ctx, state); err != nil {
			return res, err
		}
	}
	return res, nil
}

// RecentCriticalHits는 「최근 고위험 취약점」의 조회 결과.
type RecentCriticalHits struct {
	CVEID    string  `json:"cve_id"`
	Severity string  `json:"severity"`
	Score    float64 `json:"cvss_score"`
	KEV      bool    `json:"kev"`
	Title    string  `json:"title"`
	// Published는 ISO 날짜 문자열.
	Published string `json:"published"`
	// VersionUndetermined가 true면 NVD가 영향 버전 구간을 아직 안 채움.
	VersionUndetermined bool `json:"version_undetermined"`
	// Products는 영향받는 제품(vendor/product 형태).
	Products []string `json:"products"`
}

// SearchRecentCritical returns recently published critical CVEs.
//
// SearchVulns와의 차이: SearchVulns는 **컴포넌트**로 조회(제품 이름 → CVE), 이것은
// **시간**으로 조회(최근 공개된 고위험). 그래서 worker가 「막 PHP 자산을 스캔했을」 때
// 조회할 CVE 번호를 몰라도 「최근 PHP에 무슨 고위험이 나왔나」를 바로 물을 수 있음.
//
// days는 소급 일수(기본 7일, 0 = 기본 사용). limit 상한 100.
func (s *Store) SearchRecentCritical(ctx context.Context, days, limit int) ([]RecentCriticalHits, error) {
	if days <= 0 {
		days = 7
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT c.cve_id, c.severity, COALESCE(c.cvss_score,0), c.kev,
       COALESCE(c.published_at::text,''), COALESCE(c.title,''),
       COALESCE(c.cpe_criteria::text,'[]')
  FROM vuln_cves c
 WHERE c.published_at > now() - ($1 || ' days')::interval
   AND (c.kev = true OR COALESCE(c.cvss_score,0) >= $2)
 ORDER BY c.kev DESC, c.cvss_score DESC NULLS LAST, c.published_at DESC
 LIMIT $3`, fmt.Sprint(days), recentCriticalScoreThreshold, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RecentCriticalHits{}
	for rows.Next() {
		var h RecentCriticalHits
		var criteria string
		if err := rows.Scan(&h.CVEID, &h.Severity, &h.Score, &h.KEV,
			&h.Published, &h.Title, &criteria); err != nil {
			return nil, err
		}
		h.Products = productsFromCriteria(criteria)
		h.VersionUndetermined = len(h.Products) > 0 && allCriteriaUnpinned(criteria)
		out = append(out, h)
	}
	return out, rows.Err()
}

// productsFromCriteria는 cpe_criteria JSON 배열에서 vendor/product 형태를 뽑음.
func productsFromCriteria(criteriaJSON string) []string {
	var crits []string
	if err := json.Unmarshal([]byte(criteriaJSON), &crits); err != nil {
		return nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, c := range crits {
		v, p, ok := cpeVendorProduct(c)
		if !ok || p == "" {
			continue
		}
		key := p
		if v != "" {
			key = v + "/" + p
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

// allCriteriaUnpinned는 criteria 배열의 버전 자리가 전부 *인지 판단(버전 미정).
func allCriteriaUnpinned(criteriaJSON string) bool {
	var crits []string
	if err := json.Unmarshal([]byte(criteriaJSON), &crits); err != nil {
		return true
	}
	if len(crits) == 0 {
		return true
	}
	for _, c := range crits {
		if cpeVersionPinned(c) {
			return false
		}
	}
	return true
}
