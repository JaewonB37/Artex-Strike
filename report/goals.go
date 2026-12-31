package report

import (
	"encoding/json"

	"github.com/JaewonB37/Artex-Strike/db"
)

// GoalLine은 보고서의 작업 목표 하나와 달성 현황(v0.6.31).
//
// 배경: 작업이 일부 목표만 끝냈을 수 있는데 예전 보고서에는 원본 Goal 텍스트만 있어
// 「어느 목표가 증명됐고 어느 것이 안 됐는지」를 알 수 없었다. 이제 Markdown/docx 모두 목표별
// 상태를 나열하고, 전부 달성이 아니면 명확히 표시해 전달물이 「전부 완료」처럼 보이지 않게 한다.
type GoalLine struct {
	Text     string
	State    string // open | met(goal 노드 상태)
	Criteria string // 확인 가능한 검수 기준(빌 수 있음)
}

// Met는 이 목표가 prove_goal로 항목별 증명됐음을 뜻한다.
func (g GoalLine) Met() bool { return g.State == "met" }

// GoalLines는 goal 노드를 보고서 줄로 바꾼다. nil/빈 입력은 nil 반환(보고서에서 그 절 생략).
func GoalLines(nodes []*db.Node) []GoalLine {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]GoalLine, 0, len(nodes))
	for _, n := range nodes {
		var p struct {
			Text     string `json:"text"`
			Criteria string `json:"criteria"`
		}
		_ = json.Unmarshal(n.Payload, &p)
		if p.Text == "" {
			continue
		}
		out = append(out, GoalLine{Text: p.Text, State: n.State, Criteria: p.Criteria})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// GoalTally는 (달성 수, 전체 수)를 반환.
func GoalTally(goals []GoalLine) (met, total int) {
	for _, g := range goals {
		total++
		if g.Met() {
			met++
		}
	}
	return met, total
}
