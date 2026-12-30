package agent

// cold-digest §4/§5/§7: the Compactor ties the pure algorithms (coldgraph.go)
// to the store (db/digest.go) and the LLM. It runs in two modes:
//
//	maintain — cheap, synchronous, once per planner round: bump round_no,
//	           recompute hot/cold, stamp/clear cold_since_round (§2.3). This is
//	           the bookkeeping the planner does anyway; it never calls the LLM.
//	minor/major — background, off the planner hot path (§7): group cold nodes
//	           and compress each ≥2 block into a digest via the LLM. minor folds
//	           only the not-yet-covered cold set (tiered append); major re-derives
//	           the whole grouping from source and merges fragments (§5.1/§5.2),
//	           reusing bodies whose signature is unchanged (§5.3).
//
// Concurrency: one compaction per task at a time (mutex), ≥cooldown between runs,
// and a commit-time liveness recheck drops any member that revived while the body
// was being generated so a digest never covers a hot node.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	"github.com/chu0119/pojun/db"
)

// Compactor performs background cold-node compaction for many explorations.
type Compactor struct {
	prov     llm.Provider
	model    string
	params   coldParams
	n, m     int           // minor / major thresholds (§7 N=20, M=8)
	cooldown time.Duration // min gap between compactions per task (§7 60s)
	maxDur   time.Duration // hard cap on one background compaction
	// outTokens는 압축 호출 한 번의 출력 예산이다(사고+본문 공유). 0 = defaultCompactionTokens 사용.
	//
	// 작은 값을 쓸 수 없는 이유: adaptive thinking 모델(MiniMax-M3.1 등 사고가 강제된 모델)은 **max_tokens
	// 예산에 맞춰 계속 사고**하며, 예산이 작을수록 더 오래 사고해 본문 차례가 오지 않는다. 같은
	// 26노드 입력으로 실측한 결과, 예산 1500에서는 사고가 1500을 다 태우고 본문은 0자, 예산 2048에서도 본문은 0,
	// 예산 32768에서는 사고가 약 2000 token에서 끝나고 본문이 정상 출력되었다. 즉 예산이 작으면
	// "출력이 잘리는" 것이 아니라 **모델이 아예 본문까지 가지 못한다**.
	outTokens int
	// maxBlockMembers는 압축 요청 한 번의 구성원 노드 수 상한이다. 0 = 제한 없음.
	//
	// 제한하는 이유: 실측상 **마무리 여부는 예산 크기가 아니라 단일 입력 규모에 달려 있다**. 노드 3개
	// (743 prompt token)는 32768 예산에서 정상 마무리되었고(사고 약 2000 token), 노드 26개
	// (3084 prompt token)는 32768을 줘도 예산을 다 태우고 211초를 돌아도 본문이 나오지 않았다.
	// 따라서 초대형 연결 블록은 반드시 나누어, 요청마다 규모가 모델이 감당할 수 있는 범위에 들게 해야 한다.
	maxBlockMembers int

	mu      sync.Mutex
	running map[int64]bool
	lastRun map[int64]time.Time
	// consecFails는 탐색마다 압축이 연속 몇 라운드 실패했는지 기록하며 실패 백오프에 쓴다(cooldownForLocked 참고).
	consecFails map[int64]int
}

// defaultCompactionTokens는 압축 호출의 기본 출력 예산이다.
//
// 65536의 근거: 실측에서 블록당 6노드는 65536 예산으로 124초 만에 정상 마무리되었다(11733
// token 사용). 블록당 9노드는 32768 예산에서 3블록 중 1블록이 예산을 다 태우고 실패했다. 예산을 넉넉히 주면
// 성공률이 크게 오른다. 사고형 모델은 max_tokens 예산에 맞춰 계속 사고하므로 예산이 클수록
// 더 오래 사고하지만, 그만큼 마무리할 수 있는 지점까지 생각할 가능성도 커진다.
//
// 65536도 "사고+본문 공유" 한도이며, 작게 주면 모델이 계속 생각만 하고 본문 차례가 오지 않는다
// (outTokens 필드 주석 참고).
const defaultCompactionTokens = 65536

// defaultCompactionDuration은 백그라운드 압축 한 번의 실제 경과 시간 상한이다.
//
// 압축은 **백그라운드 고루틴**이며 worker의 인텐트 수령과 병렬로 돈다(로그에서 압축과 '인텐트 수령'이 번갈아 나타난다).
// 좀 더 기다려도 주 흐름의 진행에는 영향이 없고 콜드 노드 압축이 조금 늦게 반영될 뿐이다. 긴 입력을 받는
// adaptive thinking 모델에 5분은 분명히 부족하므로(실측 26노드는 10분 이상 걸림) 늘렸다.
const defaultCompactionDuration = 20 * time.Minute

