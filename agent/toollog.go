package agent

import (
	"context"
	"encoding/json"
	"log"
	"regexp"
	"strconv"
	"strings"

	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

// toolLogHooks는 「누가 어떤 작업에서 어떤 도구를 호출했고, 결과는 어땠으며, 어떻게 끝났는가」를 journal에 기록한다.
//
// 왜 필요한가: worker/planner/main의 도구 호출은 이전에는 **전혀 관측할 수 없었다**. journal에는
// planner의 하트비트와 vulnintel의 도배뿐이라, worker가 실제로 일하고 있는지, 어느 단계에서 막혔는지, 오류가 났는지는
// transcripts/*.jsonl의 mtime을 뒤져야만 확인할 수 있었다. 튜닝 루프(로그 수집→도구 사용 확인→
// 파라미터 조정)에 이 신호가 없으면 눈을 감고 조정하는 것과 같다.
//
// 설계상 취사선택:
//   - **전체 명령/출력을 남기지 않는다**. Bash 명령은 걸핏하면 수백 바이트이고 도구 출력은 수십 KB에 이르러 모두 남기면
//     journal이 터지고 디스크가 느려진다. 【첫 줄 요약 + 바이트 수】+【결과 분류】만 남긴다.
//   - **원문이 아니라 결과 분류**. ok/error/blocked 세 상태가 튜닝에 가장 필요한 신호다(모델이
//     WAF에 부딪히는지, 도구가 파라미터 오류를 내는지 판단). 원문은 transcript에서 본다.
//   - **호출마다 두 줄**(pre + post). pre 줄은 "무엇을 하려는지", post 줄은 "해냈는지"를 알려 준다.
//     두 줄이 모두 있어야 "호출 전에 막힘"(모델이 도구를 출력하지 않음)과 "호출 후에 막힘"(도구 실패)을 구분할 수 있다.
//
// 순수한 관찰 경로다. 차단하지 않고 입력을 바꾸지 않으며 의사결정에 영향을 주지 않는다. nil이면 바로 반환하면 된다.
type toolLogHooks struct {
	// kind는 agent 역할 라벨(planner/worker/main/chat)이며 로그 접두사에 쓴다.
	kind string
	// label은 더 구체적인 실행 라벨(예: "worker-1 · #42")이며 선택 사항이다.
	label string
	// inner는 기존 hook 체인(차단 통제)이고, 이 계층은 옆에서 관찰만 한 뒤 전달한다.
	inner harness.HookRunner
}

// toolLogSink는 관찰만 하고 개입하지 않는 hook 체인을 만든다(inner 없음).
func toolLogSink(kind string) *toolLogHooks {
	return &toolLogHooks{kind: kind}
}

// wrapToolLog는 로그 계층을 기존 hook 체인 바깥에 씌운다. 먼저 로그를 남기고 inner에 전달한다.
// inner가 nil이면 이 계층이 전부다.
func wrapToolLog(inner harness.HookRunner, kind string, label string) *toolLogHooks {
	return &toolLogHooks{kind: kind, label: label, inner: inner}
}

// PreToolUse는 도구 호출 한 번의 시작을 기록한다.
//
// 순서가 중요하다. **먼저 inner에 전달하고 그다음 로그를 남긴다**. inner(차단/steer)는
// 「이번 호출이 차단됨」을 반환하는데, 로그 계층이 이 결과를 알아야 정확히 표시할 수 있기 때문이다.
//
//	먼저 기록하고 전달 → 로그는 「이 도구를 호출하려 함」만 말하고 실제로 차단됐는지는 추측이 된다.
//	먼저 전달하고 기록 → 로그에 바로 BLOCKED로 표시된다.
//
// 그리고 「차단됨」의 판단 기준은 반드시 【플랫폼 자신의 차단 결정】이어야 하며, 출력에 403/denied
// 같은 문구가 나오는 것이 아니다. 실측상 취약점 보고서를 생성하는 명령(출력에 취약점 설명 포함)이 blocked로 오판된 적이 있다.
func (h *toolLogHooks) PreToolUse(ctx context.Context, name string, input []byte) (bool, string, []byte) {
	var (
		block   bool
		message string
		updated []byte
	)
	if h.inner != nil {
		block, message, updated = h.inner.PreToolUse(ctx, name, input)
	}
	tag := ""
	if block {
		tag = " BLOCKED"
	}
	log.Printf("%s → %s%s %s", h.prefix(ctx), name, tag, summarizeToolInput(name, input))
	return block, message, updated
}

// PostToolUse는 도구 호출 한 번의 결과를 기록한다.
func (h *toolLogHooks) PostToolUse(ctx context.Context, name string, input, result []byte, isErr bool) {
	h.logPost(ctx, name, input, result, isErr)
	if h.inner != nil {
		h.inner.PostToolUse(ctx, name, input, result, isErr)
	}
}

// Stop은 run 한 번의 종료를 기록한다.
func (h *toolLogHooks) Stop(ctx context.Context, messages []llm.Message) (bool, []string, string) {
	h.logStop(ctx, messages)
	if h.inner != nil {
		return h.inner.Stop(ctx, messages)
	}
	return false, nil, ""
}

// --- 로그 줄 ---

func (h *toolLogHooks) prefix(ctx context.Context) string {
	ri := RunInfoFrom(ctx)
	kind := ri.Kind
	if kind == "" {
		kind = h.kind
	}
	p := "[tool] " + kind
	if h.label != "" {
		p += " " + h.label
	}
	switch {
	case ri.TaskID != 0:
		p += " task=" + strconv.FormatInt(ri.TaskID, 10)
	case ri.SessionID != "":
		p += " session=" + shortID(ri.SessionID)
	}
	if ri.ExplorationID != 0 {
		p += " exp=" + strconv.FormatInt(ri.ExplorationID, 10)
	}
	if ri.IntentID != 0 {
		p += " intent=#" + strconv.FormatInt(ri.IntentID, 10)
	}
	return p
}

func (h *toolLogHooks) logPost(ctx context.Context, name string, input, result []byte, isErr bool) {
	log.Printf("%s ← %s %s out=%dB", h.prefix(ctx), name, classifyToolResult(name, result, isErr), len(result))
}

// logStop은 종료 줄을 남긴다. 마지막 어시스턴트 턴에 본문/도구 호출이 있었는가? 이것은
// 「정상 완료」「공회전 종료」「모델 오류」를 구분하는 1차 신호다.
func (h *toolLogHooks) logStop(ctx context.Context, messages []llm.Message) {
	var textLen int
	var tools int
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.Role != llm.RoleAssistant {
			continue
		}
		textLen = len(strings.TrimSpace(m.Text()))
		tools = len(m.ToolUses())
		break
	}
	log.Printf("%s ⏹ stop text=%dB tools=%d msgs=%d", h.prefix(ctx), textLen, tools, len(messages))
}

