package server

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
)

// 작업 수준 예산 게이트웨이(v0.4.101 P0-3).
//
// 기존 intent 수준 예산은 의도 하나만 제약. planner 라운드, 압축, reporter, 재시험은 모두 예산 밖.
// 여기서 작업 수준에 게이트를 하나 더 둠:
//   - token / USD / 벽시계 세 종류 상한(0=제한 없음);
//   - warn_pct(기본 80%)에 닿으면 마무리 알림을 한 번 주입. planner가 이를 근거로 수렴해 뚫고 새 긴 사슬은 안 엶;
//   - 100%에 닿으면 settleTaskWithReason("budget"), 종료 원인은 다른 timeout과 구분 가능.
//
// 자동 모델 교체는 안 함: 작업 사슬의 profile 비용 차이를 신뢰성 있게 추론할 수 없고 섣불리 바꾸면 작업이
// 쓸 수 없는 작은 모델로 떨어질 수 있음. 후속 P1으로 보류(profile 가격 메타데이터 필요).
const (
	settingTaskBudgetTokens  = "task_budget_tokens"
	settingTaskBudgetUSD     = "task_budget_usd"
	settingTaskBudgetMinutes = "task_budget_minutes"
	settingTaskBudgetWarnPct = "task_budget_warn_pct"

	defaultTaskBudgetWarnPct = 80
)

type taskBudgetConfig struct {
	Tokens  int64
	USD     float64
	Minutes int
	WarnPct int
}

func (c taskBudgetConfig) enabled() bool {
	return c.Tokens > 0 || c.USD > 0 || c.Minutes > 0
}

func taskBudgetFromPG(pg *db.DB) taskBudgetConfig {
	c := taskBudgetConfig{WarnPct: defaultTaskBudgetWarnPct}
	if pg == nil {
		return c
	}
	if n, ok := settingInt(pg, settingTaskBudgetTokens); ok && n > 0 {
		c.Tokens = int64(clampInt(n, 100_000, 2_000_000_000))
	}
	if v, ok, err := pg.GetSetting(settingTaskBudgetUSD); err == nil && ok {
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f > 0 {
			if f > 1_000_000 {
				f = 1_000_000
			}
			c.USD = f
		}
	}
	if n, ok := settingInt(pg, settingTaskBudgetMinutes); ok && n > 0 {
		c.Minutes = clampInt(n, 1, 10080)
	}
	if n, ok := settingInt(pg, settingTaskBudgetWarnPct); ok {
		c.WarnPct = clampInt(n, 50, 95)
	}
	return c
}

type taskBudgetStatus struct {
	Config      taskBudgetConfig
	TokensUsed  int64
	USDUsed     float64
	MinutesUsed float64
	Pct         float64
	Level       string // ok|warn|exceeded
	Detail      string
	Unpriced    bool
}

