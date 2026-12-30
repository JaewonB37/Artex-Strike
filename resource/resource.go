// Package resource는 호스트/컨테이너의 실제 용량을 탐지해 보수적인 자원 계획을 도출한다.
//
// 설계 제약(공개판으로 내려옴): 탐지는 항상 읽기 전용이며 실패는 해당 차원만 강등하고 조치 가능한
// 경고를 남길 뿐 기동을 막지 않는다. 계획은 설정 페이지에서 「자원 적응」을 명시적으로 켜거나 수동
// 덮어쓰기를 채운 뒤에만 효력이 있고, 안 켜면 모든 호출 측이 중립값(작업 제한 없음, 스캔 축소 없음)을
// 본다. 그래서 업그레이드 전후 공개판의 기본 동작이 완전히 같다.
package resource

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Capacity는 자원 탐지 한 번의 결과. MemTotal/MemCurrent는 컨테이너 안에서는 cgroup 한도.
// 파생 필드(MemFromCgroup/CPUFromCgroup)는 설정 페이지에서 「근거」를 설명할 때 쓴다.
type Capacity struct {
	CPUCores      float64   `json:"cpu_cores"`
	MemTotal      uint64    `json:"mem_total"`
	MemAvailable  uint64    `json:"mem_available"`
	MemCurrent    uint64    `json:"mem_current"`
	DiskTotal     uint64    `json:"disk_total"`
	DiskFree      uint64    `json:"disk_free"`
	Load1         float64   `json:"load1"`
	CgroupV2      bool      `json:"cgroup_v2"`
	InContainer   bool      `json:"in_container"`
	MemFromCgroup bool      `json:"mem_from_cgroup"`
	CPUFromCgroup bool      `json:"cpu_from_cgroup"`
	Warnings      []string  `json:"warnings,omitempty"`
	DetectedAt    time.Time `json:"detected_at"`
}

// Manual은 자동 계획에 대한 사용자 덮어쓰기(nil = 덮어쓰지 않음). 수동 덮어쓰기는 객체 전체 교체:
// PUT /api/resource에서 생략한 필드는 「자동 계획 따라가기 복원」.
type Manual struct {
	Workers         *int     `json:"workers,omitempty"`
	MaxJobs         *int     `json:"max_jobs,omitempty"`
	JobMaxPerTask   *int     `json:"job_max_per_task,omitempty"`
	JobMemoryMB     *int     `json:"job_memory_mb,omitempty"`
	JobCPUPercent   *int     `json:"job_cpu_percent,omitempty"`
	ScannerScale    *float64 `json:"scanner_scale,omitempty"`
	GoMemLimitMB    *int     `json:"gomemlimit_mb,omitempty"`
	GOMAXPROCS      *int     `json:"gomaxprocs,omitempty"`
	CrackerWorkload *int     `json:"cracker_workload,omitempty"`
	CrackerRuntimeS *int     `json:"cracker_runtime_s,omitempty"`
}

// Plan은 실행 시 곳곳에 적용되는 자원 상한.
type Plan struct {
	// Enabled는 계획이 실제로 효력이 있는지. 자동 튜닝을 안 켜고 수동 덮어쓰기도 없으면 false이며
	// 모든 게이트/축소는 중립값으로 처리(업그레이드 전과 완전히 동일).
	Enabled         bool      `json:"enabled"`
	Mode            string    `json:"mode"` // auto|manual
	Workers         int       `json:"workers"`
	TaskConcurrency int       `json:"task_concurrency"`
	MaxJobs         int       `json:"max_jobs"`
	JobMaxPerTask   int       `json:"job_max_per_task"`
	JobMemoryMB     int       `json:"job_memory_mb"`
	JobCPUPercent   int       `json:"job_cpu_percent"`
	JobRuntimeS     int       `json:"job_runtime_s"`
	ScannerScale    float64   `json:"scanner_scale"`
	GoMemLimitMB    int       `json:"gomemlimit_mb"`
	GOMAXPROCS      int       `json:"gomaxprocs"`
	CrackerWorkload int       `json:"cracker_workload"`
	CrackerRuntimeS int       `json:"cracker_runtime_s"`
	Reasons         []string  `json:"reasons,omitempty"`
	GeneratedAt     time.Time `json:"generated_at"`
}

