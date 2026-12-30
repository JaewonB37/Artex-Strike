package server

import (
	"testing"
	"time"
)

// 엔지니어링 검토 3묶음 B2(내부판 v0.12.80 장점): 정체 watchdog — running 의도가 문턱 넘게
// 진전 없음 → 경고 활동 쓰기 + 중복 제거. 문턱 0=끔. 공개판에는 의도 임대가 없어 watchdog이 유일한
// 시간 차원 대비, 임대 분기 없음.
func TestIntentStallTickWarnsAndDedups(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	pg := s.m.pg
	if pg == nil {
		t.Skip("no pg")
	}
	resetStallWarned()
	prevMins, hadMins, _ := pg.GetSetting("intent_stall_minutes")
	t.Cleanup(func() {
		if hadMins {
			_ = pg.SetSetting("intent_stall_minutes", prevMins)
		} else {
			_, _ = pg.Exec(`DELETE FROM settings WHERE key='intent_stall_minutes'`)
		}
		resetStallWarned()
	})
	_ = pg.SetSetting("intent_stall_minutes", "60")

	var expID int64
	if err := pg.QueryRow(`INSERT INTO explorations(goal) VALUES ('stall-watchdog-test') RETURNING id`).Scan(&expID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.Exec(`DELETE FROM explorations WHERE id=$1`, expID) })
	var nID int64
	old := time.Now().Add(-3 * time.Hour)
	if err := pg.QueryRow(`INSERT INTO exploration_nodes(exploration_id, kind, state, updated_at) VALUES ($1,'intent','running',$2) RETURNING id`, expID, old).Scan(&nID); err != nil {
		t.Fatal(err)
	}

	if n := s.engine.intentStallTick(time.Now()); n < 1 {
		t.Fatalf("停滞意图应告警（至少本用例的 1 条），got %d", n)
	}
	var cnt int
	if err := pg.QueryRow(`SELECT count(*) FROM activity WHERE node_id=$1 AND kind='stall_watchdog'`, nID).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 1 {
		t.Fatalf("告警活动条数=%d, want 1", cnt)
	}
	// 중복 제거: 같은 의도는 1시간 안에 다시 경고 안 함(공유 DB에 다른 잔여 의도가 있을 수 있어 이 사례의 노드로 셈).
	s.engine.intentStallTick(time.Now())
	if err := pg.QueryRow(`SELECT count(*) FROM activity WHERE node_id=$1 AND kind='stall_watchdog'`, nID).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 1 {
		t.Fatalf("去重失败：本用例 node 告警活动=%d, want 1", cnt)
	}
	// 문턱 0 = 끔.
	_ = pg.SetSetting("intent_stall_minutes", "0")
	resetStallWarned()
	if n := s.engine.intentStallTick(time.Now()); n != 0 {
		t.Fatalf("阈值 0 应关闭，warned=%d", n)
	}
}
