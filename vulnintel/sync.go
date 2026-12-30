package vulnintel

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
)

// Config controls one sync run.
type Config struct {
	NvdAPIKey    string // optional; lifts the 5 req/30s anonymous cap
	ProxyURL     string // global egress proxy for outbound fetches (empty = direct)
	GitHubToken  string // optional; lifts GitHub search limits for PoC aggregation
	PocEnabled   bool   // aggregate GitHub PoC repos for recently synced CVEs
	// EPSSEnabled는 FIRST EPSS 일일 악용 확률 점수를 동기화(DB의 기존 CVE만 갱신).
	// 기본은 server 쪽 setting이 결정(공개판 기본 끔, settingVulnIntelEPSSEnabled 참조).
	EPSSEnabled bool
	// EPSSURL은 공식 일일 CSV 주소를 덮어씀. 테스트/미러 전용, 빈 값=공식 주소.
	EPSSURL      string
	BackfillDays int    // first-run lookback; 0 (default) = full catalog (~409k records,
	// ≈205 pages: ~22 min anonymous / ~3 min with a key, split across runs)
	PageDelay  time.Duration // inter-request delay; 0 = derived from the key
	MaxRuntime time.Duration // per-run ceiling (default 30m) — the rest waits for the next tick
}

// Run executes one full sync: KEV flags first (cheap, high signal), then the
// PageDelayFor derives the inter-request delay for the NVD API from the key.
//
// NVD 속도 제한: 익명 약 5회/30s, key 있으면 약 50회/30s. 그래서 간격은 각각
// 6.5s와 0.7s.
//
// 따로 뽑은 이유는 **주 동기화와 고속 차선이 같은 속도 제한 할당량을 공유**하기 때문 — 두 곳에 숫자를
// 따로 쓰고 한쪽에서 key 조정을 잊으면 빠른 쪽이 느린 쪽을 429로 밀어냄
// （2026-10-22 실측: 고속 차선이 1s 하드코드라 익명 접근에서 첫 페이지부터 rate limited).
func PageDelayFor(apiKey string) time.Duration {
	if strings.TrimSpace(apiKey) != "" {
		return 700 * time.Millisecond // 50 req / 30s
	}
	return 6500 * time.Millisecond // 5 req / 30s
}

// NVD window (incremental when a cursor exists, backfill otherwise). Errors are
// recorded per source into vuln_sync_state and also returned joined.
func Run(ctx context.Context, st *Store, cfg Config) error {
	if cfg.BackfillDays < 0 {
		cfg.BackfillDays = 0
	}
	if cfg.PageDelay <= 0 {
		cfg.PageDelay = PageDelayFor(cfg.NvdAPIKey)
	}
	if cfg.MaxRuntime <= 0 {
		cfg.MaxRuntime = 30 * time.Minute
	}
	// parent는 호출자의 취소 의미를 보존. ctx에는 이번 라운드의 MaxRuntime 상한을 더 얹음.
	parent := ctx
	deadline := time.Now().Add(cfg.MaxRuntime)
	if d, ok := ctx.Deadline(); !ok || d.After(deadline) {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}

	var kevErr, nvdErr, epssErr, pocErr, knvdErr error
	if err := syncKEV(ctx, st, cfg); err != nil {
		kevErr = err
		log.Printf("[vulnintel] kev sync: %v", err)
	}
	if err := syncKNVD(ctx, st, cfg); err != nil {
		knvdErr = err
		log.Printf("[vulnintel] knvd sync: %v", err)
	}
	if err := syncNVD(ctx, st, cfg); err != nil {
		nvdErr = err
		log.Printf("[vulnintel] nvd sync: %v", err)
	}
	// NVD 첫 전량 백필이 이번 라운드의 30분 예산을 다 먹을 수 있음. 그 때문에 EPSS/PoC가 굶으면 안 됨.
	// 주 ctx는 타임아웃됐지만 부모 ctx가 살아 있으면 두 가벼운 소스에 각각 5분 독립 예산을 줌. 부모 ctx가
	// 이미 취소(사용자 중단)됐으면 이어 달리지 않아 「중단 즉시 정지」 의미 유지.
	secondary := func(name string, fn func(context.Context) error) error {
		runCtx := ctx
		var cancel context.CancelFunc
		if ctx.Err() != nil && parent.Err() == nil {
			runCtx, cancel = context.WithTimeout(parent, 5*time.Minute)
			defer cancel()
			log.Printf("[vulnintel] %s이(가) 독립 예산 사용(NVD가 이번 라운드 주 예산을 다 씀)", name)
		}
		return fn(runCtx)
	}
	if cfg.EPSSEnabled {
		if err := secondary("epss", func(c context.Context) error { return syncEPSS(c, st, cfg) }); err != nil {
			epssErr = err
			log.Printf("[vulnintel] epss sync: %v", err)
		}
	}
	if cfg.PocEnabled {
		if err := secondary("poc", func(c context.Context) error { return syncPoCs(c, st, cfg) }); err != nil {
			pocErr = err
			log.Printf("[vulnintel] poc sync: %v", err)
		}
	}
	return errors.Join(kevErr, nvdErr, epssErr, pocErr, knvdErr)
}

