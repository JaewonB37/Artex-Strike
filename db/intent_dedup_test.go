package db

import (
	"testing"
)

// 정규화는 대소문자, 공백, 중영문 문장 부호를 없애야 함 — 아니면 같은 말이 부호만 바꿔도 두 개로 판정.
func TestNormalizeIntentText(t *testing.T) {
	same := []string{
		"扫描 8080 端口",
		"扫描8080端口",
		"扫描 8080 端口。",
		"  扫描 8080 端口 !! ",
	}
	want := normalizeIntentText(same[0])
	for _, s := range same {
		if got := normalizeIntentText(s); got != want {
			t.Errorf("normalize(%q)=%q，期望 %q", s, got, want)
		}
	}
	if normalizeIntentText("扫描8080端口") == normalizeIntentText("扫描443端口") {
		t.Error("不同端口不该归一化成同一个串")
	}
}

// FindSimilarOpenIntent는 디스패치 중복 제거: 같은 작업에서 매우 비슷한 open/running 의도는 다시 내리지 않음.
func TestFindSimilarOpenIntent(t *testing.T) {
	dsn, _, err := TestDSN()
	if err != nil || dsn == "" {
		t.Skip("requires ARTEX_PG_DSN")
	}
	d, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	expID, err := d.CreateExploration("dedup intent test", "goal")
	if err != nil {
		t.Fatal(err)
	}
	ts := d.Exploration(expID)

	id, err := ts.AddIntent(map[string]any{"summary": "对 example.com 做目录爆破"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}

	// 문장 부호/공백만 다름 → 중복
	if got, _, ok, err := ts.FindSimilarOpenIntent("对 example.com 做目录爆破。"); err != nil || !ok {
		t.Fatalf("标点差异应判定为重复：ok=%v err=%v", ok, err)
	} else if got != id {
		t.Fatalf("应返回已有意图 id=%d，得到 %d", id, got)
	}

	// 명확히 다른 방향 → 중복 아님
	if _, _, ok, err := ts.FindSimilarOpenIntent("对 example.com 做子域名枚举"); err != nil || ok {
		t.Fatalf("不同方向不该判重：ok=%v err=%v", ok, err)
	}

	// 의도 완료 후에는 중복 판정에 안 참여(다시 내릴 수 있음)
	if err := ts.SetIntentState(id, "done"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, _ := ts.FindSimilarOpenIntent("对 example.com 做目录爆破"); ok {
		t.Fatal("已完成的意图不该再挡住新意图")
	}
}
