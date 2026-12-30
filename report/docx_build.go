package report

// 보고서 내보내기 docx 조립: 작업 총보고서 + 단일 취약점 보고서.
// 데이터는 findings 테이블(ListFindingsForExport/GetFinding, report 본문과 증거 포함)에서 오며
// 여기서는 조판만 한다. 내장 템플릿의 두 판식은 BuildTaskDocx / BuildFindingDocx 참조.

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/db"
)

// TaskDocxInput은 총보고서의 입력.
type TaskDocxInput struct {
	TaskID      int64
	Title       string
	Goal        string
	GeneratedAt time.Time
	AssetCounts map[string]int
	Findings    []*db.DBFinding
	// Goals는 작업 목표별 달성 상태(레드팀판 v0.6.31에서 내려옴). nil = 보고서에서 「목표 달성 현황」 생략.
	Goals []GoalLine
	// AssetNames 자산 id → 읽기용 이름(도메인/IP/URL). nil/누락은 "id:N"으로 대체(A8).
	AssetNames map[int64]string
	// Retests finding id → 재검증 기록(최신이 앞). 보고서에 「재검증 기록」 소절 포함(A9).
	Retests map[int64][]*db.FindingRetest
	// Customer 의뢰처(기업명, 쉼표 연결. 비면 표지에서 그 줄 생략). A12
	Customer string
	// TestWindow 테스트 기간 설명(예 「2026-10-29 ~ 2026-10-31」. 비면 생성 시각만). A12
	TestWindow string
	// AppendixAssets 부록 자산 목록: 유형 → 읽기용 이름 목록(A16. nil = 부록 없음).
	AppendixAssets map[string][]string
	// Classification 비밀 등급/용도 자리(비면 기본 「내부 자료 · 승인된 당사자 한정」). A12
	Classification string
	// PageHeader 머리글 텍스트(비면 「침투 테스트 보고서」).
	PageHeader string
	// ArtifactImage 증거 첨부 이미지 해석기(v0.5.0): Markdown의
	// ![설명](artifact:<id>)는 이미지로 내장된다. nil = 글 설명으로 강등.
	ArtifactImage func(id int64) (data []byte, caption string, ok bool)
	// Coverage는 「범위와 제외」 소절(v0.4.100). nil = 생략.
	Coverage *CoverageSection
	// RedTeamMeta는 finding id → MITRE ATT&CK 태그 및 블루팀 탐지 상태.
	RedTeamMeta map[int64]db.FindingRedTeamMeta
	// AttackPath는 작업의 주요 공격 경로 및 퍼플팀 탐지 집계 요약.
	AttackPath *db.AttackPathSummary
}

func overallRiskRating(fs []*db.DBFinding) (grade, summary string) {
	c := countSev(fs, "critical")
	h := countSev(fs, "high")
	m := countSev(fs, "medium")
	l := countSev(fs, "low")
	switch {
	case c > 0:
		return "매우 위험 (긴급 조치 필요)",
			fmt.Sprintf("이번 진단에서 즉시 악용될 수 있는 '심각' 등급 취약점이 %d건(전체 %d건 중) 확인되었습니다. 공격자가 중요 정보 유출, 권한 탈취 또는 서비스 중단을 일으킬 수 있으므로 관련 담당자들과 협의해 즉시~72시간 내 긴급 조치를 권장합니다.", c, len(fs))
	case h > 0:
		return "위험 (조기 개선 필요)",
			fmt.Sprintf("'심각' 등급은 없으나 실제 보안 사고로 이어질 수 있는 '높음' 등급 취약점이 %d건(전체 %d건 중) 확인되었습니다. 외부 노출 영역과 인증·권한 경계를 중심으로 7일 이내 우선 개선을 권장합니다.", h, len(fs))
	case m > 0:
		return "주의 (단계적 보완 권장)",
			fmt.Sprintf("치명적인 취약점은 확인되지 않았으나 특정 조건에서 악용 가능한 '중간' 등급 취약점 %d건이 확인되었습니다. 정기 개발·운영 일정(30일 이내)에 반영해 단계적으로 보완하십시오.", m)
	case l > 0:
		return "양호 (권고 사항 참고)",
			fmt.Sprintf("주요 보안 위험은 확인되지 않았으며 보안 수준 강화를 위한 '낮음' 등급 개선 권고 %d건이 도출되었습니다.", l)
	default:
		return "양호",
			"이번 진단 범위 내에서는 확인된 보안 취약점이 없습니다. 다만 미테스트 영역(2장 참고)과 지속적인 변경 사항에 대한 정기 점검을 권장합니다."
	}
}

func remediationSLA(sev string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return "즉시 ~ 72시간 이내"
	case "high":
		return "7일 이내"
	case "medium":
		return "30일 이내"
	case "low":
		return "정기 업데이트 반영"
	default:
		return "검토 후 반영"
	}
}

func businessImpactBrief(sev string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return "별도 내부 권한 없이도 주요 데이터 유출, 계정·시스템 장악 또는 서비스 중단으로 직결될 수 있는 매우 높은 위험입니다."
	case "high":
		return "비인가 접근, 권한 상승 또는 중요 정보 노출 가능성이 높아 신속한 차단·수정이 필요한 위험입니다."
	case "medium":
		return "특정 조건이 충족될 경우 보안 경계가 약화되거나 추가 공격의 발판으로 활용될 수 있는 위험입니다."
	case "low":
		return "당장 큰 피해로 이어질 가능성은 낮으나 방치 시 정보 노출이나 보안 수준 저하를 유발할 수 있는 개선 권고입니다."
	default:
		return "보안 관리 수준을 높이기 위한 참고 사항입니다."
	}
}

func detectionStatusKO(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "alerted":
		return "경보 탐지(Alerted)"
	case "logged":
		return "로그 기록(Logged)"
	case "blocked":
		return "사전 차단(Blocked)"
	case "missed":
		return "미탐(Missed)"
	default:
		return "미검증(Untested)"
	}
}

func sevRankKey(f *db.DBFinding) int {
	switch strings.ToLower(f.Severity) {
	case "critical":
		return 0
	case "high":
		return 1
	case "medium":
		return 2
	case "low":
		return 3
	default:
		return 4
	}
}