// syncPoCs aggregates GitHub PoC repos for CVEs synced since the previous PoC
// watermark (or, first run, recent high-impact records). Only CVEs present in
// vuln_cves are queried — the pool of KEV + recent high-severity first, since
// 409k × 1 search each is neither feasible nor useful.
func syncPoCs(ctx context.Context, st *Store, cfg Config) error {
	client, err := NewGitHubClient(cfg.GitHubToken, cfg.ProxyURL)
	if err != nil {
		return err
	}
	state, err := st.GetSyncState(ctx, "poc")
	if err != nil {
		return err
	}
	// Query pool: KEV and KVE/KNVD first, skipping entries that already have PoCs
	// so every round expands coverage instead of re-scanning the same top items.
	// Cap per-run batch size so unauthenticated runs finish cleanly within ~3 minutes.
	batchLimit := 30
	sleepDur := 6 * time.Second
	if client.Token != "" {
		batchLimit = 200
		sleepDur = 1 * time.Second
	}
	rows, err := st.db.QueryContext(ctx, `SELECT cve_id FROM vuln_cves
		WHERE (kev = true
		   OR source = 'knvd'
		   OR cve_id LIKE 'KVE-%'
		   OR description LIKE '[KISA KNVD]%'
		   OR refs::text LIKE '%knvd.krcert.or.kr%'
		   OR published_at > now() - interval '30 days')
		  AND NOT EXISTS (SELECT 1 FROM vuln_pocs p WHERE p.cve_id = vuln_cves.cve_id)
		ORDER BY kev DESC,
		         (source = 'knvd' OR cve_id LIKE 'KVE-%' OR description LIKE '[KISA KNVD]%' OR refs::text LIKE '%knvd.krcert.or.kr%') DESC,
		         GREATEST(COALESCE(cvss_score,0), 0) DESC,
		         published_at DESC
		LIMIT $1`, batchLimit)
	if err != nil {
		return err
	}
	var targets []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			targets = append(targets, id)
		}
	}
	rows.Close()
	savePocProgress := func(fetched, failures int, errMsg string) error {
		var totalPocs int64
		if qerr := st.db.QueryRowContext(ctx, `SELECT count(*) FROM vuln_pocs`).Scan(&totalPocs); qerr != nil {
			totalPocs = int64(fetched)
		}
		state.LastSyncAt = nowPtr()
		state.TotalSynced = totalPocs
		state.Enabled = true
		state.LastError = errMsg
		return st.SaveSyncState(ctx, state)
	}
	fetched := 0
	failures := 0
	for _, cveID := range targets {
		if err := ctx.Err(); err != nil {
			break
		}
		pocs, err := client.SearchPoCs(ctx, cveID)
		if err != nil {
			var rl *RateLimited
			if errors.As(err, &rl) {
				wait := rl.RetryAfter
				if wait <= 0 {
					wait = 70 * time.Second // unauthenticated search: 10/min window resets
				}
				select {
				case <-ctx.Done():
					break // outer
				case <-time.After(wait):
				}
				continue
			}
			failures++
			if failures > 5 { // source down / quirk — abandon for this run
				log.Printf("[vulnintel] poc sync aborting after %d failures: %v", failures, err)
				break
			}
			continue
		}
		for _, p := range pocs {
			if err := st.UpsertPoC(ctx, p); err != nil {
				log.Printf("[vulnintel] poc upsert %s: %v", p.CVEID, err)
			}
		}
		fetched++
		if fetched%10 == 0 {
			_ = savePocProgress(fetched, failures, "")
		}
		time.Sleep(sleepDur)
	}
	errMsg := ""
	if ctx.Err() != nil {
		errMsg = ctx.Err().Error()
	} else if failures > 0 && fetched == 0 {
		errMsg = fmt.Sprintf("%d/%d lookups failed", failures, fetched+failures)
	}
	if err := savePocProgress(fetched, failures, errMsg); err != nil {
		return err
	}
	log.Printf("[vulnintel] poc synced: %d CVE/KVE lookups (total pocs=%d)", fetched, state.TotalSynced)
	return nil
}