// defaultCompactionMaxMembers는 압축 요청 한 번의 구성원 노드 수 상한이다.
//
// 6의 근거(실제 26노드 입력 하나를 단계별로 나누어 실측):
//   - 블록당 26노드: max_tokens를 65536까지 줘도 예산을 다 태우고 10분 동안 본문이 나오지 않는다.
//   - 블록당 9노드: 3블록 중 2개 성공(194s / 324s), 1개 실패(32768을 다 태움).
//   - 블록당 6노드: 124초 만에 정상 마무리, 11733 token 사용.
//
// 즉 잘게 나눌수록 모델이 쉽게 마무리하고 시간도 짧다. 6은 '성공률'과
// '요약을 너무 잘게 쪼개지 않기(쪼개면 『종합』의 의미를 잃는다)' 사이의 균형점이다.
const defaultCompactionMaxMembers = 6

// compactionSubConcurrency는 블록 하나 안에서 하위 블록 압축의 동시성이다.
//
// 4의 근거: 실측에서 하위 블록 하나(6노드)가 약 124초 걸린다. 200노드 연결 블록을 블록당 6노드로
// 나누면 하위 블록이 32개이고, 직렬이면 32×124 ≈ 66분으로 백그라운드 압축 한 번의 상한인 실제 경과 시간 20분을
// 크게 넘어 반드시 context deadline exceeded가 난다. 4개 동시 실행이면 약 17분으로 줄어 안정적으로
// 상한 안에 들어온다.
//
// 더 높이지 않는 이유: 업스트림은 공유되는 속도 제한 게이트웨이라서 32개를 동시에 돌리면 업스트림이 무너져 오히려 모두 실패한다.
// 4는 '시간 상한에 걸리지 않기'와 '업스트림을 무너뜨리지 않기' 사이의 균형점이다.
const compactionSubConcurrency = 4

// NewCompactor builds a compactor. prov/model are used for the §4 body LLM call
// (same model the agent runs on, per §4). A nil Compactor is a safe no-op.
func NewCompactor(prov llm.Provider, model string) *Compactor {
	return &Compactor{
		prov:      prov,
		model:     model,
		params:    defaultColdParams(),
		n:         20,
		m:         8,
		cooldown:  60 * time.Second,
		maxDur:    defaultCompactionDuration,
		outTokens: defaultCompactionTokens,
		// maxBlockMembers는 기본으로 나눈다: 초대형 연결 블록은 사고형 모델을 지나치게 긴 사고에 빠뜨린다.
		maxBlockMembers: defaultCompactionMaxMembers,
		running:         map[int64]bool{},
		lastRun:         map[int64]time.Time{},
		consecFails:     map[int64]int{},
	}
}

// SetOutputTokens는 압축 호출의 출력 예산을 설정한다. 0 = 기본값 복원.
// 배포하는 쪽이 코드의 상수를 고치지 않고 '사고형 모델에 필요한 예산'에 맞춰 조정할 수 있게 한다.
func (c *Compactor) SetOutputTokens(n int) {
	if c == nil {
		return
	}
	if n <= 0 {
		n = defaultCompactionTokens
	}
	c.outTokens = n
}

// SetMaxDuration은 백그라운드 압축 한 번의 실제 경과 시간 상한을 설정한다. <=0 = 기본값 복원.
func (c *Compactor) SetMaxDuration(d time.Duration) {
	if c == nil {
		return
	}
	if d <= 0 {
		d = defaultCompactionDuration
	}
	c.maxDur = d
}

// SetMaxBlockMembers는 압축 요청 한 번의 구성원 노드 수 상한을 설정한다. <=0 = 기본값 복원.
// "나누지 않음" 옵션은 의도적으로 제공하지 않는다: 실측상 초대형 연결 블록은 반드시 사고형 모델을 지나치게 긴 사고에 빠뜨리며,
// 분할은 선택적 최적화가 아니라 압축이 완료되도록 보장하는 필수 조건이다.
func (c *Compactor) SetMaxBlockMembers(n int) {
	if c == nil {
		return
	}
	if n <= 0 {
		n = defaultCompactionMaxMembers
	}
	c.maxBlockMembers = n
}

// OnPlannerRound is the single entry the planner calls each wake-up. It bumps the
// round, maintains the cold stamps synchronously, then (if a threshold is hit and
// no compaction is running / cooling down) launches a background compaction that
// outlives this planner round.
func (c *Compactor) OnPlannerRound(ctx context.Context, ts *db.ExplorationStore) {
	if c == nil || c.prov == nil || ts == nil {
		return
	}
	round, uncompressed, activeDigests, err := c.maintain(ts)
	if err != nil {
		log.Printf("[compaction] maintain exp=%d: %v", ts.ID(), err)
		return
	}
	needMinor := uncompressed >= c.n
	needMajor := activeDigests >= c.m
	if !needMinor && !needMajor {
		return
	}
	if !c.tryStart(ts.ID()) {
		return // already running, or within cooldown — 파생 상태는 최종 일관성이므로 다음 라운드에 다시 압축한다
	}
	go func() {
		defer c.finish(ts.ID())
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.maxDur)
		defer cancel()
		// 압축은 날것의 provider 호출이며(compress 안에서 prov.Complete를 직접 호출) agentcore의
		// 세션 루프를 거치지 않으므로 ctx에 session id가 없다. session-id 헤더로 프롬프트 캐시/스티키
		// 라우팅을 하는 게이트웨이(opencode zen은 x-opencode-session이 없으면 바로 400)는 이 헤더를 받지 못한다.
		// 여기서 탐색별로 안정적인 id를 보충한다: 같은 탐색의 모든 압축 요청이 이를 공유하여 헤더도 붙고,
		// llmrec이 이 호출의 token을 해당 탐색에 귀속시킬 수도 있다(이전에는 기록되지 않았다).
		bg = transcript.WithSessionID(bg, fmt.Sprintf("exp%d-compactor", ts.ID()))
		if needMajor {
			c.major(bg, ts)
		} else {
			c.minor(bg, ts)
		}
	}()
	_ = round
}