// BuildTaskDocx는 작업 총보고서를 렌더한다:
// 표지(가운데 제목/의뢰처/비밀 등급/날짜) → 목차(TOC 필드) → 一、평가 개요 →
// 二、테스트 범위와 방법론 → 三、취약점 상세(유형별 접기 그룹+색상+재검증+트래픽 증거) →
func riskGradeKR(sev string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return "상 (심각)"
	case "high":
		return "상 (높음)"
	case "medium":
		return "중 (중간)"
	case "low":
		return "하 (낮음)"
	default:
		return "참고"
	}
}

func firstSentence(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if s == "" {
		return "-"
	}
	for _, sep := range []string{". ", "다. ", "요. "} {
		if idx := strings.Index(s, sep); idx > 0 {
			s = strings.TrimSpace(s[:idx+len(sep)-1])
			break
		}
	}
	r := []rune(s)
	if maxRunes > 0 && len(r) > maxRunes {
		return string(r[:maxRunes]) + "…"
	}
	return s
}

func extractRemediationBullets(reportText, sev string) string {
	lines := strings.Split(reportText, "\n")
	inRem := false
	var bullets []string
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "#") {
			low := strings.ToLower(t)
			inRem = strings.Contains(low, "조치") || strings.Contains(low, "대응") || strings.Contains(low, "수정") || strings.Contains(low, "권고") || strings.Contains(low, "remediation")
			continue
		}
		if inRem && (strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "• ") || strings.HasPrefix(t, "* ")) {
			item := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(t, "- "), "• "), "* "))
			if item != "" {
				bullets = append(bullets, "• "+item)
			}
		}
	}
	if len(bullets) > 0 {
		return strings.Join(bullets, "\n")
	}
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical", "high":
		return "• 서버 측 권한·인증 검증 로직을 즉시 보강하고 비인가 요청을 기본 차단하도록 조치 권고\n• 임시 완화 조치(WAF/접근 제어 강화) 후 수정 배포 및 재테스트 검증 권고"
	case "medium":
		return "• 취약한 설정 및 비밀번호/권한 정책을 강화하고 정기 배포 일정 내 수정 권고\n• 관련 보안 이벤트 로그 모니터링 규칙 보강 권고"
	default:
		return "• 보안 모범 사례에 따라 설정 헤더 및 운영 정책을 단계적으로 보강 권고"
	}
}

