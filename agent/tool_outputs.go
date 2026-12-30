package agent

// 도구 출력 대장과 증거의 글자 단위 재검증(v0.4.29, 동종 제품 비교 분석 P0b #2).
//
// 출처: PentestGPT 신버전 agent의 evidence_excerpt 메커니즘(MIT, 메커니즘은 자체 재작성).
// executor가 반환한 증거 인용은 이번 episode의 실제 명령 출력에 글자 그대로 연속해서 나오는 부분 문자열이어야 하며,
// append-only trace에서 출처를 찾지 못하면 validation 실패로 판정한다. 증거 위조는 SRC 환경에서 오탐/
// 신뢰 상실의 가장 큰 원인이며, "검토해 주세요" 같은 어떤 prompt보다 강력하다.
//
// 우리의 구현은 '먼저 관찰, 그다음 차단'의 3단계 모드다(역최적화 방지):
//   off   —— 검증하지 않음(기본값이 아니라 명시적으로 끌 때 사용)
//   warn  —— 대조만 하고 report_finding 반환에 안내를 덧붙이며 막지 않음(기본값)
//   block —— critical/high이고 증거의 어느 한 줄도 이번 도구 반향에서 출처를 찾을 수 없음 → 반려
//
// 일치 규칙은 PentestGPT의 2단계 완화를 따라 재작성했다: 공백을 정규화한 뒤 줄 단위로 부분 문자열을 맞춘다. 증거의
// 짧은 줄(<20자)은 분모에 넣지 않아 "GET /api" 같은 흔한 줄이 판정을 흐리지 않게 한다.

import (
	"context"
	"regexp"
	"strings"
	"sync"
)

// EvidenceVerifyMode는 증거 재검증 단계다.
type EvidenceVerifyMode int

const (
	EvidenceVerifyOff EvidenceVerifyMode = iota
	EvidenceVerifyWarn
	EvidenceVerifyBlock
)

// EvidenceVerifyModeFromString은 설정값을 해석한다(모르는 값은 warn으로 폴백한다. 막기보다 알리는 쪽을 택한다).
func EvidenceVerifyModeFromString(v string) EvidenceVerifyMode {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "off", "false", "0":
		return EvidenceVerifyOff
	case "block", "strict":
		return EvidenceVerifyBlock
	default:
		return EvidenceVerifyWarn
	}
}

type toolOutputCtxKey struct{}

type toolOutputsCtx struct {
	ledger *ToolOutputLedger
	mode   EvidenceVerifyMode
}

// WithToolOutputs는 이번 run의 도구 출력 대장과 재검증 단계를 ctx에 붙이고, report_finding이
// ctx에서 읽는다(agent 패키지는 DB 설정 계층에 의존하지 않는다).
func WithToolOutputs(ctx context.Context, ledger *ToolOutputLedger, mode EvidenceVerifyMode) context.Context {
	if ledger == nil {
		return ctx
	}
	return context.WithValue(ctx, toolOutputCtxKey{}, toolOutputsCtx{ledger: ledger, mode: mode})
}

// ToolOutputsFromContext는 대장과 단계를 꺼낸다(연결되지 않았으면 ledger=nil).
func ToolOutputsFromContext(ctx context.Context) (*ToolOutputLedger, EvidenceVerifyMode) {
	v, ok := ctx.Value(toolOutputCtxKey{}).(toolOutputsCtx)
	if !ok || v.ledger == nil {
		return nil, EvidenceVerifyOff
	}
	return v.ledger, v.mode
}

const (
	toolOutputLedgerMaxEntries = 200
	toolOutputLedgerMaxBytes   = 4 << 20 // 정규화된 텍스트 상한 4MB
	toolOutputLedgerEntryCap   = 16 << 10
)

// ToolOutputLedger는 이번 run에서 모델이 실제로 본 도구 반향 텍스트다(잘린 뒤의 내용이며,
// 마침 모델이 인용할 수 있는 글자 전부이기도 하다). addFinding이 이것으로 증거의 출처를 대조한다.
type ToolOutputLedger struct {
	mu      sync.Mutex
	entries []string // 이미 정규화된 출력
	bytes   int
}

// NewToolOutputLedger는 빈 대장을 만든다.
func NewToolOutputLedger() *ToolOutputLedger { return &ToolOutputLedger{} }

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// normalizeForMatch는 ANSI 제어 시퀀스를 제거하고 줄 안의 연속 공백을 공백 하나로 줄인다.
func normalizeForMatch(s string) string {
	s = ansiEscapeRe.ReplaceAllString(s, "")
	if !strings.ContainsAny(s, " \t\r\f\v") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		switch r {
		case ' ', '\t', '\r', '\f', '\v':
			space = true
			continue
		case '\n':
			space = false
			b.WriteRune('\n')
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Add는 도구 반향 한 건(잘린 뒤의 텍스트)을 추가한다.
func (l *ToolOutputLedger) Add(text string) {
	if l == nil || strings.TrimSpace(text) == "" {
		return
	}
	if len(text) > toolOutputLedgerEntryCap {
		text = text[:toolOutputLedgerEntryCap]
	}
	norm := normalizeForMatch(text)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, norm)
	l.bytes += len(norm)
	for len(l.entries) > toolOutputLedgerMaxEntries || l.bytes > toolOutputLedgerMaxBytes {
		l.bytes -= len(l.entries[0])
		l.entries = l.entries[1:]
	}
}

// VerifyEvidence는 증거의 '의미 있는 줄'(공백 제거 후 ≥20바이트) 가운데 몇 줄이 도구
// 반향에서 글자 그대로 발견되는지 센다. (적중 줄 수, 집계 대상 줄 수)를 반환한다. total이 0이면 증거가 너무 짧거나 유효한 줄이 없다는 뜻이며,
// 호출자는 판정을 건너뛰어야 한다.
func (l *ToolOutputLedger) VerifyEvidence(evidence string) (matched, total int) {
	if l == nil {
		return 0, 0
	}
	l.mu.Lock()
	joined := strings.Join(l.entries, "\n")
	l.mu.Unlock()
	if joined == "" {
		return 0, 0
	}
	for _, line := range strings.Split(evidence, "\n") {
		line = strings.TrimSpace(line)
		if len(line) < 20 {
			continue
		}
		total++
		if strings.Contains(joined, normalizeForMatch(line)) {
			matched++
		}
	}
	return matched, total
}

// evidenceVerdict는 적중 상황을 세 단계로 분류한다. total<2이면 판정할 수 없는 것으로 본다(good을 반환하고 방해하지 않는다).
func evidenceVerdict(matched, total int) string {
	if total < 2 {
		return "good"
	}
	if matched == 0 {
		return "none"
	}
	if matched*2 >= total {
		return "good"
	}
	return "partial"
}

// String은 설정값 형식(off|warn|block)을 반환하며 설정 표시에 쓴다.
func (m EvidenceVerifyMode) String() string {
	switch m {
	case EvidenceVerifyOff:
		return "off"
	case EvidenceVerifyBlock:
		return "block"
	default:
		return "warn"
	}
}
