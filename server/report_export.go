// 보고서 내보내기 API: 작업 총 보고서(docx/md)와 단일 취약점 보고서(docx).
// 내용은 findings 테이블(report 본문/증거 포함)에서 가져오고 docx는 report 패키지 내장 템플릿이 렌더.
// v0.3.93부터: 납품은 기본으로 오탐/중복/무시/위험 수용 제외(A7), 자산의 읽기 쉬운 이름(A8),
// 재시험 기록(A9), 트래픽 증거(A10)를 함께 Word에 넣음.
package server

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
	"github.com/chu0119/pojun/report"
)

// reportCoverage builds the «覆盖与排除» section from the same matrix used by
// the planner/nudge/autopilot (v0.4.100). Returns nil when the task has no
// scoped assets or the matrix query fails — reports must never fail on advisory
// coverage data.
func (s *Server) reportCoverage(t *Task) *report.CoverageSection {
	if t == nil || t.Store == nil {
		return nil
	}
	tid, _ := strconv.ParseInt(t.ID, 10, 64)
	m := agent.CoverageMatrixForTask(s.m.Assets(), t.Store, tid)
	if m == nil || m.Assets == 0 {
		return nil
	}
	rows := make([]report.CoverageRow, 0, len(m.TopGaps))
	for _, g := range m.TopGaps {
		rows = append(rows, report.CoverageRow{
			Dimension: agent.DimensionLabel(g.Dimension),
			AssetType: g.AssetType,
			Untested:  g.Untested,
			Samples:   strings.Join(g.Samples, "、"),
		})
	}
	return &report.CoverageSection{
		Assets: m.Assets, Tested: m.Tested, InProgress: m.InProgress,
		Findings: m.Findings, Rows: rows,
		Note: "커버리지는 「자산 × 차원」으로 계산; 미측정이 취약점 없음을 뜻하지 않으며, 산출이 0인 방향도 제외 범위에 포함됩니다.",
	}
}

// exportExcludeStatuses는 납품물에서 기본 제외하는 분류 상태.
// false_positive/duplicate/ignored/risk_accepted는 「고객 앞에 나오면 안 되는」
// 상태이며 pending/in_progress/confirmed/resolved/fixed는 정상 납품.
var exportExcludeStatuses = []string{
	db.FindingFalsePositive, db.FindingDuplicate, db.FindingIgnored, db.FindingRiskAccepted,
}

