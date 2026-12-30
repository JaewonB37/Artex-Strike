package agent

// 압축 가드 3종 세트(v0.12.78, 운영 환경 24h 압축 재시도 폭주의 근본 해결):
//
// 1. 전역 동시성 세마포어 — 이전 동시성 제한은 「탐색당 4개 하위 블록」이었고 탐색 수에는 상한이 없었다:
//    작업 23개가 동시에 압축하면 약 92개 동시 요청이 같은 업스트림 게이트웨이에 몰렸다. 전역 세마포어는 탐색 간에 공유하며,
//    용량 기본값은 8이고 server 조립 시 리소스 계획에 따라 조정할 수 있다(SetCompactionGlobalConcurrency).
//
// 2. 블록 단위 실패 예산 — 같은 블록(blockSignature 기준)이 연속 3번 실패하면 24h 동안 건너뛴다.
//    이전에는 탐색 단위 지수 백오프(최대 30분, 영원히 포기하지 않음)만 있어서, 내용이 바뀌지 않은 성공 블록과
//    실패 블록을 매번 다시 묶어 재시도했다(운영 환경 실측에서 같은 block 묶음이 17:04부터 다음 날
//    16:50까지 재시도, 오류 4300건 이상). 건너뛸 때는 업스트림 악화를 알아챌 수 있게 눈에 보이는 경고를 하나 남긴다.
//
// 3. 압축 상태 강등 — 최근 압축 시도 20회의 실패율이 ≥60%이고 표본이 ≥10이면 압축을 전역으로
//    10분간 일시 중지한다(업스트림 과부하/악화 시 압축이 worker에 양보한다. 압축 실패는 원래 주 흐름을
//    막지 않으며 planner는 원본 노드를 직접 본다).

import (
	"context"
	"log"
	"runtime"
	"sync"
	"time"
)

const (
	defaultGlobalCompactionConcurrency = 8
	compactionBlockFailBudget          = 3
	compactionBlockSkipDuration        = 24 * time.Hour
	compactionBlockSkipMapCap          = 512
	compactionHealthWindow             = 20
	compactionHealthMinSamples         = 10
	compactionHealthFailRate           = 0.6
	compactionHealthPause              = 10 * time.Minute
)

type compactionGuard struct {
	mu             sync.Mutex
	limit          int
	inUse          int
	wait           chan struct{} // 해제/용량 조정 시 close 후 새것으로 교체하고, 대기자를 깨워 다시 확인하게 한다
	blockFails     map[string]int
	blockSkipUntil map[string]time.Time
	recent         []bool // 링 버퍼: 최근 N회 시도의 성공/실패
	recentIdx      int
	pauseUntil     time.Time
	pauseReason    string
}

func newCompactionGuard(concurrency int) *compactionGuard {
	if concurrency <= 0 {
		concurrency = defaultGlobalCompactionConcurrency
	}
	return &compactionGuard{
		limit:          concurrency,
		wait:           make(chan struct{}),
		blockFails:     make(map[string]int),
		blockSkipUntil: make(map[string]time.Time),
	}
}

// compGuard는 패키지 수준 싱글턴이다: 모든 Compactor 인스턴스(작업당 하나)가 같은
// 전역 속도 제한/실패 예산을 공유한다.
var compGuard = newCompactionGuard(defaultGlobalCompactionConcurrency)

// SetCompactionGlobalConcurrency는 전역 압축 동시성을 조정한다. 실행 중인 acquire에는 영향이 없고,
// 새 acquire는 새 용량에 따라 대기한다. n<=0이면 기본값으로 되돌린다.
func SetCompactionGlobalConcurrency(n int) {
	compGuard.resize(n)
}

