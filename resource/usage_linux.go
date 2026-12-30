//go:build linux

package resource

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// samplePlatform은 /proc/stat, /proc/meminfo, /proc/uptime, 데이터 디스크 statfs를 읽는다.
// 모두 순수 파일 읽기라 마이크로초 단위. cgroup 한도는 readCapacity를 재사용(컨테이너 안의 메모리
// 총량/사용량은 cgroup 기준이라 호스트의 64G를 자기 것으로 오인하지 않음).
func samplePlatform(dataDir string) usageSample {
	procRoot := envPath("POJUN_RESOURCE_PROC", "/proc")
	sysRoot := envPath("POJUN_RESOURCE_SYSFS", "/sys/fs/cgroup")

	var s usageSample
	s.cpuTotal, s.cpuIdle = readProcStat(filepath.Join(procRoot, "stat"))
	if s.cpuTotal == 0 {
		return s // /proc/stat이 없는 Linux 운영 환경은 있을 수 없다
	}

	c := readCapacity(procRoot, sysRoot, float64(runtime.NumCPU()))
	s.memTotal = c.MemTotal
	if c.MemCurrent > 0 {
		s.memUsed = c.MemCurrent
	} else if c.MemTotal > c.MemAvailable {
		s.memUsed = c.MemTotal - c.MemAvailable
	}

	if dataDir != "" {
		if st, err := statfs(dataDir); err == nil && st.Total > 0 {
			used := st.Total - st.Free
			s.diskPct = float64(used) * 100 / float64(st.Total)
		}
	}

	if raw, err := os.ReadFile(filepath.Join(procRoot, "uptime")); err == nil {
		if f := strings.Fields(string(raw)); len(f) > 0 {
			if sec, err := strconv.ParseFloat(f[0], 64); err == nil {
				s.uptime = int64(sec)
			}
		}
	}
	s.ok = true
	return s
}
