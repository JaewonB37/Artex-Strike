package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/resource"
)

// 자원 자동 조절: 용량 탐지, 계획 유도, 설정 읽기/쓰기.
//
// 공개판의 기본값은 내부판과 다름: auto_tune 기본 false. 안 켜면 worker를 안 바꾸고
// 백그라운드 작업을 제한하지 않으며 스캔을 축소하지 않고 Go 런타임을 안 건드려 업그레이드 전후 동작이 같다.
// 사용자가 명시적으로 켜거나 설정 페이지에서 수동 덮어쓰기를 해야 계획이 적용.
const (
	settingResourceAutoTune  = "resource_auto_tune"
	settingResourceMode      = "resource_mode"
	settingResourceHigh      = "resource_threshold_high"
	settingResourceCritical  = "resource_threshold_critical"
	settingResourceAutoPause = "resource_auto_pause_scans"
	settingResourceManual    = "resource_manual"

	defaultResourceHigh     = 85
	defaultResourceCritical = 95
)

type resourceSettings struct {
	AutoTune  bool            `json:"auto_tune"`
	Mode      string          `json:"mode"`
	High      int             `json:"threshold_high"`
	Critical  int             `json:"threshold_critical"`
	AutoPause bool            `json:"auto_pause_scans"`
	Manual    resource.Manual `json:"manual"`
}

func (s *Server) loadResourceSettings() resourceSettings {
	rs := resourceSettings{
		AutoTune: false, Mode: "auto", High: defaultResourceHigh,
		Critical: defaultResourceCritical, AutoPause: true,
	}
	if s == nil || s.m == nil || s.m.pg == nil {
		return rs
	}
	pg := s.m.pg
	rs.AutoTune = pg.GetBool(settingResourceAutoTune, false)
	rs.AutoPause = pg.GetBool(settingResourceAutoPause, true)
	if v, ok, err := pg.GetSetting(settingResourceMode); err == nil && ok && strings.TrimSpace(v) != "" {
		mode := strings.TrimSpace(v)
		if mode == "auto" || mode == "manual" {
			rs.Mode = mode
		}
	}
	if n, ok := settingIntFromPG(pg, settingResourceHigh); ok {
		rs.High = clampInt(n, 50, 95)
	}
	if n, ok := settingIntFromPG(pg, settingResourceCritical); ok {
		rs.Critical = clampInt(n, 60, 99)
	}
	if rs.Critical <= rs.High {
		rs.Critical = rs.High + 5
		if rs.Critical > 99 {
			rs.Critical = 99
			rs.High = 94
		}
	}
	if raw, ok, err := pg.GetSetting(settingResourceManual); err == nil && ok {
		rs.Manual = resource.ParseManual(raw)
	}
	return rs
}

// settingIntFromPG는 정수 설정을 읽음. 없거나 불법이면 ok=false.
func settingIntFromPG(pg *db.DB, key string) (int, bool) {
	raw, ok, err := pg.GetSetting(key)
	if err != nil || !ok {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, false
	}
	return n, true
}

// applyResourcePlan은 다시 탐지해 계획을 런타임에 적용(Go 힙/P 수, worker, 작업 게이트).
func (s *Server) applyResourcePlan() (resource.Capacity, resource.Plan, resourceSettings) {
	rs := s.loadResourceSettings()
	dataDir := ""
	if s != nil && s.m != nil {
		dataDir = s.m.dir
	}
	c := resource.Detect(dataDir)
	mode := "auto"
	if !rs.AutoTune || rs.Mode == "manual" {
		mode = "manual"
	}
	p := resource.Replan(c, rs.Manual, mode)
	s.applyGoRuntime(p)
	if p.Enabled {
		log.Printf("[resource] 계획 적용 mode=%s workers=%d max_jobs=%d job_max_per_task=%d scanner_scale=%.2f gomemlimit=%dMB gomaxprocs=%d",
			p.Mode, p.Workers, p.MaxJobs, p.JobMaxPerTask, p.ScannerScale, p.GoMemLimitMB, p.GOMAXPROCS)
	} else {
		log.Printf("[resource] 자동 튜닝 미활성화(용량 탐지됨: CPU=%.2f 메모리=%dMB 컨테이너=%v); worker/작업/스캔/Go 런타임을 변경하지 않음",
			c.CPUCores, c.MemTotal>>20, c.InContainer)
	}
	if len(c.Warnings) > 0 {
		log.Printf("[resource] 탐지 강등: %s", strings.Join(c.Warnings, "；"))
	}
	return c, p, rs
}

