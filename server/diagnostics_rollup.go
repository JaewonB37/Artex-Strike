package server

// 진단 롤링 스냅샷 + 비정상 종료 사고 아카이브(공학 검토 3차 B3, 내부판 v0.12.80 장점).
//
// 운영 사고 복기(내부판 2026-12-24 크래시 루프)의 교훈: 프로세스가 OOM으로 강제 종료되면 현장이
// 전혀 없다 — server_logs는 DB에 쓰고(죽을 때 마지막 몇 초는 저장 안 됨) journal은 root가 있어야
// 본다. 기본 켜진 로컬 롤링 스냅샷이 「다음 사고」에 흔적을 남긴다:
//
//   1. 매분 <dataDir>/diagnostics/rollup/rollup-YYYYMMDD.jsonl에 지표 한 줄 추가
//      (goroutines, 메모리, 활성 작업 수, 정체 의도 수). 로컬 순환, 48시간 보존.
//   2. 기동 때 <dataDir>/diagnostics/run.marker 검사: 있으면 = 지난번 정상 종료를 못 마침
//      (크래시/OOM/kill) → marker와 마지막 rollup을
//      <dataDir>/diagnostics/incidents/incident-<시간>/에 아카이브(journal 조각은 root 필요,
//      권한 없으면 로컬 스냅샷만으로 강등).
//   3. 정상 종료(Server.Close)는 marker 삭제.
//
// 공개판 차이: aimd_factor/effective_cap/intent_slots 필드 없음(AIMD와 작업 간 의도 슬롯은 안 내려옴).
// stalled_intents는 3차 B2에서 이식한 StalledRunningIntents에 의존.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const (
	diagRollupInterval  = time.Minute
	diagRollupKeepHours = 48
	diagMarkerName      = "run.marker"
)

func diagRoot(dataDir string) string      { return filepath.Join(dataDir, "diagnostics") }
func diagRollupDir(dataDir string) string { return filepath.Join(diagRoot(dataDir), "rollup") }
func diagIncidentDir(dataDir string) string {
	return filepath.Join(diagRoot(dataDir), "incidents")
}
func diagMarkerPath(dataDir string) string { return filepath.Join(diagRoot(dataDir), diagMarkerName) }

// startDiagnosticsRollup은 Server.New가 시작(기본 켬).
func (s *Server) startDiagnosticsRollup(ctx context.Context) {
	if s == nil || s.dataDir == "" {
		return
	}
	go func() {
		s.diagRollupBoot()
		t := time.NewTicker(diagRollupInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.diagRollupTick()
			}
		}
	}()
}

// diagRollupBoot: 비정상 종료 감지 + 사고 아카이브 + 새 marker 작성.
func (s *Server) diagRollupBoot() {
	if err := os.MkdirAll(diagRollupDir(s.dataDir), 0o755); err != nil {
		return
	}
	_ = os.MkdirAll(diagIncidentDir(s.dataDir), 0o755)

	if b, err := os.ReadFile(diagMarkerPath(s.dataDir)); err == nil {
		// 지난번에 정상 종료 안 함 → incident 아카이브.
		dir := filepath.Join(diagIncidentDir(s.dataDir), "incident-"+time.Now().Format("20060102-150405"))
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "reason.txt"),
			[]byte("이전 실행이 정상 종료되지 않았음을 감지했습니다(run.marker 잔존): 크래시/OOM/강제 종료일 수 있습니다.\n"+
				"이전 시작 기록:\n"+string(b)), 0o644)
		// 롤링 스냅샷(최근 일부)을 함께 담아 재시작 너머의 현장을 남김.
		if files, _ := filepath.Glob(filepath.Join(diagRollupDir(s.dataDir), "rollup-*.jsonl")); len(files) > 0 {
			// 마지막 날 파일 하나만 복사(스냅샷 자체는 48h 보존).
			last := files[len(files)-1]
			if data, err := os.ReadFile(last); err == nil {
				_ = os.WriteFile(filepath.Join(dir, filepath.Base(last)), data, 0o644)
			}
		}
		log.Printf("[diagnostics] 이전 비정상 종료 감지, 현장 스냅샷 보관됨: %s", dir)
	}
	marker := fmt.Sprintf("started_at=%s\npid=%d\n", time.Now().Format(time.RFC3339), os.Getpid())
	_ = os.WriteFile(diagMarkerPath(s.dataDir), []byte(marker), 0o644)
}

// diagRollupTick은 롤링 스냅샷 한 줄을 추가하고 48h 정리.
func (s *Server) diagRollupTick() {
	if s == nil || s.dataDir == "" {
		return
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	line := map[string]any{
		"ts":         time.Now().UTC().Format(time.RFC3339),
		"goroutines": runtime.NumGoroutine(),
		"heap_alloc": ms.HeapAlloc,
		"heap_sys":   ms.HeapSys,
		"sys":        ms.Sys,
		"num_gc":     ms.NumGC,
	}
	if s.engine != nil {
		snaps := s.engine.Snapshot()
		line["tasks_active"] = len(snaps)
	}
	if s.m != nil && s.m.pg != nil {
		// 정체 의도 수(3차 B2에서 이식한 원장 추론. 2시간 창은 내부판 기준과 동일).
		if stalled, err := s.m.pg.StalledRunningIntents(time.Now().Add(-2 * time.Hour)); err == nil {
			line["stalled_intents"] = len(stalled)
		}
	}
	b, err := json.Marshal(line)
	if err != nil {
		return
	}
	dir := diagRollupDir(s.dataDir)
	_ = os.MkdirAll(dir, 0o755)
	f := filepath.Join(dir, "rollup-"+time.Now().Format("20060102")+".jsonl")
	if fh, err := os.OpenFile(f, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		_, _ = fh.Write(append(b, '\n'))
		_ = fh.Close()
	}
	// 48h 보존: mtime 기준으로 옛 파일 삭제.
	if files, err := filepath.Glob(filepath.Join(dir, "rollup-*.jsonl")); err == nil {
		cutoff := time.Now().Add(-diagRollupKeepHours * time.Hour)
		for _, p := range files {
			if fi, err := os.Stat(p); err == nil && fi.ModTime().Before(cutoff) {
				_ = os.Remove(p)
			}
		}
	}
}

// clearDiagnosticsMarker는 정상 종료 때 호출(Server.Close). 표시 삭제 = 깨끗한 종료.
func (s *Server) clearDiagnosticsMarker() {
	if s == nil || s.dataDir == "" {
		return
	}
	_ = os.Remove(diagMarkerPath(s.dataDir))
}
