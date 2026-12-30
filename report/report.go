// Package report renders a deliverable Markdown report from the exploration
// graph: confirmed findings (with severity/evidence) (docs §15 P5).
package report

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/chu0119/pojun/db"
)

// Input bundles what the report needs.
type Input struct {
	Title       string
	Goal        string
	GeneratedAt time.Time
	AssetCounts map[string]int
	Findings    []*db.Node
	// Goals는 작업 목표별 달성 상태(레드팀판 v0.6.31에서 내려옴). nil = 보고서에서 「목표 달성 현황」 생략.
	Goals []GoalLine
	// Coverage는 「범위와 제외」 소절(v0.4.100). nil = 생략.
	Coverage *CoverageSection
}

// CoverageRow is one untested asset-type × dimension gap.
type CoverageRow struct {
	Dimension string
	AssetType string
	Untested  int
	Samples   string
}

// CoverageSection is the report-facing coverage/exclusion summary. It is built
// from agent.CoverageMatrix by the server so the report package stays free of
// agent/db-query imports.
type CoverageSection struct {
	Assets     int
	Tested     int
	InProgress int
	Findings   int
	Rows       []CoverageRow
	Note       string
}

type findingView struct {
	VulnClass string
	Name      string
	Severity  string
	Summary   string
	PoC       string
}

func parseFinding(n *db.Node) findingView {
	var p struct {
		VulnClass string `json:"vulnclass"`
		Name      string `json:"name"`
		Severity  string `json:"severity"`
		Summary   string `json:"summary"`
		Evidence  struct {
			PoC string `json:"poc"`
		} `json:"evidence"`
	}
	_ = json.Unmarshal(n.Payload, &p)
	return findingView{p.VulnClass, p.Name, p.Severity, p.Summary, p.Evidence.PoC}
}

var sevRank = map[string]int{"critical": 0, "high": 1, "medium": 2, "low": 3, "": 4}

// Markdown renders the report.
func Markdown(in Input) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Artex Strike 보안 진단 · 모의해킹 보고서 — %s\n\n", nz(in.Title, "이름 없는 작업"))
	fmt.Fprintf(&b, "- **작업 목표**: %s\n", nz(in.Goal, "(지정되지 않음)"))
	fmt.Fprintf(&b, "- **생성 시각**: %s\n\n", in.GeneratedAt.Format("2006-01-02 15:04:05"))

	// summary
	fmt.Fprintf(&b, "## 1. 경영진 및 비전공자 요약\n\n")
	fmt.Fprintf(&b, "- 확인된 취약점: **%d**건\n", len(in.Findings))
	fmt.Fprintf(&b, "- 진단 자산: ")
	var types []string
	for t := range in.AssetCounts {
		types = append(types, t)
	}
	sort.Strings(types)
	for i, t := range types {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s %d", t, in.AssetCounts[t])
	}
	b.WriteString("\n\n")

	// 목표 달성 현황(레드팀판 v0.6.31에서 내려옴): 「얼마나 끝냈는지」를 사실대로 보여, 일부만
	// 완료하고 전부 완료처럼 보이는 것을 피한다.
	if len(in.Goals) > 0 {
		met, total := GoalTally(in.Goals)
		fmt.Fprintf(&b, "## 목표 달성 현황\n\n")
		fmt.Fprintf(&b, "- 목표 총계: **%d**, 달성 입증: **%d**", total, met)
		if met < total {
			b.WriteString(" (**전체 달성 아님**, 작업은 「미완료」로 기록됨)")
		}
		b.WriteString("\n\n")
		for i, g := range in.Goals {
			mark := "미달성"
			if g.Met() {
				mark = "달성"
			}
			fmt.Fprintf(&b, "%d. [%s] %s", i+1, mark, g.Text)
			if g.Criteria != "" {
				fmt.Fprintf(&b, " (검수 기준: %s)", g.Criteria)
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}

	// coverage / exclusion(v0.4.100): 보고서는 무엇을 찾았는지뿐 아니라 무엇을 안 테스트했고
	// 어느 방향을 시도했으나 산출이 0인지도 말한다. 데이터는 커버리지 매트릭스에서 오며 planner 정세/엔진 알림과 같은 출처.
	if c := in.Coverage; c != nil {
		fmt.Fprintf(&b, "## 커버리지 및 제외 항목\n\n")
		fmt.Fprintf(&b, "- 범위 내 자산: **%d**개, 접근 완료: **%d**개, 진행 중: **%d**개, 확인된 취약점: **%d**개.\n\n", c.Assets, c.Tested, c.InProgress, c.Findings)
		if len(c.Rows) > 0 {
			b.WriteString("| 미테스트 차원 | 자산 유형 | 미테스트 수량 | 샘플 |\n|---|---|---:|---|\n")
			for _, r := range c.Rows {
				fmt.Fprintf(&b, "| %s | %s | %d | %s |\n", r.Dimension, r.AssetType, r.Untested, r.Samples)
			}
			b.WriteString("\n")
		}
		if c.Note != "" {
			fmt.Fprintf(&b, "> %s\n\n", c.Note)
		}
	}

	// findings
	fmt.Fprintf(&b, "## 발견 사항\n\n")
	if len(in.Findings) == 0 {
		b.WriteString("_이번에 확인된 취약점이 없습니다._\n\n")
	} else {
		fs := make([]findingView, 0, len(in.Findings))
		for _, n := range in.Findings {
			fs = append(fs, parseFinding(n))
		}
		sort.SliceStable(fs, func(i, j int) bool { return sevRank[fs[i].Severity] < sevRank[fs[j].Severity] })
		for i, f := range fs {
			fmt.Fprintf(&b, "### %d. [%s] %s\n\n", i+1, strings.ToUpper(nz(f.Severity, "info")), nz(f.Name, nz(vulnClassKO(f.VulnClass), "미분류")))
			fmt.Fprintf(&b, "%s\n\n", nz(f.Summary, ""))
			if f.PoC != "" {
				fmt.Fprintf(&b, "**PoC / 증거:**\n\n```\n%s\n```\n\n", f.PoC)
			}
		}
	}

	return b.String()
}

func nz(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}