// BuildTaskDocx는 한국 보안 컨설팅 표준 양식(표지 → Confidential Agreements → 차례 →
// Ⅰ. 개요 → Ⅱ. 모의해킹 수행 결과 → Ⅲ. 발견 취약점 및 대응방안 → Ⅳ. 별첨)과
// 현대 레드팀 리포팅(SpecterOps Attack Narrative + MITRE ATT&CK)을 결합해 보고서를 생성한다.
func BuildTaskDocx(in TaskDocxInput) *Docx {
	d := NewDocx()
	d.SetArtifactImageResolver(in.ArtifactImage)
	if in.PageHeader != "" {
		d.SetHeaderText(in.PageHeader)
	}

	grade, riskSummary := overallRiskRating(in.Findings)
	critCnt := countSev(in.Findings, "critical")
	highCnt := countSev(in.Findings, "high")
	medCnt := countSev(in.Findings, "medium")
	lowCnt := countSev(in.Findings, "low")
	customerLabel := nz(in.Customer, "고객사")
	classification := in.Classification
	if classification == "" {
		classification = "내부 자료 · 인가된 대상에 한함"
	}

	// ── Page 1: 표지 ──
	for i := 0; i < 4; i++ {
		d.CoverLine("", 0, false)
	}
	d.CoverLine(fmt.Sprintf("%d년 %s 정보시스템 보안 진단", in.GeneratedAt.Year(), customerLabel), 24, false)
	d.CoverLine("", 0, false)
	d.CoverLine(in.Title, 32, true)
	d.CoverLineColored("모의해킹 결과보고서", 52, "1B365D", true)
	d.CoverLine("", 0, false)
	d.CoverLine(in.GeneratedAt.Format("2006. 01."), 26, false)
	for i := 0; i < 3; i++ {
		d.CoverLine("", 0, false)
	}
	if in.Customer != "" {
		d.CoverLine("의뢰처:"+in.Customer, 26, false)
	}
	d.CoverLine(classification, 22, false)
	d.CoverLine("종합 보안 등급: "+grade, 24, true)
	d.CoverLine(fmt.Sprintf("발견 취약점 총 %d건 (심각 %d / 높음 %d / 중간 %d / 낮음 %d)", len(in.Findings), critCnt, highCnt, medCnt, lowCnt), 22, false)
	d.CoverLine("Artex Strike", 24, true)
	d.PageBreak()

	// ── Page 2: Confidential Agreements ──
	d.H1("Confidential Agreements")
	d.P(fmt.Sprintf("Artex Strike는 최선의 노력과 성의를 다하여 수행한 %s IT 취약점 진단·모의해킹 평가의 결과물로서 본 보고서를 제출합니다.", customerLabel))
	d.P("본 보고서에는 고객사와 관련한 기밀사항이 포함되어 있으므로 내부의 정보보안 담당자 및 승인 받은 관련자에 한하여 열람이 가능하도록 관리하여 주시기 바랍니다.")
	d.P("아울러 사업 수행을 위하여 적용한 고유한 점검 방법론과 기술에 대해서는 전체 또는 부분을 외부에 유출하거나 무단으로 사용할 수 없으므로 유의하여 주시기 바랍니다.")
	d.P("Artex Strike는 고객사의 동의 및 승인 없이 본 보고서의 내용을 보관 또는 활용하지 않을 것을 약속드립니다.")
	d.P("")
	d.Table(
		[]string{"항목", "내용"},
		[][]string{
			{"작성일자", in.GeneratedAt.Format("2006년 01월 02일")},
			{"검 토 자", customerLabel},
			{"작 성 자", "Artex Strike"},
			{"문서 등급", classification},
		},
	)
	d.PageBreak()

	// ── Page 3: 차 례 ──
	d.CoverLineColored("차  례", 36, "1B365D", true)
	d.P("")
	d.Table(
		[]string{"구분", "주요 내용"},
		[][]string{
			{"[ 요 약 ]", "종합 보안 등급 · 발견 취약점 총괄 현황 · 주요 공격 경로"},
			{"Ⅰ. 개요", "목적 · 진단 일정 및 수행 인력 · 진단 대상 · 시나리오 및 방법론"},
			{"Ⅱ. 모의해킹 수행 결과", "총평 · 공격 시나리오 요약 · 등급 기준 및 조치 우선순위 로드맵"},
			{"Ⅲ. 발견 취약점 및 대응방안", "취약점별 요약 카드 · 비전공자 설명 · 상세 증적 · 대응 방안"},
			{"Ⅳ. 별첨", "진단 대상 자산 전체 목록 및 부가 자료"},
		},
	)
	d.TOC()
	d.PageBreak()

	// ── Ⅰ. 개요 ──
	d.H1("Ⅰ. 개요")
	d.H2("1. 목적")
	d.P("□ 대상 정보시스템에 모의해킹 침투테스트를 수행하여 잠재적인 취약점 및 보안 대책의 미비점을 파악하고 대응 방안을 제시함으로써 정보시스템의 안정성과 신뢰성을 제고함.")

	d.H2("2. 진단 일정 및 수행 인력")
	window := nz(in.TestWindow, FormatTimeUTC(in.GeneratedAt))
	d.Table(
		[]string{"구분", "항목", "수행 기간", "수행 인력"},
		[][]string{
			{"모의해킹 진단", "침투 테스트 등 모의해킹", window, "Artex Strike"},
			{"보고서 작성", "결과 분석 및 보고서 작성", in.GeneratedAt.Format("2006-01-02"), "Artex Strike"},
		},
	)

	d.H2("3. 진단 대상")
	var targetRows [][]string
	idx := 1
	for _, ty := range []string{"root_domain", "subdomain", "ip", "app", "service", "endpoint"} {
		for _, item := range in.AppendixAssets[ty] {
			if idx > 15 {
				break
			}
			urlCol, ipCol := "-", "-"
			if ty == "ip" {
				ipCol = item
			} else {
				urlCol = item
			}
			targetRows = append(targetRows, []string{fmt.Sprint(idx), assetTypeCN(ty), urlCol, ipCol})
			idx++
		}
	}
	if len(targetRows) == 0 && len(in.AssetNames) > 0 {
		var ids []int64
		for id := range in.AssetNames {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for _, id := range ids {
			if idx > 15 {
				break
			}
			targetRows = append(targetRows, []string{fmt.Sprint(idx), "진단 대상", in.AssetNames[id], "-"})
			idx++
		}
	}
	if len(targetRows) > 0 {
		d.Table([]string{"No", "구분", "URL / 도메인", "IP"}, targetRows)
	}
	if len(in.AssetCounts) > 0 {
		types := make([]string, 0, len(in.AssetCounts))
		for k := range in.AssetCounts {
			types = append(types, k)
		}
		sort.Strings(types)
		parts := make([]string, 0, len(types))
		total := 0
		for _, ty := range types {
			parts = append(parts, fmt.Sprintf("%s %d건", assetTypeCN(ty), in.AssetCounts[ty]))
			total += in.AssetCounts[ty]
		}
		d.P(fmt.Sprintf("※ 범위 내 총 자산 %d건 (%s). 전체 목록은 Ⅳ. 별첨을 참조하십시오.", total, strings.Join(parts, ", ")))
	}

	d.H2("4. 모의해킹 시나리오 및 방법론")
	if in.Goal != "" {
		d.P("□ " + in.Goal)
	}
	d.P("본 진단은 OWASP WSTG, OWASP API Security Top 10, PTES, NIST SP 800-115 및 MITRE ATT&CK 기준에 따라 수행했습니다. " +
		"AI 멀티 에이전트 자율 보안 진단 플랫폼 Artex Strike가 계획·정찰·검증·증거 수집 전 과정을 수행했으며, 모든 취약점은 재현 가능한 증거로 뒷받침됩니다.")
	if len(in.Goals) > 0 {
		met, total := GoalTally(in.Goals)
		d.P(fmt.Sprintf("목표 달성 현황: 총 %d개 목표 중 %d개 달성 입증.", total, met))
		gRows := make([][]string, 0, len(in.Goals))
		for _, g := range in.Goals {
			st := "미달성"
			if g.Met() {
				st = "달성"
			}
			gRows = append(gRows, []string{g.Text, st, nz(g.Criteria, "-")})
		}
		d.Table([]string{"목표", "상태", "검수 기준"}, gRows)
	}
	if c := in.Coverage; c != nil {
		d.P(fmt.Sprintf("커버리지 현황: 범위 내 자산 %d개 중 접근 완료 %d개, 진행 중 %d개, 확인된 취약점 %d건.", c.Assets, c.Tested, c.InProgress, c.Findings))
		if c.Note != "" {
			d.P("제외 및 유의 사항: " + c.Note)
		}
	}
	d.PageBreak()

	// ── Ⅱ. 모의해킹 수행 결과 ──
	d.H1("Ⅱ. 모의해킹 수행 결과")
	d.H2("1. 총평")
	d.P(riskSummary)
	d.P(fmt.Sprintf("발견된 취약점은 총 %d개의 취약점이며 아래와 같습니다.", len(in.Findings)))

	sorted := append([]*db.DBFinding(nil), in.Findings...)
	sort.SliceStable(sorted, func(i, j int) bool { return sevRankKey(sorted[i]) < sevRankKey(sorted[j]) })
	if len(sorted) > 0 {
		sRows := make([][]string, 0, len(sorted))
		sFills := make([]string, 0, len(sorted))
		for i, f := range sorted {
			sRows = append(sRows, []string{
				fmt.Sprint(i + 1),
				findingTitle(f),
				riskGradeKR(f.Severity),
				firstSentence(f.Summary, 90),
			})
			sFills = append(sFills, SeverityHexSoft(f.Severity))
		}
		d.TableFills([]string{"No", "취약점", "위험도", "점검 결과"}, sRows, sFills)
		if critCnt > 0 || highCnt > 0 {
			d.P("* 상기 취약점은 위험도를 고려하여 즉시 ~ 2주 내 이행 조치를 권고드립니다.")
		} else {
			d.P("* 상기 취약점은 정기 개발·운영 일정에 맞춰 단계적 조치를 권고드립니다.")
		}
	} else {
		d.P("※ 이번 진단 범위 내에서 확인된 취약점이 없습니다.")
	}

	if groups := groupByClass(in.Findings); len(groups) > 0 {
		d.H2("취약점 유형 분포")
		gRows := make([][]string, 0, len(groups))
		for _, g := range groups {
			gRows = append(gRows, []string{vulnClassKO(g.class), fmt.Sprint(len(g.items)), fmt.Sprint(len(g.assets))})
		}
		d.Table([]string{"취약점 유형", "건수", "관련 자산 수"}, gRows)
	}

	// 2. 주요 공격 시나리오 요약 (Attack Narrative — SpecterOps/Ghostwriter 스타일)
	detCounts := map[string]int{"alerted": 0, "logged": 0, "blocked": 0, "missed": 0, "untested": 0}
	techSet := map[string]bool{}
	hasRedTeam := false
	for _, m := range in.RedTeamMeta {
		if len(m.MitreTechniques) > 0 || (m.DetectionStatus != "" && m.DetectionStatus != "untested") {
			hasRedTeam = true
		}
		for _, tid := range m.MitreTechniques {
			techSet[tid] = true
		}
		st := strings.ToLower(strings.TrimSpace(m.DetectionStatus))
		if st == "" {
			st = "untested"
		}
		detCounts[st]++
	}
	if ap := in.AttackPath; ap != nil {
		for _, tid := range ap.MitreTechniques {
			techSet[tid] = true
			hasRedTeam = true
		}
		if len(ap.EntryAssets) > 0 || len(ap.VerifiedCredentials) > 0 {
			d.H2("2. 주요 공격 시나리오 요약 (Attack Narrative)")
			d.P("공격자의 관점에서 외부 진입부터 권한 확보 및 핵심 자산 영향까지의 흐름을 요약했습니다.")
			apRows := [][]string{
				{"1단계 · 외부 진입", fmt.Sprintf("진입 대상 자산 %d개 식별 (%s)", len(ap.EntryAssets), nz(strings.Join(limitStrings(ap.EntryAssets, 5), ", "), "-"))},
				{"2단계 · 자격 증명", fmt.Sprintf("확인된 자격 증명 메타데이터 %d건 (평문 미저장, 마스킹 힌트 관리)", len(ap.VerifiedCredentials))},
				{"3단계 · 취약점 악용", fmt.Sprintf("확인된 보안 취약점 %d건 연계 (심각 %d / 높음 %d / 중간 %d / 낮음 %d)", len(sorted), critCnt, highCnt, medCnt, lowCnt)},
			}
			d.Table([]string{"단계", "요약 내용"}, apRows)
		}
	}
	if hasRedTeam {
		d.H2("MITRE ATT&CK 및 블루팀 탐지 현황 (Purple Team)")
		var tids []string
		for tid := range techSet {
			tids = append(tids, tid)
		}
		sort.Strings(tids)
		if len(tids) > 0 {
			d.P("식별된 공격 기법(ATT&CK ID): " + strings.Join(tids, ", "))
		}
		d.Table(
			[]string{"탐지 상태", "건수", "설명"},
			[][]string{
				{"경보 탐지 (Alerted)", fmt.Sprint(detCounts["alerted"]), "보안 경보(SIEM/EDR/WAF) 정상 발생"},
				{"로그 기록 (Logged)", fmt.Sprint(detCounts["logged"]), "로그는 기록됐으나 경보 규칙 보강 필요"},
				{"사전 차단 (Blocked)", fmt.Sprint(detCounts["blocked"]), "보안 장비/정책에서 사전 차단됨"},
				{"미탐 (Missed)", fmt.Sprint(detCounts["missed"]), "로그·경보 미확인 (탐지 공백 개선 권고)"},
				{"미검증 (Untested)", fmt.Sprint(detCounts["untested"]), "블루팀과 탐지 여부 교차 확인 대기"},
			},
		)
	}

	d.H2("3. 심각도 등급 기준 및 조치 우선순위")
	d.TableFills(
		[]string{"위험도", "등급", "비즈니스 영향 (쉬운 설명)", "권장 조치 기한"},
		[][]string{
			{"상", "심각 (Critical)", "중요 정보 유출, 계정·시스템 장악, 서비스 중단 직결 위험", "즉시 ~ 72시간 이내"},
			{"상", "높음 (High)", "비인가 접근·권한 상승 가능성이 높아 조기 차단 필요", "7일 ~ 2주 이내"},
			{"중", "중간 (Medium)", "특정 조건에서 악용되거나 추가 공격의 발판이 될 수 있음", "30일 이내"},
			{"하", "낮음 (Low)", "즉시 피해 가능성은 낮으나 전반적 보안 강화를 위한 권고", "정기 업데이트 반영"},
		},
		[]string{SeverityHexSoft("critical"), SeverityHexSoft("high"), SeverityHexSoft("medium"), SeverityHexSoft("low")},
	)
	writeRemediationRoadmap(d, in.Findings)
	d.PageBreak()

	// ── Ⅲ. 발견 취약점 및 대응방안 ──
	d.H1("Ⅲ. 발견 취약점 및 대응방안")
	for fi, f := range sorted {
		title := fmt.Sprintf("%d. %s", fi+1, findingTitle(f))
		if hex := SeverityHex(f.Severity); hex != "" {
			d.headingColored(title, 2, hex)
		} else {
			d.H2(title)
		}
		rt := in.RedTeamMeta[f.ID]
		affectedText := "-"
		if len(f.AssetIDs) > 0 {
			affectedText = assetNames(f.AssetIDs, in.AssetNames)
		}
		descLines := "• " + businessImpactBrief(f.Severity)
		if s := strings.TrimSpace(f.Summary); s != "" {
			descLines += "\n• " + s
		}
		locLines := "• 영향 자산: " + affectedText
		if len(rt.MitreTechniques) > 0 {
			locLines += "\n• MITRE ATT&CK: " + strings.Join(rt.MitreTechniques, ", ")
		}
		locLines += "\n• 블루팀 탐지: " + detectionStatusKO(rt.DetectionStatus)
		if strings.TrimSpace(rt.DetectionNotes) != "" {
			locLines += " (" + strings.TrimSpace(rt.DetectionNotes) + ")"
		}
		d.Table(
			[]string{"항목", "내용"},
			[][]string{
				{"위험도", fmt.Sprintf("%s  (권장 조치 기한: %s)", riskGradeKR(f.Severity), remediationSLA(f.Severity))},
				{"취약점 설명", descLines},
				{"발생 위치", locLines},
				{"대응 방안", extractRemediationBullets(f.Report, f.Severity)},
			},
		)
		if len(f.AssetIDs) > 0 {
			d.P(fmt.Sprintf("영향 자산:%s", affectedText))
		}
		if body := strings.TrimSpace(f.Report); body != "" {
			d.H3("상세 검증 과정 및 기술 분석")
			writeMarkdownish(d, body)
		}
		if ev := strings.TrimSpace(f.Evidence); ev != "" {
			d.H3("[Request / 증적]")
			d.Code(ev)
		}
		writeTrafficEvidenceDocx(d, f)
		writeRetestDocx(d, f, in.Retests)
		d.P("")
	}

	// ── Ⅳ. 별첨 ──
	if len(in.AppendixAssets) > 0 {
		d.PageBreak()
		d.H1("Ⅳ. 별첨")
		d.H2("부록 A 자산 목록")
		types := make([]string, 0, len(in.AppendixAssets))
		for k := range in.AppendixAssets {
			types = append(types, k)
		}
		sort.Strings(types)
		const appendixCap = 200
		for _, ty := range types {
			names := in.AppendixAssets[ty]
			if len(names) == 0 {
				continue
			}
			d.H3(assetTypeCN(ty) + fmt.Sprintf(" (총 %d건)", len(names)))
			shown := names
			if len(shown) > appendixCap {
				shown = shown[:appendixCap]
			}
			rows := make([][]string, 0, len(shown))
			for i, n := range shown {
				rows = append(rows, []string{fmt.Sprint(i + 1), n})
			}
			d.Table([]string{"#", "자산"}, rows)
			if len(names) > appendixCap {
				d.P(fmt.Sprintf("(나머지 %d건은 생략합니다. 플랫폼의 「자산」 페이지에서 전체를 확인할 수 있습니다.)", len(names)-appendixCap))
			}
		}
	}
	return d
}

// writeRemediationRoadmap 수정 우선순위 3단계 표(A15).
// v1은 「목록 + 일반 지침」 형태 — 취약점별 전문 수정 권고는 이미 상세 보고서 본문의
// 「수정 권고」 절에 있고, 여기서는 「무엇부터 고칠지」의 순서 문제만 다룬다.
func writeRemediationRoadmap(d *Docx, fs []*db.DBFinding) {
	tiers := []struct {
		title  string
		sevs   []string
		advice string
	}{
		{"즉시 조치(7일 이내 권장)", []string{"critical", "high"},
			"직접 악용되거나 데이터 유출로 이어질 위험이 있습니다. 즉시 수정 일정을 잡고 임시 완화 조치(WAF 규칙/서비스 중단/접근 제어 강화)를 적용할 것을 권장합니다.",
		},
		{"단기 계획(30일 이내 권장)", []string{"medium"},
			"특정 조건에서만 악용 가능하거나 영향이 제한적입니다. 정기 개발 주기에 포함해 수정하고, 수정 후 재테스트로 검증하십시오.",
		},
		{"적절한 시기에 조치", []string{"low", "info"},
			"위험이 낮거나 보안 강화 권고 사항입니다. 버전 업데이트 때 처리하되, 설정 관련 항목은 먼저 조정할 수 있습니다.",
		},
	}
	for _, tier := range tiers {
		var items []*db.DBFinding
		for _, f := range fs {
			for _, s := range tier.sevs {
				if strings.EqualFold(f.Severity, s) {
					items = append(items, f)
					break
				}
			}
		}
		d.H2(tier.title)
		if len(items) == 0 {
			d.P("해당 항목 없음.")
			continue
		}
		d.P(tier.advice)
		sort.SliceStable(items, func(i, j int) bool { return sevRankKey(items[i]) < sevRankKey(items[j]) })
		rows := make([][]string, 0, len(items))
		for i, f := range items {
			rows = append(rows, []string{fmt.Sprint(i + 1), findingTitle(f), SeverityCN(f.Severity), statusCN(f.Status)})
		}
		d.TableFills([]string{"#", "취약점", "심각도", "현재 상태"}, rows, nil)
	}
}

func limitStrings(in []string, n int) []string {
	if len(in) <= n {
		return in
	}
	return in[:n]
}

// statusCN 분류 상태의 한국어 표기(로드맵 표용).
func statusCN(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "pending":
		return "처리 대기"
	case "in_progress":
		return "처리 중"
	case "confirmed":
		return "확인됨"
	case "resolved":
		return "처리됨"
	case "fixed":
		return "수정됨"
	case "false_positive":
		return "오탐"
	case "ignored":
		return "무시"
	case "duplicate":
		return "중복"
	case "risk_accepted":
		return "위험 수용"
	default:
		return nz(s, "-")
	}
}