// maintain bumps round_no, recomputes hot/cold over the whole graph, and applies
// the cold_since_round stamp/clear ops (§2.3). Returns the new round plus the
// counts that drive the trigger: how many eligible-cold nodes are not yet covered
// (minor) and how many active digests exist (major).
func (c *Compactor) maintain(ts *db.ExplorationStore) (round int64, uncompressed, activeDigests int, err error) {
	round, err = ts.BumpRound()
	if err != nil {
		return
	}
	g, _, err := loadColdGraph(ts)
	if err != nil {
		return
	}
	stamps, err := ts.ColdStamps()
	if err != nil {
		return
	}
	hot := g.hotSet()
	structCold := g.structuralCold(hot)
	ops := computeStampOps(structCold, stamps, round)
	if err = ts.ApplyStampOps(toDBStampOps(ops)); err != nil {
		return
	}
	applyStampsInPlace(stamps, ops)
	elig := g.eligibleCold(structCold, stamps, round, c.params)
	covered, err := ts.CoveredMembers()
	if err != nil {
		return
	}
	for id := range elig {
		if _, ok := covered[id]; !ok {
			uncompressed++
		}
	}
	ad, err := ts.ActiveDigests()
	if err != nil {
		return
	}
	activeDigests = len(ad)
	return
}

// minor folds the not-yet-covered eligible-cold set into new digest segments
// (tiered append, §5). Existing digests are untouched.
func (c *Compactor) minor(ctx context.Context, ts *db.ExplorationStore) {
	// 압축 가드(3차 A3): 상태 악화 강등의 일시 중지 기간에는 이번 회차 전체를 건너뛴다(업스트림 과부하 시 압축이 worker에 양보).
	if ok, _, _ := compGuard.attemptAllowed(); !ok {
		return
	}
	round, err := ts.RoundNo()
	if err != nil {
		return
	}
	g, nodeByID, err := loadColdGraph(ts)
	if err != nil {
		return
	}
	stamps, err := ts.ColdStamps()
	if err != nil {
		return
	}
	cvers, err := ts.ContentVersions()
	if err != nil {
		return
	}
	covered, err := ts.CoveredMembers()
	if err != nil {
		return
	}
	hot := g.hotSet()
	elig := g.eligibleCold(g.structuralCold(hot), stamps, round, c.params)
	uncompressed := map[int64]bool{}
	for id := range elig {
		if _, ok := covered[id]; !ok {
			uncompressed[id] = true
		}
	}
	blocks := g.group(uncompressed, c.params)
	if len(blocks) == 0 {
		return // this batch has no ≥2 connected/shared-parent block — nothing to fold (§7)
	}
	allOK := true
	for _, b := range blocks {
		if !c.foldBlock(ctx, ts, g, b, nodeByID, cvers, c.generationFor(b, nil)) {
			allOK = false
		}
	}
	c.recordResult(ts.ID(), allOK)
	// A minor may have pushed the segment count over M → merge in the same run.
	if ad, e := ts.ActiveDigests(); e == nil && len(ad) >= c.m {
		c.major(ctx, ts)
	}
}

