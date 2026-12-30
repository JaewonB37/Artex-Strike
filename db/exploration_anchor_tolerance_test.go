package db

import (
	"testing"
)

// 앵커가 없는 자산을 참조해도 노드 자체는 그대로 써야 함.
//
// 회귀 배경(2026-10-21 운영 사고): worker가 record_fact로 탐색 사실을 되써 넣는데
// asset_ids에 없는 자산 id가 섞임(모델이 기억으로 지어냈거나 자산이 삭제됨).
// exploration_anchors.asset_id에 FK REFERENCES assets(id)가 있어 INSERT가
//
//	ERROR: insert or update on table "exploration_anchors" violates foreign key
//	       constraint "exploration_anchors_asset_id_fkey" (SQLSTATE 23503)
//
// 를 내고, AddNode는 노드 INSERT와 앵커 INSERT를 **같은 트랜잭션**에 둠 — 앵커가 실패하면
// 트랜잭션 전체가 롤백돼 **사실 노드가 모델이 애써 탐지한 결론과 함께 사라짐**. planner가
// 이 사실을 못 봐 같은 방향을 다시 탐지해 순전히 헛수고.
//
// 올바른 의미: 앵커는 「선택적 출처 간선」이지 사실의 담체가 아님. 앵커가 가리키는 자산이 없으면
// 잃는 것은 간선이지 사실이 아님.
func TestAddNodeSkipsMissingAssetAnchors(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	expID, err := d.CreateExploration("test", "锚点容错")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	es := d.Exploration(expID)

	// 실제 존재하는 자산 하나 + 절대 없는 자산 id 하나.
	realID, err := d.Assets().UpsertRootDomain(UpsertRootDomainReq{Domain: "anchor-ok.example"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM assets WHERE id=$1`, realID) })
	const missingID = int64(999999999)

	// fact 하나를 쓰며 존재하는 자산과 없는 자산에 동시에 앵커.
	nodeID, err := es.AddNode(KindFact, map[string]any{"summary": "锚点里有坏 id 也要写成"}, 5, "confirmed", "worker-1", []int64{realID, missingID})
	if err != nil {
		t.Fatalf("AddNode must not fail on a missing asset anchor: %v", err)
	}
	if nodeID <= 0 {
		t.Fatalf("node id = %d, want > 0", nodeID)
	}

	// 노드는 실제로 DB에 저장돼야 함(회귀 대상 경로).
	var cnt int
	if err := d.QueryRow(`SELECT count(*) FROM exploration_nodes WHERE id=$1 AND kind='fact'`, nodeID).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 1 {
		t.Fatalf("fact node persisted = %d, want 1", cnt)
	}

	// 진짜 앵커는 보존해야 함.
	var anchored int
	if err := d.QueryRow(`SELECT count(*) FROM exploration_anchors WHERE node_id=$1 AND asset_id=$2`, nodeID, realID).Scan(&anchored); err != nil {
		t.Fatal(err)
	}
	if anchored != 1 {
		t.Errorf("valid asset anchor kept = %d, want 1", anchored)
	}

	// 없는 자산의 댕글링 앵커 행이 남으면 안 됨.
	var dangling int
	if err := d.QueryRow(`SELECT count(*) FROM exploration_anchors WHERE node_id=$1 AND asset_id=$2`, nodeID, missingID).Scan(&dangling); err != nil {
		t.Fatal(err)
	}
	if dangling != 0 {
		t.Errorf("dangling anchor = %d, want 0", dangling)
	}
}

// AddIntent도 같은 AddNode 경로라 나쁜 앵커가 의도 쓰기를 마찬가지로 뚫으면 안 됨 —
// 의도를 못 쓰면 탐색 방향이 바로 사라져 사실 유실보다 심각.
func TestAddIntentSkipsMissingAssetAnchors(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	expID, err := d.CreateExploration("test", "意图锚点容错")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	es := d.Exploration(expID)

	intentID, err := es.AddIntent(map[string]any{"summary": "锚点含坏 id 的意图"}, 5, []int64{999999998}, "planner")
	if err != nil {
		t.Fatalf("AddIntent must not fail on a missing asset anchor: %v", err)
	}
	if intentID <= 0 {
		t.Fatalf("intent id = %d, want > 0", intentID)
	}

	// 의도는 실제로 frontier에 들어가야 함(worker가 가져갈 수 있음).
	fr, err := es.Frontier(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(fr) != 1 || fr[0].ID != intentID {
		t.Fatalf("frontier = %+v, want the intent to survive", fr)
	}
}