var (
	stateMu     sync.RWMutex
	capacity    Capacity
	plan        Plan
	initialized bool
)

// Init은 프로세스 기동 초기에 호출: 용량 탐지와 중립 계획 장착만 하고 실행 제한은 안 바꾼다.
// 설정에 따른 실제 계획은 server가 DB를 읽은 뒤 Replan을 호출해 생성(applyResourcePlan 참조).
func Init(dataDir string) Plan {
	c := Detect(dataDir)
	stateMu.Lock()
	capacity = c
	plan = NeutralPlan()
	initialized = true
	p := plan
	stateMu.Unlock()
	return p
}

// NeutralPlan은 「자동 튜닝 안 켬 + 수동 덮어쓰기 없음」의 중립 계획: 작업 제한 없음,
// 스캔 축소 없음, Go 런타임 변경 없음.
func NeutralPlan() Plan {
	return Plan{Mode: "manual", ScannerScale: 1, GeneratedAt: time.Now()}
}

// SetCapacity는 용량 스냅샷을 갱신(계획은 다시 계산하지 않음).
func SetCapacity(c Capacity) {
	stateMu.Lock()
	capacity = c
	initialized = true
	stateMu.Unlock()
}

// Replan은 새 용량 + 수동 덮어쓰기로 계획을 다시 만든다. mode는 auto|manual만 받고 빈 값은 auto.
// manual 모드는 중립 계획을 먼저 취하고 덮어쓰기를 씌운다: 수동을 고른 사용자는 수동 값만 쓴다.
func Replan(c Capacity, m Manual, mode string) Plan {
	if mode != "auto" && mode != "manual" {
		mode = "auto"
	}
	var p Plan
	if mode == "manual" {
		p = NeutralPlan()
	} else {
		p = Build(c)
	}
	p.Mode = mode
	p.Enabled = mode != "manual" || HasManualOverrides(m)
	applyManual(&p, m)
	if p.Enabled && p.MaxJobs > 0 && p.JobRuntimeS <= 0 {
		p.JobRuntimeS = 6 * 3600
	}
	p.GeneratedAt = time.Now()
	stateMu.Lock()
	capacity = c
	plan = p
	initialized = true
	stateMu.Unlock()
	return p
}

// Snapshot은 현재 용량, 계획, 초기화 여부를 반환.
func Snapshot() (Capacity, Plan, bool) {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return capacity, plan, initialized
}

// PlanNow는 현재 계획을 반환(영값은 미초기화).
func PlanNow() Plan {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return plan
}

// Initialized는 Init/Replan이 실행됐는지 알려준다.
func Initialized() bool {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return initialized
}

// SetPlan은 테스트/재계산 전용.
func SetPlan(p Plan) {
	stateMu.Lock()
	plan = p
	initialized = true
	stateMu.Unlock()
}