// major re-derives the whole grouping from source over ALL eligible-cold nodes
// (§5.1 원본에서 재압축), then reconciles against the active digests by signature:
// unchanged blocks keep their digest (no LLM), stale digests are superseded, and
// new/changed blocks are compressed afresh. This is where tiered fragments of one
// direction merge and where "later became connected" blocks unify (§5.2).
func (c *Compactor) major(ctx context.Context, ts *db.ExplorationStore) {
	// 압축 가드(3차 A3): 상태 악화 강등의 일시 중지 기간에는 이번 회차 전체를 건너뛴다.
	if ok, _, _ := compGuard.attemptAllowed(); !ok {
		return
	}
	round, err := ts.RoundNo()
	if err != nil {
		return
	}
	g, nodeByID, err := loadColdGraph(ts)
	if err != nil {
		return
	}
	stamps, err := ts.ColdStamps()
	if err != nil {
		return
	}
	cvers, err := ts.ContentVersions()
	if err != nil {
		return
	}
	active, err := ts.ActiveDigests()
	if err != nil {
		return
	}
	hot := g.hotSet()
	elig := g.eligibleCold(g.structuralCold(hot), stamps, round, c.params)
	blocks := g.group(elig, c.params)

	bySig := map[string]*db.Node{}
	for _, d := range active {
		sig, _ := digestSigGen(d)
		bySig[sig] = d
	}
	desired := map[string]bool{}
	var toCreate []block
	for _, b := range blocks {
		sig := blockSignature(b, cvers)
		desired[sig] = true
		if _, ok := bySig[sig]; ok {
			continue // unchanged → reuse the existing digest, skip LLM (§5.3)
		}
		toCreate = append(toCreate, b)
	}
	// Supersede stale digests FIRST (atomic drop of their covers edges) so a member
	// is never covered by both an old and a new digest (§5.1 one-member-one-digest).
	var stale []int64
	for _, d := range active {
		sig, _ := digestSigGen(d)
		if !desired[sig] {
			stale = append(stale, d.ID)
		}
	}
	if err := ts.SupersedeDigests(stale); err != nil {
		log.Printf("[compaction] supersede exp=%d: %v", ts.ID(), err)
	}
	allOK := true
	for _, b := range toCreate {
		if !c.foldBlock(ctx, ts, g, b, nodeByID, cvers, c.generationFor(b, active)) {
			allOK = false
		}
	}
	c.recordResult(ts.ID(), allOK)
}

// foldBlock compresses one block and writes its digest — with a commit-time
// liveness recheck (§ concurrency): between grouping and write the graph may have
// changed, so any member that has since gone hot (revived) is dropped from the
// covers set. If the block dissolves below K it is skipped.
//
// 성공 여부(압축+digest 쓰기가 모두 오류 없음)를 반환하며, 상위 계층이 실패 백오프에 쓴다.
// foldBlock 블록 단위 실패 예산 래퍼(배치3 A3): 동일 블록(blockSignature 기준)이
// 연속 3회 실패하면 24시간 동안 건너뛴다. skip은 성공도 실패도 아니므로 탐색 단위
// allOK나 상태 집계에 영향을 주지 않는다.
func (c *Compactor) foldBlock(ctx context.Context, ts *db.ExplorationStore, g *coldGraph, b block, nodeByID map[int64]*db.Node, cvers map[int64]int, generation int) bool {
	sig := blockSignature(b, cvers)
	if ok, _ := compGuard.blockAllowed(sig); !ok {
		return true
	}
	ok := c.foldBlockInner(ctx, ts, g, b, nodeByID, cvers, generation)
	compGuard.noteBlockResult(sig, ok)
	return ok
}

func (c *Compactor) foldBlockInner(ctx context.Context, ts *db.ExplorationStore, g *coldGraph, b block, nodeByID map[int64]*db.Node, cvers map[int64]int, generation int) bool {
	// 초대형 블록은 여러 하위 블록으로 나누어 각각 압축한다(compressChunked 주석 참고: 사고형 모델의
	// 마무리 여부는 단일 입력 규모에 달려 있다). 여러 body를 한 단락으로 이어 붙이며 의미는 원래의 한 단락과 같다.
	bodies, err := c.compressChunked(ctx, g, b, nodeByID)
	if err != nil {
		log.Printf("[compaction] compress exp=%d block=%v: %v", ts.ID(), b.Members, err)
		return false
	}
	body := strings.Join(bodies, "\n\n")
	// Re-read fresh state and drop any member that revived while we compressed.
	fresh, _, err := loadColdGraph(ts)
	if err != nil {
		return false
	}
	freshHot := fresh.hotSet()
	members := make([]int64, 0, len(b.Members))
	for _, mID := range b.Members {
		if !freshHot[mID] {
			members = append(members, mID)
		}
	}
	if len(members) < c.params.K {
		return true // block revived out from under us — leave those nodes hot, don't fold
	}
	final := block{Members: members, Anchors: b.Anchors}
	payload := digestPayload(body, final, nodeByID, generation, blockSignature(final, cvers))
	if _, err := ts.AddDigest(payload, members); err != nil {
		log.Printf("[compaction] add digest exp=%d: %v", ts.ID(), err)
		return false
	}
	return true
}

// generationFor computes a digest's 재요약 세대 (§1): 1 for a fresh fold; for a major
// merge, max(generation) over the active digests that overlap this block's
// members, +1.
func (c *Compactor) generationFor(b block, active []*db.Node) int {
	if len(active) == 0 {
		return 1
	}
	memberSet := make(map[int64]bool, len(b.Members))
	for _, m := range b.Members {
		memberSet[m] = true
	}
	best := 0
	for _, d := range active {
		_, gen := digestSigGen(d)
		for _, m := range digestMemberIDs(d) {
			if memberSet[m] {
				if gen > best {
					best = gen
				}
				break
			}
		}
	}
	return best + 1
}

