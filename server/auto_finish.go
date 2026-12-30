package server

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
)

// 자동 마무리 설정(v0.5.0). 전역 적용. 0은 그 판정 기준 끔(coverage/max).
const (
	settingAutoFinishEnabled    = "auto_finish_enabled"
	settingAutoFinishIdleRounds = "auto_finish_idle_rounds"
	settingAutoFinishMinRounds  = "auto_finish_min_rounds"
	settingAutoFinishCoverage   = "auto_finish_coverage_pct"
	settingAutoFinishMaxRounds  = "auto_finish_max_rounds"
	// 「산출이 있으면 연장」(내부판 v0.12.71 장점 채용, 7차 A14): 라운드 수가 다 되면 최근
	// roundsProgressWindow 라운드의 산출을 먼저 보고, 새 것이 있으면(사실+2/취약점/테스트한 자산) 보폭만큼 연장.
	// 강한 상한=설정값×3. 끄면 설정한 라운드 수로 엄격히 마무리(v0.12.71 이전 동작).
	settingAutoFinishExtendOnProgress = "auto_finish_extend_on_progress"

	defaultAutoFinishIdleRounds = 3
	defaultAutoFinishMinRounds  = 5
	defaultAutoFinishCoverage   = 0
	defaultAutoFinishMaxRounds  = 80
)

type autoFinishConfig struct {
	Enabled     bool
	IdleRounds  int
	MinRounds   int
	CoveragePct int
	MaxRounds   int
	// ExtendOnProgress: max 도달 후 「산출이 있으면 연장」 스위치(기본 켬).
	ExtendOnProgress bool
}

// autoFinishConfigFromPG는 전역 설정을 읽어 안전 범위로 조인다. DB 읽기 실패 시 기본값이며,
// 설정 조회 실패로 작업이 「영원히 마무리 안 됨」에 갇혀서는 안 된다.
func autoFinishConfigFromPG(pg *db.DB) autoFinishConfig {
	c := autoFinishConfig{
		Enabled:          true,
		IdleRounds:       defaultAutoFinishIdleRounds,
		MinRounds:        defaultAutoFinishMinRounds,
		CoveragePct:      defaultAutoFinishCoverage,
		MaxRounds:        defaultAutoFinishMaxRounds,
		ExtendOnProgress: true,
	}
	if pg == nil {
		return c
	}
	if v, ok, err := pg.GetSetting(settingAutoFinishEnabled); err == nil && ok {
		c.Enabled = v == "true" || v == "1"
	}
	if v, ok, err := pg.GetSetting(settingAutoFinishExtendOnProgress); err == nil && ok {
		c.ExtendOnProgress = !(v == "false" || v == "0")
	}
	if n, ok := settingInt(pg, settingAutoFinishIdleRounds); ok {
		c.IdleRounds = clampInt(n, 2, 20)
	}
	if n, ok := settingInt(pg, settingAutoFinishMinRounds); ok {
		c.MinRounds = clampInt(n, 1, 50)
	}
	if n, ok := settingInt(pg, settingAutoFinishCoverage); ok {
		c.CoveragePct = clampInt(n, 0, 100)
	}
	if n, ok := settingInt(pg, settingAutoFinishMaxRounds); ok {
		c.MaxRounds = clampInt(n, 0, 500)
	}
	return c
}

func settingInt(pg *db.DB, key string) (int, bool) {
	v, ok, err := pg.GetSetting(key)
	if err != nil || !ok || strings.TrimSpace(v) == "" {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0, false
	}
	return n, true
}

func clampInt(n, lo, hi int) int {
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}

