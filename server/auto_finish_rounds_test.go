package server

import (
	"strings"
	"testing"
)

// auto_rounds의 「산출이 있으면 연장」(7묶음 A14, 내부판 v0.12.71 장점). 작업 #110이
// 40라운드에서 강제 마무리될 때 거의 1시간 고위험이 계속 늘고 있었고 의도 4개의 되써 넣기 0 — 상한의 본뜻은
// 헛돌며 돈 태우기 방지이지 아직 산출 중인 작업을 죽이는 게 아님. 이 파일은 예산 추적기의 기록/연장/마무리 판정 전체를 검증.

func TestRoundsBudgetObserve(t *testing.T) {
	b := newRoundsBudgetTracker(40)
	// 같은 라운드 중복 기록(실패 라운드는 성공 라운드 번호를 안 올림)은 마지막을 덮음.
	b.observe(progressPoint{round: 1, facts: 3})
	b.observe(progressPoint{round: 1, facts: 5})
	if got := b.hist[len(b.hist)-1]; got.facts != 5 || len(b.hist) != 1 {
		t.Fatalf("同轮记录应覆盖：hist=%+v", b.hist)
	}
	// 라운드 번호 후퇴(카운터 초기화)는 새 세대라 옛 이력을 버려야 함 — 아니면 연장 판정이
	// 지난 세대의 산출을 기준선으로 씀.
	b.observe(progressPoint{round: 2, facts: 6})
	b.observe(progressPoint{round: 1, facts: 1})
	if len(b.hist) != 1 || b.hist[0].round != 1 {
		t.Fatalf("轮号回退应清空历史：hist=%+v", b.hist)
	}
	// 이력은 창+1건만 보존, 기준선은 항상 창 가장자리.
	for r := int64(2); r <= 30; r++ {
		b.observe(progressPoint{round: r, facts: r})
	}
	if len(b.hist) > roundsProgressWindow+1 {
		t.Fatalf("历史应截断到 %d 条，实际 %d", roundsProgressWindow+1, len(b.hist))
	}
}

func TestRoundsBudgetProductive(t *testing.T) {
	b := newRoundsBudgetTracker(40)
	// 기준선: 10라운드 facts=10, findings=2, tested=3.
	b.observe(progressPoint{round: 10, facts: 10, findings: 2, tested: 3})
	cases := []struct {
		name string
		p    progressPoint
		want bool
	}{
		// 사실 하나는 산출이 아님: 「의도 실행 불가」의 부정 사실도 facts에 들어감.
		{"single-fact-not-productive", progressPoint{round: 20, facts: 11}, false},
		{"two-facts-productive", progressPoint{round: 20, facts: 12}, true},
		{"new-finding-productive", progressPoint{round: 20, findings: 3}, true},
		{"new-tested-productive", progressPoint{round: 20, tested: 4}, true},
		{"flat-not-productive", progressPoint{round: 20, facts: 10, findings: 2, tested: 3}, false},
		{"regress-not-productive", progressPoint{round: 20, facts: 5, findings: 1, tested: 1}, false},
	}
	for _, tc := range cases {
		b.hist = append(b.hist[:1], tc.p)
		if got := b.productive(20); got != tc.want {
			t.Fatalf("%s: productive=%v want=%v", tc.name, got, tc.want)
		}
	}
	// 이력이 현재 하나뿐(프로세스 재시작 후 첫 라운드에 만료)이면 비교할 기준선이 없어 산출 없음으로 마무리.
	b2 := newRoundsBudgetTracker(40)
	b2.observe(progressPoint{round: 40, facts: 999, findings: 999, tested: 999})
	if b2.productive(40) {
		t.Fatal("无基线时 productive 应为 false（宁可早收也不凭空延长）")
	}
}

func TestRoundsBudgetExtend(t *testing.T) {
	// 보폭 = 설정 값의 1/4(최소 5), 강제 상한 = 설정×3.
	b := newRoundsBudgetTracker(40)
	if _, ok := b.extend(); !ok || b.limit != 50 {
		t.Fatalf("40 的第一步延长应到 50，实际 %d", b.limit)
	}
	if _, ok := b.extend(); !ok || b.limit != 60 {
		t.Fatalf("第二步应到 60，实际 %d", b.limit)
	}
	b.limit = 115 // 강제 상한 가장자리까지: 범위 넘는 보폭은 강제 상한에 조임
	if _, ok := b.extend(); !ok || b.limit != 120 {
		t.Fatalf("越界延长应夹到硬上限 120，实际 %d", b.limit)
	}
	// 이미 강제 상한: 더할 보폭 없음, 그대로.
	if _, ok := b.extend(); ok || b.limit != 120 {
		t.Fatalf("硬上限处 extend 应 no-op，实际 %d", b.limit)
	}
	// 설정 0=무제한: 연장 스위치 무효(roundsDecision의 reached가 이미 막음), extend 동작 안 함.
	zero := newRoundsBudgetTracker(0)
	if _, ok := zero.extend(); ok {
		t.Fatal("base=0（不限轮数）不应延长")
	}
	// 작은 설정: 보폭 하한 5.
	small := newRoundsBudgetTracker(8)
	if _, ok := small.extend(); !ok || small.limit != 13 {
		t.Fatalf("8 的步长应为下限 5，实际 %d", small.limit)
	}
}