// tryStart acquires the per-task compaction lock, honoring the cooldown.
//
// 실패 백오프: 연속으로 실패하면 해당 탐색의 쿨다운이 지수적으로 늘어난다. 이유는 매우 현실적이다. 실패한
// 압축 한 번은 LLM 시간을 수백 초 태우는데(실측에서 사고형 모델은 긴 입력에 300초 이상 사고한 뒤에야
// 포기한다) 쿨다운이 60초뿐이면 '매분 5분어치를 태우는' 무의미한 순환이 된다.
// 압축 실패는 주 흐름을 막지 않으므로(digest가 없으면 planner가 원본 노드를 직접 본다) 백오프는
// 기능을 지키는 것이 아니라 자원을 아낄 뿐이다.
func (c *Compactor) tryStart(expID int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running[expID] {
		return false
	}
	// cooldownForLocked, not cooldownFor: this method already holds c.mu, and
	// sync.Mutex is NOT reentrant — calling cooldownFor here would try to lock
	// c.mu a second time and self-deadlock forever.
	//
	// How it stayed hidden so long: the branch is only reached once
	// c.lastRun[expID] exists, and lastRun is only set by finish() when a
	// compaction goroutine completes. So the first compaction of an exploration
	// is fine; the next planner round after it completed deadlocks — and
	// because a deadlocked mutex ignores ctx cancellation, the planner's
	// wall-clock timeout could not break it either. Symptom: the task goes
	// permanently silent (no new intents, no planner log at all) while the
	// service keeps running. A service restart cleared it, which is why it
	// looked like an upstream/LLM problem.
	if t, ok := c.lastRun[expID]; ok && time.Since(t) < c.cooldownForLocked(expID) {
		return false
	}
	c.running[expID] = true
	return true
}

// cooldownFor는 해당 탐색의 현재 쿨다운 길이를 반환한다(성공=기준값, 연속 실패는 지수 백오프).
//
// 이것은 **락을 잡지 않았을 때**의 입구다. 이미 c.mu를 잡은 호출자는 반드시 cooldownForLocked를 써야 한다
// (sync.Mutex는 재진입이 안 되므로 한 번 더 잠그면 자기 교착이다).
func (c *Compactor) cooldownFor(expID int64) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cooldownForLocked(expID)
}

// cooldownForLocked는 해당 탐색의 현재 쿨다운 길이를 반환한다(성공=기준값, 연속 실패는 지수 백오프).
//
// 반드시 Locked 버전이어야 한다: 호출자가 c.mu를 잡은 채 락을 거는 같은 이름의 함수를 부르면 자기 교착이고
// (sync.Mutex는 재진입 불가) ctx 취소로도 구할 수 없다. 교착된 goroutine은 반환되지 않으므로
// planner의 실제 경과 시간 상한도 함께 무력해진다. 핫 패스 tryStart가 쓰는 것이 바로 이것이다.
func (c *Compactor) cooldownForLocked(expID int64) time.Duration {
	fails := c.consecFails[expID]
	if fails <= 0 {
		return c.cooldown
	}
	// 지수 백오프, 상한 30분.
	d := c.cooldown
	for i := 0; i < fails && d < 30*time.Minute; i++ {
		d *= 2
	}
	if d > 30*time.Minute {
		d = 30 * time.Minute
	}
	return d
}

func (c *Compactor) finish(expID int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.running[expID] = false
	c.lastRun[expID] = time.Now()
}

// recordResult는 압축 한 라운드의 결과를 기록한다: 성공하면 연속 실패 횟수를 0으로, 실패하면 누적한다.
func (c *Compactor) recordResult(expID int64, ok bool) {
	// 동시에 전역 상태 강등에도 전달한다(3차 A3): 실패율이 높으면 → 압축을 일시 중지하고 worker에 양보.
	compGuard.noteAttempt(ok)
	c.mu.Lock()
	defer c.mu.Unlock()
	if ok {
		delete(c.consecFails, expID)
		return
	}
	c.consecFails[expID]++
}

// --- helpers: db ↔ coldgraph ---

// loadColdGraph reads the exploration's nodes + edges and builds the cold-graph
// view plus an id→node index (for summaries/payload during compression).
func loadColdGraph(ts *db.ExplorationStore) (*coldGraph, map[int64]*db.Node, error) {
	// Compaction must see the WHOLE graph, not the default row caps — pass a very
	// high limit so the LIMIT clause is effectively unbounded for real task sizes.
	const allRows = 1 << 30
	nodes, err := ts.Nodes(allRows)
	if err != nil {
		return nil, nil, err
	}
	edges, err := ts.Edges(allRows)
	if err != nil {
		return nil, nil, err
	}
	cgNodes := make([]cgNode, 0, len(nodes))
	byID := make(map[int64]*db.Node, len(nodes))
	for _, n := range nodes {
		cgNodes = append(cgNodes, cgNode{ID: n.ID, Kind: n.Kind, State: n.State})
		byID[n.ID] = n
	}
	cgEdges := make([]cgEdge, 0, len(edges))
	for _, e := range edges {
		cgEdges = append(cgEdges, cgEdge{From: e.From, Rel: e.Rel, To: e.To})
	}
	return newColdGraph(cgNodes, cgEdges), byID, nil
}

