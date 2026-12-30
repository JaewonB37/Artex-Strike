package vulnintel

// EPSS(FIRST Exploit Prediction Scoring System) 일일 점수 동기화.
//
// 데이터 형태(공식 일일 CSV, 현재 .csv.gz로 배포):
//
//	#model_version:v2025.03.14,score_date:2026-11-23T00:00:00Z
//	cve,epss,percentile
//	CVE-2021-44228,0.99999,1.00000
//
// 메타데이터만 함: EPSS는 「향후 30일 내 악용될 확률」이며 어떤 악용 코드도 없음. 동기화는 이미
// 있는 CVE만 갱신 — CPE 없는 stub 행은 search_vulns에 가치가 없어 30만 건을 억지로 넣으면
// 테이블만 부풂. 동기화 실패/점수 누락은 NVD/KEV 주 흐름에 영향 없음(독립 예산, sync.go 참조).

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// defaultEPSSURL은 FIRST 공식 일일 점수 주소(gz 형태, 약 2.8MB).
const defaultEPSSURL = "https://epss.empiricalsecurity.com/epss_scores-current.csv.gz"

// EPSSScore는 CSV의 점수 한 줄.
type EPSSScore struct {
	CVE        string
	Score      float64
	Percentile float64
	Date       time.Time
}

// ParseEPSS는 공식 CSV를 해석(gzip magic과 # 주석 줄 호환). date는 주석의
// score_date에서 뽑으며 없으면 영값(DB 쓰기 때 기존 epss_date 유지).
func ParseEPSS(r io.Reader) ([]EPSSScore, error) {
	// 운영 경로의 호출 측은 이미 압축 해제(syncEPSS가 gzip.Reader를 직접 줌). 테스트/수동 디버그는
	// 원본 *os.File을 넘길 수 있어 여기서 magic 표식으로 대비 해제, gzip 바이너리를 CSV로 읽지 않게.
	if f, ok := r.(*os.File); ok {
		var magic [2]byte
		if _, err := io.ReadFull(f, magic[:]); err == nil {
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return nil, err
			}
			if magic[0] == 0x1f && magic[1] == 0x8b {
				gz, err := gzip.NewReader(f)
				if err != nil {
					return nil, err
				}
				defer gz.Close()
				r = gz
			}
		}
	}
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	var out []EPSSScore
	var scoreDate time.Time
	headerSeen := false
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("EPSS CSV 파싱: %w", err)
		}
		if len(rec) == 0 {
			continue
		}
		first := strings.TrimSpace(rec[0])
		if strings.HasPrefix(first, "#") {
			// 주석 줄의 쉼표는 CSV가 여러 열로 쪼개므로 다시 합친 뒤 key:value로 해석.
			if d := epssDateFromComment(strings.Join(rec, ",")); !d.IsZero() {
				scoreDate = d
			}
			continue
		}
		if !headerSeen {
			if strings.EqualFold(first, "cve") {
				headerSeen = true
				continue
			}
		}
		if len(rec) < 3 {
			continue
		}
		cve := strings.ToUpper(strings.TrimSpace(rec[0]))
		if !strings.HasPrefix(cve, "CVE-") {
			continue
		}
		score, err1 := strconv.ParseFloat(strings.TrimSpace(rec[1]), 64)
		pct, err2 := strconv.ParseFloat(strings.TrimSpace(rec[2]), 64)
		if err1 != nil || err2 != nil {
			continue
		}
		// NaN/±Inf는 ParseFloat를 통과하지만 JSON은 인코딩 못 함: 일괄 upsert가 묶음 전체
		// 실패하고 그 묶음 이후의 모든 행을 잃음(나쁜 데이터 하나가 feed 전체를 망침). 여기서 건너뜀.
		if math.IsNaN(score) || math.IsInf(score, 0) || math.IsNaN(pct) || math.IsInf(pct, 0) {
			continue
		}
		out = append(out, EPSSScore{CVE: cve, Score: score, Percentile: pct, Date: scoreDate})
	}
	return out, nil
}

func epssDateFromComment(s string) time.Time {
	for _, part := range strings.Split(strings.TrimPrefix(s, "#"), ",") {
		kv := strings.SplitN(part, ":", 2)
		if len(kv) != 2 || strings.TrimSpace(kv[0]) != "score_date" {
			continue
		}
		v := strings.TrimSpace(kv[1])
		for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
			if t, err := time.Parse(layout, v); err == nil {
				return t
			}
		}
	}
	return time.Time{}
}

// UpsertEPSS는 기존 CVE의 EPSS 필드를 묶음 갱신하고 실제 갱신 행 수를 반환.
//
// 반환 count는 「제출한 행 수」가 아니라 「실제 적중 행 수」: CSV에는 30만 건이지만 DB에는
// 동기화한 CVE 일부만 있음 — 커버리지는 이 숫자로 판단하며 부풀리면 상태 페이지가 왜곡됨.
func (s *Store) UpsertEPSS(ctx context.Context, scores []EPSSScore) (int64, error) {
	const batch = 5000
	var updated int64
	for start := 0; start < len(scores); start += batch {
		end := start + batch
		if end > len(scores) {
			end = len(scores)
		}
		n, err := s.upsertEPSSBatch(ctx, scores[start:end])
		if err != nil {
			return updated, err
		}
		updated += n
	}
	return updated, nil
}

