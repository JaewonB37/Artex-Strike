//go:build !windows

package hostd

import (
	"os"
	"syscall"
	"time"
)

// processGroupAttr은 설치 명령이 자체 프로세스 그룹을 이루게 한다.
//
// 필수인 이유: exec.CommandContext의 기본 취소는 **직접 자식 프로세스**에만 SIGKILL을 보낸다.
// script류 설치의 직접 자식은 timeout(그 아래가 sh/curl/npm)이고, apt/pip도 dpkg 같은 손자 프로세스를
// 낳는다 — 프로세스 그룹을 만들지 않으면 못 죽여 고아가 root로 시스템에 계속 쓴다.
// agent/job_proc_unix.go의 작업 프로세스 그룹 기준과 일치한다.
func processGroupAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup은 프로세스 그룹 전체에 SIGKILL을 보낸다. pid는 그룹장(Setpgid 후 직접 자식의 PID)이며,
// 그룹 kill에 실패하면 단일 프로세스 kill로 물러나 적어도 직접 자식은 놓치지 않는다.
func killProcessGroup(p *os.Process) error {
	if p == nil {
		return nil
	}
	if err := syscall.Kill(-p.Pid, syscall.SIGKILL); err == nil {
		return nil
	}
	return p.Kill()
}

// waitProcessGone은 취소 후 프로세스 그룹이 실제로 사라질 때까지 (상한 있게) 기다린다.
//
// SIGKILL은 신호를 큐에 넣을 뿐이다: 대상 프로세스가 아직 스케줄되어 끝나지 않았을 수 있고
// apt/dpkg 잠금도 바로 풀리지 않을 수 있다. 이 짧은 시간을 기다리지 않으면 바로 이어지는 다음 설치가
// 이전 회차의 남은 잠금이나 반쯤 설정된 상태에 부딪힌다. 기준은 주 서비스의 jobWaitGone과 같다.
func waitProcessGone(p *os.Process, timeout time.Duration) {
	if p == nil || timeout <= 0 {
		return
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(-p.Pid, 0); err != nil {
			return // ESRCH: 그룹 전체가 이미 없음
		}
		time.Sleep(10 * time.Millisecond)
	}
}