// assetNames 자산 id 목록 → 읽기용 이름(A8). 매핑이 없으면 "id:N"으로 대체.
func assetNames(ids []int64, names map[int64]string) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		if n, ok := names[id]; ok && strings.TrimSpace(n) != "" {
			parts = append(parts, n)
			continue
		}
		parts = append(parts, fmt.Sprintf("id:%d", id))
	}
	return strings.Join(parts, ", ")
}

// retestVerdictCN 재검증 결론의 중국어 표기(A9).
func retestVerdictCN(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "reproduced":
		return "재현됨"
	case "fixed":
		return "수정됨"
	case "inconclusive":
		return "판단 불가"
	default:
		return nz(v, "-")
	}
}

// writeRetestDocx 재검증 기록 소절(A9): 최신 결론이 앞, 이력 건수 부기.
func writeRetestDocx(d *Docx, f *db.DBFinding, retests map[int64][]*db.FindingRetest) {
	rs := retests[f.ID]
	if len(rs) == 0 {
		return
	}
	latest := rs[0]
	d.H4("재테스트 기록")
	line := fmt.Sprintf("최근 재테스트:%s · %s", retestVerdictCN(latest.Verdict), FormatTimeUTC(latest.CreatedAt))
	if s := strings.TrimSpace(latest.Summary); s != "" {
		line += " · " + s
	}
	d.P(line)
	if len(rs) > 1 {
		d.P(fmt.Sprintf("재테스트 이력 총 %d회(플랫폼의 「발견 → 재테스트」에서 전체 과정을 볼 수 있습니다).", len(rs)))
	}
}

