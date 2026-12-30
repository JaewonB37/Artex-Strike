package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// v0.12.80: 진단 순환 스냅샷과 사고 보관 —
// boot가 marker를 씀. 다시 boot(marker 남음)하면 incident 보관. 정상 종료는 marker 삭제.
// tick은 JSON 한 줄 추가.
func TestDiagnosticsRollupBootIncidentAndTick(t *testing.T) {
	dir := t.TempDir()
	s := &Server{dataDir: dir}

	s.diagRollupBoot()
	if _, err := os.Stat(diagMarkerPath(dir)); err != nil {
		t.Fatalf("boot 后应有 run.marker: %v", err)
	}

	// 지난 비정상 종료 모사: 바로 다시 boot(marker 남아 있음).
	s.diagRollupBoot()
	incs, _ := filepath.Glob(filepath.Join(diagIncidentDir(dir), "incident-*"))
	if len(incs) != 1 {
		t.Fatalf("incident 目录数=%d, want 1 (%v)", len(incs), incs)
	}
	reason, err := os.ReadFile(filepath.Join(incs[0], "reason.txt"))
	if err != nil || !strings.Contains(string(reason), "정상 종료되지 않았") {
		t.Fatalf("incident reason.txt 异常: %v %q", err, string(reason))
	}

	// tick은 JSON 스냅샷 한 줄을 씀.
	s.diagRollupTick()
	files, _ := filepath.Glob(filepath.Join(diagRollupDir(dir), "rollup-*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("rollup 文件数=%d, want 1", len(files))
	}
	raw, _ := os.ReadFile(files[0])
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("rollup 行数=%d, want 1", len(lines))
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &m); err != nil {
		t.Fatalf("rollup 行不是合法 JSON: %v", err)
	}
	for _, k := range []string{"ts", "goroutines", "heap_alloc"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("rollup 缺字段 %s: %v", k, m)
		}
	}

	// 정상 종료: marker 삭제.
	s.clearDiagnosticsMarker()
	if _, err := os.Stat(diagMarkerPath(dir)); !os.IsNotExist(err) {
		t.Fatal("正常关闭后 marker 应删除")
	}
	// marker 삭제 후 다시 boot해도 새 incident가 생기면 안 됨.
	s.diagRollupBoot()
	incs2, _ := filepath.Glob(filepath.Join(diagIncidentDir(dir), "incident-*"))
	if len(incs2) != 1 {
		t.Fatalf("干净退出后不应新增 incident: %d", len(incs2))
	}
}