// evaluateAutoFinish는 순수 판정 함수(단위 테스트 용이). active는 open/running 의도가 있음.
// coveragePct는 0..100, 0=커버리지 사용 불가/끔. maxRounds는 이번에 효력 있는 라운드 상한(0=무제한) —
// 운영 경로는 roundsBudgetTracker가 주며(산출이 있어 연장됐을 수 있음) 순수 함수는 cfg.MaxRounds를
// 직접 읽지 않아 roundsDecision과의 이중 판정을 피한다.
//
// 판정 우선순위: 최대 라운드(강한 상한, 의도가 있어도 마무리) → 커버리지 → 연속 신규 0.
// idle/coverage는 모두 active=false를 요구해, 진행 중인 작업을 잘못 거두지 않는다.
func evaluateAutoFinish(round int64, idle int, active bool, coveragePct int, maxRounds int64, cfg autoFinishConfig) (reason, detail string, ok bool) {
	if !cfg.Enabled {
		return "", "", false
	}
	if maxRounds > 0 && round >= maxRounds {
		return "auto_rounds", fmt.Sprintf("최대 계획 라운드 %d에 도달", maxRounds), true
	}
	if round < int64(cfg.MinRounds) {
		return "", "", false
	}
	if active {
		return "", "", false
	}
	if cfg.CoveragePct > 0 && idle >= 1 && coveragePct >= cfg.CoveragePct {
		return "auto_coverage", fmt.Sprintf("자산 커버리지 %d%% ≥ %d%%(그리고 연속 %d 라운드 신규 없음)", coveragePct, cfg.CoveragePct, idle), true
	}
	if idle >= cfg.IdleRounds {
		return "auto_idle", fmt.Sprintf("연속 %d 라운드 신규 없음(%d번째 라운드)", idle, round), true
	}
	return "", "", false
}

// freshDirection은 이번 trigger에 사용자가 추가한 목표/힌트가 있는지 판단. 있으면 마무리 카운트를 0으로
// 돌려, 목표를 막 더했는데 옛 idle 카운트 때문에 거둬지는 것을 피한다.
func freshDirection(triggers []agent.TriggerEvent) bool {
	for _, ev := range triggers {
		switch ev.Kind {
		case "goal", "goal_edited", "goal_deleted", "hint":
			return true
		}
	}
	return false
}

// recordAndEvaluateAutoFinish는 일반 계획 라운드 하나가 끝난 뒤 진행을 기록하고 마무리 원인을 등록.
// 등록만 하고 settle은 실행하지 않음: 호출 측(plannerLoop)이 이번 inflight를 놓은 뒤 마무리.
func (e *Engine) recordAndEvaluateAutoFinish(t *Task, round int64, triggers []agent.TriggerEvent) {
	pg := e.m.pg
	if pg == nil || t.ExpID <= 0 || t.Store == nil {
		return
	}
	cfg := autoFinishConfigFromPG(pg)
	if !cfg.Enabled {
		return
	}
	facts, findings, err := pg.CountExplorationProgress(t.ExpID)
	if err != nil {
		log.Printf("[auto-finish] task %s 진행 상황 읽기 실패: %v", t.ID, err)
		return
	}
	tested := int64(0)
	coveragePct := 0
	if t.CoverageEnabled {
		if taskID, err := strconv.ParseInt(t.ID, 10, 64); err == nil && e.m.assets != nil {
			if cov, err := e.m.assets.TaskCoverageWithSources(taskID); err == nil && cov != nil {
				tested = int64(cov.Tested)
				if cov.Pct != nil {
					coveragePct = clampInt(int(*cov.Pct*100+0.5), 0, 100)
				}
			}
		}
	}
	idle, err := pg.RecordTaskProgress(t.ID, round, facts, findings, tested)
	if err != nil {
		log.Printf("[auto-finish] task %s 진행 상황 기록 실패: %v", t.ID, err)
		return
	}
	if freshDirection(triggers) {
		if err := pg.ResetTaskProgress(t.ID); err == nil {
			idle = 0
		}
	}
	active := true
	if a, err := t.Store.HasActiveIntent(); err == nil {
		active = a
	} else {
		log.Printf("[auto-finish] task %s frontier 읽기 실패, 아직 판정 안 함: %v", t.ID, err)
		return
	}
	// 라운드 상한(7차 A14, v0.12.71 장점): 도달하면 최근 창의 산출을 먼저 본다 — 아직 산출 중이면 연장하고
	// 작업 페이지에 이유를 명시(작업이 설정 라운드보다 오래 도는 것은 보여야 함). 산출 없음/강한 상한
	// 도달/스위치 꺼짐일 때만 설정 라운드로 마무리.
	maxRounds := int64(0)
	if cfg.MaxRounds > 0 {
		tracker := e.roundsBudgetFor(t.ID, cfg.MaxRounds)
		tracker.observe(progressPoint{round: round, facts: facts, findings: findings, tested: tested})
		prevLimit := tracker.currentLimit()
		settle, detail, limit := roundsDecision(tracker, round, cfg.ExtendOnProgress)
		if settle {
			log.Printf("[auto-finish] task %s 마무리 발동: %s(round=%d idle=%d active=%v coverage=%d%%)",
				t.ID, detail, round, idle, active, coveragePct)
			t.requestSettle("auto_rounds", detail)
			return
		}
		if limit > prevLimit {
			e.noteRoundsExtended(t, tracker, round, limit)
		}
		maxRounds = limit
	}
	reason, detail, ok := evaluateAutoFinish(round, idle, active, coveragePct, maxRounds, cfg)
	if !ok {
		return
	}
	log.Printf("[auto-finish] task %s 마무리 발동: %s(round=%d idle=%d active=%v coverage=%d%%)",
		t.ID, detail, round, idle, active, coveragePct)
	t.requestSettle(reason, detail)
}

