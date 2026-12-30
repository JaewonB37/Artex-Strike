package agent

import (
	"fmt"
	"strings"
	"time"

	"github.com/chu0119/pojun/db"
)

// renderBacklogHygiene는 '너무 오래 대기'했거나 '전제가 무효로 의심되는' open 인텐트를 이번 라운드 계획 입력에 나열하고,
// 계획자가 건별로 판정하게 한다(유지 / retire_intent로 폐기 / 새 사실에 따라 재배정).
//
// 필요한 이유(2026-11-13 작업 20 점검): 계획자는 이미 새 결론을 읽었지만(인텐트 124/124가 모두 기존 fact에
// 앵커됨) '이미 대기열에 있는 옛 인텐트'를 철회할 도구가 없었다. #5225/#5226은 목표가 반증된 지
// 6시간 뒤에도 여전히 open이어서 worker가 언젠가 헛수고를 할 상황이었다. 여기서는 알리기만 하고 폐기는 여전히 모델이 명시적으로 호출하며,
// 추적 가능한 사유를 남기고 자동으로 종료시키지 않는다.
func renderBacklogHygiene(ts *db.ExplorationStore) string {
	if ts == nil {
		return ""
	}
	items, err := ts.OpenIntentHygiene(2*time.Hour, 40)
	if err != nil || len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n【적체 정리(이번 라운드 필수 처리)】: 아래 대기 의도는 2시간 넘게 대기했거나, 기준이 된 사실이 이후 결론으로 부정되었습니다.")
	b.WriteString("하나씩 판정: 여전히 유효 → 유지; 전제가 무효/방향이 배제됨 → retire_intent 호출(reason에 어느 fact/finding이 부정했는지 명시);")
	b.WriteString("중복 때문이면 → retire_intent에 반드시 살아 있는 대체 의도(open/running/done)를 가리키는 superseded_by를 넣고, 이미 퇴역한 것을 가리키면 안 됩니다;")
	b.WriteString("라운드당 최대 6개까지 퇴역하고 나머지는 다음 라운드에 처리하세요 — 먼저 대체 관계를 분명히 확인하고, 적체를 치우려고 한 부류의 능력을 통째로 지우지 마세요.")
	const maxShow = 5
	for i, it := range items {
		if i == maxShow {
			fmt.Fprintf(&b, "\n- …같은 유형의 적체 %d건이 더 있음(graph_overview 참조)", len(items)-maxShow)
			break
		}
		fmt.Fprintf(&b, "\n- #%d(대기 %.1f시간, 우선순위 %d): %s", it.ID, it.AgeHours, it.Priority, clampForPrompt(it.Summary, 70))
		for _, w := range it.Warnings {
			b.WriteString("\n  ⚠ " + clampForPrompt(w, 100))
		}
	}
	return b.String()
}

// clampForPrompt는 프롬프트의 긴 텍스트를 자른다(rune 단위, 원래 뜻이 담긴 앞부분을 유지).
func clampForPrompt(s string, n int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
