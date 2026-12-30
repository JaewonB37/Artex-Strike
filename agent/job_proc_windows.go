//go:build windows

package agent

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const createNewProcessGroup = 0x00000200

func jobSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: createNewProcessGroup}
}

// jobKillGroup은 taskkill /T로 프로세스 트리 전체를 종료한다(바깥쪽 bash + 안쪽 스크립트/자식 프로세스).
func jobKillGroup(pid int) error {
	if pid <= 0 {
		return nil
	}
	return exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}

// jobOwnsProcess: Windows에는 가벼운 argv 읽기 인터페이스가 없으므로(QueryFullProcessImageName은
// 실행 파일 경로만 주어 같은 bash.exe의 서로 다른 작업을 구분할 수 없다) 기존대로 PID로 생존을 판정한다.
// 운영 환경의 주무대는 Linux다. Windows에서는 같은 이름의 재실행/작업 정리가 여전히 PID 재사용의 영향을 받을 수 있다.
func jobOwnsProcess(m jobMeta) bool { return m.PID > 0 }

// jobWaitGone은 taskkill이 실제로 적용될 때까지 기다린다: taskkill이 반환된 뒤에도 프로세스 핸들이 완전히 해제되지 않았을 수 있어,
// 곧바로 tasklist로 단언하면 가끔 남은 항목이 보인다.
func jobWaitGone(pid int, timeout time.Duration) {
	if pid <= 0 {
		return
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if alive, known := jobProcessAlive(pid); known && !alive {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func jobProcessAlive(pid int) (alive bool, known bool) {
	if pid <= 0 {
		return false, true
	}
	out, err := exec.Command("tasklist", "/FI", "PID eq "+strconv.Itoa(pid), "/FO", "CSV", "/NH").Output()
	if err != nil {
		return true, false
	}
	return strings.Contains(string(out), strconv.Itoa(pid)), true
}