// trafficRoleCN 트래픽 증거 역할의 중국어 표기(A10).
func trafficRoleCN(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "baseline":
		return "정상 대조"
	case "proof":
		return "취약점 증명"
	case "verification":
		return "추가 검증"
	case "supporting":
		return "보조 증거"
	default:
		return nz(role, "-")
	}
}

// writeTrafficEvidenceDocx 트래픽 증거 소절(A10): md 내보내기(report/findings.go)에 이미 있는
// 로직을 Word 쪽에서 같은 구조로 표시 — 바인딩 메타 정보 + 요청/응답 헤더 코드 블록. 메시지 본문은
// 크고 바이너리 형태도 있어 전달본에는 헤더와 스냅샷 메타 정보만 남긴다(본문은 md 내보내기의 첨부 파일).
func writeTrafficEvidenceDocx(d *Docx, f *db.DBFinding) {
	if len(f.TrafficBindings) == 0 {
		return
	}
	stale := f.Report != "" && f.EvidenceVersion != f.ReportEvidenceVersion
	d.H4("관련 트래픽 증거")
	d.P(fmt.Sprintf("증거 버전:%d · 연결 %d건", f.EvidenceVersion, len(f.TrafficBindings)))
	if stale {
		d.P("⚠ 증거가 변경되었습니다. 상세 보고서 갱신이 필요합니다.")
	}
	for i, b := range f.TrafficBindings {
		d.P(fmt.Sprintf("%d. 증거 #%d · %s — %s %s · 상태 코드 %d",
			i+1, b.ID, trafficRoleCN(b.Role), nz(b.Snapshot.Method, "GET"), b.Snapshot.URL, b.Snapshot.Status))
		if n := strings.TrimSpace(b.Note); n != "" {
			d.PRich("   설명:" + n)
		}
		if h := strings.TrimSpace(b.Snapshot.ReqHead); h != "" {
			d.P("요청 헤더:")
			d.Code(h)
		}
		if h := strings.TrimSpace(b.Snapshot.RespHead); h != "" {
			d.P("응답 헤더:")
			d.Code(h)
		}
	}
}