func TestRoundsBudgetRebase(t *testing.T) {
	b := newRoundsBudgetTracker(40)
	b.extend()
	if b.limit == b.base {
		t.Fatal("前置：应已延长")
	}
	// 사용자가 상한을 줄임: 연장해 준 한도는 0으로 해야 하며 옛 설정의 예산을 이어 쓰면 안 됨.
	b.rebase(20)
	if b.base != 20 || b.limit != 20 {
		t.Fatalf("rebase 后应回到配置值：base=%d limit=%d", b.base, b.limit)
	}
	// 같은 값 rebase는 멱등(라운드마다 roundsBudgetFor가 호출).
	b.extend()
	b.rebase(20)
	if b.limit == 20 {
		t.Fatal("同值 rebase 不应清掉本次延长")
	}
}

func TestRoundsDecision(t *testing.T) {
	// 스위치 끔: 설정 라운드대로 엄격 마무리(v0.12.71 이전 동작).
	strict := newRoundsBudgetTracker(40)
	for r := int64(1); r <= 40; r++ {
		strict.observe(progressPoint{round: r, findings: r})
	}
	settle, detail, limit := roundsDecision(strict, 40, false)
	if !settle || limit != 40 || !strings.Contains(detail, "최대 계획 라운드 40에 도달") {
		t.Fatalf("extendOn=false 应按配置收尾：settle=%v detail=%q limit=%d", settle, detail, limit)
	}

	// 산출 있음: 연장하고 마무리 안 함, 다음 라운드는 새 상한으로 계속.
	product := newRoundsBudgetTracker(40)
	for r := int64(1); r <= 40; r++ {
		product.observe(progressPoint{round: r, findings: r}) // 창 안 findings 12→40
	}
	settle, detail, limit = roundsDecision(product, 40, true)
	if settle || limit != 50 || detail != "" {
		t.Fatalf("有产出应延长：settle=%v detail=%q limit=%d", settle, detail, limit)
	}
	if product.reached(41) {
		t.Fatal("延长后第 41 轮不应再判到点")
	}

	// 산출 없음: 만료 즉시 거두고 판단 근거 설명(연속 N라운드 신규 없음).
	idle := newRoundsBudgetTracker(40)
	for r := int64(1); r <= 40; r++ {
		idle.observe(progressPoint{round: r, facts: 7}) // 계속 신규 없음
	}
	settle, detail, _ = roundsDecision(idle, 40, true)
	if !settle || !strings.Contains(detail, "새 사실/취약점/테스트한 자산 없음") {
		t.Fatalf("无产出应收尾：settle=%v detail=%q", settle, detail)
	}

	// 산출은 있지만 강제 상한 도달: 그래도 거두며 설정 값이 아니라 강제 상한이라고 설명.
	ceiling := newRoundsBudgetTracker(8)
	for r := int64(1); r <= 24; r++ {
		ceiling.observe(progressPoint{round: r, findings: r})
	}
	for ceiling.limit < ceiling.ceiling() {
		ceiling.extend()
	}
	if ceiling.limit != 24 {
		t.Fatalf("前置：硬上限应为 24，实际 %d", ceiling.limit)
	}
	settle, detail, _ = roundsDecision(ceiling, 24, true)
	if !settle || !strings.Contains(detail, "하드 상한 24") {
		t.Fatalf("硬上限应收尾并写明：settle=%v detail=%q", settle, detail)
	}

	// 만료 전: 아무것도 안 함.
	settle, detail, limit = roundsDecision(strict, 39, true)
	if settle || detail != "" || limit != 40 {
		t.Fatalf("未到点不应收尾：settle=%v detail=%q limit=%d", settle, detail, limit)
	}
}

// 설정 상한 변경 후 rebase 적용: 옛 설정이 연장한 한도는 0, 만료 판정은 새 설정으로 다시 —
// 산출이 있으면 새 설정 규칙대로 연장 가능(강제 상한도 새 설정을 따름), 산출 없음/스위치 끔은 새 설정대로 거둠.
func TestRoundsDecisionAfterRebase(t *testing.T) {
	b := newRoundsBudgetTracker(100)
	for r := int64(1); r <= 60; r++ {
		b.observe(progressPoint{round: r, findings: r})
	}
	// 스위치 끔이나 산출 없음: 설정을 줄인 뒤 초과 라운드는 즉시 거두며 옛 한도를 이어 쓰면 안 됨.
	b.rebase(50)
	settle, _, _ := roundsDecision(b, 60, false)
	if !settle {
		t.Fatal("改小配置后 extendOn=false 应按新配置直接收尾")
	}
	// 산출 있음: 새 설정(50)대로 62로 연장하며 옛 설정의 강제 상한 300을 이어 쓰지 않음.
	settle, _, limit := roundsDecision(b, 60, true)
	if settle || limit != 62 {
		t.Fatalf("rebase 后应按新配置延长：settle=%v limit=%d（想要 62）", settle, limit)
	}
	if b.ceiling() != 150 {
		t.Fatalf("硬上限应跟新配置走：ceiling=%d（想要 150）", b.ceiling())
	}
}