// reportAssetNames는 자산 id → 읽기 쉬운 이름(도메인/IP/URL, A8)을 일괄 해석.
func (s *Server) reportAssetNames(findings []*db.DBFinding) map[int64]string {
	seen := map[int64]bool{}
	var ids []int64
	for _, f := range findings {
		for _, a := range f.AssetIDs {
			if a > 0 && !seen[a] {
				seen[a] = true
				ids = append(ids, a)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	list, err := s.m.pg.Assets().GetByIDs(ids)
	if err != nil {
		return nil
	}
	out := make(map[int64]string, len(list))
	for _, a := range list {
		out[a.ID] = assetDisplayName(a)
	}
	return out
}

// assetDisplayName 자산의 읽기 쉬운 이름: 유형별로 가장 식별력 있는 필드를 선택.
func assetDisplayName(a *db.Asset) string {
	switch a.Type {
	case "endpoint", "app", "service":
		if a.URL != "" {
			return a.URL
		}
		if a.Domain != "" && a.Port != nil {
			return fmt.Sprintf("%s:%d", a.Domain, *a.Port)
		}
		if a.IP != "" && a.Port != nil {
			return fmt.Sprintf("%s:%d", a.IP, *a.Port)
		}
	case "subdomain", "root_domain":
		if a.Domain != "" {
			return a.Domain
		}
	case "ip":
		if a.IP != "" {
			return a.IP
		}
	}
	// 대비: 값이 있는 유형별 필드를 차례로 시도
	if a.URL != "" {
		return a.URL
	}
	if a.Domain != "" {
		return a.Domain
	}
	if a.IP != "" {
		return a.IP
	}
	if a.RootDomain != "" {
		return a.RootDomain
	}
	return ""
}

// reportRetests는 각 finding의 재시험 기록을 일괄 가져옴(A9. 최신이 앞, ListFindingRetests가 이미 id DESC).
func (s *Server) reportRetests(findings []*db.DBFinding) map[int64][]*db.FindingRetest {
	out := make(map[int64][]*db.FindingRetest)
	for _, f := range findings {
		rs, err := s.m.pg.ListFindingRetests(f.ID)
		if err != nil || len(rs) == 0 {
			continue
		}
		out[f.ID] = rs
	}
	return out
}

// writeReportDownload 는 format 쿼리(hwpx 기본 / docx)에 맞춰 보고서를 내려보낸다.
// format=hwp 요청도 OWPML 표준인 .hwpx 로 안전하게 응답한다.
func writeReportDownload(w http.ResponseWriter, format, docxName string, doc *report.Docx) {
	name, contentType, encode := docxName, "application/vnd.openxmlformats-officedocument.wordprocessingml.document", doc.Encode
	if format == "" || format == "hwpx" || format == "hwp" {
		name = strings.TrimSuffix(docxName, ".docx") + ".hwpx"
		contentType, encode = report.HWPXContentType, doc.EncodeHWPX
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", attachmentDisposition(name))
	w.WriteHeader(200)
	if err := encode(w); err != nil {
		log.Printf("[report] %s 생성 실패: %v", name, err)
	}
}

// exportTaskDocx 작업 총 보고서(Word).
func (s *Server) exportTaskDocx(w http.ResponseWriter, r *http.Request) {
	t := s.m.ResolveTask(r.URL.Query().Get("task"))
	if t == nil {
		writeErr(w, 404, "no active task")
		return
	}
	findings, err := s.m.pg.ListFindingsForExport(db.FindingFilter{TaskID: t.ID, ExcludeStatuses: exportExcludeStatuses}, nil)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	counts := map[string]int{}
	appendix := map[string][]string{}
	for _, ty := range []string{"root_domain", "ip", "subdomain", "app", "service", "endpoint"} {
		// 보고서 자산은 작업별로 가져와야 함: 전역 QueryByType은 다른 작업의 자산을
		// 부록과 카운트에 섞는다(다중 작업 배치에서 보고서 숫자가 섞임, 내부판 v0.10.25와 같은 수정).
		ns, _ := s.m.Assets().QueryByTask(taskID, ty, 100000, 0)
		if len(ns) == 0 {
			continue
		}
		counts[ty] = len(ns)
		names := make([]string, 0, len(ns)) // 부록 A 자산 목록(A16)
		for _, a := range ns {
			if n := assetDisplayName(a); n != "" {
				names = append(names, n)
			}
		}
		appendix[ty] = names
	}
	goals, _ := t.Store.ListByKind(db.KindGoal, 1000)
	fids := make([]int64, 0, len(findings))
	for _, f := range findings {
		if f.ID > 0 {
			fids = append(fids, f.ID)
		}
	}
	rtMeta, _ := s.m.pg.GetFindingsRedTeamMeta(fids)
	attackPath, _ := s.m.pg.TaskAttackPath(taskID)
	taskInput := report.TaskDocxInput{
		Title:          fmt.Sprintf("보안 진단 보고서 — %s", t.Description),
		Goal:           t.Goal,
		GeneratedAt:    time.Now(),
		AssetCounts:    counts,
		Findings:       findings,
		Goals:          report.GoalLines(goals),
		AssetNames:     s.reportAssetNames(findings),
		Retests:        s.reportRetests(findings),
		Customer:       s.taskCustomerNames(t),
		TestWindow:     taskTestWindow(t),
		AppendixAssets: appendix,
		PageHeader:     fmt.Sprintf("Artex Strike 보안 진단 보고서 — %s", t.Description),
		ArtifactImage:  s.artifactImageResolver(t.ID, 0),
		Coverage:       s.reportCoverage(t),
		RedTeamMeta:    rtMeta,
		AttackPath:     attackPath,
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" || format == "hwp" {
		name := fmt.Sprintf("artex-strike-report-task%s-%s.hwp", t.ID, time.Now().Format("20060102"))
		w.Header().Set("Content-Type", report.HWPContentType)
		w.Header().Set("Content-Disposition", attachmentDisposition(name))
		w.WriteHeader(200)
		if err := report.BuildTaskHWP(taskInput, w); err != nil {
			log.Printf("[report] %s 생성 실패: %v", name, err)
		}
		return
	}
	doc := report.BuildTaskDocx(taskInput)
	name := fmt.Sprintf("artex-strike-report-task%s-%s.docx", t.ID, time.Now().Format("20060102"))
	writeReportDownload(w, format, name, doc)
}

// artifactImageResolver는 증거 첨부 이미지 해석기(v0.5.0): 이 작업의 이미지 첨부만 해석하며
// 이미지가 아님/작업 간/파일 유실은 모두 ok=false(보고서는 글 설명으로 낮춤).
func (s *Server) artifactImageResolver(taskID string, onlyFindingID int64) func(int64) ([]byte, string, bool) {
	if taskID == "" {
		return nil
	}
	return func(id int64) ([]byte, string, bool) {
		pg := s.m.PG()
		if pg == nil {
			return nil, "", false
		}
		a, err := pg.GetTaskArtifact(id)
		if err != nil || a == nil || a.TaskID != taskID {
			return nil, "", false
		}
		// 단일 취약점 보고서는 「그 취약점의 그림」만 삽입: 다른 취약점 소속이나 작업 수준 자료는 모두 안 넣어
		// 엉뚱하게 붙는 것을 방지.
		if onlyFindingID > 0 && a.FindingID != onlyFindingID {
			return nil, "", false
		}
		data, ok := s.artifactImageData(a)
		caption := a.Note
		if caption == "" {
			caption = a.Name
		}
		// 문서 첨부(v0.4.21): 문서를 인용할 때 첫 페이지 미리보기 그림을 넣어 보고서에서도 「보이게」.
		if !ok && a.PreviewState == "ready" && a.PreviewPages > 0 {
			p := filepath.Join(s.previewDir(a.TaskID, a.ID), "page-1.jpg")
			if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
				data, ok = b, true
				caption = caption + "(문서 1페이지 미리보기)"
			}
		}
		if !ok {
			return nil, "", false
		}
		// 큰 이미지는 먼저 1600px JPEG로 압축: 20MB 원본을 docx에 그대로 넣으면 보고서가 수십 MB로 부푼다.
		if len(data) > 2<<20 {
			if small, ok := s.shrinkDocxImage(data); ok {
				data = small
			}
		}
		return data, caption, true
	}
}

// shrinkDocxImage는 큰 이미지를 긴 변 1600의 JPEG로 줄임. 실패하면 false를 반환해 호출 측이 원본 사용.
// findingDocName은 단일 취약점 보고서의 다운로드 이름을 만듦(#140): 번호와 취약점 이름을 담아
// （pojun-finding-122-sql인젝션.docx） 번호+날짜뿐이라 구분하기 어려운 형식을 대체.
// 이름은 파일 시스템 안전화: 경로 구분자/제어 문자/예약 기호는 공백으로, 공백 압축,
// 총길이 제한(번호 부분 유지). 이름이 비면 옛 날짜 형식으로 폴백.
func findingDocName(id int64, title string) string {
	const maxNameRunes = 60
	var b strings.Builder
	for _, r := range strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', '\t', '\n', '\r':
			return ' '
		}
		if r < 0x20 {
			return -1
		}
		return r
	}, strings.TrimSpace(title)) {
		b.WriteRune(r)
		if b.Len() >= maxNameRunes {
			break
		}
	}
	name := strings.TrimSpace(b.String())
	if name == "" {
		return fmt.Sprintf("pojun-finding-%d-%s.docx", id, time.Now().Format("20060102"))
	}
	return fmt.Sprintf("pojun-finding-%d-%s.docx", id, name)
}

