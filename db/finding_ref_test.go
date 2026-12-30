package db

import (
	"context"
	"errors"
	"testing"
)

// 5묶음 A1 회귀: findings.id와 node_id 두 독립 시퀀스가 겹칠 때 기준 없는 인자는 쓰기를
// 거부해야 하며(ErrFindingIDAmbiguous) 보고서를 다른(작업이 다를 수도 있는) 기록에 조용히 쓰면 안 됨.
// DB에 자연 겹침 쌍이 없으면 능동으로 만듦(INSERT에서 id를 명시해 기존 node_id 값 재사용).
func TestSetFindingReportVersionAmbiguousIDRejected(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	ctx := context.Background()
	tk, err := d.CreateTask("ref 撞号 fixture", "fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.DeleteTaskCascade(tk.ID, true, true) })
	ts := d.Exploration(tk.ExplorationID)
	nodeA, err := ts.AddNode("fact", map[string]any{"summary": "批五 A1 撞号构造：nodeA 的证据原文，包含命令输出与响应片段，长度足够"}, 5, "confirmed", "t", nil)
	if err != nil {
		t.Fatal(err)
	}
	nodeB, err := ts.AddNode("fact", map[string]any{"summary": "批五 A1 撞号构造：nodeB 的证据原文，长度足够"}, 5, "confirmed", "t", nil)
	if err != nil {
		t.Fatal(err)
	}

	// 撞号对：F_A(id=nodeA) node_id=nodeB；F_B(id=nodeB) node_id=nodeA。
	// resolve(nodeA)：byRecord(id=nodeA)=F_A、byNode(node_id=nodeA)=F_B → 两行不同 → 拒绝。
	nodeAID, err := d.AddFinding(tk.ID, nodeA, "注入", "A 记录", "high", "A 摘要", "A 可复现证据原文，包含命令输出与响应片段，长度足够", "t", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = nodeAID
	_, err = d.AddFinding(tk.ID, nodeB, "注入", "B 记录", "high", "B 摘要", "B 可复现证据原文，包含命令输出与响应片段，长度足够", "t", nil)
	if err != nil {
		t.Fatal(err)
	}
	// 번호가 겹치는 기록 R: id=nodeA(마침 nodeA 기록의 node_id 값), node_id=nodeB.
	if _, err := d.Exec(`INSERT INTO findings(id,task_id,node_id,vulnclass,name,severity,summary,evidence,worker,asset_ids,fingerprint)
VALUES ($1,$2,$3,'注入','R 撞号构造','high','批五 A1 撞号构造记录','构造证据原文','t','[]','fp-ref-ambiguous')`,
		nodeA, tk.ID, nodeB); err != nil {
		t.Fatalf("构造撞号记录失败: %v", err)
	}
	if _, err := d.Exec(`SELECT setval(pg_get_serial_sequence('findings','id'), GREATEST((SELECT MAX(id) FROM findings), $1))`, nodeA); err != nil {
		t.Fatal(err)
	}
	recordID := nodeA

	// 기준 없음(Auto): 서로 다른 두 기록에 적중 → 거부하고 둘 다 안 씀.
	if _, err := d.SetFindingReportVersion(ctx, FindingRef{ID: recordID}, "撞号报告", nil); !errors.Is(err, ErrFindingIDAmbiguous) {
		t.Fatalf("want ErrFindingIDAmbiguous, got %v", err)
	}
	for _, id := range []int64{recordID, nodeA} {
		var rep string
		if err := d.QueryRow(`SELECT COALESCE(report,'') FROM findings WHERE id=$1`, id).Scan(&rep); err != nil {
			t.Fatal(err)
		}
		if rep == "撞号报告" {
			t.Fatalf("ambiguous id %d must not write either row", id)
		}
	}

	// 명시 기준(record): 기준대로 기록 자체에 정확히 적중, 충돌도 모호도 없음.
	if _, err := d.SetFindingReportVersion(ctx, FindingRef{ID: recordID, Kind: FindingRefRecord}, "显式口径报告", nil); err != nil {
		t.Fatalf("record-kind write: %v", err)
	}
	var rep string
	if err := d.QueryRow(`SELECT report FROM findings WHERE id=$1`, recordID).Scan(&rep); err != nil {
		t.Fatal(err)
	}
	if rep != "显式口径报告" {
		t.Fatalf("record-kind report not written: %q", rep)
	}
}