func toDBStampOps(ops []stampOp) []db.StampOp {
	out := make([]db.StampOp, len(ops))
	for i, o := range ops {
		out[i] = db.StampOp{ID: o.ID, Set: o.Set, Round: o.Round}
	}
	return out
}

// applyStampsInPlace folds the just-applied ops into the in-memory stamp map so
// eligibility can be computed immediately without a re-read.
func applyStampsInPlace(stamps map[int64]*int64, ops []stampOp) {
	for _, o := range ops {
		if o.Set {
			r := o.Round
			stamps[o.ID] = &r
		} else {
			stamps[o.ID] = nil
		}
	}
}

// --- helpers: digest payload ---

// digestPayload builds the digest node payload (cold-digest §1): the body, the
// member ids split by kind (restore cache; source of truth is the covers edges),
// the anchor ids, the generation, and the change-detection signature.
func digestPayload(body string, b block, nodeByID map[int64]*db.Node, generation int, signature string) map[string]any {
	var facts, intents []int64
	for _, m := range b.Members {
		if n := nodeByID[m]; n != nil && n.Kind == db.KindIntent {
			intents = append(intents, m)
		} else {
			facts = append(facts, m)
		}
	}
	return map[string]any{
		"body":       body,
		"member_ids": map[string]any{"facts": facts, "intents": intents},
		"anchor_ids": b.Anchors,
		"generation": generation,
		"signature":  signature,
	}
}

func digestSigGen(n *db.Node) (string, int) {
	var p struct {
		Signature  string `json:"signature"`
		Generation int    `json:"generation"`
	}
	_ = json.Unmarshal(n.Payload, &p)
	return p.Signature, p.Generation
}

func digestMemberIDs(n *db.Node) []int64 {
	var p struct {
		MemberIDs struct {
			Facts   []int64 `json:"facts"`
			Intents []int64 `json:"intents"`
		} `json:"member_ids"`
	}
	_ = json.Unmarshal(n.Payload, &p)
	return append(append([]int64{}, p.MemberIDs.Facts...), p.MemberIDs.Intents...)
}

// --- helpers: compression input + LLM (§4) ---

func nodeSummary(n *db.Node) string {
	if n == nil {
		return ""
	}
	var p map[string]any
	if json.Unmarshal(n.Payload, &p) == nil {
		if s, ok := p["summary"].(string); ok {
			return s
		}
		if t, ok := p["text"].(string); ok {
			return t
		}
	}
	return ""
}

func nodeConfidence(n *db.Node) string {
	if n == nil {
		return ""
	}
	var p map[string]any
	if json.Unmarshal(n.Payload, &p) == nil {
		if c, ok := p["confidence"].(string); ok {
			return c
		}
	}
	return ""
}