// syncKEV overwrites the in-the-wild flags from the full catalog.KEV moves
// faster than NVD, so entries absent from vuln_cves get a stub row visible to
// search until the NVD sync fills in details.
func syncKEV(ctx context.Context, st *Store, cfg Config) error {
	client, err := NewNvdClient(cfg.NvdAPIKey, cfg.ProxyURL)
	if err != nil {
		return err
	}
	cat, err := client.FetchKEV(ctx)
	if err != nil {
		_ = st.recordError(ctx, "kev", err)
		return err
	}
	marked := 0
	for _, e := range cat.Vulnerabilities {
		if ctx.Err() != nil {
			break
		}
		if err := st.MarkKEVEntry(ctx, e); err != nil {
			log.Printf("[vulnintel] kev mark %s: %v", e.CVEID, err)
			continue
		}
		marked++
	}
	state, _ := st.GetSyncState(ctx, "kev")
	state.LastSyncAt = nowPtr()
	state.TotalSynced = int64(marked)
	state.LastError = ""
	state.Enabled = true
	if ctx.Err() != nil {
		state.LastError = ctx.Err().Error()
	}
	if err := st.SaveSyncState(ctx, state); err != nil {
		return err
	}
	log.Printf("[vulnintel] kev synced: %d/%d entries (catalog %s)", marked, cat.Count, cat.Version)
	return ctx.Err()
}

