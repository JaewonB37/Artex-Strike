package db

import (
	"testing"
)

// agent의 단일 run 벽시계 예산의 **씨앗 기본**은 1200s(20분)여야 함.
//
// 이 값을 잠그는 이유(2026-10-21 수정):
//
// 업스트림 POJUN-upstream의 씨앗 기본이 1200s이며 「짧은 run → exhausted →
// 계획자가 trace로 진행 판단 → 이어 보내기나 방법 바꾸기」의 잰걸음 닫힌 고리.
//
// 우리는 2026-10-20에 3600s로 옮겼는데 이유는 「의도 89개 exhausted 대 done 8개
// → 너무 빠듯」. 그 귀인은 틀림: exhausted는 실패 신호가 아니라 「이 작은 걸음이 덜 끝남」
// 신호. 3600s로 늘리면 오히려 고리가 깨짐 — run이 1시간까지 끌려 거의 모두
// 강제 상한에 걸리고 계획자는 모두 「실행 타임아웃」 → 같은 사슬 이어 보내기 → 실측 4.1시간
// 머신 시간에 사실 산출 0.
//
// 당시 다른 간섭 요인(컨텍스트 창 200K → 1M)은 따로 고쳤음. 두 변수가 섞인 걸
// 하나에 귀인한 것이 이번 헛걸음의 근원. 이 테스트는 세 번째 변경을 방지.
func TestBuiltinAgentsUseSeedRunSeconds(t *testing.T) {
	// 내장 agent는 모두 run_seconds를 명시하지 않음(nil → 씨앗 기본 적용).
	// pentest만 예외: 0=무제한을 명시(혼자 침투 사슬 전체를 끝내며
	// 단일 run 벽시계에 끊기면 안 됨).
	for _, a := range builtinAgents {
		if a.key == "pentest" {
			if a.runSeconds == nil {
				t.Error("pentest 应显式设 run_seconds=0（不限时），实际是 nil")
			} else if *a.runSeconds != 0 {
				t.Errorf("pentest 的 run_seconds = %d, want 0", *a.runSeconds)
			}
			continue
		}
		if a.runSeconds != nil {
			t.Errorf("内置 agent %q 显式指定了 run_seconds=%d —— 应留 nil 走种子默认（1200），"+
				"否则调种子默认值时它不会跟着变", a.key, *a.runSeconds)
		}
	}
}

// 마이그레이션 방향은 3600→1200(run 단축)이어야 하며 반대가 아님.
//
// 이것이 잠그는 것은 【방향】— 이전의 1200→3600 마이그레이션이 헛걸음의 근원이었고 일회성
// 마이그레이션이라 한 번 돌면 끝이라 사후에 방향이 맞았는지 검증 불가. 재작성 로직을 applyAgentRunSeconds로
// 뽑아야 단위 테스트에서 직접 검증 가능.
func TestApplyAgentRunSecondsDirection(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	// key는 CHECK (key ~ '^[a-z][a-z0-9_]*$')에 맞아야 함.
	const key = "runsec_migrate_test"
	if _, err := d.Exec(`DELETE FROM agents WHERE key=$1`, key); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO agents(key,name,description,role,builtin,enabled,run_seconds)
VALUES ($1,'t','t','assistant',false,true,3600)`, key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM agents WHERE key=$1`, key) })

	// 마이그레이션 방향: 3600 → 1200.
	if err := d.applyAgentRunSeconds(3600, 1200); err != nil {
		t.Fatalf("applyAgentRunSeconds: %v", err)
	}

	var got int
	if err := d.QueryRow(`SELECT run_seconds FROM agents WHERE key=$1`, key).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != 1200 {
		t.Errorf("run_seconds = %d, want 1200（迁移方向必须是 3600→1200）", got)
	}
}

// 「여전히 옛 값」인 행만 변경: 사용자가 직접 조정한 인스턴스는 그대로.
func TestApplyAgentRunSecondsOnlyTouchesMatchingRows(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	rows := []struct {
		key  string
		secs int
	}{
		{"runsec_keep_a", 900},  // 사용자 조정 → 안 건드림
		{"runsec_move_b", 3600}, // 옛 기본값 → 1200으로
	}
	for _, r := range rows {
		if _, err := d.Exec(`DELETE FROM agents WHERE key=$1`, r.key); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(`INSERT INTO agents(key,name,description,role,builtin,enabled,run_seconds)
VALUES ($1,'t','t','assistant',false,true,$2)`, r.key, r.secs); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, r := range rows {
			d.Exec(`DELETE FROM agents WHERE key=$1`, r.key)
		}
	})

	if err := d.applyAgentRunSeconds(3600, 1200); err != nil {
		t.Fatalf("applyAgentRunSeconds: %v", err)
	}

	for _, r := range rows {
		var got int
		if err := d.QueryRow(`SELECT run_seconds FROM agents WHERE key=$1`, r.key).Scan(&got); err != nil {
			t.Fatal(err)
		}
		want := r.secs
		if r.secs == 3600 {
			want = 1200
		}
		if got != want {
			t.Errorf("%s: run_seconds = %d, want %d", r.key, got, want)
		}
	}
}