// classGroup 같은 취약점 유형의 발견 묶음(중복 제거한 자산 집합 포함).
// 정규화는 db.NormalizeVulnClass: 쓰기 계층이 새 기록을 이미 정규화하며, 과거 변형(SQLi vs 주입)은
// 읽기 쪽에서도 같이 접어 총보고서가 옛 데이터 때문에 빈틈이 생기지 않게 한다.
type classGroup struct {
	class  string
	items  []*db.DBFinding
	assets map[int64]struct{}
}

func groupByClass(fs []*db.DBFinding) []classGroup {
	idx := map[string]*classGroup{}
	var order []string
	for _, f := range fs {
		c := db.NormalizeVulnClass(f.VulnClass)
		if c == "" {
			c = "미분류"
		}
		g, ok := idx[c]
		if !ok {
			g = &classGroup{class: c, assets: map[int64]struct{}{}}
			idx[c] = g
			order = append(order, c)
		}
		g.items = append(g.items, f)
		for _, a := range f.AssetIDs {
			g.assets[a] = struct{}{}
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		gi, gj := idx[order[i]], idx[order[j]]
		// 건수 내림차순, 건수가 같으면 유형 이름 사전순으로 안정 보장
		if len(gi.items) != len(gj.items) {
			return len(gi.items) > len(gj.items)
		}
		return gi.class < gj.class
	})
	out := make([]classGroup, 0, len(order))
	for _, c := range order {
		g := idx[c]
		sort.SliceStable(g.items, func(i, j int) bool { return sevRankKey(g.items[i]) < sevRankKey(g.items[j]) })
		out = append(out, *g)
	}
	return out
}

// FindingDocxInput은 단일 취약점 보고서의 입력(v0.4.0: 총보고서와 같은 급의 표지/머리글).
type FindingDocxInput struct {
	Finding *db.DBFinding
	// ArtifactImage 증거 첨부 이미지 해석기(v0.5.0, TaskDocxInput.ArtifactImage 참조).
	ArtifactImage  func(id int64) (data []byte, caption string, ok bool)
	GeneratedAt    time.Time
	AssetNameMap   map[int64]string
	Retests        []*db.FindingRetest
	Customer       string // 의뢰처(비면 그 줄 생략)
	Classification string // 비밀 등급 자리(비면 기본 「내부 자료 · 승인된 당사자 한정」)
}

