package resource

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// readCapacity는 /proc와 cgroup 파일을 해석한다(순수 파일 읽기, 크로스 플랫폼 단위 테스트 용이).
// hostCPU는 호스트 논리 코어 수이며 cgroup 한도가 더 작으면 한도를 취한다.
// 파일 하나를 못 읽어도 해당 차원에만 영향을 주고 warning을 덧붙이며 error는 반환하지 않는다.
func readCapacity(procRoot, sysRoot string, hostCPU float64) Capacity {
	c := Capacity{CPUCores: hostCPU, DetectedAt: time.Now()}
	if c.CPUCores <= 0 {
		c.CPUCores = 1
	}

	hostMem, hostAvail := readMeminfo(filepath.Join(procRoot, "meminfo"))
	c.MemTotal, c.MemAvailable = hostMem, hostAvail

	cgContent := ""
	if content, err := os.ReadFile(filepath.Join(procRoot, "self", "cgroup")); err == nil {
		cgContent = string(content)
		if strings.Contains(cgContent, "docker") || strings.Contains(cgContent, "kubepods") ||
			strings.Contains(cgContent, "containerd") || strings.Contains(cgContent, "libpod") ||
			strings.Contains(cgContent, "lxc") {
			c.InContainer = true
		}
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		c.InContainer = true
	}
	if v := strings.TrimSpace(os.Getenv("POJUN_RESOURCE_CONTAINER")); v == "1" {
		c.InContainer = true
	}

	// cgroup v2: systemd 서비스는 /system.slice/<unit>에 있고(/proc/self/cgroup이 상대 경로를 줌),
	// 컨테이너 안은 보통 네임스페이스 루트다. 루트만 읽으면 systemd의 MemoryMax/CPUQuota를 놓친다.
	v2Base := sysRoot
	if rel := cgroupV2Rel(cgContent); rel != "" && rel != "/" {
		if cand, ok := joinCgroup(sysRoot, rel); ok && (fileExists(filepath.Join(cand, "memory.max")) ||
			fileExists(filepath.Join(cand, "cpu.max"))) {
			v2Base = cand
		}
	}
	if memRaw, err := os.ReadFile(filepath.Join(v2Base, "memory.max")); err == nil {
		c.CgroupV2 = true
		if limit := parseUintOrMax(string(memRaw)); limit > 0 && limit < 1<<60 {
			c.MemTotal = minU64(c.MemTotal, limit)
			c.MemFromCgroup = true
		}
		if cur, err := os.ReadFile(filepath.Join(v2Base, "memory.current")); err == nil {
			c.MemCurrent = parseUintOrMax(string(cur))
		}
	}
	if cpuRaw, err := os.ReadFile(filepath.Join(v2Base, "cpu.max")); err == nil {
		c.CgroupV2 = true
		if quotaCores := parseCPUMax(string(cpuRaw)); quotaCores > 0 && quotaCores < c.CPUCores {
			c.CPUCores = quotaCores
			c.CPUFromCgroup = true
		}
	}
	if !c.CgroupV2 {
		readCgroupV1(&c, cgContent, sysRoot)
	}

	if c.MemAvailable > c.MemTotal && c.MemTotal > 0 {
		c.MemAvailable = c.MemTotal
	}
	if c.MemTotal == 0 {
		c.Warnings = append(c.Warnings, "메모리 총량을 읽지 못함(/proc/meminfo 없음 또는 비정규 커널), 계획은 8G로 보수적으로 추정함")
	}
	if c.InContainer && c.MemTotal > 0 && !c.MemFromCgroup {
		c.Warnings = append(c.Warnings, "컨테이너 내에서 cgroup 메모리 한도를 읽지 못함, 호스트 메모리로 추정(과대평가 가능); 컨테이너에 mem_limit 설정 권장")
	}
	if c.InContainer && !c.CPUFromCgroup {
		c.Warnings = append(c.Warnings, "컨테이너 내에서 cgroup CPU 한도를 읽지 못함, 호스트 코어 수로 추정(과대평가 가능); 컨테이너에 cpus 할당 설정 권장")
	}
	if raw, err := os.ReadFile(filepath.Join(procRoot, "loadavg")); err == nil {
		if f := strings.Fields(string(raw)); len(f) > 0 {
			c.Load1, _ = strconv.ParseFloat(f[0], 64)
		}
	}
	return c
}

