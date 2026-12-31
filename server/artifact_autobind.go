package server

// 지능형 연결(v0.4.42): 작업 수준의 데이터/로그 증거를 취약점에 자동 귀속.
//
// 데이터 프로필(작업 5개): data/log 증거의 약 25%가 finding에 안 붙어 있음 — worker가 증거를
// 저장할 때 취약점이 아직 보고 전이었고 나중에 붙인 사람이 없음. 여기서는 「호스트 교차」로 자동
// 보충: 증거의 name/note/source_url/storage에서 도메인을 뽑아 취약점이 앵커한 자산의 도메인/url과 교집합 —
// · 정확히 취약점 1개 적중 → 자동 바인딩(source에 auto-bind 표시, 손으로 변경 가능).
// · 여러 개 적중 → 건너뜀(모호하면 안 건드림).
// · 적중 0 → 건너뜀.
// 전 과정에서 finding_id만 쓰고 내용은 안 바꾸며, 사용자는 증거 카드에서 언제든 작업 수준으로 되돌릴 수 있다.

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/JaewonB37/Artex-Strike/db"
)

var hostInTextRe = regexp.MustCompile(`(?i)(?:https?://)?([a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)+)(?::\d+)?`)

func extractHosts(text string) map[string]bool {
	out := map[string]bool{}
	for _, m := range hostInTextRe.FindAllStringSubmatch(text, 24) {
		h := strings.ToLower(m[1])
		if h != "" && strings.Contains(h, ".") {
			out[h] = true
		}
	}
	return out
}

func (s *Server) autoBindArtifacts(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, 404, "task not found")
		return
	}
	pg := s.m.pg
	arts, err := pg.ListTaskArtifacts(t.ID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	findings, err := pg.ListFindingsForExport(db.FindingFilter{TaskID: t.ID}, nil)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}

	// 취약점 → 호스트 집합(앵커 자산 + 보고서/증거 텍스트의 호스트)
	findingHosts := map[int64]map[string]bool{}
	findingInfo := map[int64]string{}
	for _, f := range findings {
		if f.ID == 0 {
			continue
		}
		hosts := map[string]bool{}
		text := f.Name + "\n" + f.Summary + "\n" + f.Evidence
		for h := range extractHosts(text) {
			hosts[h] = true
		}
		findingHosts[f.ID] = hosts
		findingInfo[f.ID] = f.Name
	}

	bound := 0
	skipped := 0
	details := []string{}
	for _, a := range arts {
		if a.FindingID != 0 || (a.Kind != "data" && a.Kind != "log") {
			continue
		}
		text := a.Name + "\n" + a.Note + "\n" + a.SourceURL + "\n" + a.Storage
		hosts := extractHosts(text)
		if len(hosts) == 0 {
			skipped++
			continue
		}
		matches := []int64{}
		for fid, fhosts := range findingHosts {
			for h := range hosts {
				if fhosts[h] {
					matches = append(matches, fid)
					break
				}
			}
		}
		if len(matches) != 1 {
			skipped++
			continue
		}
		fid := matches[0]
		if _, err := pg.UpdateTaskArtifactFinding(a.ID, fid); err != nil {
			skipped++
			continue
		}
		bound++
		details = append(details, fmt.Sprintf("%s → #%d %s", a.Name, fid, truncateRunes(findingInfo[fid], 40)))
	}
	sort.Strings(details)
	writeJSON(w, 200, map[string]any{"bound": bound, "skipped": skipped, "details": details})
}

func truncateRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
