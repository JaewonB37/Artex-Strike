package resource

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Usage는 상단 상태 표시줄용 실시간 자원 스냅샷(Capacity와 다름: Capacity는 「이 장비가 얼마나 큰가」,
// Usage는 「지금 얼마나 쓰는가」). 일부러 Detect와 독립:
//   - Detect는 cgroup/디스크를 탐지해 비용이 크고 계획 도출에 캐시되어 몇 초마다 폴링에 맞지 않음.
//   - Usage는 /proc/stat, /proc/meminfo, /proc/uptime과 statfs 한 번만 읽어 마이크로초 단위.
//
// 비 Linux(개발 장비 Windows/macOS)는 /proc가 없어 Available=false이며 프런트엔드는 가짜 0% 대신
// 「—」를 표시해 「측정 불가」를 「한가함」으로 오해하지 않게 한다.
type Usage struct {
	CPUPercent    float64   `json:"cpu_percent"`
	MemUsed       uint64    `json:"mem_used"`
	MemTotal      uint64    `json:"mem_total"`
	DiskUsedPct   float64   `json:"disk_used_pct"`
	UptimeSeconds int64     `json:"uptime_seconds"`
	SampledAt     time.Time `json:"sampled_at"`
	Available     bool      `json:"available"`
}

// usageState는 직전 CPU 샘플을 저장해 「두 샘플 사이 사용률」을 계산.
// 전역 원자 대신 패키지 수준 상태를 쓰는 이유: SampleUsage 자체가 이미 직렬화되며 세 필드를 함께 갱신해야 함.
var usageState struct {
	mu        sync.Mutex
	lastTotal uint64
	lastIdle  uint64
	lastPct   float64
}

// sampleFn은 플랫폼 샘플의 주입 지점: 운영은 항상 samplePlatform이고 테스트는 고정 카운트를 넣는다
// (아니면 CPU% 증분 로직은 Linux에서만 테스트 가능).
var sampleFn = samplePlatform

// usageSample은 플랫폼 계층이 반환하는 원시 샘플.
type usageSample struct {
	cpuTotal uint64
	cpuIdle  uint64
	memUsed  uint64
	memTotal uint64
	uptime   int64
	diskPct  float64
	ok       bool
}

// SampleUsage는 현재 자원 사용률을 반환. dataDir은 데이터 디스크 사용률 계산용(비면 디스크 건너뜀).
//
// CPU%는 「직전 샘플 이후」의 증분 비율. 첫 호출은 기준선이 없어 부팅 이후 평균을 반환해
// (/proc/stat 누적값으로 자연히 계산됨) 0% 공백 구간이 없다.
func SampleUsage(dataDir string) Usage {
	s := sampleFn(dataDir)
	u := Usage{
		MemUsed:       s.memUsed,
		MemTotal:      s.memTotal,
		DiskUsedPct:   s.diskPct,
		UptimeSeconds: s.uptime,
		SampledAt:     time.Now(),
		Available:     s.ok,
	}
	if !s.ok {
		return u
	}

	usageState.mu.Lock()
	defer usageState.mu.Unlock()
	if usageState.lastTotal != 0 && s.cpuTotal > usageState.lastTotal {
		dt := s.cpuTotal - usageState.lastTotal
		di := uint64(0)
		if s.cpuIdle > usageState.lastIdle {
			di = s.cpuIdle - usageState.lastIdle
		}
		if dt > 0 {
			pct := float64(dt-di) * 100 / float64(dt)
			if pct < 0 {
				pct = 0
			}
			if pct > 100 {
				pct = 100
			}
			usageState.lastPct = pct
		}
	} else if s.cpuTotal > 0 && s.cpuIdle <= s.cpuTotal {
		// 첫 샘플(또는 카운터 되감김): 누적값으로 부팅 이후 평균 사용률을 계산.
		usageState.lastPct = float64(s.cpuTotal-s.cpuIdle) * 100 / float64(s.cpuTotal)
	}
	usageState.lastTotal = s.cpuTotal
	usageState.lastIdle = s.cpuIdle
	u.CPUPercent = usageState.lastPct
	return u
}

// ResetUsageForTest는 CPU 샘플 기준선을 지운다(테스트 전용).
func ResetUsageForTest() {
	usageState.mu.Lock()
	usageState.lastTotal, usageState.lastIdle = 0, 0
	usageState.lastPct = 0
	usageState.mu.Unlock()
}

// readProcStat은 /proc/stat 첫 줄(장비 전체 CPU 누적 jiffies)을 읽는다.
// total은 모든 필드의 합, idle은 idle+iowait만(iowait 동안 CPU는 작업을 실행하지 않아 idle에 넣어야
// top의 「유휴」 기준에 맞음). 공용 파일에 둔 것은 비 Linux 개발 장비에서 픽스처 파일로 해석 로직을
// 단위 테스트할 수 있게 하기 위해서다.
func readProcStat(path string) (total, idle uint64) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		for i, v := range strings.Fields(line)[1:] {
			n, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				return 0, 0
			}
			total += n
			if i == 3 || i == 4 { // idle, iowait
				idle += n
			}
		}
		return total, idle
	}
	return 0, 0
}