// readCgroupV1은 v1의 memory/cpu 컨트롤러를 읽는다. 컨트롤러별로 해석하며 하나가 없으면 그 차원만 강등.
func readCgroupV1(c *Capacity, cgContent, sysRoot string) {
	memBase := filepath.Join(sysRoot, "memory")
	if rel := cgroupV1Rel(cgContent, "memory"); rel != "" && rel != "/" {
		if cand, ok := joinCgroup(memBase, rel); ok && fileExists(filepath.Join(cand, "memory.limit_in_bytes")) {
			memBase = cand
		}
	}
	if raw, err := os.ReadFile(filepath.Join(memBase, "memory.limit_in_bytes")); err == nil {
		if limit := parseUintOrMax(string(raw)); limit > 0 && limit < 1<<60 {
			c.MemTotal = minU64(c.MemTotal, limit)
			c.MemFromCgroup = true
			c.InContainer = true
		}
		if cur, err := os.ReadFile(filepath.Join(memBase, "memory.usage_in_bytes")); err == nil {
			c.MemCurrent = parseUintOrMax(string(cur))
		}
	}
	cpuBase := filepath.Join(sysRoot, "cpu")
	if rel := cgroupV1Rel(cgContent, "cpu"); rel != "" && rel != "/" {
		if cand, ok := joinCgroup(cpuBase, rel); ok && fileExists(filepath.Join(cand, "cpu.cfs_quota_us")) {
			cpuBase = cand
		}
	}
	quotaRaw, qerr := os.ReadFile(filepath.Join(cpuBase, "cpu.cfs_quota_us"))
	periodRaw, perr := os.ReadFile(filepath.Join(cpuBase, "cpu.cfs_period_us"))
	if qerr != nil || perr != nil {
		return
	}
	quota, e1 := strconv.ParseInt(strings.TrimSpace(string(quotaRaw)), 10, 64)
	period, e2 := strconv.ParseInt(strings.TrimSpace(string(periodRaw)), 10, 64)
	if e1 != nil || e2 != nil || quota <= 0 || period <= 0 {
		return
	}
	cores := float64(quota) / float64(period)
	if cores > 0 && cores < c.CPUCores {
		c.CPUCores = cores
		c.CPUFromCgroup = true
		c.InContainer = true
	}
}

// joinCgroup은 /proc/self/cgroup의 상대 경로를 컨트롤러 루트 아래에 안전하게 붙인다.
// .. 탈출은 거부(회귀 파일은 본 장비 것이지만 경로 결합을 예측 가능하게 해 단위 테스트가 쉽다).
func joinCgroup(root, rel string) (string, bool) {
	rel = strings.TrimSpace(rel)
	for _, part := range strings.Split(strings.ReplaceAll(rel, "\\", "/"), "/") {
		if part == ".." {
			return "", false
		}
	}
	clean := filepath.Clean("/" + rel)
	if clean == "/" {
		return "", false
	}
	return filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(clean, "/"))), true
}

// cgroupV2Rel은 /proc/self/cgroup에서 v2 상대 경로(`0::/path`)를 얻는다.
func cgroupV2Rel(content string) string {
	for _, line := range strings.Split(content, "\n") {
		f := strings.SplitN(line, ":", 3)
		if len(f) == 3 && f[0] == "0" && f[1] == "" {
			return strings.TrimSpace(f[2])
		}
	}
	return ""
}

// cgroupV1Rel은 지정 컨트롤러(memory/cpu)의 상대 경로를 얻는다. v1 컨트롤러는 쉼표 목록
// (`4:cpu,cpuacct:/path` 등)이라 전체 문자열 비교가 아닌 목록 매칭이어야 한다.
func cgroupV1Rel(content, controller string) string {
	for _, line := range strings.Split(content, "\n") {
		f := strings.SplitN(line, ":", 3)
		if len(f) != 3 {
			continue
		}
		for _, name := range strings.Split(f[1], ",") {
			if strings.TrimSpace(name) == controller {
				return strings.TrimSpace(f[2])
			}
		}
	}
	return ""
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func readMeminfo(path string) (total, avail uint64) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		n, err := strconv.ParseUint(f[1], 10, 64) // kB
		if err != nil {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			total = n << 10
		case "MemAvailable:":
			avail = n << 10
		}
	}
	return total, avail
}

// parseUintOrMax는 cgroup의 바이트 수/최댓값을 해석. `max`와 음수(v1의 -1)는 모두 무제한이며 0 반환.
func parseUintOrMax(s string) uint64 {
	s = strings.TrimSpace(s)
	if s == "" || s == "max" {
		return 0
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// parseCPUMax는 v2의 `quota period`를 해석. quota가 max이면 0(무제한) 반환.
func parseCPUMax(s string) float64 {
	f := strings.Fields(strings.TrimSpace(s))
	if len(f) == 0 || f[0] == "max" {
		return 0
	}
	quota, err1 := strconv.ParseFloat(f[0], 64)
	period := 100000.0
	if len(f) > 1 {
		if v, err := strconv.ParseFloat(f[1], 64); err == nil && v > 0 {
			period = v
		}
	}
	if err1 != nil || quota <= 0 || period <= 0 {
		return 0
	}
	return quota / period
}

func minU64(a, b uint64) uint64 {
	if a == 0 {
		return b
	}
	if a < b {
		return a
	}
	return b
}

// envPath는 환경 변수로 /proc, cgroup 루트 경로를 덮어쓸 수 있게 한다(컨테이너/테스트/비표준 마운트).
// linux 빌드의 detect_linux.go만 참조한다. Windows에서 「안 쓰임」처럼 보여도 지우지 말 것.
func envPath(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}