// BuildFindingDocx는 단일 취약점 보고서(재현 절차/증거/수정 권고를 담은 자체 완결 문서)를 렌더한다.
// v0.4.0: 진짜 표지(가운데 제목/의뢰처/비밀 등급/날짜) + 머리글(취약점 이름) 보충 — 총보고서와
// 같은 전달 기준. 본문의 요청/응답/재검증 장은 v0.3.93의 렌더를 유지.
func BuildFindingDocx(in FindingDocxInput) *Docx {
	f := in.Finding
	generatedAt := in.GeneratedAt
	d := NewDocx()
	// 원본(중국 공문서 글꼴 내장): 모든 보고서를 맑은 고딕으로 통일하면서 비활성화.
	// embedGongwenFonts(d) // 公文字体随文档嵌入（GB/T 9704 全链路）
	d.SetArtifactImageResolver(in.ArtifactImage)
	d.SetHeaderText("침투 테스트 보고서 — " + findingTitle(f))

	// 표지(총보고서와 같은 판식)
	for i := 0; i < 6; i++ {
		d.CoverLine("", 0, false)
	}
	if hex := SeverityHex(f.Severity); hex != "" {
		d.CoverLineColored(fmt.Sprintf("[%s] %s", SeverityCN(f.Severity), findingTitle(f)), 44, hex, true)
	} else {
		d.CoverLine(fmt.Sprintf("[%s] %s", SeverityCN(f.Severity), findingTitle(f)), 44, true)
	}
	d.CoverLine("", 0, false)
	if in.Customer != "" {
		d.CoverLine("의뢰처:"+in.Customer, 28, false)
	}
	classification := in.Classification
	if classification == "" {
		classification = "내부 자료 · 인가된 대상에 한함"
	}
	d.CoverLine(classification, 24, false)
	d.CoverLine("", 0, false)
	d.CoverLine("보고서 생성 시각:"+FormatTimeUTC(generatedAt), 24, false)
	d.PageBreak()

	// 목차(총보고서와 동일: TOC 필드, settings updateFields로 열 때 자동 새로 고침)
	d.TOC()
	d.PageBreak()

	d.P(fmt.Sprintf("취약점 유형:%s · 심각도:%s · 상태:%s", nz(vulnClassKO(f.VulnClass), "미분류"), SeverityCN(f.Severity), statusCN(f.Status)))
	if len(f.AssetIDs) > 0 {
		d.P(fmt.Sprintf("영향 자산:%s", assetNames(f.AssetIDs, in.AssetNameMap)))
	}
	d.P(fmt.Sprintf("발견 시각:%s · 발견자:%s", FormatTimeUTC(f.CreatedAt), nz(f.Worker, "-")))
	if s := strings.TrimSpace(f.Summary); s != "" {
		d.Hei1("1. 취약점 개요")
		d.P(s)
	}
	if body := strings.TrimSpace(f.Report); body != "" {
		d.Hei1("2. 상세 보고서")
		writeMarkdownish(d, body)
	}
	if ev := strings.TrimSpace(f.Evidence); ev != "" {
		d.Hei1("3. 증거 / PoC")
		d.Code(ev)
	}
	// 四、트래픽 증거 / 五、재검증 기록 —— 총보고서와 같은 출처(A9/A10)
	writeTrafficEvidenceDocx(d, f)
	if len(in.Retests) > 0 {
		d.Hei1("재테스트 기록")
		latest := in.Retests[0]
		line := fmt.Sprintf("최근 재테스트:%s · %s", retestVerdictCN(latest.Verdict), FormatTimeUTC(latest.CreatedAt))
		if s := strings.TrimSpace(latest.Summary); s != "" {
			line += " · " + s
		}
		d.P(line)
		if len(in.Retests) > 1 {
			d.P(fmt.Sprintf("재테스트 이력 총 %d회.", len(in.Retests)))
		}
	} else {
		// 미재검증 표시(v0.4.27): pending이며 재검증 기록이 하나도 없는 취약점은 보고서에 「사람의 재검토 필요」로
		// 분명히 표시해, 읽는 사람이 모델 결론을 검증된 사실로 여기지 않게 한다.
		if strings.EqualFold(f.Status, "pending") {
			d.P("재테스트 기록: 미실시(수동 검토 대기)")
		}
	}
	return d
}

