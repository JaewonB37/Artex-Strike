package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/JaewonB37/Artex-Strike/db"
)

// record_fact가 없는 asset id를 받았을 때: 사실은 반드시 써야 하고 모델에게
// 그 id가 없음을 알려야 함.
//
// 회귀 배경(2026-10-21 운영 사고): 모델이 기억으로 asset id를 지어내 record_fact가
// FK 제약에 바로 걸려 오류가 났고 사실 전체가 앵커와 함께 롤백돼 사라짐 — planner가 이 사실을 못 봐
// 같은 방향을 다시 탐지. 모델도 자기 id가 가짜임을 몰라 다음에도 사용.
//
// 수정은 두 계층: db 계층은 댕글링 앵커를 건너뛰고(사실 보존), 도구 계층은 무효 id를 모델에 알림
// （list_assets로 조회한 진짜 id를 쓰게).
func TestRecordFactReportsMissingAssetIDs(t *testing.T) {
	d := testDB(t)
	defer d.Close()

	task, err := d.CreateTask("fact-asset-hint", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })

	exp, err := d.CreateExploration("fact-asset-hint", "goal")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM explorations WHERE id=$1`, exp) })
	store := d.Exploration(exp)

	intentID, err := store.AddIntent(map[string]any{"summary": "探测某接口"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}

	assets := d.Assets()
	realID, err := assets.UpsertRootDomain(db.UpsertRootDomainReq{Domain: "fact-hint-host.invalid", TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = assets.DeleteByIDs([]int64{realID}) })

	tools := NewToolSet(store, "worker")
	tools.SetTaskID(task.ID)
	tools.SetAssetStore(assets, assets.Companies())

	const missingID = int64(987654321)
	input := fmt.Sprintf(`{"summary":"引用了假资产 id 的事实","intent_id":%d,"asset_ids":[%d,%d]}`, intentID, realID, missingID)

	tool := tools.recordFact()
	res, err := tool.Call(context.Background(), json.RawMessage(input), nil)
	if err != nil {
		t.Fatalf("record_fact must not fail on a missing asset id: %v", err)
	}
	text := res.Flatten()

	// 사실은 실제로 DB에 저장돼야 함.
	facts, err := store.ListByKind(db.KindFact, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts) != 1 {
		t.Fatalf("facts persisted = %d, want 1", len(facts))
	}

	// 진짜 자산의 앵커는 유지해야 함.
	var anchored int
	if err := d.QueryRow(`SELECT count(*) FROM exploration_anchors WHERE node_id=$1 AND asset_id=$2`, facts[0].ID, realID).Scan(&anchored); err != nil {
		t.Fatal(err)
	}
	if anchored != 1 {
		t.Errorf("valid asset anchor = %d, want 1", anchored)
	}

	// 가짜 id는 반환에 나와야 함 — 모델이 어디가 틀렸는지 알아야 함.
	if !strings.Contains(text, fmt.Sprint(missingID)) {
		t.Errorf("tool result must mention the missing asset id %d; got: %s", missingID, text)
	}
	if !strings.Contains(text, "list_assets") {
		t.Errorf("tool result must point the model at list_assets; got: %s", text)
	}
}

// 모든 asset id가 유효하면 반환에 불필요한 경고가 없어야 함 — 모델 컨텍스트 오염 방지.
func TestRecordFactNoWarningWhenAssetsValid(t *testing.T) {
	d := testDB(t)
	defer d.Close()

	task, err := d.CreateTask("fact-asset-ok", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })

	exp, err := d.CreateExploration("fact-asset-ok", "goal")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM explorations WHERE id=$1`, exp) })
	store := d.Exploration(exp)

	assets := d.Assets()
	realID, err := assets.UpsertRootDomain(db.UpsertRootDomainReq{Domain: "fact-ok-host.invalid", TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = assets.DeleteByIDs([]int64{realID}) })

	tools := NewToolSet(store, "worker")
	tools.SetTaskID(task.ID)
	tools.SetAssetStore(assets, assets.Companies())

	input := fmt.Sprintf(`{"summary":"锚点全有效的事实","asset_ids":[%d]}`, realID)
	tool := tools.recordFact()
	res, err := tool.Call(context.Background(), json.RawMessage(input), nil)
	if err != nil {
		t.Fatalf("record_fact: %v", err)
	}
	text := res.Flatten()
	if strings.Contains(text, "不存在") {
		t.Errorf("no warning expected when every asset id is valid; got: %s", text)
	}
	if !strings.Contains(text, "fact recorded") {
		t.Errorf("unexpected result shape: %s", text)
	}
}

var _ = actool.CoreTool(nil)