// --- 도구 입력/결과 요약 ---

// summarizeToolInput은 도구 입력 인자의 한 줄 요약을 준다. 명령은 첫 줄만 취하고(앞 공백 제거) 길이를 제한해
// 여러 줄짜리 스크립트 전체가 journal에 들어가는 것을 막는다.
func summarizeToolInput(name string, input []byte) string {
	if len(input) == 0 {
		return ""
	}
	switch name {
	case "Bash":
		var in struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(input, &in) == nil && in.Command != "" {
			return cmdHead(in.Command)
		}
	case "record_fact", "report_finding", "insert_assets", "record_asset":
		var in struct {
			Type  string `json:"type"`
			Title string `json:"title"`
			Kind  string `json:"kind"`
			Name  string `json:"name"`
		}
		if json.Unmarshal(input, &in) == nil {
			var bits []string
			for _, s := range []string{in.Type, in.Kind, in.Name, in.Title} {
				if s != "" {
					bits = append(bits, trunc(s, 48))
				}
			}
			if len(bits) > 0 {
				return strings.Join(bits, " ")
			}
		}
	}
	// 폴백: 전체 JSON을 한 줄로 압축하고 길이를 제한한다. 빈 객체/빈 배열은 정보량이 없으므로 "{}"가 아니라 빈 문자열을 반환한다.
	s := strings.Join(strings.Fields(string(input)), " ")
	if s == "{}" || s == "[]" {
		return ""
	}
	return trunc(s, 96)
}

// cmdHead는 명령의 첫 줄을 취하며 96자로 제한한다.
func cmdHead(cmd string) string {
	line := cmd
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = line[:i]
	}
	return trunc(strings.TrimSpace(line), 96)
}

// 활동 로그/도구 요약은 명령줄 원문을 보존한다(v0.4.37: 1차 증거는 출처를 추적할 수 있어야 하므로 더 이상 마스킹하지 않음).

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func shortID(s string) string {
	if len(s) <= 8 {
		return s
	}
	return s[:8]
}

// reToolBlocked는 「대상 측 차단」의 전형적 표현(WAF/403/CAPTCHA/속도 제한)을 식별한다. guard의
// 귀속 정규식과 출처가 같지만 여기서는 라벨을 붙이는 데만 쓰고 의사결정에는 참여하지 않는다.
var reToolBlocked = regexp.MustCompile(`(?i)\b(403|forbidden|waf|blocked|rate.?limit|429|captcha|denied|too many requests)\b`)

// platformBlockMarker는 플랫폼 차단 메시지의 고정 접두사다(guard.systemBlockMessage 참고).
// 이것이 나타남 = 이번 호출을 POJUN 자신이 막았다는 뜻으로, 대상 측 WAF와는 별개다.
const platformBlockMarker = "【POJUN 플랫폼 관리·비대상 방어】"

// classifyToolResult는 도구 결과를 분류 라벨 하나로 압축한다.
//
// 의미 계층이 다르니 섞지 말 것:
//   - blocked: 플랫폼 **자신이** 이번 호출을 막았다. 판단 기준은 POJUN의 고정 접두사이며 정확하고 신뢰할 수 있다.
//     (PreToolUse 줄이 BLOCKED로 표시하므로 여기는 폴백이다. 이론상 차단된 호출에는 post 줄이 없다.)
//   - waf: 출력에 WAF/403/denied 표현이 나옴. **Bash에만 적용한다**. Bash는 대상을 공격하는 도구이므로
//     명령 출력의 403은 대상에게 막혔다는 뜻이며, planner가 원인을 귀속하는 데 유용한 신호다.
//     그러나 데이터류 도구(list_findings/list_assets)의 출력에 403/denied가 나오는 것은 대개
//     **취약점 설명 자체**일 뿐이다. 실측상 30KB짜리 취약점 목록과 취약점 보고서가 모두 오판된 적이 있다.
//   - error: 도구 실행 오류.
//   - ok: 나머지.
//
// waf를 blocked에 합치지 않는 이유: 실측상 「취약점 보고서 생성」 명령(출력에 취약점 설명 포함)이
// blocked로 판정됐는데, 「플랫폼에 차단됨」은 완전히 다른 의미다. 전자는 정상 작업이고 후자는
// 플랫폼 통제를 받은 것이다. 섞으면 blocked 집계가 의미를 완전히 잃는다.
func classifyToolResult(name string, result []byte, isErr bool) string {
	s := string(result)
	if isErr {
		return "error"
	}
	if strings.Contains(s, platformBlockMarker) {
		return "blocked"
	}
	if name == "Bash" && reToolBlocked.MatchString(s) {
		return "waf"
	}
	return "ok"
}