// writeMarkdownish는 finding.report의 Markdown을 Word에 조판한다(A5 리치 렌더):
// - '# '/'## '/'### ' → H3/H4/H4(취약점 제목이 이미 H3라 본문 소절은 평탄화하지 않음)
// - '- '/'* ' → 글머리표(numbering.xml 수정 뒤 실제 렌더)
// - '```' 울타리 → 코드 블록
// - '| |' 표 블록 → 진짜 OOXML 표(둘째 줄 구분선 자동 제거)
// - '**굵게**' → 리치 텍스트 run(단락과 목록 항목 모두 지원)
// 나머지는 단락. Markdown 완전 지원은 추구하지 않는다 — 보고서 본문은 모델 산출물이라 흔한 부분집합이면 충분.
func writeMarkdownish(d *Docx, md string) {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	inCode := false
	// 표 블록 수집: |로 시작하는 연속 줄
	var tableBuf []string
	flushTable := func() {
		if len(tableBuf) == 0 {
			return
		}
		rows := make([][]string, 0, len(tableBuf))
		for _, ln := range tableBuf {
			cells := splitMarkdownRow(ln)
			if isTableSeparator(cells) {
				continue // |---|---| 구분 줄
			}
			rows = append(rows, cells)
		}
		if len(rows) > 0 {
			header := rows[0]
			body := rows[1:]
			if len(body) == 0 {
				// 머리 한 줄만 있는 퇴화한 표는 일반 단락으로 출력
				d.P(strings.Join(header, " | "))
			} else {
				d.Table(header, body)
			}
		}
		tableBuf = tableBuf[:0]
	}
	// 울타리 코드 블록 수집: 블록 전체를 Code 단락 하나로(줄 사이 w:br) — 줄마다 단락이면 긴
	// JSON/curl이 수십 개 독립 단락으로 쪼개져 뭉친다(v0.4.1).
	var codeBuf []string
	flushCode := func() {
		if len(codeBuf) > 0 {
			d.Code(strings.Join(codeBuf, "\n"))
			codeBuf = codeBuf[:0]
		}
	}
	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "```") {
			flushTable()
			flushCode()
			inCode = !inCode
			continue
		}
		if inCode {
			codeBuf = append(codeBuf, ln)
			continue
		}
		if strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|") {
			tableBuf = append(tableBuf, trimmed)
			continue
		}
		flushTable()
		// 증거 첨부 이미지: ![설명](artifact:<id>) → 인라인 스크린샷 + 캡션(v0.5.0).
		if artRe.MatchString(trimmed) {
			m := artRe.FindStringSubmatch(trimmed)
			alt, rawID := strings.TrimSpace(m[1]), m[2]
			id, _ := strconv.ParseInt(rawID, 10, 64)
			inserted := false
			if id > 0 && d.artifactImage != nil {
				if data, caption, ok := d.artifactImage(id); ok {
					if caption == "" {
						caption = alt
					}
					inserted = d.Image(data, caption)
				}
			}
			if !inserted {
				// 첨부 없음/이미지 아님/환경 미지원: 설명 한 줄로 강등하고 보고서를 중단하지 않음.
				d.P("(증거 이미지:" + alt + ", 첨부 파일이 없거나 삽입할 수 없음)")
			}
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "### "):
			d.H4(strings.TrimPrefix(trimmed, "### "))
		case strings.HasPrefix(trimmed, "## "):
			// 공문 2단계 제목: 해서 3호(v0.4.3에서 참고본에 맞춤)
			d.Kai2(strings.TrimPrefix(trimmed, "## "))
		case strings.HasPrefix(trimmed, "# "):
			// 공문 1단계 제목: 흑체 3호(v0.4.3에서 참고본에 맞춤)
			d.Hei1(strings.TrimPrefix(trimmed, "# "))
		case strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* "):
			// 중첩 목록: 줄 앞 공백 2개마다 한 단계(reporter가 2단계 목록을 자주 씀). ilvl은
			// numbering.xml의 다단계 정의에 맡긴다. 평탄화하면 계층 관계가 모두 사라진다(v0.4.0).
			indent := len(ln) - len(strings.TrimLeft(ln, " 	"))
			lvl := indent / 2
			if lvl > 2 {
				lvl = 2
			}
			fmt.Fprintf(&d.buf, `<w:p><w:pPr><w:numPr><w:ilvl w:val="%d"/><w:numId w:val="1"/></w:numPr><w:ind w:firstLine="0" w:left="%d"/><w:jc w:val="both"/></w:pPr>`, lvl, 720+lvl*360)
			d.buf.WriteString(runsXML(parseRich(strings.TrimPrefix(strings.TrimPrefix(trimmed, "- "), "* "))))
			d.buf.WriteString(`</w:p>`)
		case trimmed == "":
			// 단락 사이 빈 줄, 단락 간격은 스타일이 이미 주므로 건너뜀
		default:
			// 공문 번호 제목 인식(v0.4.3에서 참고본에 맞춤): reporter 본문에 「一、排查经过」(흑체 1단계)와
			// 「（一）现场证据采集。」(해서 2단계)가 자주 나오며, 짧은 줄은 제목으로 조판하고 긴 줄은
			// 본문 그대로(내용이 있는 단락을 잘못 건드리지 않게).
			if gongwenHeiRe.MatchString(trimmed) && len([]rune(trimmed)) <= 40 {
				d.Hei1(trimmed)
				continue
			}
			if gongwenKaiRe.MatchString(trimmed) && len([]rune(trimmed)) <= 30 {
				d.Kai2(trimmed)
				continue
			}
			d.PRich(trimmed)
		}
	}
	flushTable()
	flushCode()
}

// 공문 번호 제목 인식: 一、/二、… 로 시작(흑체 1단계), (一)/(二)… 로 시작(해서 2단계).
// 【줄 전체가 짧은 구절】일 때만 적용 — 본문 내용이 있는 단락은 건드리지 않는다.
var (
	gongwenHeiRe = regexp.MustCompile(`^[一二三四五六七八九十]{1,3}、`)
	gongwenKaiRe = regexp.MustCompile(`^（[一二三四五六七八九十]{1,3}）`)
	// artRe는 보고서의 증거 이미지 참조에 매칭: ![설명](artifact:12)
	artRe = regexp.MustCompile(`^!\[(.*?)\]\(artifact:(\d+)\)$`)
)

// splitMarkdownRow는 한 줄 | a | b | → [a, b]로 나눈다.
func splitMarkdownRow(ln string) []string {
	trimmed := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(ln), "|"), "|")
	parts := strings.Split(trimmed, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

// isTableSeparator는 |---|:---:| 구분 줄을 식별.
func isTableSeparator(cells []string) bool {
	if len(cells) == 0 {
		return false
	}
	for _, c := range cells {
		t := strings.TrimSpace(c)
		if t == "" {
			return false
		}
		for _, r := range t {
			if r != '-' && r != ':' && r != ' ' {
				return false
			}
		}
	}
	return true
}

func countSev(fs []*db.DBFinding, sev string) int {
	n := 0
	for _, f := range fs {
		if strings.EqualFold(f.Severity, sev) {
			n++
		}
	}
	return n
}

// vulnClassKO maps canonical DB vulnclass values (stored in Chinese/English)
// to Korean display labels for exported DOCX/Markdown reports.
func vulnClassKO(c string) string {
	switch db.NormalizeVulnClass(c) {
	case "Injection":
		return "인젝션(Injection)"
	case "Unauthorized Access":
		return "비인가 접근(IDOR/접근 제어 미흡)"
	case "Weak Password":
		return "약한 비밀번호"
	case "Arbitrary File Upload":
		return "임의 파일 업로드"
	case "Arbitrary File Read":
		return "임의 파일 읽기(경로 순회/LFI)"
	case "Deserialization":
		return "안전하지 않은 역직렬화"
	case "Information Disclosure":
		return "정보 유출"
	case "Privilege Escalation":
		return "권한 상승"
	case "Authentication Bypass":
		return "인증 우회"
	case "Business Logic":
		return "비즈니스 로직 취약점"
	case "Denial of Service":
		return "서비스 거부(DoS)"
	case "MITM":
		return "중간자 공격(MITM)"
	case "Known Vulnerability":
		return "알려진 취약점(CVE/N-day)"
	case "Misconfiguration":
		return "보안 설정 오류"
	case "Other":
		return "기타"
	default:
		return strings.TrimSpace(c)
	}
}

// assetTypeCN 자산 유형의 중국어 표기(개요 표용).
func assetTypeCN(ty string) string {
	switch ty {
	case "root_domain":
		return "루트 도메인"
	case "subdomain":
		return "서브도메인"
	case "ip":
		return "IP"
	case "service":
		return "서비스"
	case "endpoint":
		return "엔드포인트"
	case "app":
		return "애플리케이션"
	default:
		return ty
	}
}