func (e *Engine) taskBudgetStatus(t *Task) *taskBudgetStatus {
	if e == nil || e.m == nil || e.m.pg == nil || t == nil {
		return nil
	}
	cfg := taskBudgetFromPG(e.m.pg)
	if !cfg.enabled() {
		return nil
	}
	st := &taskBudgetStatus{Config: cfg}
	if u, err := e.m.pg.UsageByTask(t.ID); err == nil {
		st.TokensUsed = int64(u.InputTokens + u.OutputTokens)
	}
	if rows, err := e.m.pg.UsageModelsByTask(t.ID); err == nil {
		for _, r := range rows {
			c, known := estimateUSDCost(r.Model, r.InputTokens, r.OutputTokens)
			st.USDUsed += c
			if !known {
				st.Unpriced = true
			}
		}
	}
	// 분 예산 = 첫 실행부터 현재 - 누적 일시 중지 - 현재의 일시 중지. t.FirstRunAt이 아니라
	// DB를 직접 읽음: 후자는 lifecycleMu 아래에서 써 맨 읽기는 StampTaskFirstRun과 경쟁.
	// 일시 중지 시간을 안 빼면 「잠시 중지 후 복구」가 바로 상한에 부딪혀 마무리된다.
	if lifecycle := t.lifecycleSnapshot(); lifecycle.FirstRunAt > 0 {
		var secs float64
		err := e.m.pg.QueryRow(`SELECT GREATEST(0,
  EXTRACT(EPOCH FROM (now() - first_run_at))
  - COALESCE(paused_total_seconds,0)
  - CASE WHEN paused_at IS NOT NULL THEN EXTRACT(EPOCH FROM (now() - paused_at)) ELSE 0 END)
FROM tasks WHERE id=$1 AND first_run_at IS NOT NULL`, t.ID).Scan(&secs)
		if err != nil {
			secs = time.Since(time.Unix(lifecycle.FirstRunAt, 0)).Seconds()
		}
		st.MinutesUsed = secs / 60
	}
	maxPct := 0.0
	if cfg.Tokens > 0 {
		p := float64(st.TokensUsed) / float64(cfg.Tokens) * 100
		if p > maxPct {
			maxPct = p
		}
	}
	if cfg.USD > 0 {
		p := st.USDUsed / cfg.USD * 100
		if p > maxPct {
			maxPct = p
		}
	}
	if cfg.Minutes > 0 {
		p := st.MinutesUsed / float64(cfg.Minutes) * 100
		if p > maxPct {
			maxPct = p
		}
	}
	st.Pct = maxPct
	switch {
	case maxPct >= 100:
		st.Level = "exceeded"
	case maxPct >= float64(cfg.WarnPct):
		st.Level = "warn"
	default:
		st.Level = "ok"
	}
	parts := make([]string, 0, 3)
	if cfg.Tokens > 0 {
		parts = append(parts, fmt.Sprintf("tokens %d/%d (%.0f%%)", st.TokensUsed, cfg.Tokens, float64(st.TokensUsed)/float64(cfg.Tokens)*100))
	}
	if cfg.USD > 0 {
		parts = append(parts, fmt.Sprintf("USD %.2f/%.2f (%.0f%%)", st.USDUsed, cfg.USD, st.USDUsed/cfg.USD*100))
	}
	if cfg.Minutes > 0 {
		parts = append(parts, fmt.Sprintf("%.0f/%d min", st.MinutesUsed, cfg.Minutes))
	}
	st.Detail = strings.Join(parts, "；")
	if st.Unpriced {
		st.Detail += "; 일부 모델은 가격이 없어 USD는 하한값입니다"
	}
	return st
}

// enforceTaskBudget is called at planner-round and worker-claim boundaries.
// Returns true when the task was settled due to budget exhaustion.
func (e *Engine) enforceTaskBudget(t *Task) bool {
	if e == nil || t == nil {
		return false
	}
	st := e.taskBudgetStatus(t)
	if st == nil || st.Level == "ok" {
		return false
	}
	switch st.Level {
	case "warn":
		key := fmt.Sprintf("task_budget_warned_%s", t.ID)
		if v, ok, _ := e.m.pg.GetSetting(key); ok {
			if ts, err := strconv.ParseInt(v, 10, 64); err == nil && time.Since(time.Unix(ts, 0)) < 30*time.Minute {
				return false
			}
		}
		_ = e.m.pg.SetSetting(key, strconv.FormatInt(time.Now().Unix(), 10))
		msg := fmt.Sprintf("【작업 예산 경고】작업 예산의 %.0f%%(%s)에 도달했습니다. 즉시 수렴하세요: 새 긴 체인/새 방향 시작을 멈추고,"+
			"기존 단서를 먼저 뚫어 fact/finding으로 기록하세요; 예산이 소진되면 작업이 강제로 마무리됩니다.", st.Pct, st.Detail)
		t.trigMu.Lock()
		t.pendingTriggers = append(t.pendingTriggers, agent.TriggerEvent{Kind: "budget_warn", Detail: msg})
		t.trigMu.Unlock()
		log.Printf("[budget] task %s 작업 예산 %.0f%%(%s), 수렴 알림 주입", t.ID, st.Pct, st.Detail)
		t.Notify()
		return false
	case "exceeded":
		log.Printf("[budget] task %s 작업 예산 소진(%s), 강제 마무리", t.ID, st.Detail)
		e.emitActivity(t, db.Activity{Worker: "system", Kind: "text",
			Summary: fmt.Sprintf("작업 예산 소진: %s; 새 탐색을 멈추고 마무리하세요", st.Detail)})
		// 예산 마무리는 종국 planner를 안 돌림(token 한 라운드를 또 태움). 기존 목표/증거로 종료 상태를 바로 저장.
		e.settleTaskWithReason(context.Background(), t, "budget", "작업 예산 소진: "+st.Detail)
		return true
	}
	return false
}
