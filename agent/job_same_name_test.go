package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// 감사 F3: job_start의 「옛것 읽기→죽이기→시작→등록」은 쓰기 잠금 아래 직렬화해야 함 —
// 아니면 같은 이름 동시 시작에서 먼저 시작한 프로세스가 원장에서 빠져 일시 중지/삭제가 못 죽임.
func TestJobStartSameNameConcurrentNoOrphan(t *testing.T) {
	taskDir := filepath.Join(t.TempDir(), "tasks", "1")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ts := &ToolSet{runDir: taskDir, ownerNode: 1}

	var mu sync.Mutex
	var pids []int
	jobStartAfterStartHook = func(pid int) {
		mu.Lock()
		pids = append(pids, pid)
		mu.Unlock()
	}
	defer func() { jobStartAfterStartHook = nil }()

	const n = 8
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = ts.jobStart().Call(context.Background(), json.RawMessage(
				`{"name":"conc","command":"sleep 30"}`), nil)
		}()
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(pids) != n {
		t.Fatalf("应有 %d 个启动事件，实际 %d", n, len(pids))
	}
	jobsDir := filepath.Join(taskDir, "shared", "jobs")
	m, ok := readJobMeta(jobsDir, "conc")
	if !ok {
		t.Fatal("最终 meta 缺失")
	}
	// 직렬화 + 같은 이름 옛것 죽이기: 마지막 것 말고 나머지 프로세스는 후속 시작이 이미 죽였어야 함.
	orphans := 0
	for _, pid := range pids[:len(pids)-1] {
		if alive, known := jobProcessAlive(pid); known && alive {
			orphans++
			_ = jobKillGroup(pid)
		}
	}
	if orphans > 0 {
		t.Fatalf("发现 %d 个孤儿进程：同名并发启动未被串行化/杀旧", orphans)
	}
	if alive, known := jobProcessAlive(m.PID); known && !alive {
		t.Fatalf("最终作业 pid=%d 应存活（供 job_status/输出使用）", m.PID)
	}
	// 정리: 최종 작업도 죽여야 하며 테스트 머신에 남기면 안 됨
	_ = jobKillGroup(m.PID)
	jobWaitGone(m.PID, 3*time.Second)
	if b, err := os.ReadFile(filepath.Join(jobsDir, "conc.log")); err == nil {
		_ = strings.TrimSpace(string(b)) // 로그 보존은 테스트 프레임워크의 임시 디렉터리가 대비
	}
}