// buildCompressionInput renders the connected sub-graph for the §4 prompt:
// member nodes (summary + id + kind + state + confidence), the internal blood
// edges among members, and — for a §3.1 shared-parent group — the anchor parents
// as context ("공통 부모 #p"), which are NOT members.
func buildCompressionInput(g *coldGraph, b block, nodeByID map[int64]*db.Node) string {
	memberSet := make(map[int64]bool, len(b.Members))
	for _, m := range b.Members {
		memberSet[m] = true
	}
	var sb strings.Builder
	sb.WriteString("【구성원 노드(압축 대상)】:\n")
	for _, m := range b.Members {
		n := nodeByID[m]
		kind := "fact"
		if n != nil && n.Kind == db.KindIntent {
			kind = "intent"
		}
		state := ""
		if n != nil {
			state = n.State
		}
		line := fmt.Sprintf("- #%d [%s/%s] %s", m, kind, state, nodeSummary(n))
		if conf := nodeConfidence(n); conf != "" {
			line += fmt.Sprintf(" (confidence=%s)", conf)
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	// internal edges among members
	var edgeLines []string
	for _, m := range b.Members {
		for _, to := range g.children[m] {
			if memberSet[to] {
				edgeLines = append(edgeLines, fmt.Sprintf("- #%d 산출/파생→ #%d", m, to))
			}
		}
	}
	if len(edgeLines) > 0 {
		sb.WriteString("\n【구성원 사이의 계보 간선(부모→자식)】:\n")
		sort.Strings(edgeLines)
		sb.WriteString(strings.Join(edgeLines, "\n"))
		sb.WriteByte('\n')
	}
	if len(b.Anchors) > 0 {
		sb.WriteString("\n【공통 부모 / 컨텍스트 앵커(구성원이 아니며, 이 결과들이 어떤 의도에서 탐색되었는지 이해하는 용도)】:\n")
		for _, a := range b.Anchors {
			n := nodeByID[a]
			state := ""
			if n != nil {
				state = n.State
			}
			fmt.Fprintf(&sb, "- #%d [%s] %s\n", a, state, nodeSummary(n))
		}
	}
	return sb.String()
}

// compress runs the §4 body LLM call on one block. Uses the same model the agent
// runs on; thinking is left to the model/gateway (a pure summarization step —
// but MiniMax-M3.1 등 **adaptive thinking이 강제된** 모델은 명시적인
// thinking.type=disabled를 거부하므로 여기서는 이 필드를 보내지 않는다).
func (c *Compactor) compress(ctx context.Context, g *coldGraph, b block, nodeByID map[int64]*db.Node) (string, error) {
	tokens := c.outTokens
	if tokens <= 0 {
		tokens = defaultCompactionTokens
	}
	req := llm.CompletionRequest{
		System: []string{compressionSystemPrompt},
		// MaxTokens는 사고+본문 공유 예산이며, 작게 주면 모델이 계속 생각만 하고 본문 차례가 오지 않는다(
		// outTokens 필드 주석 참고). 여기서는 여유를 충분히 준다.
		Messages:  []llm.Message{llm.UserText(buildCompressionInput(g, b, nodeByID))},
		MaxTokens: tokens,
	}
	// 전역 동시성 세마포어(3차 A3, 내부판 v0.12.78에서 가져옴): 탐색 간에 공유한다. 예전에는 탐색마다
	// 각자 4개의 하위 블록을 동시 실행해, 작업 23개가 동시에 압축하면 약 92개 요청이 같은 업스트림에 몰렸다. ctx 취소는 블록 전체
	// 실패로 처리하며 재시도 의미는 바뀌지 않는다.
	if err := compGuard.acquire(ctx); err != nil {
		return "", fmt.Errorf("전역 압축 슬롯 대기 취소됨: %w", err)
	}
	defer compGuard.release()
	msg, stop, usage, err := c.prov.Complete(ctx, req)
	if err != nil {
		return "", err
	}
	body := strings.TrimSpace(msg.Text())
	if body == "" {
		// 본문이 비면 반드시 진단 정보를 함께 내보내야 한다. 그러지 않으면 'empty body from model' 한마디뿐이라
		// 원인을 전혀 찾을 수 없다. 예전에는 여기서 stop reason과 usage를 버려 추측으로만 조사할 수 있었다.
		// 실측으로 확인한 근본 원인 두 가지:
		//   - stop="length": 출력이 max_tokens에서 잘림(adaptive thinking 모델은
		//     먼저 긴 사고를 태우고, 본문 차례가 오기 전에 상한에 부딪힌다).
		//   - thinking 블록만 있고 text 블록이 없음: 모델이 실제로 사고했지만 본문이 비어 있다.
		return "", fmt.Errorf("empty body from model (stop=%q blocks=%d in=%d out=%d thinking=%d)",
			stop, len(msg.Content), usage.InputTokens, usage.OutputTokens, countThinking(msg))
	}
	return body, nil
}

// compressChunked는 블록 하나를 압축하되, 너무 큰 블록은 먼저 여러 하위 블록으로 나누어 하나씩 압축한다.
//
// 나누는 이유: 실측상 사고형 모델의 마무리 여부는 **단일 입력 규모**에 달려 있고 출력 예산과는 무관하다.
// 노드 3개(743 prompt token)는 32768 예산에서 정상 마무리되었고, 노드 26개(3084 prompt
// token)는 32768을 줘도 예산을 다 태우고 211초를 돌아도 본문이 나오지 않았다. 초대형 연결 블록(연결
// 성분 하나에 노드가 수십 개일 수 있음)은 실제로 이러하므로 반드시 나누어야 한다.
//
// 분할해도 원래 의미는 유지된다: 블록은 여전히 '서로 연관된 노드 한 묶음'이고 규모만 작다. 반환된
// 여러 body는 호출자가 구분 표시와 함께 요약 하나로 이어 붙이며, 의미는 원래의 body 하나와 같다.
//
// 하위 블록은 **동시에** 압축한다(직렬이면 시간 상한에 걸린다): 200노드 연결 블록을 블록당 6노드로
// 나누면 하위 블록이 32개이고, 실측에서 하위 블록 하나가 약 124초 걸린다. 직렬이면 32×124 ≈ 66분인데
// 백그라운드 압축 한 번의 시간 상한은 20분뿐이라(defaultCompactionDuration) 반드시
// context deadline exceeded가 난다. 실측한 운영 환경이 바로 이 형태였다: 한 블록이 '하위 블록 15/32
// 압축 실패'를 보고했고, 앞의 하위 블록 14개가 이미 LLM 시간 30분을 헛되이 태운 채 블록 전체가 폐기되었다.
//
// 동시성을 32개 전부가 아니라 4로 잡은 이유: 업스트림은 공유되는 속도 제한 게이트웨이라서 32개를 동시에 돌리면 업스트림이 무너져
// 오히려 모두 실패한다. 4개 동시 실행은 66분을 약 17분으로 줄여 20분 상한 안에 안정적으로 들어온다.
// 하위 블록 하나가 실패하면 여전히 블록 전체가 실패하지만(반쪽짜리 요약을 쓰느니 재시도한다), **성공한 하위 블록의
// 결과는 보존되므로** 실패 후 재시도할 때 처음부터 다시 할 필요가 없다.
func (c *Compactor) compressChunked(ctx context.Context, g *coldGraph, b block, nodeByID map[int64]*db.Node) ([]string, error) {
	limit := c.maxBlockMembers
	if limit <= 0 || len(b.Members) <= limit {
		body, err := c.compress(ctx, g, b, nodeByID)
		if err != nil {
			return nil, err
		}
		return []string{body}, nil
	}
	// 하위 블록 수: limit에 따라 나누며 마지막 블록은 다 차지 않을 수 있다.
	nSubs := (len(b.Members) + limit - 1) / limit
	type subResult struct {
		body string
		err  error
	}
	subs := make([]subResult, nSubs)

	// 동시에 실행하되 동시성을 제한한다.
	sem := make(chan struct{}, compactionSubConcurrency)
	var wg sync.WaitGroup
	for k := 0; k < nSubs; k++ {
		wg.Add(1)
		go func(k int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			i := k * limit
			j := i + limit
			if j > len(b.Members) {
				j = len(b.Members)
			}
			sub := block{Members: b.Members[i:j], Anchors: b.Anchors}
			body, err := c.compress(ctx, g, sub, nodeByID)
			subs[k] = subResult{body: body, err: err}
		}(k)
	}
	wg.Wait()

	out := make([]string, 0, nSubs)
	for k, s := range subs {
		if s.err != nil {
			// 하위 블록 하나가 실패함: 블록 전체를 실패로 본다(반쪽짜리 요약을 쓰느니 재시도한다).
			return nil, fmt.Errorf("하위 블록 %d/%d 압축 실패: %w", k+1, nSubs, s.err)
		}
		out = append(out, s.body)
	}
	return out, nil
}

// countThinking은 메시지에 사고 블록이 몇 개인지 센다. '모델이 사고만 하고 본문이 없음'과
// '모델이 아무것도 반환하지 않음'을 구분하는 데 쓴다.
func countThinking(msg llm.Message) int {
	n := 0
	for _, b := range msg.Content {
		if b.Type == llm.BlockThinking {
			n++
		}
	}
	return n
}

// compressionSystemPrompt is the §4 body prompt.
const compressionSystemPrompt = `당신은 【서로 연관된】 탐색 노드 묶음을 압축해, 플래너가 "이 영역에서 무엇이 밝혀졌는지"를 빠르게 파악할 수 있는 종합 결론(body)을 만듭니다.

입력은 연결된 하위 그래프입니다:
- 노드: 각 항목은 의도 또는 사실의 summary(한 문장)이며 id, 유형(intent/fact), state, confidence(있으면)가 붙어 있습니다.
- 관계: 노드 사이의 계보 간선(A는 B에서 파생 / A가 B를 산출)으로 어떻게 이어지는지 보여 줍니다.
- 노드 사이에 직접 계보 간선은 없지만 같은 상위 의도에 속한다면(그 상위 의도가 "공통 부모 #p"로 따로 주어짐), "이 의도(#p)가 무엇을 탐색해 냈는가"의 관점으로 종합합니다 — 공통 부모는 컨텍스트 앵커일 뿐 압축 대상 구성원이 아닙니다.

이에 따라 body를 작성합니다:
1. 나열하지 말고 종합: 관계를 따라 인과를 엮어(어떤 사실이 어떤 의도를 낳았고, 어떤 의도가 어떤 결론을 냈는지) "이 영역 탐색에서 무엇을 얻었는지"로 서술하고, summary를 하나하나 베끼지 마세요.
2. 구별성 유지: 서로 다른 결론은 각각 분명히 쓰고 뭉뚱그린 한 문장으로 합치지 마세요.
3. 증거 강도 유지: confidence가 있는 결론에는 observed / inferred를 표시합니다. inferred인 부정/의심 결론은 추론일 뿐 재검토 가능하다는 점을 밝히고 확정처럼 쓰지 마세요.
4. id 포함: 각 결론 뒤에 출처 노드 id를 표시해(예: "…(#12,#28)") 플래너가 id로 원래 노드를 복원할 수 있게 합니다.
5. 긍정적 진술, 입력에 있는 것만: 상상으로 보태지 말고 입력에 없는 판단을 들여오지 마세요.
6. 길이는 내용에 맞게: 결론이 적으면 짧게, 많고 서로 다르면 충분히 쓰되 전체는 모든 입력 summary 합계보다 확연히 짧아야 합니다.
7. 종료 상태 의미 유지: intent 구성원은 state와 종료 의미를 유지합니다 — exhausted는 「수단 소진, 방향에 증분 없음」인지 「단계/시간 제한으로 끊김, 미완료이나 막다른 길 아님」인지 밝히고(입력에 stop_reason이 있으면 그대로 옮김), blocked는 외부 장애임을 표시합니다. 플래너는 이것으로 「이 방향을 이어 갈 수 있는지」 판단하므로, 압축하며 이 정보를 삼키면 후속 결정의 근거가 사라집니다.

body 본문만 출력하세요. 한국어로 작성합니다.`
