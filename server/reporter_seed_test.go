package server

import (
	"testing"

	"github.com/JaewonB37/Artex-Strike/db"
)

// reporter의 seed는 settings flag로 「1회성」을 지킨다. flag=true일 때 바로 return하므로,
// **agent는 존재하지만 트리거가 누락된** 상황에서는 영원히 복구되지 않는다.
//
// 실측으로 밟은 문제(2026-10-21 전체 초기화): TRUNCATE ... CASCADE가 agent_triggers까지 연쇄 삭제하면서
// reporter의 report_finding 트리거가 사라졌는데 flag는 여전히 true였다.
// 결과: 취약점 보고 후 보고 에이전트가 자동으로 트리거되지 않음 → 트래픽 증거를 확인·바인딩할 주체가 없음 →
// 보고서의 HTTP 증거가 모두 누락(traffic_evidence_snapshots / finding_traffic_bindings 모두 0건).
//
// 수정 방법: flag=true일 때도 「누락 항목 채우기」를 한 번 수행하고, 이미 존재하는 항목은 덮어쓰지 않는다.
func TestSeedReporterAgentRepairsMissingTrigger(t *testing.T) {
	dsn, _, err := db.TestDSN()
	if err != nil {
		t.Skipf("no database config (%v) — skipping", err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer pg.Close()

	// 격리: reporter의 트리거와 flag를 백업하고 테스트 종료 후 복원한다.
	origTriggers, err := pg.ListTriggersFor("reporter")
	if err != nil {
		t.Fatal(err)
	}
	origFlag, _, _ := pg.GetSetting("reporter_agent_seed_v1")
	t.Cleanup(func() {
		for _, tr := range origTriggers {
			_ = pg.DeleteTrigger(tr.ID)
		}
		for _, tr := range origTriggers {
			_, _ = pg.CreateTrigger(&db.AgentTrigger{
				AgentKey:        tr.AgentKey,
				Enabled:         tr.Enabled,
				IntervalSec:     tr.IntervalSec,
				OnToolCall:      tr.OnToolCall,
				ToolNames:       tr.ToolNames,
				ToolCallMessage: tr.ToolCallMessage,
			})
		}
		_ = pg.SetSetting("reporter_agent_seed_v1", origFlag)
	})

	// 전제: reporter agent 존재, flag=true, 트리거 전부 삭제.
	if _, err := pg.GetAgentByKey("reporter"); err != nil {
		t.Skipf("reporter agent missing (%v) — skipping", err)
	}
	for _, tr := range origTriggers {
		if err := pg.DeleteTrigger(tr.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := pg.SetSetting("reporter_agent_seed_v1", "true"); err != nil {
		t.Fatal(err)
	}
	if list, _ := pg.ListTriggersFor("reporter"); len(list) != 0 {
		t.Fatalf("precondition: triggers should be empty, got %d", len(list))
	}

	// seed 실행 —— flag가 이미 true라 기존 구현은 바로 return한다(트리거가 복구되지 않음).
	s := &Server{m: &Manager{pg: pg}}
	s.seedReporterAgent()

	list, err := pg.ListTriggersFor("reporter")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tr := range list {
		if tr.OnToolCall && containsString(tr.ToolNames, "report_finding") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("report_finding trigger was not repaired: %+v", list)
	}
}