// captureBaseRuntime은 프로세스 시작 때의 Go 런타임 인자를 기록. 자원 자동 조절을 끄면 이 두
// 값을 복원하며 「기본값 = 무제한/NumCPU」로 가정하지 않는다 — 사용자가 GOMEMLIMIT을 명시했을 수 있고
// Go 1.25+는 cgroup 할당량대로 GOMAXPROCS를 이미 계산했을 수 있음.
func (s *Server) captureBaseRuntime() {
	s.baseGOMAXPROCS = runtime.GOMAXPROCS(0)
	s.baseMemLimit = debug.SetMemoryLimit(-1)
}

// applyGoRuntime은 계획이 적용될 때만 Go 힙 상한과 P 수를 설정. 끄면 프로세스 시작 값을 복원.
func (s *Server) applyGoRuntime(p resource.Plan) {
	if p.Enabled {
		if p.GoMemLimitMB > 0 {
			debug.SetMemoryLimit(int64(p.GoMemLimitMB) << 20)
		}
		if p.GOMAXPROCS > 0 {
			runtime.GOMAXPROCS(p.GOMAXPROCS)
		}
		return
	}
	baseMem := int64(math.MaxInt64)
	baseProcs := runtime.NumCPU()
	if s != nil {
		if s.baseMemLimit > 0 {
			baseMem = s.baseMemLimit
		}
		if s.baseGOMAXPROCS > 0 {
			baseProcs = s.baseGOMAXPROCS
		}
	}
	debug.SetMemoryLimit(baseMem)
	runtime.GOMAXPROCS(baseProcs)
}

func (s *Server) resourceStatus() map[string]any {
	c, p, ok := resource.Snapshot()
	rs := s.loadResourceSettings()
	effective := map[string]any{
		"job_gate":      resource.JobGateEnabled(),
		"scanner_scale": resource.ScannerScaleNow(),
		"gomaxprocs":    runtime.GOMAXPROCS(0),
		"gomemlimit_mb": debug.SetMemoryLimit(-1) >> 20,
	}
	if s != nil && s.m != nil {
		effective["workers"] = s.m.Workers()
		on, limit := s.m.ConcurrencyLimit()
		effective["task_concurrency_enabled"] = on
		effective["task_concurrency_limit"] = limit
	}
	return map[string]any{
		"capacity":    c,
		"plan":        p,
		"initialized": ok,
		"settings":    rs,
		"effective":   effective,
		"usage": map[string]any{
			"mem_current": c.MemCurrent,
			"mem_total":   c.MemTotal,
			"load1":       c.Load1,
			"cgroup_v2":   c.CgroupV2,
			"container":   c.InContainer,
		},
		"generated_at": time.Now(),
	}
}

func (s *Server) resourceGet(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.m == nil || s.m.pg == nil {
		writeErr(w, http.StatusServiceUnavailable, "데이터베이스가 준비되지 않았습니다")
		return
	}
	// GET 때 가벼운 새로고침(메모리/부하는 변함), 계획은 재구축 안 함.
	c := resource.Detect(s.m.dir)
	resource.SetCapacity(c)
	writeJSON(w, http.StatusOK, s.resourceStatus())
}

func (s *Server) resourceRetune(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.m == nil || s.m.pg == nil {
		writeErr(w, http.StatusServiceUnavailable, "데이터베이스가 준비되지 않았습니다")
		return
	}
	s.applyResourcePlan()
	writeJSON(w, http.StatusOK, s.resourceStatus())
}

