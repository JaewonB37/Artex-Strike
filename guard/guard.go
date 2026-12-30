// Package guard implements the safety boundary layer (docs §11): an audit log,
// user-configured intercept-rule evaluation, and Observer/G5 failure attribution.
// Every tool call passes through the PreToolUse hook before executing.
// (The RoE authorization-scope mechanism was removed; a replacement may be added
// later.) Destructive/exfil gating is no longer hard-coded here — it lives in the
// DB intercept rules (seeded as ordinary [内置] rules, so users can disable or
// delete them), evaluated via applyIntercept.
package guard

import (
	"context"
	"encoding/json"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/norma/hook"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/chu0119/pojun/honeyguard"
	"github.com/chu0119/pojun/intercept"
	"github.com/chu0119/pojun/opsec"
)

// AuditEntry records one gated tool call.
type AuditEntry struct {
	TS      int64  `json:"ts"`
	Tool    string `json:"tool"`
	Action  string `json:"action"` // allow|block
	Reason  string `json:"reason,omitempty"`
	Command string `json:"command,omitempty"`
}

// Guard enforces the side-effect policy via agent-core hooks.
type Guard struct {
	mu          sync.Mutex
	audit       []AuditEntry
	attrib      map[string]int // failure attribution counts (Observer / G5)
	attribSamps map[string][]AttribSample
	reg         *hook.Registry
	interceptor *intercept.Interceptor // optional; nil disables user-configured rules
	// honeypot은 허니팟 대응 방어선 정책(issue #118)이다. 영값 = 미설정 → 기본 정책 사용
	// (활성화. 위험 명령 audit, 격리 디렉터리 실행 block).
	honeypot honeyguard.Policy
}

// AttribSample은 blocked/error 귀속의 최근 표본(B6)이다: planner가 수치만 보면 「어느 명령이
// 막혔는지」 알 수 없고, 복기/전술 교체에는 실물을 봐야 한다. Command는 attribSampleMax로 자르며
// (초장문 명령이 상황 블록을 도배하는 것 방지), TS는 표시하기 쉽게 Unix 초.
type AttribSample struct {
	Tool    string `json:"tool"`
	Command string `json:"command,omitempty"`
	TS      int64  `json:"ts"`
}

// attribSampleMax 부류마다 보관하는 표본 수(최근). 수치는 여전히 전량이며 표본은 「최근 3건」일 뿐.
const attribSampleMax = 3

// attribSampleMaxBytes command 한 건의 자름 길이(바이트).
const attribSampleMaxBytes = 200

// New creates a Guard without user-configured intercept rules (used for pentest
// tasks where the Interceptor is not yet available).
func New() *Guard { return newGuard(nil) }

// NewWithInterceptor creates a Guard with user-configured intercept rules.
func NewWithInterceptor(ic *intercept.Interceptor) *Guard { return newGuard(ic) }

func newGuard(ic *intercept.Interceptor) *Guard {
	g := &Guard{
		attrib: map[string]int{}, attribSamps: map[string][]AttribSample{}, interceptor: ic,
		honeypot: honeyguard.DefaultPolicy(),
	}
	g.reg = hook.NewRegistry().
		On(hook.PreToolUse, g.preToolUse).
		On(hook.PostToolUse, g.postToolUse)
	return g
}

// Hooks returns the hook registry to attach to an agent session.
func (g *Guard) Hooks() *hook.Registry { return g.reg }

// SetHoneypotPolicy는 허니팟 대응 방어선 정책을 덮어쓴다(server 조립 때 PolicyFromEnv로 넣는다).
// Enabled=false를 넘기면 방어선 전체를 끈다(위험 명령 스캔 + 격리 디렉터리 실행 검사 모두 중지).
func (g *Guard) SetHoneypotPolicy(p honeyguard.Policy) {
	g.mu.Lock()
	g.honeypot = p
	g.mu.Unlock()
}

// HoneypotPolicy는 현재 정책을 반환한다(테스트/설정 페이지용).
func (g *Guard) HoneypotPolicy() honeyguard.Policy {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.honeypot
}