func (s *Server) shrinkDocxImage(data []byte) ([]byte, bool) {
	f, err := os.CreateTemp("", "pojun-embed-*.img")
	if err != nil {
		return nil, false
	}
	src := f.Name()
	defer os.Remove(src)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return nil, false
	}
	if err := f.Close(); err != nil {
		return nil, false
	}
	dst := src + ".jpg"
	defer os.Remove(dst)
	if err := writeThumbnail(src, dst, 1600); err != nil {
		return nil, false
	}
	out, err := os.ReadFile(dst)
	if err != nil || len(out) == 0 || len(out) >= len(data) {
		return nil, false
	}
	return out, true
}

// taskCustomerNames 작업에 연관된 회사 이름(표지 「의뢰처」 줄. A12).
func (s *Server) taskCustomerNames(t *Task) string {
	if len(t.CompanyIDs) == 0 {
		return ""
	}
	names := make([]string, 0, len(t.CompanyIDs))
	for _, id := range t.CompanyIDs {
		c, err := s.m.pg.Companies().GetCompany(id)
		if err != nil || c == nil {
			continue
		}
		names = append(names, c.Name)
	}
	return strings.Join(names, "、")
}

// taskTestWindow 테스트 기간 설명(표지/방법론 장. A12).
func taskTestWindow(t *Task) string {
	if t.FirstRunAt <= 0 {
		return ""
	}
	start := time.Unix(t.FirstRunAt, 0).UTC().Format("2006-01-02 15:04 UTC")
	if t.CompletedAt > 0 {
		return start + " ~ " + time.Unix(t.CompletedAt, 0).UTC().Format("2006-01-02 15:04 UTC")
	}
	return start + " 부터(작업 미마무리, 데이터는 보고서 생성 시점 기준)"
}

