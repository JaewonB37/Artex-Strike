package agent

// P2-1 도구 라우팅 학습(읽기 전용, 프롬프트 계층): 이 작업에서 같은 차원의 종료 상태 인텐트가 남긴 도구 성적을
// worker의 system prompt에 주입하여 오류율이 높은 수단을 피하게 돕는다. 데이터는
// activity + intent_reflections에서 나온다. 표본이 부족하면 빈 문자열을 반환하며 프롬프트는 글자 하나 바뀌지 않는다.
//
// 이것은 강제 금지가 아니다: 목록에 없는 도구도 쓸 수 있고 목록에 있는 도구도 못 쓰는 것이 아니다. 다만
// '이 차원에서 어느 길이 반복해서 오류를 내는지'를 모델에게 미리 알려 같은 함정에 거듭 빠지는 일을 줄인다.

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/chu0119/pojun/db"
)

// toolRoutingExclude는 결과 기록/제어류 도구다: 이들의 실패는 플랫폼/인자 문제이지
// '이 차원의 탐지 수단' 문제가 아니다. worker가 결과 기록 도구를 바꾸도록 오도하지 않게 통계에서 제외한다.
var toolRoutingExclude = map[string]bool{
	"record_fact": true, "report_finding": true, "insert_assets": true,
	"save_evidence": true, "add_intent": true, "set_goals": true,
	"prove_goal": true, "goal_met": true, "add_hint": true,
	"add_task_scope": true, "remove_task_scope": true, "list_task_scope": true, "retire_intent": true, "steer_work": true,
	"kill_work": true, "job_start": true, "job_stop": true,
	"save_script": true, "Skill": true, "TodoWrite": true,
}

// toolRoutingBlock renders the dimension-scoped tool history. Empty when there
// are fewer than two tools or fewer than 8 total uses (not enough signal).
func toolRoutingBlock(ts *db.ExplorationStore, intent *db.Node, limit int) string {
	if ts == nil || intent == nil {
		return ""
	}
	var p struct {
		Dimension string `json:"dimension"`
		Summary   string `json:"summary"`
		Title     string `json:"title"`
	}
	_ = json.Unmarshal(intent.Payload, &p)
	summary := p.Summary
	if summary == "" {
		summary = p.Title
	}
	dim := IntentDimension(p.Dimension, summary)
	if dim == "" || dim == dimOther {
		return ""
	}
	if limit <= 0 {
		limit = 5
	}
	stats, err := ts.ToolOutcomeStats(dim, limit)
	if err != nil {
		return ""
	}
	riskyRaw, _ := ts.HighErrorTools(dim, 5, 0.6, 3)
	best := make([]db.ToolOutcomeStat, 0, len(stats))
	risky := make([]db.ToolOutcomeStat, 0, len(riskyRaw))
	total := 0
	seen := map[string]bool{}
	accept := func(st db.ToolOutcomeStat, high bool) {
		if toolRoutingExclude[st.Tool] || st.Uses <= 0 || seen[st.Tool] {
			return
		}
		rate := float64(st.Errors) / float64(st.Uses)
		if high && rate < 0.6 {
			return
		}
		if !high && rate >= 0.6 {
			return
		}
		seen[st.Tool] = true
		total += st.Uses
		if high {
			risky = append(risky, st)
		} else {
			best = append(best, st)
		}
	}
	for _, st := range stats {
		accept(st, false)
	}
	for _, st := range riskyRaw {
		accept(st, true)
	}
	if len(best)+len(risky) < 2 || total < 8 {
		return ""
	}
	return renderToolRoutingStats(dim, best, risky)
}

// renderToolRoutingStats is pure so it can be tested without a DB.
func renderToolRoutingStats(dim string, best, risky []db.ToolOutcomeStat) string {
	if len(best) == 0 && len(risky) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n【이 차원의 도구 성과(과거 기록이며 참고용일 뿐 제한이 아님)】")
	b.WriteString("\n차원: " + DimensionLabel(dim) + "。")
	writeStats := func(items []db.ToolOutcomeStat) {
		for _, st := range items {
			rate := 0.0
			if st.Uses > 0 {
				rate = float64(st.Errors) / float64(st.Uses) * 100
				if rate > 100 {
					rate = 100 // use 하나가 여러 error result에 대응할 수 있어 표시할 때 상한을 둔다
				}
			}
			b.WriteString(fmt.Sprintf("\n- %s: %d회 / 오류 %d(%.0f%%)", st.Tool, st.Uses, st.Errors, rate))
		}
	}
	if len(best) > 0 {
		b.WriteString("\n과거 오류율 낮은 순: ")
		writeStats(best)
	}
	if len(risky) > 0 {
		b.WriteString("\n【이 차원의 과거 고오류율(파라미터/입구/도구를 우선 바꾸세요)】")
		writeStats(risky)
	}
	b.WriteString("\n오류율이 높은 도구는 먼저 파라미터/입구/도구를 바꾸세요. 같은 실패 공략을 3회 넘게 반복하지 마세요. 나열되지 않은 도구도 쓸 수 있습니다.")
	return b.String()
}