// Build는 용량으로 보수적 계획을 도출한다(수동 덮어쓰기 제외). 연속 공식이 아닌 장비 규모 구간:
// 작은 장비는 보수적으로, 큰 장비는 통제 가능하게 하며 구간 경계에서의 흔들림도 피한다.
func Build(c Capacity) Plan {
	effCPU := c.CPUCores
	if effCPU <= 0 {
		effCPU = float64(runtime.NumCPU())
	}
	if effCPU <= 0 {
		effCPU = 2
	}
	effMem := c.MemTotal
	reasons := append([]string{}, c.Warnings...)
	if effMem == 0 {
		effMem = 8 << 30
		reasons = append(reasons, "메모리 총량을 탐지하지 못함, 8G로 보수적으로 추정")
	}
	usableCPU := effCPU * 0.80
	usableMem := float64(effMem) * 0.70

	workers := 2
	switch {
	case effCPU <= 2:
		workers = 2
	case effCPU <= 4:
		workers = 3
	case effCPU <= 8:
		workers = 4
	case effCPU <= 16:
		workers = 6
	default:
		workers = 8
	}
	if effMem <= 4<<30 && workers > 2 {
		workers = 2
	}
	maxJobs := clampInt(workers*2, 2, 12)
	if effCPU <= 2 {
		maxJobs = workers // 2코어 장비에서는 worker당 작업 하나로 스캔끼리 코어를 다투지 않게 한다
	}
	taskConc := clampInt(workers/2, 1, 4)
	// 작업당 메모리/CPU 권장값은 안내와 크래커 저부하 파라미터에만 쓰며 강제 cgroup 제한은 하지 않는다.
	jobMem := clampInt(int(usableMem/float64(maxJobs)/2)>>20, 256, 8192)
	if capMB := int(usableMem / float64(maxJobs) / float64(1<<20)); capMB > 0 && jobMem > capMB {
		jobMem = capMB
	}
	jobCPU := clampInt(int(usableCPU*100/float64(maxJobs)), 100, 400)
	scale := usableCPU / 8
	if scale > 1 {
		scale = 1
	}
	if scale < 0.3 {
		scale = 0.3
	}
	goMem := clampInt(int(usableMem*0.55)>>20, 512, 28*1024)
	procs := int(math.Ceil(effCPU))
	if procs < 1 {
		procs = 1
	}
	crackW, crackT := 1, 1800
	if effCPU >= 8 && effMem >= 16<<30 {
		crackW, crackT = 2, 3600
	}
	reasons = append(reasons,
		"CPU "+formatFloat(effCPU)+" 코어(cgroup 한도 포함)",
		"메모리 "+formatBytes(effMem)+"(cgroup 한도 포함)",
	)
	if c.DiskFree > 0 {
		reasons = append(reasons, "데이터 디렉터리 디스크 여유 "+formatBytes(c.DiskFree))
	}
	return Plan{
		Enabled: true, Mode: "auto", Workers: workers, TaskConcurrency: taskConc,
		MaxJobs: maxJobs, JobMaxPerTask: clampInt(maxJobs/2, 1, 6),
		JobMemoryMB: jobMem, JobCPUPercent: jobCPU, JobRuntimeS: 6 * 3600,
		ScannerScale: scale, GoMemLimitMB: goMem, GOMAXPROCS: procs,
		CrackerWorkload: crackW, CrackerRuntimeS: crackT,
		Reasons: reasons, GeneratedAt: time.Now(),
	}
}

// applyManual은 수동 덮어쓰기를 계획에 적용. 범위 밖 값은 여기서 잘라 둔다(server API 계층이
// 먼저 명시 검사해 400을 반환하며, 여기는 DB의 더러운 데이터 대비).
func applyManual(p *Plan, m Manual) {
	if m.Workers != nil && *m.Workers > 0 {
		p.Workers = clampInt(*m.Workers, 1, 64)
	}
	if m.MaxJobs != nil && *m.MaxJobs > 0 {
		p.MaxJobs = clampInt(*m.MaxJobs, 1, 128)
	}
	if m.JobMaxPerTask != nil && *m.JobMaxPerTask > 0 {
		p.JobMaxPerTask = clampInt(*m.JobMaxPerTask, 1, 32)
	}
	if m.JobMemoryMB != nil && *m.JobMemoryMB > 0 {
		p.JobMemoryMB = clampInt(*m.JobMemoryMB, 128, 128*1024)
	}
	if m.JobCPUPercent != nil && *m.JobCPUPercent > 0 {
		p.JobCPUPercent = clampInt(*m.JobCPUPercent, 10, 6400)
	}
	if m.ScannerScale != nil && *m.ScannerScale > 0 {
		p.ScannerScale = clampFloat(*m.ScannerScale, 0.1, 1)
	}
	if m.GoMemLimitMB != nil && *m.GoMemLimitMB > 0 {
		p.GoMemLimitMB = clampInt(*m.GoMemLimitMB, 256, 256*1024)
	}
	if m.GOMAXPROCS != nil && *m.GOMAXPROCS > 0 {
		p.GOMAXPROCS = clampInt(*m.GOMAXPROCS, 1, 256)
	}
	if m.CrackerWorkload != nil && *m.CrackerWorkload > 0 {
		p.CrackerWorkload = clampInt(*m.CrackerWorkload, 1, 3)
	}
	if m.CrackerRuntimeS != nil && *m.CrackerRuntimeS > 0 {
		p.CrackerRuntimeS = clampInt(*m.CrackerRuntimeS, 60, 24*3600)
	}
}

