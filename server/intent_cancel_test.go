package server

import (
	"context"
	"strings"
	"testing"

	"github.com/JaewonB37/Artex-Strike/db"
)

// v0.12.76: 사용자 피드백 「헛도는 의도가 안 지워지고 계속 남음」 — exhausted/blocked/stopped의
// 종료 상태 의도가 cancel 화이트리스트에 없었음(open/running/paused만). 사용자는 예산이 소진된
// 죽은 의도를 치울 입구가 없었음. 이제 소프트 삭제는 종료 상태도 허용. 물리 삭제(hard)는 여전히
// open/running/paused로 제한(종료 상태 의도는 공유 fact를 받칠 수 있어 연쇄 삭제가 해치기 쉬움).
func TestCancelIntentAllowsTerminalStatesSoftOnly(t *testing.T) {
	m, err := NewManager(tempDir(t), "")
	if err != nil || m.pg == nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer func() { _ = m.Close() }()
	td := tempDir(t)
	s := New(context.Background(), m, td, td, td)

	makeTask := func(name string) (*Task, int64) {
		task, err := m.CreateTask(name, "goal", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = m.DeleteTask(task.ID, DeleteTaskOptions{}) })
		es := task.Store
		id, err := es.AddIntent(map[string]any{"summary": name}, 5, nil, "system")
		if err != nil {
			t.Fatal(err)
		}
		return task, id
	}

	for _, state := range []string{"exhausted", "blocked", "stopped"} {
		t.Run("soft delete "+state, func(t *testing.T) {
			task, iid := makeTask("终态软删 " + state)
			if err := task.Store.SetIntentState(iid, state); err != nil {
				t.Fatal(err)
			}
			res, err := s.applyIntentControl(context.Background(), task, iid, "cancel", "测试清理", "")
			if err != nil {
				t.Fatalf("%s 软删除应被允许: %v", state, err)
			}
			if res.State != db.StateIntentDeleted {
				t.Fatalf("%s 软删除后 state=%q，应为 deleted", state, res.State)
			}
			node, err := task.Store.GetNode(iid)
			if err != nil || node == nil {
				t.Fatal(err)
			}
			if node.State != db.StateIntentDeleted {
				t.Fatalf("DB state=%q，应为 deleted", node.State)
			}
		})
		t.Run("hard delete "+state+" rejected", func(t *testing.T) {
			task, iid := makeTask("终态硬删 " + state)
			if err := task.Store.SetIntentState(iid, state); err != nil {
				t.Fatal(err)
			}
			_, err := s.applyIntentControl(context.Background(), task, iid, "cancel", "测试清理", "hard")
			if err == nil {
				t.Fatalf("%s 物理删除应被拒绝（终态意图可能支撑共享 fact）", state)
			}
			if !strings.Contains(err.Error(), "소프트 삭제") {
				t.Fatalf("错误应引导用软删除: %v", err)
			}
		})
	}

	// open은 여전히 두 모드 모두 삭제 가능(회귀).
	t.Run("open both modes", func(t *testing.T) {
		task, iid := makeTask("open 删除回归")
		if _, err := s.applyIntentControl(context.Background(), task, iid, "cancel", "测试", ""); err != nil {
			t.Fatalf("open 软删: %v", err)
		}
		task2, iid2 := makeTask("open 硬删回归")
		res, err := s.applyIntentControl(context.Background(), task2, iid2, "cancel", "测试", "hard")
		if err != nil {
			t.Fatalf("open 硬删: %v", err)
		}
		if res.Deleted == nil {
			t.Fatal("硬删应返回级联清理统计")
		}
	})
}