func (s *Server) resourcePut(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.m == nil || s.m.pg == nil {
		writeErr(w, http.StatusServiceUnavailable, "데이터베이스가 준비되지 않았습니다")
		return
	}
	var body struct {
		AutoTune  *bool            `json:"auto_tune"`
		Mode      *string          `json:"mode"`
		High      *int             `json:"threshold_high"`
		Critical  *int             `json:"threshold_critical"`
		AutoPause *bool            `json:"auto_pause_scans"`
		Manual    *resource.Manual `json:"manual"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "요청 본문이 올바른 JSON이 아닙니다: "+err.Error())
		return
	}
	// 먼저 전체를 검증하고 저장: 일부 필드가 불법일 때 「auto_tune은 바뀌고 manual은 안 바뀐」
	// 반쪽 상태를 남기면 안 됨.
	mode := ""
	if body.Mode != nil {
		mode = strings.TrimSpace(*body.Mode)
		if mode != "auto" && mode != "manual" {
			writeErr(w, http.StatusBadRequest, "mode는 auto 또는 manual만 가능합니다")
			return
		}
	}
	high, critical := 0, 0
	thresholdsChanged := body.High != nil || body.Critical != nil
	if thresholdsChanged {
		rs := s.loadResourceSettings()
		high, critical = rs.High, rs.Critical
		if body.High != nil {
			high = *body.High
		}
		if body.Critical != nil {
			critical = *body.Critical
		}
		if high < 50 || high > 95 {
			writeErr(w, http.StatusBadRequest, "스로틀링 임계값 threshold_high는 50–95 사이여야 합니다")
			return
		}
		if critical < 60 || critical > 99 {
			writeErr(w, http.StatusBadRequest, "일시 중지 임계값 threshold_critical은 60–99 사이여야 합니다")
			return
		}
		if critical <= high {
			writeErr(w, http.StatusBadRequest, "일시 중지 임계값은 스로틀링 임계값보다 커야 합니다(critical > high)")
			return
		}
	}
	if body.Manual != nil {
		if err := validateResourceManual(*body.Manual); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	pg := s.m.pg
	if body.AutoTune != nil {
		if err := pg.SetBool(settingResourceAutoTune, *body.AutoTune); err != nil {
			writeInternalError(w, "api", err)
			return
		}
	}
	if body.AutoPause != nil {
		if err := pg.SetBool(settingResourceAutoPause, *body.AutoPause); err != nil {
			writeInternalError(w, "api", err)
			return
		}
	}
	if mode != "" {
		if err := pg.SetSetting(settingResourceMode, mode); err != nil {
			writeInternalError(w, "api", err)
			return
		}
	}
	if thresholdsChanged {
		if err := pg.SetSetting(settingResourceHigh, strconv.Itoa(high)); err != nil {
			writeInternalError(w, "api", err)
			return
		}
		if err := pg.SetSetting(settingResourceCritical, strconv.Itoa(critical)); err != nil {
			writeInternalError(w, "api", err)
			return
		}
	}
	if body.Manual != nil {
		raw, err := json.Marshal(body.Manual)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "manual 파라미터 형식 오류")
			return
		}
		if err := pg.SetSetting(settingResourceManual, string(raw)); err != nil {
			writeInternalError(w, "api", err)
			return
		}
		// worker 덮어쓰기는 일반 설정에도 함께 기록: 옛 DB에는 명시적 workers가 흔해 계획만 바꾸고 이것을 안 바꾸면
		// 「적용 안 된」 것처럼 보인다. 사용자가 덮어쓰기를 명시 입력할 때만이며 자동 고쳐쓰기가 아님.
		if body.Manual.Workers != nil {
			if err := s.m.SetWorkers(*body.Manual.Workers); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
		}
	}
	s.applyResourcePlan()
	writeJSON(w, http.StatusOK, s.resourceStatus())
}

// validateResourceManual은 수동 덮어쓰기의 범위를 명시 검증. 비움(필드 생략)은 자동 계획을 따름이며
// 명시적 0/음수는 「덮어쓰기 취소」가 아니라 불법으로 봐 프런트엔드의 실수 비우기를 방지.
func validateResourceManual(m resource.Manual) error {
	check := func(name string, v *int, lo, hi int) error {
		if v == nil {
			return nil
		}
		if *v < lo || *v > hi {
			return fmt.Errorf("%s은(는) %d–%d 사이여야 합니다(비우면 자동 계획을 따름)", name, lo, hi)
		}
		return nil
	}
	if err := check("workers", m.Workers, 1, 64); err != nil {
		return err
	}
	if err := check("max_jobs", m.MaxJobs, 1, 128); err != nil {
		return err
	}
	if err := check("job_max_per_task", m.JobMaxPerTask, 1, 32); err != nil {
		return err
	}
	if err := check("job_memory_mb", m.JobMemoryMB, 128, 128*1024); err != nil {
		return err
	}
	if err := check("job_cpu_percent", m.JobCPUPercent, 10, 6400); err != nil {
		return err
	}
	if m.ScannerScale != nil && (*m.ScannerScale < 0.1 || *m.ScannerScale > 1) {
		return errors.New("scanner_scale은 0.1–1 사이여야 합니다(1=스케일링 안 함)")
	}
	if err := check("gomemlimit_mb", m.GoMemLimitMB, 256, 256*1024); err != nil {
		return err
	}
	if err := check("gomaxprocs", m.GOMAXPROCS, 1, 256); err != nil {
		return err
	}
	if err := check("cracker_workload", m.CrackerWorkload, 1, 3); err != nil {
		return err
	}
	if err := check("cracker_runtime_s", m.CrackerRuntimeS, 60, 24*3600); err != nil {
		return err
	}
	return nil
}

// resourceLoop는 시간마다 다시 계산: 컨테이너/VM 확장, systemd 제한 조정 후 서비스 재시작 불필요.
// 계획만 다시 계산하고 시스템 설정은 안 씀. 실패해도 주 흐름에 영향 없음.
func (s *Server) resourceLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.applyResourcePlan()
		}
	}
}
