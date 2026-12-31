package vulnintel

import (
	"context"
	"errors"
	"log"
	"strconv"
	"time"
)

// kisaCNASource는 KISA(KrCERT/CC)가 NVD에서 CVE를 채번할 때 쓰는 sourceIdentifier다.
// 국내 SW 취약점이 KVE- 대신 CVE- 번호로 등록될 때 이 값으로 식별된다.
const kisaCNASource = "vuln@krcert.or.kr"

// syncKISACNA는 KISA가 발급한 역대 CVE를 NVD sourceIdentifier 필터로 백필한다. 각 레코드는
// UpsertCVE를 통해 cna 컬럼이 채워지며, kisaKVEPredicate가 이를 KVE로 집계·PoC 큐에 포함한다.
//
// 상태 source="knvd_cna"의 Cursor에 다음 startIndex를 저장해 실행 간 이어받는다. 전량 수집이 끝나면
// (startIndex >= totalResults) Cursor를 비워 다음 실행이 변경분을 다시 처음부터 확인한다.
// 레이트리밋/부분 실패는 커서를 보존하고 조용히 멈춘다(다음 실행 재개). 전체 동기화를 막지 않도록
// 호출부(sync.go)에서 best-effort로 감싼다.
func syncKISACNA(ctx context.Context, st *Store, cfg Config) error {
	client, err := NewNvdClient(cfg.NvdAPIKey, cfg.ProxyURL)
	if err != nil {
		_ = st.recordError(ctx, "knvd_cna", err)
		return err
	}
	state, err := st.GetSyncState(ctx, "knvd_cna")
	if err != nil {
		return err
	}

	const pageSize = 2000
	startIndex := 0
	if state.Cursor != "" {
		if idx, e := strconv.Atoi(state.Cursor); e == nil && idx > 0 {
			startIndex = idx
		}
	}

	upserted := 0
	for {
		if ctx.Err() != nil {
			break // 런타임 상한/취소: 커서는 아래에서 보존된 채로 종료
		}
		resp, ferr := client.FetchBySource(ctx, startIndex, pageSize, kisaCNASource)
		if ferr != nil {
			var rl *RateLimited
			if errors.As(ferr, &rl) || ctx.Err() != nil {
				// 할당량/취소: 지금까지의 커서를 저장하고 다음 실행에서 재개.
				break
			}
			state.LastError = ferr.Error()
			state.Cursor = strconv.Itoa(startIndex)
			_ = st.SaveSyncState(ctx, state)
			return ferr
		}
		for _, w := range resp.Vulnerabilities {
			c, ok := ToCVE(w)
			if !ok {
				continue
			}
			if c.CNA == "" {
				c.CNA = kisaCNASource // 방어적: 필터로 받았으므로 KISA로 태깅 보장
			}
			if e := st.UpsertCVE(ctx, c); e != nil {
				log.Printf("[vulnintel] knvd_cna upsert %s: %v", c.ID, e)
				continue
			}
			upserted++
		}

		startIndex += pageSize
		state.Cursor = strconv.Itoa(startIndex)
		state.TotalSynced += int64(len(resp.Vulnerabilities))
		state.LastError = ""
		if e := st.SaveSyncState(ctx, state); e != nil {
			return e
		}
		if startIndex >= resp.TotalResults || len(resp.Vulnerabilities) == 0 {
			state.Cursor = "" // 전량 완료: 다음 실행은 처음부터 변경분 확인
			break
		}
		if cfg.PageDelay > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(cfg.PageDelay):
			}
		}
	}

	state.LastSyncAt = nowPtr()
	state.Enabled = true
	if e := st.SaveSyncState(ctx, state); e != nil {
		return e
	}
	log.Printf("[vulnintel] knvd_cna synced: %d KISA-issued CVEs this run", upserted)
	return nil
}