// syncNVD pulls the lastModified window: incremental when a cursor exists
// (24h overlap to absorb NVD-side indexing lag), a full-catalog crawl on first
// run. 120-day API window is split into chunks; each chunk pages by startIndex.
// The cursor advances per completed WINDOW (not per run), so a run cut short by
// MaxRuntime resumes from the next window instead of starting over.
func syncNVD(ctx context.Context, st *Store, cfg Config) error {
	client, err := NewNvdClient(cfg.NvdAPIKey, cfg.ProxyURL)
	if err != nil {
		return err
	}
	state, err := st.GetSyncState(ctx, "nvd")
	if err != nil {
		return err
	}
	now := time.Now()
	var from time.Time
	if state.Cursor != "" {
		if t, e := time.Parse(time.RFC3339, state.Cursor); e == nil {
			from = t.Add(-24 * time.Hour)
		}
	}
	if from.IsZero() && cfg.BackfillDays > 0 {
		from = now.AddDate(0, 0, -cfg.BackfillDays)
	}
	// Full-catalog backfill anchors at NVD's own epoch (earliest published record
	// is 1988) — a literal zero time would spin hundreds of thousands of empty
	// 120-day windows down to year 1.
	if from.IsZero() {
		from = time.Date(1988, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	total := 0
	for winStart := from; winStart.Before(now); {
		winEnd := winStart.AddDate(0, 0, 120)
		if !winEnd.Before(now) {
			winEnd = now
		}
		// Resume inside the window when a previous run stopped mid-window.
		// Without this the window restarts at page 0 every time, and a window
		// that needs more than one run's MaxRuntime NEVER completes — the
		// cursor stays pinned to the same window forever.
		startIndex := 0
		if ws, idx, ok := parsePageCursor(state.PageCursor); ok && ws.Equal(winStart) {
			startIndex = idx
			log.Printf("[vulnintel] nvd 이어실행 창 %s, startIndex=%d", winStart.Format("2006-01-02"), idx)
		}
		n, err := syncNVDWindow(ctx, client, st, winStart, winEnd, cfg.PageDelay, startIndex, &state)
		total += n
		state.TotalSynced += int64(n)
		if err != nil {
			state.LastError = err.Error()
			_ = st.SaveSyncState(ctx, state)
			return err
		}
		// Window completed: advance the cursor so an interrupted later window
		// doesn't replay this one (the 24h overlap on resume keeps it safe).
		state.Cursor = winEnd.UTC().Format(time.RFC3339)
		state.PageCursor = ""
		state.LastError = ""
		if err := st.SaveSyncState(ctx, state); err != nil {
			return err
		}
		winStart = winEnd
	}
	state.LastSyncAt = nowPtr()
	state.Cursor = now.UTC().Format(time.RFC3339)
	state.PageCursor = ""
	state.LastError = ""
	state.Enabled = true
	if err := st.SaveSyncState(ctx, state); err != nil {
		return err
	}
	log.Printf("[vulnintel] nvd synced: %d records this run", total)
	return nil
}

// formatPageCursor encodes "window start | next startIndex" for the page-level
// resume watermark.
func formatPageCursor(winStart time.Time, startIndex int) string {
	return winStart.UTC().Format(time.RFC3339) + "|" + strconv.Itoa(startIndex)
}

// parsePageCursor decodes the page-level watermark. ok=false when absent or
// malformed (the caller then starts the window from page 0).
func parsePageCursor(raw string) (time.Time, int, bool) {
	if raw == "" {
		return time.Time{}, 0, false
	}
	i := strings.LastIndex(raw, "|")
	if i <= 0 {
		return time.Time{}, 0, false
	}
	t, err := time.Parse(time.RFC3339, raw[:i])
	if err != nil {
		return time.Time{}, 0, false
	}
	idx, err := strconv.Atoi(raw[i+1:])
	if err != nil || idx < 0 {
		return time.Time{}, 0, false
	}
	return t, idx, true
}

// syncNVDWindow pages one ≤120-day window to exhaustion, upserting each record.
//
// startIndex lets the caller resume mid-window; state (a *SyncState) receives the
// page-level watermark after every successful page, so a run cut short by
// MaxRuntime continues from the next page instead of replaying the whole window.
func syncNVDWindow(ctx context.Context, client *NvdClient, st *Store, start, end time.Time, delay time.Duration, startIndex int, state *SyncState) (int, error) {
	const pageSize = 2000
	total := 0
	for idx := startIndex; ; idx += pageSize {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		resp, err := client.FetchPage(ctx, idx, pageSize, start, end)
		if err != nil {
			var rl *RateLimited
			if errors.As(err, &rl) {
				wait := rl.RetryAfter
				if wait <= 0 {
					wait = delay * 2
				}
				select {
				case <-ctx.Done():
					return total, ctx.Err()
				case <-time.After(wait):
				}
				continue // retry same page
			}
			return total, fmt.Errorf("window %s..%s @%d: %w", start.Format("2006-01-02"), end.Format("2006-01-02"), idx, err)
		}
		for _, w := range resp.Vulnerabilities {
			c, ok := ToCVE(w)
			if !ok {
				continue
			}
			if err := st.UpsertCVE(ctx, c); err != nil {
				return total, err
			}
			total++
		}
		// Page done: persist the resume point before moving on. The next page
		// is the one to re-fetch if this run dies.
		if state != nil {
			state.PageCursor = formatPageCursor(start, idx+pageSize)
			if serr := st.SaveSyncState(ctx, *state); serr != nil {
				return total, serr
			}
		}
		if idx+resp.ResultsPerPage >= resp.TotalResults || len(resp.Vulnerabilities) == 0 {
			return total, nil
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(delay):
		}
	}
}

// recordError persists a source-level failure without touching the cursor —
// the next run retries the same window.
func (s *Store) recordError(ctx context.Context, source string, err error) error {
	state, e := s.GetSyncState(ctx, source)
	if e != nil {
		return e
	}
	state.LastError = err.Error()
	state.Enabled = true
	return s.SaveSyncState(ctx, state)
}

func nowPtr() *time.Time { t := time.Now(); return &t }