// exportFindingDocx 단일 취약점 보고서(Word).
func (s *Server) exportFindingDocx(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "bad finding id")
		return
	}
	f, err := s.m.pg.GetFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if f == nil {
		writeErr(w, 404, "finding not found")
		return
	}
	names := s.reportAssetNames([]*db.DBFinding{f})
	retests, _ := s.m.pg.ListFindingRetests(f.ID)
	customer := ""
	classification := ""
	if f.TaskID != nil && *f.TaskID > 0 {
		if t := s.m.ResolveTask(strconv.FormatInt(*f.TaskID, 10)); t != nil {
			customer = s.taskCustomerNames(t)
			classification = "내부 자료 · 인가된 대상에 한함"
		}
	}
	doc := report.BuildFindingDocx(report.FindingDocxInput{
		Finding:        f,
		GeneratedAt:    time.Now(),
		AssetNameMap:   names,
		Retests:        retests,
		Customer:       customer,
		Classification: classification,
		ArtifactImage: func() func(int64) ([]byte, string, bool) {
			if f.TaskID == nil || *f.TaskID <= 0 {
				return nil
			}
			// 단일 취약점 보고서는 이 취약점 소속 그림만 엄격히 삽입(v0.4.20): 작업 수준 그림으로 폴백 안 함.
			// 과거 사진은 작업 「증거 첨부」에서 소속을 일괄 변경 가능.
			return s.artifactImageResolver(strconv.FormatInt(*f.TaskID, 10), f.ID)
		}(),
	})
	writeReportDownload(w, r.URL.Query().Get("format"), findingDocName(f.ID, f.Name), doc)
}