// HasManualOverrides는 수동 덮어쓰기에 유효한 값이 하나라도 있는지 알려준다.
func HasManualOverrides(m Manual) bool {
	return (m.Workers != nil && *m.Workers > 0) ||
		(m.MaxJobs != nil && *m.MaxJobs > 0) ||
		(m.JobMaxPerTask != nil && *m.JobMaxPerTask > 0) ||
		(m.JobMemoryMB != nil && *m.JobMemoryMB > 0) ||
		(m.JobCPUPercent != nil && *m.JobCPUPercent > 0) ||
		(m.ScannerScale != nil && *m.ScannerScale > 0) ||
		(m.GoMemLimitMB != nil && *m.GoMemLimitMB > 0) ||
		(m.GOMAXPROCS != nil && *m.GOMAXPROCS > 0) ||
		(m.CrackerWorkload != nil && *m.CrackerWorkload > 0) ||
		(m.CrackerRuntimeS != nil && *m.CrackerRuntimeS > 0)
}

// ScannerScaleNow는 스캐너 속도 축소 비율을 반환. 계획이 안 켜졌으면 1(동작 불변).
func ScannerScaleNow() float64 {
	stateMu.RLock()
	defer stateMu.RUnlock()
	if !initialized || !plan.Enabled || plan.ScannerScale <= 0 {
		return 1
	}
	return plan.ScannerScale
}

// NucleiRateLimit는 호출 측의 기준 속도(req/s)를 계획에 따라 축소. 안 켜졌으면 0을 반환하며,
// 호출 측은 -rate-limit을 붙이지 않아야 하고 명령은 업그레이드 전과 완전히 같다.
func NucleiRateLimit(base int) int {
	if base <= 0 {
		return 0
	}
	scale := ScannerScaleNow()
	if scale >= 1 {
		return 0
	}
	n := int(math.Round(float64(base) * scale))
	if n < 10 {
		n = 10
	}
	if n > base {
		n = base
	}
	return n
}

// MemoryTotal은 탐지한 메모리 총량 반환(0=알 수 없음).
func MemoryTotal() uint64 {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return capacity.MemTotal
}

// JobGateEnabled는 백그라운드 작업 게이트가 효력 있는지 알려준다.
func JobGateEnabled() bool {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return initialized && plan.Enabled && plan.MaxJobs > 0
}

// ---- 작업 게이트 ----

// jobQueueTimeout은 슬롯 대기 줄의 상한: 오래 슬롯을 못 얻으면 동시성 설정이 잘못된 것이며,
// 조치 가능한 오류를 반환하는 편이 도구 호출이 무한 대기하는 것보다 낫다.
const jobQueueTimeout = 10 * time.Minute

var jobGate = struct {
	mu       sync.Mutex
	inflight int
	perTask  map[int64]int
}{perTask: map[int64]int{}}

