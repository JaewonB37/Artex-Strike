package agent

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// KillJobsForTaskDir는 작업 디렉터리 아래에서 아직 실행 중인 백그라운드 잡을 종료한다(작업 일시 중지/삭제/종료 상태 진입 시 호출).
//
// 잡 프로세스는 독립 프로세스 그룹으로 시작되어 run을 넘어 살아남는 것이 설계 목표다. 그러나 작업이 일시 중지/종료된 뒤에도 대상을 계속 공격하면
// 권한 부여 윈도를 벗어나며, 작업 디렉터리를 삭제하면 rc/로그 경로가 사라져 잡이 주인 없는 프로세스가 된다.
// 종료된 잡 수를 반환한다. 디렉터리/메타데이터를 읽을 수 없으면 조용히 건너뛴다(정리는 최선 노력).
func KillJobsForTaskDir(taskDir string) int {
	if strings.TrimSpace(taskDir) == "" {
		return 0
	}
	// 진행 중인 모든 job_start가 「시작 + 메타데이터 등록」을 마칠 때까지 기다린 뒤 스캔한다. job_start는 읽기 잠금을 보유한다.
	// 이 잠금이 없으면 프로세스는 시작됐지만 JSON이 아직 디스크에 기록되지 않은 틈에 정리가 스캔해 종료를 놓칠 수 있다.
	jobLifecycleMu.Lock()
	defer jobLifecycleMu.Unlock()
	jobsDir := filepath.Join(taskDir, "shared", "jobs")
	entries, err := os.ReadDir(jobsDir)
	if err != nil {
		return 0
	}
	killed := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".json")
		m, ok := readJobMeta(jobsDir, name)
		if !ok {
			continue
		}
		if st, _ := jobState(m); st != "running" || m.PID <= 0 {
			continue
		}
		if err := jobKillGroup(m.PID); err != nil {
			continue
		}
		jobWaitGone(m.PID, 2*time.Second)
		_ = os.WriteFile(m.RCFile, []byte("137"), 0o644)
		killed++
	}
	return killed
}
