package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/JaewonB37/Artex-Strike/db"
)

// 이어가기 세대 상한은 반드시 **쓰기 경로**에서 실제로 적용돼야 함 — 단위 테스트로 세대 계산만 덮으면 부족하고
// addOneIntent가 세대 초과 이어가기를 거부하는지 검증해야 함.
//
// 회귀 배경: 이어가기 사슬에 게이트가 없어 운영에서 3세대 이어가기(#635 → #578 → #660)가 나왔고
// 세대마다 컨텍스트를 처음부터 다시 만들며 같은 파일을 반복해 읽고 같은 자산을 반복해 훑음.
func TestAddIntentRejectsContinuationBeyondDepth(t *testing.T) {
	d := testDB(t)
	task, err := d.CreateTask("续代数测试", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	store := d.Exploration(task.ExplorationID)
	tools := NewToolSet(store, "planner")
	tools.SetTaskID(task.ID)

	// 사슬 만들기: intent1 → intent2 → intent3, 각 항이 앞 항을 이어감.
	prevID, err := tools.addOneIntent(intentItem{Summary: "第一代：探某个方向"})
	if err != nil {
		t.Fatalf("第一代: %v", err)
	}
	mkID := func(id int64) json.RawMessage {
		b, _ := json.Marshal(id)
		return b
	}
	for gen := 2; gen <= maxContinuationDepth; gen++ {
		next, err := tools.addOneIntent(intentItem{
			Summary:   "接续第 " + string(rune('0'+gen)) + " 代",
			Continues: []json.RawMessage{mkID(prevID)},
		})
		if err != nil {
			t.Fatalf("第 %d 代接续应被允许（上限 %d）: %v", gen, maxContinuationDepth, err)
		}
		prevID = next
	}
	// 한 세대 더 이으면 초과.
	if _, err := tools.addOneIntent(intentItem{
		Summary:   "接续第 " + string(rune('0'+maxContinuationDepth+1)) + " 代",
		Continues: []json.RawMessage{mkID(prevID)},
	}); err == nil {
		t.Fatalf("接续代数超过 %d 应被拒绝", maxContinuationDepth)
	} else if !strings.Contains(err.Error(), "이어 가기 세대") {
		t.Fatalf("拒绝原因应说明是接续代数超限: %v", err)
	}
}

// 이어가기 세대는 **노드에 기록**돼야 planner가 읽을 수 있음(데이터 계층에서 계산 가능한 전제).
func TestAddIntentRecordsContinuationDepth(t *testing.T) {
	d := testDB(t)
	task, err := d.CreateTask("续代数记录", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	store := d.Exploration(task.ExplorationID)
	tools := NewToolSet(store, "planner")
	tools.SetTaskID(task.ID)

	first, err := tools.addOneIntent(intentItem{Summary: "首探"})
	if err != nil {
		t.Fatal(err)
	}
	mkID := func(id int64) json.RawMessage {
		b, _ := json.Marshal(id)
		return b
	}
	second, err := tools.addOneIntent(intentItem{
		Summary:   "接续首探",
		Continues: []json.RawMessage{mkID(first)},
	})
	if err != nil {
		t.Fatal(err)
	}
	node, err := store.GetNode(second)
	if err != nil || node == nil {
		t.Fatalf("取接续意图失败: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(node.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if got := continuationDepthOf(node); got != 2 {
		t.Fatalf("接续意图的代数应为 2,got %d", got)
	}
	if payload["continues"] == nil {
		t.Error("接续意图应记录 continues")
	}
}

// 의도 summary가 초장문이면 잘라야 함 — 긴 summary 때문에 planner 판단이 왜곡
// （길면 → 「곧 된다」고 느끼기 쉬움 → 이어 배정 → 더 길어짐, 양성 피드백).
func TestAddIntentClampsLongSummary(t *testing.T) {
	d := testDB(t)
	task, err := d.CreateTask("summary 截断", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	store := d.Exploration(task.ExplorationID)
	tools := NewToolSet(store, "planner")
	tools.SetTaskID(task.ID)

	long := "目标主机 10.0.0.1 的登录面探测与默认口令尝试，附带大量重复叙述" +
		strings.Repeat("补充说明细节", 200)
	id, err := tools.addOneIntent(intentItem{Summary: long})
	if err != nil {
		t.Fatal(err)
	}
	node, err := store.GetNode(id)
	if err != nil || node == nil {
		t.Fatalf("取意图失败: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(node.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	got, _ := payload["summary"].(string)
	if utf8.RuneCountInString(got) > maxIntentSummaryRunes+40 {
		t.Fatalf("summary 未被截断: %d rune", utf8.RuneCountInString(got))
	}
	if !strings.HasPrefix(got, "目标主机 10.0.0.1") {
		t.Errorf("截断应保留头部: %q", got[:min(40, len(got))])
	}
}

// continues는 **의도** 노드만 가리킬 수 있음 — fact를 가리키면 거부.
func TestAddIntentRejectsContinuesToNonIntent(t *testing.T) {
	d := testDB(t)
	task, err := d.CreateTask("continues 校验", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	store := d.Exploration(task.ExplorationID)
	tools := NewToolSet(store, "planner")
	tools.SetTaskID(task.ID)

	factID, err := store.AddNode(db.KindFact, map[string]any{"summary": "一个事实"}, 0, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(factID)
	if _, err := tools.addOneIntent(intentItem{
		Summary:   "接续一个 fact（非法）",
		Continues: []json.RawMessage{b},
	}); err == nil {
		t.Fatal("continues 指向 fact 应被拒绝")
	}
}

// continues가 없는 id를 가리키면 거부해야 함(조용히 무시하지 않음).
func TestAddIntentRejectsUnknownContinues(t *testing.T) {
	d := testDB(t)
	task, err := d.CreateTask("continues 未知", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	store := d.Exploration(task.ExplorationID)
	tools := NewToolSet(store, "planner")
	tools.SetTaskID(task.ID)

	b, _ := json.Marshal(int64(999999))
	if _, err := tools.addOneIntent(intentItem{
		Summary:   "接续一个不存在的意图",
		Continues: []json.RawMessage{b},
	}); err == nil {
		t.Fatal("continues 指向不存在的节点应被拒绝")
	}
}
