//go:build linux

package resource

import (
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

// Detect는 본 장비/컨테이너 용량을 탐지한다. 모든 실패는 warning이 되고 error를 반환하지 않는다:
// 어느 차원을 못 탐지했다고 기동 절차가 멈추면 안 된다.
func Detect(dataDir string) Capacity {
	procRoot := envPath("POJUN_RESOURCE_PROC", "/proc")
	sysRoot := envPath("POJUN_RESOURCE_SYSFS", "/sys/fs/cgroup")
	c := readCapacity(procRoot, sysRoot, float64(runtime.NumCPU()))
	if dataDir != "" {
		if st, ok := statfsNearest(dataDir); ok {
			c.DiskTotal = st.Total
			c.DiskFree = st.Free
		} else {
			c.Warnings = append(c.Warnings, "디스크 용량 미탐지: 데이터 디렉터리에 접근 불가("+dataDir+"), 시작에 영향 없음, 계획에 디스크 근거만 빠짐")
		}
	}
	if c.DetectedAt.IsZero() {
		c.DetectedAt = time.Now()
	}
	return c
}

// statfsNearest는 대상 디렉터리에서 위로 올라가며 statfs 가능한 첫 조상을 찾는다. 기동 초기에 data/가
// 아직 없을 수 있어 바로 statfs하면 실패해 디스크 차원이 영구히 빠진다.
func statfsNearest(path string) (struct{ Total, Free uint64 }, bool) {
	for i := 0; i < 8; i++ {
		if st, err := statfs(path); err == nil {
			return st, true
		}
		parent := filepath.Dir(path)
		if parent == path || parent == "" || parent == "." {
			break
		}
		path = parent
	}
	return struct{ Total, Free uint64 }{}, false
}

func statfs(path string) (struct{ Total, Free uint64 }, error) {
	var out struct{ Total, Free uint64 }
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return out, err
	}
	bs := uint64(st.Bsize)
	out.Total = st.Blocks * bs
	out.Free = st.Bavail * bs
	return out, nil
}