func (g *compactionGuard) resize(n int) {
	if n <= 0 {
		n = defaultGlobalCompactionConcurrency
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.limit == n {
		return
	}
	g.limit = n
	// 모든 대기자를 깨워 다시 확인하게 한다: 확장은 즉시 적용되고, 축소는 실행 중인 acquire가 자연히 끝나며
	// 새 acquire는 inUse < limit가 될 때까지 기다린 뒤 통과한다. 옛 구현처럼 channel을 교체하면 대기자가 옛 channel에서
	// 영원히 막히고, len(old) > n일 때 잠금 안에서 전송하면 반드시 교착 상태가 된다.
	g.wakeLocked()
}

func (g *compactionGuard) wakeLocked() {
	close(g.wait)
	g.wait = make(chan struct{})
}

// RecommendedCompactionConcurrency는 머신에서 유도한 전역 압축 동시성이다: CPU 수의 절반을
// [4,16] 범위로 제한한다.
func RecommendedCompactionConcurrency() int {
	n := runtime.NumCPU() / 2
	if n < 4 {
		n = 4
	}
	if n > 16 {
		n = 16
	}
	return n
}

// acquire는 전역 압축 슬롯을 기다린다. ctx가 취소되면 즉시 오류를 반환한다(호출자는 블록 전체 실패로 처리하며
// 재시도 의미는 바뀌지 않는다).
func (g *compactionGuard) acquire(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		g.mu.Lock()
		if g.inUse < g.limit {
			g.inUse++
			g.mu.Unlock()
			return nil
		}
		wait := g.wait
		g.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (g *compactionGuard) release() {
	g.mu.Lock()
	if g.inUse > 0 {
		g.inUse--
	}
	g.wakeLocked()
	g.mu.Unlock()
}

// attemptAllowed는 지금 압축 회차를 시작해야 하는지 알려 준다(상태 강등 검사).
func (g *compactionGuard) attemptAllowed() (ok bool, wait time.Duration, reason string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Now().After(g.pauseUntil) {
		return true, 0, ""
	}
	return false, time.Until(g.pauseUntil), g.pauseReason
}

// noteAttempt는 압축 회차 한 번의 성공/실패를 기록하고 상태 강등을 구동한다.
func (g *compactionGuard) noteAttempt(ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.recent) < compactionHealthWindow {
		g.recent = append(g.recent, ok)
	} else {
		g.recent[g.recentIdx] = ok
		g.recentIdx = (g.recentIdx + 1) % compactionHealthWindow
	}
	if time.Now().Before(g.pauseUntil) {
		return
	}
	if len(g.recent) < compactionHealthMinSamples {
		return
	}
	fails := 0
	for _, ok := range g.recent {
		if !ok {
			fails++
		}
	}
	if float64(fails)/float64(len(g.recent)) >= compactionHealthFailRate {
		g.pauseUntil = time.Now().Add(compactionHealthPause)
		g.pauseReason = "압축 실패율이 높아 worker 양보를 위해 10분간 일시 중단"
		// 일시 중지 후 표본을 비운다: 복구 기간에 다시 쌓아, 일시 중지가 끝나자마자 곧바로 다시 발동하지 않게 한다.
		g.recent = g.recent[:0]
		g.recentIdx = 0
		log.Printf("[compaction] %s(최근 창 실패 %d/%d)", g.pauseReason, fails, compactionHealthWindow)
	}
}

// blockAllowed는 해당 서명 블록의 압축이 허용되는지 알려 준다(블록 단위 실패 예산).
func (g *compactionGuard) blockAllowed(sig string) (ok bool, skipRemaining time.Duration) {
	if sig == "" {
		return true, 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if until, hit := g.blockSkipUntil[sig]; hit {
		if rem := time.Until(until); rem > 0 {
			return false, rem
		}
		delete(g.blockSkipUntil, sig)
		delete(g.blockFails, sig)
	}
	return true, 0
}

// noteBlockResult는 블록 단위 결과를 기록한다: 성공하면 0으로 초기화, 연속 실패가 예산에 도달하면 건너뛰기 기간에 들어간다.
func (g *compactionGuard) noteBlockResult(sig string, ok bool) {
	if sig == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if ok {
		delete(g.blockFails, sig)
		delete(g.blockSkipUntil, sig)
		return
	}
	g.blockFails[sig]++
	if g.blockFails[sig] >= compactionBlockFailBudget {
		g.blockSkipUntil[sig] = time.Now().Add(compactionBlockSkipDuration)
		log.Printf("[compaction] 블록 %s 연속 %d회 실패, 24시간 동안 건너뜀(상위 모델이 해당 입력을 마무리하지 못함)",
			shortBlockSig(sig), g.blockFails[sig])
		// map 크기를 제한한다: 한도를 넘으면 만료된 건너뛰기 항목을 지운다.
		if len(g.blockSkipUntil) > compactionBlockSkipMapCap {
			now := time.Now()
			for k, until := range g.blockSkipUntil {
				if now.After(until) {
					delete(g.blockSkipUntil, k)
					delete(g.blockFails, k)
				}
			}
		}
	}
}

func shortBlockSig(sig string) string {
	if len(sig) > 16 {
		return sig[:16] + "…"
	}
	return sig
}
