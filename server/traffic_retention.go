package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/traffic"
)

const (
	settingTrafficRetentionDays = "traffic_retention_days"
	settingStorageLedgerKeep    = "storage_ledger_keep_days"
	defaultTrafficRetentionDays = 0
	maxTrafficRetentionDays     = 3650

	settingTrafficEvidenceHours = "traffic_evidence_window_hours"
	defaultTrafficEvidenceHours = 24
	maxTrafficEvidenceHours     = 8760

	settingTrafficEvidenceMaxGB = "traffic_evidence_max_gb"
	defaultTrafficEvidenceMaxGB = 2
	maxTrafficEvidenceMaxGB     = 4096

	settingStorageLLMKeepDays = "storage_llm_keep_days"
	defaultStorageLLMKeepDays = 0
	maxStorageLLMKeepDays     = 3650

	settingStorageLLMMaxRows = "storage_llm_max_rows"
	defaultStorageLLMMaxRows = 0
	maxStorageLLMMaxRows     = 10000000

	retentionBatchSize  = 1000
	retentionRunEvery   = 6 * time.Hour
	retentionFirstDelay = 10 * time.Minute
)

type trafficRetentionStatus struct {
	Mode           string `json:"mode"`
	Days           int    `json:"days"`
	EvidenceHours  int    `json:"traffic_evidence_window_hours"`
	EvidenceMaxGB  int    `json:"traffic_evidence_max_gb"`
	LLMKeepDays    int    `json:"storage_llm_keep_days"`
	LLMMaxRows     int    `json:"storage_llm_max_rows"`
	Enabled        bool   `json:"enabled"`
	Cutoff         int64  `json:"cutoff"`
	Total          int    `json:"total"`
	Candidates     int64  `json:"candidates"`
	Protected      int64  `json:"protected"`
	Deletable      int64  `json:"deletable"`
	EvidencePinned int64  `json:"evidence_pinned"`
}

func (s *Server) settingInt(key string, def, lo, hi int) int {
	if s == nil || s.m == nil || s.m.pg == nil {
		return def
	}
	raw, ok, err := s.m.pg.GetSetting(key)
	if err != nil || !ok {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < lo || n > hi {
		return def
	}
	return n
}

func (s *Server) trafficRetentionDays() int {
	return s.settingInt(settingTrafficRetentionDays, defaultTrafficRetentionDays, 0, maxTrafficRetentionDays)
}

// ledgerKeepDays는 원장 세 테이블(llm_usage/activity/tool_usage)의 보존 일수를 반환
// （엔지니어링 검토 1차 A2, 내부판 v0.12.78 장점). 기본 14일 — 장기 실행 인스턴스에서 세 테이블이
// 무한 누적(내부판 실측 24h 50만 호출이면 50만 행, DB 22GB의 주 원인 중 하나).
// 0=끔. activity는 usage/thinking 행과 「종료 상태이며 기한 초과」 작업의 이력만 회수하고
// 실행 중/최근 작업의 세션 재생은 온전히 유지.
func (s *Server) ledgerKeepDays() int {
	return s.settingInt(settingStorageLedgerKeep, 14, 0, 3650)
}

func (s *Server) trafficEvidenceHours() int {
	return s.settingInt(settingTrafficEvidenceHours, defaultTrafficEvidenceHours, 0, maxTrafficEvidenceHours)
}

func (s *Server) trafficEvidenceMaxGB() int {
	return s.settingInt(settingTrafficEvidenceMaxGB, defaultTrafficEvidenceMaxGB, 0, maxTrafficEvidenceMaxGB)
}

func (s *Server) llmKeepDays() int {
	return s.settingInt(settingStorageLLMKeepDays, defaultStorageLLMKeepDays, 0, maxStorageLLMKeepDays)
}

func (s *Server) llmMaxRows() int {
	return s.settingInt(settingStorageLLMMaxRows, defaultStorageLLMMaxRows, 0, maxStorageLLMMaxRows)
}

func trafficRetentionCutoff(days int, now time.Time) time.Time {
	if days <= 0 {
		return time.Time{}
	}
	return now.Add(-time.Duration(days) * 24 * time.Hour)
}

// trafficRetentionStatusLocked computes a dry-run view. The caller holds
// trafficRetentionMu (or is the HTTP handler, which takes it).
func (s *Server) trafficRetentionStatusLocked() (trafficRetentionStatus, error) {
	st := trafficRetentionStatus{
		Mode:          s.m.TrafficMode(),
		Days:          s.trafficRetentionDays(),
		EvidenceHours: s.trafficEvidenceHours(),
		EvidenceMaxGB: s.trafficEvidenceMaxGB(),
		LLMKeepDays:   s.llmKeepDays(),
		LLMMaxRows:    s.llmMaxRows(),
	}
	if st.Mode == "evidence" {
		st.Enabled = st.EvidenceHours > 0 || st.EvidenceMaxGB > 0
	} else {
		st.Enabled = st.Days > 0
	}
	tr := s.m.Traffic()
	if tr == nil {
		return st, nil
	}
	total, _ := tr.Count()
	st.Total = total
	if !st.Enabled {
		return st, nil
	}
	if st.Mode == "evidence" {
		if st.EvidenceHours > 0 {
			cutoff := time.Now().Add(-time.Duration(st.EvidenceHours) * time.Hour).Unix()
			st.Cutoff = cutoff
			n, err := tr.PreviewUnpinnedBefore(cutoff)
			if err != nil {
				return st, err
			}
			st.Candidates, st.Deletable = n, n
		}
		if pinned, err := s.m.pg.ProtectedTrafficIDs(context.Background()); err == nil {
			st.EvidencePinned = int64(len(pinned))
			st.Protected = int64(len(pinned))
		}
		return st, nil
	}
	cutoff := trafficRetentionCutoff(st.Days, time.Now())
	st.Cutoff = cutoff.Unix()
	protected, err := s.m.pg.ProtectedTrafficIDs(context.Background())
	if err != nil {
		return st, fmt.Errorf("트래픽 보호 집합 읽기 실패: %w", err)
	}
	preview, err := tr.RetentionPreview(cutoff, protected)
	if err != nil {
		return st, err
	}
	st.Candidates, st.Protected, st.Deletable = preview.Candidates, preview.Protected, preview.Deletable
	return st, nil
}

func (s *Server) getTrafficRetention(w http.ResponseWriter, r *http.Request) {
	if s.m.Traffic() == nil {
		writeErr(w, 404, "트래픽 저장소가 초기화되지 않았습니다")
		return
	}
	s.trafficRetentionMu.Lock()
	defer s.trafficRetentionMu.Unlock()
	st, err := s.trafficRetentionStatusLocked()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, st)
}