// maybePendingSettle은 plannerLoop에서 대기 중인 마무리를 실행. true는 마무리에 들어갔다는 뜻.
// goal_met은 「open+running 의도=0」을 요구(frontier를 먼저 비우고 거둠). auto_rounds는 라운드
// 강한 상한이라 의도가 있어도 거둔다(settle이 스스로 drain). idle/coverage는 판정이 이미 active=false를
// 보장하지만 동시 추가 의도에 대비해 여기서 한 번 더 검사.
func (e *Engine) maybePendingSettle(ctx context.Context, t *Task) bool {
	reason, detail := t.peekSettle()
	if reason == "" {
		return false
	}
	if e.IsPaused(t.ID) || e.IsDeleting(t.ID) || e.isSettling(t.ID) || t.Store == nil {
		return false
	}
	if isTerminalStatus(t.lifecycleSnapshot().Status) {
		return false
	}
	if reason != "auto_rounds" {
		active, err := t.Store.HasActiveIntent()
		if err != nil {
			return false
		}
		if active {
			log.Printf("[settle] task %s 마무리 보류(%s), 실행 중 의도 종료 대기", t.ID, reason)
			return false
		}
	}
	// goal_met은 planner가 「당시」 목표 집합 기준으로 판정한 것이며, 새 목표는 먼저 DB에 저장되고
	// NotifyGoal이 메모리 트리거를 덧붙이기까지 창이 있다. 옛 목표 집합으로 마무리하면 막 추가한 목표까지
	// 작업과 함께 종료된다(settleTaskWithReason은 taskGoalProgress로 달성 현황을 다시 계산).
	// 여기서 DB를 기준으로 한 번 더 확인: open 목표가 남아 있으면 → 대기 마무리를 취소하고 계획 라운드에 재판정을 넘김.
	if reason == "goal_met" {
		open, err := t.Store.HasOpenGoal()
		if err != nil {
			return false // DB 읽기 실패: 마무리하지 않고 다음 깨움을 기다림
		}
		if open {
			t.clearSettle()
			log.Printf("[settle] task %s goal_met 마무리 취소: 목표 집합이 바뀌었고 아직 미달성 목표가 있음", t.ID)
			return false
		}
	}
	e.settleTaskWithReason(ctx, t, reason, detail)
	return true
}