// AcquireJob은 백그라운드 작업 슬롯을 얻는다. 계획 상한을 넘으면 줄을 서서 기다린다.
// 반환된 release는 작업 프로세스 종료 후 호출해야 한다(job_start는 Wait 뒤에 호출).
// 계획이 안 켜지면 빈 release를 즉시 반환해 호출 측은 분기가 필요 없다.
func AcquireJob(ctx context.Context, taskID int64) (func(), error) {
	deadline := time.Now().Add(jobQueueTimeout)
	for {
		p := PlanNow()
		if !Initialized() || !p.Enabled || p.MaxJobs <= 0 {
			return func() {}, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("백그라운드 작업이 %s 넘게 대기했으나 슬롯을 얻지 못함(전역 상한 %d, 단일 작업 상한 %d)", jobQueueTimeout, p.MaxJobs, p.JobMaxPerTask)
		}
		jobGate.mu.Lock()
		ok := jobGate.inflight < p.MaxJobs
		if ok && p.JobMaxPerTask > 0 && jobGate.perTask[taskID] >= p.JobMaxPerTask {
			ok = false
		}
		if ok {
			jobGate.inflight++
			jobGate.perTask[taskID]++
			jobGate.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					jobGate.mu.Lock()
					jobGate.inflight--
					jobGate.perTask[taskID]--
					if jobGate.perTask[taskID] <= 0 {
						delete(jobGate.perTask, taskID)
					}
					jobGate.mu.Unlock()
				})
			}, nil
		}
		jobGate.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// WrapJobCommand는 백그라운드 작업에 nice(Linux)를 씌워 주 서비스/스캐너와의 코어 다툼을 줄인다.
// 자원 계획이 안 켜지면 그대로 반환해 업그레이드 전후가 완전히 같다.
func WrapJobCommand(name string, args []string) (string, []string) {
	if !JobGateEnabled() {
		return name, args
	}
	if runtime.GOOS != "linux" {
		return name, args
	}
	if _, err := exec.LookPath("nice"); err != nil {
		return name, args
	}
	out := append([]string{"nice", "-n", "10", name}, args...)
	return out[0], out[1:]
}

var (
	timeoutForegroundOnce sync.Once
	timeoutForegroundOK   bool
)

// TimeoutPrefix는 작업 안쪽 명령 앞에 붙일 timeout 접두(끝 공백 포함)를 반환하며 지원하지 않으면 빈 문자열.
// --foreground가 필수: 기본 모드에서 GNU timeout은 자식 명령을 새 프로세스 그룹에 넣어,
// 작업 일시 중지/삭제 때 원래 프로세스 그룹으로 kill하면 진짜 스캔 프로세스를 놓친다. --foreground는 같은 그룹을 유지.
// BusyBox처럼 이 옵션이 없는 timeout은 벽시계를 포기(빈 문자열)해, 작업 시작 즉시 파라미터 오류를 피한다.
func TimeoutPrefix(secs int) string {
	if secs <= 0 {
		return ""
	}
	path, err := exec.LookPath("timeout")
	if err != nil {
		return ""
	}
	timeoutForegroundOnce.Do(func() {
		out, err := exec.Command(path, "--help").CombinedOutput()
		timeoutForegroundOK = err == nil && strings.Contains(string(out), "--foreground") &&
			strings.Contains(string(out), "--kill-after")
	})
	if !timeoutForegroundOK {
		return ""
	}
	return fmt.Sprintf("timeout --foreground --kill-after=30 %d ", secs)
}

// PlanTimeoutPrefix는 백그라운드 작업 게이트가 효력 있을 때만 timeout 접두를 반환. 수동으로
// worker/스캔 등만 덮어쓰고 작업 상한이 없으면 덩달아 작업에 벽시계를 붙이면 안 된다.
func PlanTimeoutPrefix() string {
	if !JobGateEnabled() {
		return ""
	}
	return TimeoutPrefix(PlanNow().JobRuntimeS)
}

// MarshalPlan은 계획을 settings / 로그에 쓰기 쉽게 한다.
func MarshalPlan(p Plan) string {
	b, _ := json.Marshal(p)
	return string(b)
}

// ParseManual은 settings의 수동 덮어쓰기를 해석. 나쁜 데이터는 빈 Manual 반환(자동 따라가기와 동일).
func ParseManual(raw string) Manual {
	var m Manual
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &m)
	}
	return m
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func formatFloat(v float64) string {
	if v == math.Trunc(v) {
		return strconv.Itoa(int(v))
	}
	return strconv.FormatFloat(v, 'f', 1, 64)
}

func formatBytes(v uint64) string {
	const g = 1 << 30
	if v >= g {
		return formatFloat(float64(v)/float64(g)) + "G"
	}
	return formatFloat(float64(v)/(1<<20)) + "M"
}
