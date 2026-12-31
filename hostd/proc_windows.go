//go:build windows

package hostd

import (
	"os"
	"syscall"
	"time"
)

// hostd는 Linux에만 배포한다(build.sh는 linux 대상만 artex-strike-hostd를 빌드하고, install.sh가
// systemd로 설치한다). 여기의 Windows 구현은 개발 머신의 `go build ./...`가 통과하게 할 뿐이다:
// Unix 프로세스 그룹이 없어 취소 의미는 「직접 자식만 죽임」으로 물러난다.

func processGroupAttr() *syscall.SysProcAttr { return nil }

func killProcessGroup(p *os.Process) error {
	if p == nil {
		return nil
	}
	return p.Kill()
}

// waitProcessGone은 Windows에 가벼운 프로세스 그룹 생존 판정 수단이 없어 바로 반환한다.
// hostd의 취소 경로는 Linux 배포에만 있다.
func waitProcessGone(_ *os.Process, _ time.Duration) {}
