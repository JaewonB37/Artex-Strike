package agent

import (
	"testing"
	"time"
)

// Compactor.tryStart 자기 교착.
//
// 회귀 배경(2026-10-21 운영 사고): planner가 23라운드 계획 후 **영구 침묵** —
// 새 의도도 planner 로그도 없는데 서비스는 정상 동작. goroutine dump(SIGQUIT)가 준
// 스택:
//
//	Planner.Plan (planner.go:370)
//	  → Compactor.OnPlannerRound (compaction.go:179)
//	    → Compactor.tryStart (compaction.go:435)
//	      → Compactor.cooldownFor (compaction.go:444)
//	        → sync.Mutex.Lock   ← 영구 블록
//
// tryStart는 이미 c.mu를 쥐고 있는데 다시 잠그는 cooldownFor를 호출. sync.Mutex는 재진입
// 불가 → 자기 교착.
//
// 오래 안 드러난 이유: 이 분기는 c.lastRun[expID]가 이미 있어야 하며 lastRun은
// 압축 goroutine이 끝날(finish) 때만 기록. 그래서 어떤 탐색의 **첫** 압축은 괜찮고 압축이
// 끝난 **다음 라운드 계획**에서 반드시 죽음.
//
// ctx 타임아웃이 못 구하는 이유: 교착한 goroutine은 영영 반환하지 않아 ctx 취소가 무효.
// v0.3.61이 계획 라운드에 더한 벽시계 상한이 그래서 무용 — 증상(작업 침묵)은 같지만
// 근본 원인은 상위 무응답이 아님. 서비스를 재시작하면 복구돼 그동안 상위/네트워크 문제로 오판.
func TestCompactorTryStartDoesNotSelfDeadlock(t *testing.T) {
	c := &Compactor{
		cooldown:    60 * time.Second,
		running:     map[int64]bool{},
		lastRun:     map[int64]time.Time{},
		consecFails: map[int64]int{},
	}
	const expID = int64(7)

	// 첫 번째: lastRun이 없어 냉각 분기에 안 들어가며 점유 성공해야 함.
	if !c.tryStart(expID) {
		t.Fatal("first tryStart must succeed")
	}
	c.finish(expID) // 압축 goroutine 종료를 모사: lastRun 기록

	// 두 번째: lastRun이 있고 냉각 창 안 → 교착하지 않고 false를 반환해야 함.
	// 「교착 없음」을 goroutine + 타임아웃으로 단언 — 교착이면 이 테스트는 실패가 아니라 타임아웃하므로
	// select로 명확한 정보를 줌.
	done := make(chan bool, 1)
	go func() { done <- c.tryStart(expID) }()
	select {
	case got := <-done:
		if got {
			t.Error("tryStart must respect the cooldown and return false")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("tryStart deadlocked: it called a lock-taking method while holding c.mu")
	}

	// 냉각 창이 지나면 다시 점유 가능해야 함(냉각 시간은 consecFails로 백오프하며 여기는 실패 기록 없음).
	c.lastRun[expID] = time.Now().Add(-2 * c.cooldown)
	done2 := make(chan bool, 1)
	go func() { done2 <- c.tryStart(expID) }()
	select {
	case got := <-done2:
		if !got {
			t.Error("tryStart must succeed after the cooldown expired")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("tryStart deadlocked on the cooldown path")
	}
}

// 연속 실패는 냉각을 지수 백오프(상한 30분)시키며 두 번째 잠금을 **도입하면 안 됨**.
func TestCompactorCooldownBackoff(t *testing.T) {
	c := &Compactor{
		cooldown:    60 * time.Second,
		running:     map[int64]bool{},
		lastRun:     map[int64]time.Time{},
		consecFails: map[int64]int{},
	}
	const expID = int64(1)
	// Locked 판을 직접 테스트(유일한 잠금 입구).
	c.consecFails[expID] = 0
	if got := c.cooldownForLocked(expID); got != 60*time.Second {
		t.Errorf("no failures → cooldown = %v, want 60s", got)
	}
	c.consecFails[expID] = 1
	if got := c.cooldownForLocked(expID); got != 120*time.Second {
		t.Errorf("1 failure → cooldown = %v, want 120s", got)
	}
	c.consecFails[expID] = 10
	if got := c.cooldownForLocked(expID); got != 30*time.Minute {
		t.Errorf("many failures → cooldown = %v, want 30m (capped)", got)
	}
}