func (s *Store) upsertEPSSBatch(ctx context.Context, scores []EPSSScore) (int64, error) {
	type row struct {
		CVE   string  `json:"cve"`
		Score float64 `json:"epss"`
		Pct   float64 `json:"pct"`
		Date  *string `json:"dt"`
	}
	rows := make([]row, 0, len(scores))
	for _, sc := range scores {
		r := row{CVE: sc.CVE, Score: sc.Score, Pct: sc.Percentile}
		if !sc.Date.IsZero() {
			d := sc.Date.UTC().Format("2006-01-02")
			r.Date = &d
		}
		rows = append(rows, r)
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return 0, err
	}
	// 문장 하나로 묶음 전체 갱신: 41만 건 EPSS를 하나씩 Exec하면 같은 수의 왕복과 WAL이 생겨
	// json_to_recordset으로 PG가 스스로 join하게 함. 빈 날짜는 기존 epss_date 유지.
	res, err := s.db.ExecContext(ctx, `UPDATE vuln_cves v
		SET epss=s.epss, epss_percentile=s.pct,
		    epss_date=COALESCE(s.dt, v.epss_date)
		FROM json_to_recordset($1::json) AS s(cve text, epss double precision, pct double precision, dt date)
		WHERE v.cve_id=s.cve`, string(raw))
	if err != nil {
		return 0, fmt.Errorf("EPSS 배치 업데이트: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// syncEPSS는 일일 CSV를 가져와 기존 CVE의 EPSS 필드를 갱신.
//
// 실패 의미: 어느 단계든 오류면 last_error를 쓰고 오류를 반환(가짜 성공 없음). 「기록을 해석해 내고
// 최소 0행까지 갱신」해야 완료 — 후자는 정상(DB가 아직 그 CVE를 동기화 안 함),
// 다만 해석 기록이 0건이면 명확히 오류를 기록해 상태 페이지가 데이터 없이 「동기화 성공」을 보이지 않게.
func syncEPSS(ctx context.Context, st *Store, cfg Config) error {
	u := strings.TrimSpace(cfg.EPSSURL)
	if u == "" {
		u = defaultEPSSURL
	}
	transport, err := newFallbackTransport(cfg.ProxyURL)
	if err != nil {
		_ = st.recordError(ctx, "epss", err)
		return err
	}
	client := &http.Client{Timeout: 3 * time.Minute, Transport: transport}
	var resp *http.Response
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(attempt*2) * time.Second
			select {
			case <-ctx.Done():
				_ = st.recordError(ctx, "epss", ctx.Err())
				return ctx.Err()
			case <-time.After(backoff):
			}
		}
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if rerr != nil {
			_ = st.recordError(ctx, "epss", rerr)
			return rerr
		}
		req.Header.Set("Accept", "application/gzip,text/csv,*/*")
		resp, err = client.Do(req)
		if err == nil || ctx.Err() != nil {
			break
		}
		log.Printf("[vulnintel] epss fetch attempt %d/3 failed: %v", attempt+1, err)
	}
	if err != nil {
		_ = st.recordError(ctx, "epss", err)
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("epss status %d", resp.StatusCode)
		_ = st.recordError(ctx, "epss", err)
		return err
	}
	body, err := maybeGunzip(resp.Body)
	if err != nil {
		_ = st.recordError(ctx, "epss", err)
		return fmt.Errorf("epss gzip: %w", err)
	}
	scores, err := ParseEPSS(body)
	if err != nil {
		_ = st.recordError(ctx, "epss", err)
		return err
	}
	updated, err := st.UpsertEPSS(ctx, scores)
	state, stateErr := st.GetSyncState(ctx, "epss")
	if stateErr != nil {
		return stateErr
	}
	state.LastSyncAt = nowPtr()
	state.TotalSynced = updated
	state.Enabled = true
	switch {
	case err != nil:
		state.LastError = err.Error()
	case len(scores) == 0:
		state.LastError = "EPSS CSV에 유효한 레코드가 없습니다"
	case ctx.Err() != nil:
		state.LastError = ctx.Err().Error()
	default:
		state.LastError = ""
	}
	if saveErr := st.SaveSyncState(ctx, state); saveErr != nil && err == nil {
		err = saveErr
	}
	log.Printf("[vulnintel] epss synced: parsed=%d updated=%d", len(scores), updated)
	return err
}

// maybeGunzip은 magic으로 응답 body가 gzip인지 판단. 공식 주소는 .gz지만 미러/프록시가
// 평문 CSV를 바로 줄 수 있음. 둘 다 받아 「주소 형식이 바뀌면 라운드 전체 실패」를 피함.
func maybeGunzip(r io.Reader) (io.Reader, error) {
	br := bufio.NewReader(r)
	magic, err := br.Peek(2)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		return gzip.NewReader(br)
	}
	return br, nil
}
