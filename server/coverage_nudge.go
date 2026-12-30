package server

import (
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
)

// 커버리지 매트릭스 빈틈 알림(v0.4.100 재작성).
//
// 옛 구현(v0.4.63)은 6종 키워드 정규식으로 의도 텍스트를 훑었고, planner prompt의 10종 목록,
// graph_overview의 「fact가 닿은 자산 비율」과 서로 안 맞는 세 기준이었다. 이제 agent.CoverageMatrix
// (asset × dimension)로 통일: 엔진은 매트릭스에서 「미테스트 수가 가장 많고 가치가 높은」 1–2칸만 골라
// 알리며, 자산 샘플과 차원의 공략법을 지목한다.
//
// 칸·작업당 6시간에 한 번만 알림. 작업의 의도가 너무 적으면(<5) 알리지 않음.
const coverageNudgeThrottle = 6 * time.Hour

func (e *Engine) nudgeCoverageGaps(t *Task) {
	if e.m.pg == nil || t == nil || t.Store == nil || e.m.assets == nil {
		return
	}
	intents, err := t.Store.ListByKind(db.KindIntent, 1000)
	if err != nil || len(intents) < 5 {
		// 의도가 너무 적으면(시작 직후/테스트 상황) 커버리지 빈틈은 잠시 말하지 않음.
		return
	}
	tid, _ := strconv.ParseInt(t.ID, 10, 64)
	if tid <= 0 {
		return
	}
	m := agent.CoverageMatrixForTask(e.m.assets, t.Store, tid)
	if m == nil || m.Assets == 0 {
		return
	}
	nudged := 0
	for _, gap := range m.TopGaps {
		if nudged >= 2 {
			break
		}
		if gap.Untested < 2 || gap.Dimension == "" || gap.Dimension == "other" {
			continue
		}
		settingKey := fmt.Sprintf("coverage_nudge_%s_%s_%s", t.ID, gap.Dimension, gap.AssetType)
		if v, ok, _ := e.m.pg.GetSetting(settingKey); ok {
			if ts, err := strconv.ParseInt(v, 10, 64); err == nil && time.Since(time.Unix(ts, 0)) < coverageNudgeThrottle {
				continue
			}
		}
		samples := strings.Join(gap.Samples, "、")
		if samples == "" {
			samples = "(list_untested_assets로 샘플 확인)"
		}
		msg := fmt.Sprintf("커버리지 매트릭스 공백: %s 유형 자산 %d개가 아직 【%s】 테스트되지 않음. %s에 이 유형 의도 1건 배정 권장 — %s "+
			"summary에 대상 endpoint, 도구, 판정 기준을 명확히 쓰세요. 이 유형이 이 목표에 명백히 맞지 않으면 아주 작은 확인 의도를 배정하거나 fact로 부적합을 설명하고, 조용히 건너뛰지 마세요.",
			gap.AssetType, gap.Untested, agent.DimensionLabel(gap.Dimension), samples, agent.DimensionTip(gap.Dimension))
		t.trigMu.Lock()
		t.pendingTriggers = append(t.pendingTriggers, agent.TriggerEvent{Kind: "coverage_gap", Detail: msg})
		t.trigMu.Unlock()
		_ = e.m.pg.SetSetting(settingKey, strconv.FormatInt(time.Now().Unix(), 10))
		log.Printf("[coverage] task %s 공백 알림: %s×%s 미테스트 %d", t.ID, gap.AssetType, gap.Dimension, gap.Untested)
		nudged++
	}
	if nudged > 0 {
		t.Notify()
	}
}