// unwrapDeferredEvent maps an ExecuteExtraTool call back to the tool it actually
// invokes: rules, the fallback Judge and the audit log must see the real tool
// name/params, not the deferred-execution wrapper. Without this, a rule configured
// for `shell_exec` never fires when the model reaches it through ExecuteExtraTool.
func unwrapDeferredEvent(ev hook.Event) hook.Event {
	if ev.ToolName != actool.ExecuteExtraToolName {
		return ev
	}
	var in struct {
		ToolName string          `json:"tool_name"`
		Params   json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(ev.Input, &in); err != nil || strings.TrimSpace(in.ToolName) == "" {
		return ev
	}
	ev.ToolName = in.ToolName
	if len(in.Params) > 0 {
		ev.Input = in.Params
	} else {
		ev.Input = json.RawMessage("{}")
	}
	return ev
}

func (g *Guard) preToolUse(ctx context.Context, ev hook.Event) hook.Result {
	ev = unwrapDeferredEvent(ev)
	// Extract the shell-command surface for the audit log: Bash + the interactive-shell
	// tools (shell_open's command, shell_send's text) + job_start（后台作业等价于
	// Bash，同样在本地执行）。Destructive/exfil gating is no
	// longer hard-coded here — it now lives in the DB intercept rules, evaluated by
	// applyIntercept below. Other tools record an empty command.
	var cmdField string
	var cmd string
	switch ev.ToolName {
	case "Bash", "shell_open", "job_start":
		var in struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(ev.Input, &in)
		cmdField, cmd = "command", in.Command
	case "shell_send":
		var in struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(ev.Input, &in)
		cmdField, cmd = "text", in.Text
	}
	// OPSEC 실행기 보완(내부판 v0.10.13/15 이식): 스캐너 명령에 UA가 없으면 실행 전에 플랫폼 공통 UA를
	// 채운다 — 프롬프트 계층(ops_tails)은 안내이고 여기는 보완이다. shell_send 대화형 세션은 고치지 않는다
	// (REPL에 flag를 넣으면 세션이 깨진다). UA를 명시한 명령은 그대로 통과한다.
	var rewritten json.RawMessage
	if cmd != "" && cmdField != "" && ev.ToolName != "shell_send" {
		if next, _ := opsec.NormalizeIdentity(cmd); next != cmd {
			if raw := rewriteCommandField(ev.Input, cmdField, next); raw != nil {
				rewritten = raw
				cmd = next // 감사에는 최종 실행 명령을 남긴다
				ev.Input = rewritten
			}
		}
	}
	// 감사는 한 건만 남긴다: 차단된 호출은 block()이 "block"으로 남기므로 여기서 먼저 "allow"를 남기지
	// 않는다. 아니면 같은 호출이 감사에서 허용처럼도 차단처럼도 보여 복기 때 구분할 수 없다.
	res := g.applyIntercept(ctx, ev)
	if res.Decision == "block" {
		return res
	}
	// 허니팟 대응 방어선(DB 차단 규칙과 독립된 두 번째 기록·차단).
	if hres := g.applyHoneypot(ctx, ev, cmd); hres.Decision == "block" {
		return hres
	}
	if rewritten != nil {
		res.UpdatedInput = rewritten
	}
	g.record(ev.ToolName, "allow", "", cmd)
	return res
}

// rewriteCommandField는 고친 명령을 도구 입력 JSON(Bash/shell_open의 command, shell_send의 text)에
// 다시 쓴다. 해석에 실패하면 nil(호출 측은 원문 유지).
func rewriteCommandField(input json.RawMessage, field, cmd string) json.RawMessage {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(input, &raw); err != nil {
		return nil
	}
	raw[field], _ = json.Marshal(cmd)
	out, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	return out
}

// applyHoneypot은 허니팟 대응 방어선(issue #118)이다: 기존 intercept 체계 뒤, 실행 전에
// 명령의 고위험 실행 패턴과 격리 디렉터리 실행을 검사한다.
//
// 계층 설계:
//   - 위험 명령(curl|bash, pickle.loads, pip install 대상 출처 패키지 등)은 기본 audit
//     (경고만 남기고 차단 안 함) — 차단/승인은 DB 내장 차단 규칙 v7 차수가 기존 intercept 체계로
//     맡으며(사용자에게 보이고 끄거나 동작을 바꿀 수 있음), 여기는 DB에 의존하지 않는 두 번째 기록이다.
//     정책을 block/ask로 바꾸면 이 계층이 바로 작동한다(ask는 intercept.HandleAsk 승인 흐름 재사용).
//   - 격리 디렉터리 실행은 기본 block(격리의 의미가 「기본 실행 금지」). 정책으로 완화할 수 있다.
//
// 순서는 applyIntercept 뒤: DB 규칙이 이미 deny한 호출은 여기 오지 않는다. allow한 호출도 이 계층의
// 제약을 받는다(두 방어선은 독립).
func (g *Guard) applyHoneypot(ctx context.Context, ev hook.Event, cmd string) hook.Result {
	hp := g.HoneypotPolicy()
	if !hp.Enabled || strings.TrimSpace(cmd) == "" {
		return hook.Result{}
	}

	// 1) 격리 디렉터리 실행/설치 검사(기본 block, Policy 참조).
	if qs := honeyguard.ExecFromQuarantine(cmd); len(qs) > 0 {
		reason := "허니팟 반격: 타깃이 되돌려준 파일은 격리 디렉터리(untrusted)에 놓이며, 기본적으로 직접 실행/설치가 금지됨." +
			"먼저 정적 분석(cat/grep/strings/pickletools)하고, 꼭 실행해야 하면 격리 구역에서 복사해 내어 수동 승인을 거치세요." +
			"적중: " + qs[0].Kind + " " + qs[0].Path
		if r := g.honeypotDecision(ctx, ev, cmd, hp.QuarantineMode, reason, "honeypot-quarantine"); r.Decision == "block" {
			return r
		}
	}

	// 2) 고위험 실행 패턴 검사(기본 audit).
	rep := honeyguard.Scan(cmd)
	for _, f := range rep.Findings {
		if !f.Enforceable() {
			// medium 등급(git 체크아웃, /dev/tcp)은 흔적만 남긴다: 침투 흐름에서 합법이고 빈번해
			// 바로 막으면 정상 작업이 끊긴다. 차단 범위는 필요에 따라 DB 내장 규칙 v7 차수가 맡는다.
			g.record(ev.ToolName, "allow", "honeypot-audit: "+f.Rule, cmd)
			continue
		}
		reason := "허니팟 반격(" + f.Rule + ", 대응 ArtexPot " + f.Class + "）：" + f.Reason
		if r := g.honeypotDecision(ctx, ev, cmd, hp.Mode, reason, "honeypot-"+f.Rule); r.Decision == "block" {
			return r
		}
	}
	return hook.Result{}
}

// honeypotDecision은 적중 하나를 정책 동작에 따라 처리한다:
//
//	audit → 감사 기록 + journal 경고, 허용;
//	block → 거부(플랫폼 통제 접두어가 있어 모델이 대상 WAF로 오해하지 않음);
//	ask   → intercept.HandleAsk의 사람 승인 흐름 재사용(approvals 페이지에서 보이고 승인 가능).
//	        사용할 interceptor가 없으면(DB 없음/단위 테스트) 거부로 처리.
func (g *Guard) honeypotDecision(ctx context.Context, ev hook.Event, cmd, mode, reason, tag string) hook.Result {
	switch mode {
	case honeyguard.ActionBlock, "":
		log.Printf("[honeypot] block %s: %s", tag, cmdHeadForLog(cmd))
		return g.block(ev.ToolName, systemBlockMessage(reason), cmd)
	case honeyguard.ActionAsk:
		if g.interceptor == nil {
			return g.honeypotDecision(ctx, ev, cmd, honeyguard.ActionBlock, reason, tag)
		}
		dec := intercept.Decision{
			Action:         "ask",
			RuleName:       "[허니팟 반격] " + tag,
			Message:        reason,
			TimeoutEnabled: true,
			TimeoutSeconds: 900, // 15분 동안 사람의 결정을 기다리고, 타임아웃이면 거부로 마무리(안전 쪽)
			TimeoutAction:  "deny",
		}
		if !g.interceptor.HandleAsk(ctx, intercept.ConvIDFromContext(ctx), dec, ev.ToolName, ev.Input) {
			return g.block(ev.ToolName, systemBlockMessage(reason+"; 수동 승인 미통과(사용자 거부 또는 승인 타임아웃)"), cmd)
		}
		g.record(ev.ToolName, "allow", "honeypot-approved: "+reason, cmd)
		log.Printf("[honeypot] ask approved: %s", tag)
		return hook.Result{}
	default: // audit
		g.record(ev.ToolName, "allow", reason, cmd)
		log.Printf("[honeypot] audit %s: %s", tag, cmdHeadForLog(cmd))
		return hook.Result{}
	}
}

func cmdHeadForLog(cmd string) string {
	line := cmd
	if i := strings.IndexAny(line, "\r\n"); i >= 0 {
		line = line[:i]
	}
	line = strings.Join(strings.Fields(line), " ")
	if len(line) > 160 {
		line = line[:160]
	}
	return line
}

// applyIntercept evaluates user-configured intercept rules against the tool call.
// Both rules and the fallback judge receive the complete tool input.
func (g *Guard) applyIntercept(ctx context.Context, ev hook.Event) hook.Result {
	if g.interceptor == nil {
		return hook.Result{}
	}
	if !g.interceptor.IsToolEnabled(ev.ToolName) {
		return hook.Result{}
	}
	ctx = intercept.WithCall(ctx, ev.ToolName, ev.Input)
	dec, matched := g.interceptor.Match(ev.ToolName, ev.Input)
	if !matched {
		// No rule matched. Ask the LLM fallback judge (if enabled); when it is off
		// or unwired, keep current behavior and allow.
		d, judged := g.interceptor.Judge(ctx, ev.ToolName, ev.Input)
		if !judged {
			return hook.Result{}
		}
		dec = d
	} else if dec.Action == "judge" {
		// 규칙이 「Agent 판단」을 명시 요구: 고정 동작을 쓰지 않고 모델 판정에 맡긴다. 판정 결과는 여전히
		// allow/deny/ask의 기존 분기를 탄다. 트리거한 rule_id를 남겨 감사에서 어느 규칙이 이 호출을
		// 모델에 넘겼는지 알 수 있게 한다.
		//
		// 규칙 자체의 timeout 선언도 함께 넘긴다: 작성자가 「타임아웃 때 어떻게 할지」를 명시했으면
		// 규칙이 우선한다(아니면 규칙의 timeout_enabled/seconds/action이 죽은 필드가 되어 화면과 실제가
		// 다르다). 규칙에 없으면 전역 설정을 따른다.
		ruleID := dec.RuleID
		rt := intercept.RuleTimeout{}
		if dec.TimeoutEnabled {
			rt = intercept.RuleTimeout{
				Enabled: true,
				Seconds: dec.TimeoutSeconds,
				Action:  dec.TimeoutAction,
			}
		}
		d, judged := g.interceptor.JudgeRuleWithTimeout(ctx, ev.ToolName, ev.Input, rt)
		if !judged {
			return hook.Result{}
		}
		d.RuleID = ruleID
		dec = d
	}
	switch dec.Action {
	case "deny":
		// 관측: deny 적중은 승인을 막지 않고 denied 한 건을 바로 남긴다(이력/작업 차단 페이지에서 보임).
		g.interceptor.Log(ctx, intercept.ConvIDFromContext(ctx), dec, ev.ToolName, ev.Input, "denied")
		return g.block(ev.ToolName, systemBlockMessage(dec.Message), "")
	case "allow":
		// Record explicit rule and model approvals so review details remain auditable.
		g.interceptor.Log(ctx, intercept.ConvIDFromContext(ctx), dec, ev.ToolName, ev.Input, "allowed")
		return hook.Result{}
	case "ask":
		// If the worker context is already cancelled (task stopped / killed), block
		// immediately without creating a pending record — avoids orphaned DB entries
		// and makes execOne complete fast, reducing the race against drainSynthetic.
		if ctx.Err() != nil {
			return g.block(ev.ToolName, systemBlockMessage("작업이 취소됨, 플랫폼 보안 관제가 실행을 차단함"), "")
		}
		convID := intercept.ConvIDFromContext(ctx)
		if !g.interceptor.HandleAsk(ctx, convID, dec, ev.ToolName, ev.Input) {
			return g.block(ev.ToolName, systemBlockMessage("수동 승인 미통과(사용자 거부 또는 승인 타임아웃)"), "")
		}
		return hook.Result{}
	}
	return hook.Result{}
}

// systemBlockMessage frames an intercept block as an POJUN platform-governance
// decision so the agent does not mistake it for a target-side defense.
//
// The bare reasons ("禁止执行此工具" / "用户拒绝") read exactly like a WAF/403 on
// the target, so a pentest agent's instinct is to bypass them — rewrite the
// command, swap the payload, re-encode, retry. That is both futile (the platform
// blocks the class of action, not one string) and wrong (it's a policy decision,
// not an obstacle to defeat). This prefix states plainly that the block comes
// from the platform, is not the target's protection, and that the operation is
// forbidden — so the agent pivots to another approach instead of evading it.
// Audit/history rows keep the raw reason (see Interceptor.Log); only the
// model-facing tool_result carries this framing.
func systemBlockMessage(reason string) string {
	return "【POJUN 플랫폼 관제·비타깃 방어】이 호출은 플랫폼에 의해 차단되었습니다." +
		"원인: " + reason + ". 이 작업은 금지되었습니다."
}

var reBlocked = regexp.MustCompile(`(?i)\b(403|forbidden|waf|blocked|rate.?limit|429|captcha|denied)\b`)

// postToolUse is the Observer failure-attribution hook (G5): it classifies tool
// results into blocked / error / ok so the planner can change strategy instead
// of giving up at a WAF.
func (g *Guard) postToolUse(_ context.Context, ev hook.Event) hook.Result {
	ev = unwrapDeferredEvent(ev)
	if ev.ToolName != "Bash" {
		return hook.Result{}
	}
	class := "ok"
	switch {
	case reBlocked.Match(ev.Result):
		class = "blocked"
	case ev.IsError:
		class = "error"
	}
	g.mu.Lock()
	g.attrib[class]++
	// B6: blocked/error의 실물 표본만 남기고 ok는 메모리를 쓰지 않는다. 부류마다 링 형태로 최근 3건.
	if class != "ok" {
		var input struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(ev.Input, &input)
		cmd := input.Command
		if len(cmd) > attribSampleMaxBytes {
			cmd = cmd[:attribSampleMaxBytes]
		}
		samps := append(g.attribSamps[class], AttribSample{Tool: ev.ToolName, Command: cmd, TS: time.Now().Unix()})
		if len(samps) > attribSampleMax {
			samps = samps[len(samps)-attribSampleMax:]
		}
		g.attribSamps[class] = samps
	}
	g.mu.Unlock()
	return hook.Result{}
}

// Attributions returns failure-attribution counts (Observer / G5).
func (g *Guard) Attributions() map[string]int {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make(map[string]int, len(g.attrib))
	for k, v := range g.attrib {
		out[k] = v
	}
	return out
}

// AttributionStats(B6)는 Attributions의 상황판 버전이다: 수치 외에 부류별 최근 표본
// (samples."blocked"/"error" = [{tool,command,ts}...], 최대 3건, command 자름)을 붙인다.
// planner는 「blocked×7 + 최근 명령 목록」을 보고 대조해 방식을 바꿀 수 있고, 「막혔다」만 아는 것이 아니다.
// graph_overview의 guard_attributions 블록에 그대로 넣는다.
func (g *Guard) AttributionStats() map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make(map[string]any, len(g.attrib)+1)
	for k, v := range g.attrib {
		out[k] = v
	}
	samps := make(map[string]any, len(g.attribSamps))
	for k, v := range g.attribSamps {
		if len(v) > 0 {
			samps[k] = v
		}
	}
	if len(samps) > 0 {
		out["samples"] = samps
	}
	return out
}

func (g *Guard) block(tool, reason, cmd string) hook.Result {
	g.record(tool, "block", reason, cmd)
	return hook.Result{Decision: "block", Message: reason}
}

func (g *Guard) record(tool, action, reason, cmd string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.audit = append(g.audit, AuditEntry{TS: time.Now().Unix(), Tool: tool, Action: action, Reason: reason, Command: cmd})
	if len(g.audit) > 2000 {
		g.audit = g.audit[len(g.audit)-2000:]
	}
}

// Audit returns a snapshot of recent gated calls (most recent last).
func (g *Guard) Audit() []AuditEntry {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]AuditEntry, len(g.audit))
	copy(out, g.audit)
	return out
}
