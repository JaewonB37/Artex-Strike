package server

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"unicode/utf8"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
)

// recordIntentReflection writes one deterministic terminal lesson per intent
// (v0.4.100). No LLM call: state, write counts, tool/error counts and the
// intent's own hypothesis/criteria are enough to stop the planner/worker from
// repeating a dead direction. Failures are logged and ignored — a lesson write
// must never change the terminal state of an intent.
func (e *Engine) recordIntentReflection(t *Task, intent *db.Node, state, stopReason string, wrote agent.WriteCounts) {
	if t == nil || t.Store == nil || intent == nil {
		return
	}
	var p struct {
		Dimension       string  `json:"dimension"`
		Summary         string  `json:"summary"`
		Title           string  `json:"title"`
		Hypothesis      string  `json:"hypothesis"`
		SuccessCriteria string  `json:"success_criteria"`
		AssetIDs        []int64 `json:"asset_ids"`
	}
	_ = json.Unmarshal(intent.Payload, &p)
	summary := p.Summary
	if summary == "" {
		summary = p.Title
	}
	dim := agent.IntentDimension(p.Dimension, summary)
	if dim == "" {
		dim = "other"
	}
	if len(p.AssetIDs) == 0 && len(intent.Anchors) > 0 {
		p.AssetIDs = intent.Anchors
	}
	calls, errs, err := t.Store.ActivityStatsForIntent(intent.ID)
	if err != nil {
		calls, errs = 0, 0
	}
	success := state == "done" && wrote.Total() > 0
	// PostgreSQL text/jsonb rejects invalid UTF-8. Lesson truncation already keeps
	// rune boundaries, but other fields can inherit bytes from tool output or a
	// stop reason; sanitize every text column as a final guard.
	summary = sanitizeReflectionText(summary)
	criteria := sanitizeReflectionText(p.SuccessCriteria)
	reason := sanitizeReflectionText(stopReason)
	r := db.IntentReflection{
		IntentID:        intent.ID,
		Dimension:       dim,
		TerminalState:   state,
		TerminalReason:  reason,
		WroteBack:       wrote.Total(),
		ToolCalls:       calls,
		ToolErrors:      errs,
		Success:         success,
		Hypothesis:      sanitizeReflectionText(p.Hypothesis),
		SuccessCriteria: criteria,
		Summary:         summary,
		Lesson:          buildReflectionLesson(state, reason, summary, criteria, wrote, calls, errs),
		AssetIDs:        p.AssetIDs,
		Payload:         intent.Payload,
	}
	if err := t.Store.RecordIntentReflection(r); err != nil {
		log.Printf("[reflection] task %s 의도 #%d 종료 상태 경험 DB 기록 실패: %v", t.ID, intent.ID, err)
	}
}

// buildReflectionLesson is pure and unit-tested.
func buildReflectionLesson(state, reason, summary, criteria string, wrote agent.WriteCounts, calls, errs int) string {
	var b strings.Builder
	switch state {
	case "done":
		if wrote.Total() > 0 {
			fmt.Fprintf(&b, "완료되고 기록 있음(사실 %d/자산 %d/취약점 %d, 도구 %d회/오류 %d회).",
				wrote.Facts, wrote.Assets, wrote.Findings, calls, errs)
		} else {
			fmt.Fprintf(&b, "완료되었으나 기록 0건(도구 %d회/오류 %d회): 정말 검증했는지 확인 필요, 다음 라운드에 사실을 보충하거나 증거 형태를 바꾸세요.", calls, errs)
		}
	case "exhausted":
		fmt.Fprintf(&b, "소진되고 산출 없음(원인 %s; 도구 %d회/오류 %d회): 이 방향이 경계에 도달했거나 공략이 무효일 수 있음, 다음 라운드에 입구/수법을 바꾸고 그대로 재시도하지 마세요.",
			shortReflectionReason(reason), calls, errs)
	case "blocked":
		fmt.Fprintf(&b, "차단됨(원인 %s; 도구 %d회/오류 %d회): 먼저 도구/환경/자격 증명 문제를 배제한 뒤 재시도 여부를 결정하세요.",
			shortReflectionReason(reason), calls, errs)
	case "stopped":
		fmt.Fprintf(&b, "종료됨(원인 %s; 도구 %d회/오류 %d회): 필요에 따라 각도를 바꿔 계속할 가치가 있는지 복기하세요.",
			shortReflectionReason(reason), calls, errs)
	default:
		fmt.Fprintf(&b, "종료 상태 %s(도구 %d회/오류 %d회).", state, calls, errs)
	}
	if s := strings.TrimSpace(summary); s != "" {
		fmt.Fprintf(&b, "원래 방향: %s.", firstLineText(s, 120))
	}
	if c := strings.TrimSpace(criteria); c != "" {
		fmt.Fprintf(&b, "검수 기준: %s.", firstLineText(c, 100))
	}
	return b.String()
}

func shortReflectionReason(s string) string {
	s = sanitizeReflectionText(strings.TrimSpace(s))
	if s == "" {
		return "-"
	}
	if i := strings.IndexAny(s, ":： "); i > 0 {
		s = s[:i]
	}
	return truncateUTF8Bytes(s, 80)
}

func firstLineText(s string, max int) string {
	s = sanitizeReflectionText(strings.TrimSpace(strings.SplitN(s, "\n", 2)[0]))
	return truncateUTF8Bytes(s, max)
}

// sanitizeReflectionText makes a string safe for PostgreSQL text columns.
// JSON decoding usually replaces invalid bytes already, but stop reasons and
// tool-derived summaries can still carry them; U+FFFD is the least surprising
// replacement and keeps the surrounding content readable.
func sanitizeReflectionText(s string) string {
	return strings.ToValidUTF8(s, "\uFFFD")
}

// truncateUTF8Bytes returns at most maxBytes bytes without splitting a rune.
// A plain s[:max] on Chinese/emoji text can end in the middle of a multi-byte
// sequence, which PostgreSQL rejects with SQLSTATE 22021. Sanitize before
// calling this so invalid bytes cannot survive the backtracking loop.
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
