//go:build !windows

package agent

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// jobSysProcAttr는 작업 프로세스를 독립된 프로세스 그룹으로 만든다: job_stop이 그룹 전체를 종료해 안쪽 스크립트/자식 프로세스도 함께 끝나며,
// 바깥쪽 래퍼 shell만 종료되는 일(남은 스캔 프로세스가 계속 대상을 공격)을 막는다.
func jobSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

func jobKillGroup(pid int) error {
	if pid <= 0 {
		return nil
	}
	if err := syscall.Kill(-pid, syscall.SIGKILL); err == nil {
		return nil
	}
	return syscall.Kill(pid, syscall.SIGKILL)
}

// jobOwnsProcess는 PID가 여전히 이 작업의 래퍼 프로세스인지 판단한다.
//
// 작업 메타데이터는 재시작 후에도 남고 PID는 시스템이 재사용할 수 있다(서버 재시작/프로세스 비정상 종료 후에 특히 심하다).
// kill(pid,0)만으로 생존을 판정하면 무관한 프로세스를 작업으로 여기고, 작업을 일시 중지/삭제할 때 남의 프로세스 그룹까지 종료할 수 있다.
// 래퍼 명령의 argv에는 이 작업 고유의 rc 경로가 들어 있다: cmdline에 그 경로가 없으면 우리 프로세스가 아니다.
// cmdline을 읽지 못하면(권한/플랫폼 차이) true를 반환해 기존 동작을 유지한다. 잘못 종료하느니 건드리지 않는다.
func jobOwnsProcess(m jobMeta) bool {
	if m.PID <= 0 || m.RCFile == "" {
		return m.PID > 0
	}
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", m.PID)); err == nil {
		return strings.Contains(string(b), m.RCFile)
	}
	// macOS처럼 /proc가 없는 플랫폼은 ps로 폴백한다.
	out, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(m.PID)).Output()
	if err != nil {
		return true
	}
	return strings.Contains(string(out), m.RCFile)
}

// jobWaitGone은 SIGKILL 뒤 대상이 실제로 사라질 때까지 기다린다(최대 timeout).
// kill(2)는 신호를 대기열에 넣을 뿐이고 대상이 아직 스케줄되어 종료하지 않았을 수 있다. CI에서 곧바로 프로세스가 죽었다고
// 단언하면 이 틈 때문에 거짓 실패가 난다. 프로세스는 cmd.Wait가 회수하기 전까지 좀비이며 kill(pid,0)은 여전히 성공을 반환하므로,
// kill 직후 바로 반환하지 말고 ESRCH가 나올 때까지 폴링해야 한다.
func jobWaitGone(pid int, timeout time.Duration) {
	if pid <= 0 {
		return
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if alive, known := jobProcessAlive(pid); known && !alive {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// jobProcessAlive: known=false는 현재 플랫폼이 신뢰할 만한 판정을 지원하지 않는다는 뜻이다(호출자는 pid>0으로 처리).
func jobProcessAlive(pid int) (alive bool, known bool) {
	if pid <= 0 {
		return false, true
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM, true
}
