package server

import (
	"fmt"
	"log"
	"sync"

	"github.com/chu0119/pojun/db"
)

// auto_rounds의 「산출이 있으면 연장」(v0.12.71).
//
// auto_finish_max_rounds가 세는 것은 「planner가 깨어나 라운드를 성공적으로 끝낸」 횟수이며 그 라운드에
// 뭘 캐냈는지는 모른다. 작업 #110이 40번째 라운드에 마무리될 때 최근 1시간 고위험이 13에서 17로
// 늘었고 미테스트 자산 68개, 실행 중 의도 4개였다 — 5분 배수 후 강제 취소해 의도 4개 모두 기록이 0.
// 상한의 본뜻은 「헛돌며 돈 태우지 말 것」이므로, 도달하면 최근 roundsProgressWindow 라운드의
// 산출을 먼저 본다: 산출 중이면 보폭만큼 연장, 산출이 없으면(또는 강한 상한 도달) 마무리.
// #106 같은 정세 읽기 헛돌이 작업은 새 사실/취약점/테스트 자산이 없어 연장되지 않는다.
const (
	// roundsProgressWindow는 「아직 산출 중」 판정의 회고 창(성공한 계획 라운드 수).
	roundsProgressWindow = 12
	// roundsHardCeilingFactor: 연장 후 상한은 설정값의 몇 배까지인지. 무한 실행 방지.
	roundsHardCeilingFactor = 3
)

// progressPoint는 성공한 계획 라운드 하나가 끝났을 때의 사실/취약점/테스트 자산 누적 수.
type progressPoint struct {
	round    int64
	facts    int64
	findings int64
	tested   int64
}

// roundsBudgetTracker는 작업 하나의 라운드 상한과 최근 창의 진행 스냅샷을 저장. 프로세스 내 상태이며
// plannerRoundOK와 함께 작업 제거 및 종료 상태 부활 때 정리.
type roundsBudgetTracker struct {
	mu    sync.Mutex
	base  int64 // 설정된 상한(0=무제한)
	limit int64 // 현재 효력 있는 상한(연장 후 > base)
	hist  []progressPoint
}

func newRoundsBudgetTracker(maxRounds int) *roundsBudgetTracker {
	return &roundsBudgetTracker{base: int64(maxRounds), limit: int64(maxRounds)}
}

// observe는 한 라운드의 진행을 기록. 같은 라운드의 중복 기록(실패 라운드는 성공 라운드 번호를 안 올림)은
// 마지막 것을 덮어쓰고, 라운드 번호가 되감기면(카운터 초기화) 새 생애이므로 옛 이력을 버림.
func (b *roundsBudgetTracker) observe(p progressPoint) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n := len(b.hist); n > 0 {
		switch last := b.hist[n-1].round; {
		case p.round == last:
			b.hist[n-1] = p
			return
		case p.round < last:
			b.hist = b.hist[:0]
		}
	}
	b.hist = append(b.hist, p)
	if len(b.hist) > roundsProgressWindow+1 {
		b.hist = b.hist[len(b.hist)-(roundsProgressWindow+1):]
	}
}

// rebase는 설정된 상한이 바뀌면 초기화: 상한은 사용자가 언제든 바꿀 수 있는 설정이며, 줄인 뒤 옛
// 설정으로 연장한 한도를 계속 쓰면 안 된다.
func (b *roundsBudgetTracker) rebase(maxRounds int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.base == int64(maxRounds) {
		return
	}
	b.base = int64(maxRounds)
	b.limit = int64(maxRounds)
}

func (b *roundsBudgetTracker) reached(round int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limit > 0 && round >= b.limit
}

func (b *roundsBudgetTracker) currentLimit() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limit
}

func (b *roundsBudgetTracker) ceiling() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.base * roundsHardCeilingFactor
}

func (b *roundsBudgetTracker) baseValue() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.base
}

// windowBase는 round와 비교할 기준 스냅샷을 반환: 창 안의 가장 이른 것. 이력이 창 하나에 못 미치면
// 있는 것 중 가장 이른 것. 현재 라운드가 유일하면(비교할 이전 것 없음) false.
func (b *roundsBudgetTracker) windowBase(round int64) (base, cur progressPoint, ok bool) {
	i := 0
	for i < len(b.hist) && b.hist[i].round < round-roundsProgressWindow {
		i++
	}
	if i >= len(b.hist) {
		return progressPoint{}, progressPoint{}, false
	}
	if b.hist[i].round >= round {
		if i == 0 {
			return progressPoint{}, progressPoint{}, false
		}
		i--
	}
	return b.hist[i], b.hist[len(b.hist)-1], true
}