func (s *Server) runTrafficRetentionHandler(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DryRun *bool `json:"dry_run"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, 400, "요청 형식 오류")
			return
		}
	}
	// 기본은 여전히 dry-run: 진짜 삭제는 UI/호출 측이 명시적으로 선택해야 함.
	dryRun := true
	if req.DryRun != nil {
		dryRun = *req.DryRun
	}
	s.trafficRetentionMu.Lock()
	defer s.trafficRetentionMu.Unlock()
	res, err := s.runTrafficRetentionLocked(context.Background(), dryRun)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, res)
}

type trafficRetentionRunResult struct {
	DryRun        bool   `json:"dry_run"`
	Mode          string `json:"mode"`
	Days          int    `json:"days"`
	EvidenceHours int    `json:"traffic_evidence_window_hours,omitempty"`
	Cutoff        int64  `json:"cutoff"`
	Candidates    int64  `json:"candidates"`
	Protected     int64  `json:"protected"`
	Deletable     int64  `json:"deletable"`
	Deleted       int64  `json:"deleted,omitempty"`
	LegacyDirs    int64  `json:"legacy_dirs,omitempty"`
	BlobReclaimed bool   `json:"blob_reclaimed,omitempty"`
	Capacity      bool   `json:"capacity,omitempty"`
}

func (s *Server) runTrafficRetentionLocked(ctx context.Context, dryRun bool) (trafficRetentionRunResult, error) {
	var out trafficRetentionRunResult
	out.DryRun = dryRun
	out.Mode = s.m.TrafficMode()
	if out.Mode == "off" {
		return out, fmt.Errorf("트래픽 캡처가 꺼짐(traffic_mode=off), 보존 정책 대상이 없습니다")
	}
	tr := s.m.Traffic()
	if tr == nil {
		return out, fmt.Errorf("트래픽 저장소가 초기화되지 않았습니다")
	}
	if out.Mode == "evidence" {
		return s.runEvidenceRetentionLocked(ctx, tr, dryRun)
	}
	out.Days = s.trafficRetentionDays()
	if out.Days <= 0 {
		return out, fmt.Errorf("트래픽 보존 정책이 켜져 있지 않음(traffic_retention_days=0)")
	}
	cutoff := trafficRetentionCutoff(out.Days, time.Now())
	out.Cutoff = cutoff.Unix()
	protected, err := s.m.pg.ProtectedTrafficIDs(ctx)
	if err != nil {
		// Fail closed: a failed protection query must never become "empty set".
		return out, fmt.Errorf("트래픽 보호 집합 읽기 실패, 정리 중단: %w", err)
	}
	if dryRun {
		st, err := tr.RetentionPreview(cutoff, protected)
		if err != nil {
			return out, err
		}
		out.Candidates, out.Protected, out.Deletable = st.Candidates, st.Protected, st.Deletable
		return out, nil
	}
	res, err := tr.DeleteUnreferencedBefore(cutoff, protected)
	if err != nil {
		return out, err
	}
	out.Candidates = res.Deleted + res.Protected
	out.Protected = res.Protected
	out.Deletable = res.Deleted
	out.Deleted = res.Deleted
	out.LegacyDirs = res.LegacyDirs
	out.BlobReclaimed = res.BlobReclaimed
	return out, nil
}

// runEvidenceRetentionLocked prunes only traffic that no finding pinned. Pins
// are backfilled from PostgreSQL first; any failure aborts the pass, because
// "could not read the protection set" must never mean "nothing is protected".
func (s *Server) runEvidenceRetentionLocked(ctx context.Context, tr *traffic.Traffic, dryRun bool) (trafficRetentionRunResult, error) {
	out := trafficRetentionRunResult{DryRun: dryRun, Mode: "evidence"}
	hours := s.trafficEvidenceHours()
	maxGB := s.trafficEvidenceMaxGB()
	if hours <= 0 && maxGB <= 0 {
		return out, fmt.Errorf("증거 모드 보존이 설정되지 않음(traffic_evidence_window_hours / traffic_evidence_max_gb가 모두 0)")
	}
	protected, err := s.m.pg.ProtectedTrafficIDs(ctx)
	if err != nil {
		return out, fmt.Errorf("트래픽 보호 집합 읽기 실패, 정리 중단: %w", err)
	}
	ids := make([]string, 0, len(protected))
	for id := range protected {
		ids = append(ids, id)
	}
	if err := tr.PinEvidence(ids); err != nil {
		return out, fmt.Errorf("증거 트래픽 표시 쓰기 실패, 정리 중단: %w", err)
	}
	if hours > 0 {
		cutoff := time.Now().Add(-time.Duration(hours) * time.Hour).Unix()
		out.Cutoff = cutoff
		out.EvidenceHours = hours
		if dryRun {
			n, err := tr.PreviewUnpinnedBefore(cutoff)
			if err != nil {
				return out, err
			}
			out.Candidates, out.Deletable = n, n
		} else {
			n, err := tr.PruneUnpinnedBefore(cutoff)
			if err != nil {
				return out, err
			}
			out.Candidates, out.Deletable, out.Deleted = n, n, n
		}
	}
	if maxGB > 0 {
		max := int64(maxGB) << 30
		st, err := tr.Stats()
		if err != nil {
			return out, err
		}
		if st.IndexBytes+st.BlobBytes > max {
			out.Capacity = true
			if !dryRun {
				n, err := tr.PruneUnpinnedToSize(max)
				if err != nil {
					return out, err
				}
				out.Deleted += n
				out.Deletable += n
			}
		}
	}
	if !dryRun {
		out.Protected = int64(len(protected))
	}
	return out, nil
}

type llmRetentionRunResult struct {
	DryRun    bool  `json:"dry_run"`
	KeepDays  int   `json:"keep_days"`
	MaxRows   int   `json:"max_rows"`
	Expired   int64 `json:"expired"`
	Trimmed   int64 `json:"trimmed"`
	Deleted   int64 `json:"deleted"`
	Remaining int64 `json:"remaining"`
}

// runLLMRetentionLocked applies storage_llm_keep_days and storage_llm_max_rows.
// Both default to 0 (disabled), so an upgraded instance never deletes audit rows
// until the operator opts in.
func (s *Server) runLLMRetentionLocked(ctx context.Context, dryRun bool) (llmRetentionRunResult, error) {
	out := llmRetentionRunResult{DryRun: dryRun, KeepDays: s.llmKeepDays(), MaxRows: s.llmMaxRows()}
	if s.m == nil || s.m.pg == nil {
		return out, fmt.Errorf("데이터베이스가 준비되지 않았습니다")
	}
	if !dryRun && out.KeepDays <= 0 && out.MaxRows <= 0 {
		return out, nil
	}
	if out.KeepDays > 0 {
		cutoff := time.Now().Add(-time.Duration(out.KeepDays) * 24 * time.Hour)
		if dryRun {
			if err := s.m.pg.QueryRowContext(ctx, `SELECT count(*) FROM llm_records WHERE ts < $1`, cutoff).Scan(&out.Expired); err != nil {
				return out, err
			}
		} else {
			for {
				n, err := s.m.pg.PruneLLMRecordsBefore(ctx, cutoff, retentionBatchSize)
				if err != nil {
					return out, err
				}
				out.Deleted += n
				if n < retentionBatchSize {
					break
				}
				if err := ctx.Err(); err != nil {
					return out, err
				}
			}
		}
	}
	if out.MaxRows > 0 {
		if dryRun {
			var n int64
			if err := s.m.pg.QueryRowContext(ctx, `SELECT count(*) FROM llm_records`).Scan(&n); err != nil {
				return out, err
			}
			if n > int64(out.MaxRows) {
				out.Trimmed = n - int64(out.MaxRows)
			}
		} else {
			n, err := s.m.pg.TrimLLMRecordsToMaxRows(ctx, int64(out.MaxRows), retentionBatchSize)
			if err != nil {
				return out, err
			}
			out.Trimmed = n
			out.Deleted += n
		}
	}
	if err := s.m.pg.QueryRowContext(ctx, `SELECT count(*) FROM llm_records`).Scan(&out.Remaining); err != nil {
		return out, err
	}
	return out, nil
}

// startTrafficRetentionWorker runs the configured TTL in the background. It
// deliberately waits before the first pass: a freshly upgraded instance should
// not start deleting old traffic before the operator has seen the setting.
func (s *Server) startTrafficRetentionWorker() {
	if s == nil || s.ctx == nil {
		return
	}
	s.goBackground(func() {
		timer := time.NewTimer(retentionFirstDelay)
		defer timer.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-timer.C:
				s.runScheduledRetention(s.ctx)
				timer.Reset(retentionRunEvery)
			}
		}
	})
}

// runScheduledRetention runs traffic/LLM retention and the orphan patrol. The
// traffic pass keeps its mutex so a manual pass and the timer cannot delete
// concurrently. Failures are logged, never fatal: retention is disk hygiene.
func (s *Server) runScheduledRetention(ctx context.Context) {
	if s == nil || s.m == nil || s.m.pg == nil {
		return
	}
	configured := false
	switch s.m.TrafficMode() {
	case "evidence":
		configured = s.trafficEvidenceHours() > 0 || s.trafficEvidenceMaxGB() > 0
	case "full":
		configured = s.trafficRetentionDays() > 0
	}
	if s.m.traffic != nil && configured {
		s.trafficRetentionMu.Lock()
		if _, err := s.runTrafficRetentionLocked(ctx, false); err != nil {
			log.Printf("[traffic-retention] 자동 정리 실패: %v", err)
		}
		s.trafficRetentionMu.Unlock()
	}
	if res, err := s.runLLMRetentionLocked(ctx, false); err != nil {
		log.Printf("[llm-retention] 자동 정리 실패: %v", err)
	} else if res.Deleted > 0 {
		log.Printf("[llm-retention] LLM 감사 %d건 정리됨(%d일 / %d행 보존)", res.Deleted, res.KeepDays, res.MaxRows)
	}

	// 원장 세 테이블은 storage_ledger_keep_days로 회수(1차 A2). activity는
	// usage/thinking 행과 「종료 상태이며 기한 초과」 작업 이력만 건드림. llm_usage/tool_usage는 순수
	// 계량 원장이라 시간으로 통째 회수.
	if s.m != nil && s.m.pg != nil {
		if keep := s.ledgerKeepDays(); keep > 0 {
			cutoff := time.Now().Add(-time.Duration(keep) * 24 * time.Hour)
			var total int64
			for _, step := range []struct {
				name string
				del  func(context.Context, time.Time, int) (int64, error)
			}{
				{"llm_usage", s.m.pg.DeleteLLMUsageBefore},
				{"activity(usage/thinking)", s.m.pg.DeleteActivityNoiseBefore},
				{"activity(종료 상태 작업 이력)", s.m.pg.DeleteTerminalTaskActivityBefore},
				{"tool_usage", s.m.pg.DeleteToolUsageBefore},
			} {
				n, err := step.del(ctx, cutoff, 1000)
				if err != nil {
					log.Printf("[ledger-retention] %s 회수 실패: %v", step.name, err)
					continue
				}
				total += n
			}
			if total > 0 {
				log.Printf("[ledger-retention] 원장 %d행 회수 완료(storage_ledger_keep_days=%d일)", total, keep)
			}
		}
	}
	if _, err := s.pruneOrphanStorage(ctx, false); err != nil {
		log.Printf("[storage-patrol] 고아 정리 실패: %v", err)
	}
}