// productive는 최근 창에 아직 실질 산출이 있는지 판단. 사실 하나는 치지 않음: 「의도 실행 불가」의 부정 사실도
// facts에 들어가 예산을 계속 태울 근거가 되지 못한다.
func (b *roundsBudgetTracker) productive(round int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	base, cur, ok := b.windowBase(round)
	if !ok {
		return false
	}
	return cur.findings > base.findings || cur.facts >= base.facts+2 || cur.tested > base.tested
}

// windowDelta는 창 기준선부터 현재까지의 증가량을 반환(연장 이유를 사용자에게 설명할 때 사용).
func (b *roundsBudgetTracker) windowDelta(round int64) (base, cur progressPoint, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.windowBase(round)
}

// extend는 상한을 한 걸음 올린다(설정값의 1/4, 최소 5라운드), 강한 상한을 넘지 않음.
func (b *roundsBudgetTracker) extend() (int64, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.base <= 0 {
		return b.limit, false
	}
	step := b.base / 4
	if step < 5 {
		step = 5
		if step > b.base {
			step = b.base
		}
	}
	next := b.limit + step
	if ceil := b.base * roundsHardCeilingFactor; next > ceil {
		next = ceil
	}
	if next <= b.limit {
		return b.limit, false
	}
	b.limit = next
	return next, true
}

// roundsDecision은 상한 도달 때 마무리할지 연장할지 정한다. extendOnProgress=false(설정 끔)면
// 설정한 라운드로 엄격히 마무리, 즉 v0.12.71 이전 동작.
func roundsDecision(b *roundsBudgetTracker, round int64, extendOnProgress bool) (settle bool, detail string, limit int64) {
	if !b.reached(round) {
		return false, "", b.limit
	}
	if !extendOnProgress {
		return true, fmt.Sprintf("최대 계획 라운드 %d에 도달", b.limit), b.limit
	}
	if b.productive(round) {
		if next, ok := b.extend(); ok {
			return false, "", next
		}
		return true, fmt.Sprintf("최대 계획 라운드 하드 상한 %d에 도달(최근 %d 라운드에도 새 산출이 있었음)", b.ceiling(), roundsProgressWindow), b.limit
	}
	return true, fmt.Sprintf("최대 계획 라운드 %d에 도달(최근 %d 라운드에 새 사실/취약점/테스트한 자산 없음)", b.limit, roundsProgressWindow), b.limit
}

// roundsBudgetFor는 작업의 라운드 예산 추적기를 반환(없으면 현재 설정으로 새로 만듦).
func (e *Engine) roundsBudgetFor(taskID string, maxRounds int) *roundsBudgetTracker {
	v, _ := e.roundsBudget.LoadOrStore(taskID, newRoundsBudgetTracker(maxRounds))
	b := v.(*roundsBudgetTracker)
	b.rebase(maxRounds)
	return b
}

// noteRoundsExtended는 연장 한 번을 로그, 자율 추진 이벤트, 작업 활동 흐름에 기록: 작업이 설정의
// 라운드보다 오래 도니 작업 페이지에서 이유가 보여야 한다.
func (e *Engine) noteRoundsExtended(t *Task, b *roundsBudgetTracker, round, next int64) {
	base, cur, _ := b.windowDelta(round)
	msg := fmt.Sprintf("최대 계획 라운드 %d에 도달했으나 최근 %d 라운드에 새 산출이 있어(사실 +%d, 취약점 +%d, 테스트한 자산 +%d) %d 라운드로 연장(하드 상한 %d)",
		b.baseValue(), cur.round-base.round, cur.facts-base.facts, cur.findings-base.findings, cur.tested-base.tested, next, b.ceiling())
	log.Printf("[auto-finish] task %s %s", t.ID, msg)
	if e.m == nil {
		return
	}
	if e.m.pg != nil {
		_ = e.m.pg.InsertAutopilotEvent(t.ID, "rounds_extended", msg)
	}
	e.emitActivity(t, db.Activity{Worker: "system", Kind: "text", Summary: msg})
}
