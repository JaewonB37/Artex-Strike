package agent

import (
	"bytes"
	"context"
	"fmt"
	"text/template"
	"time"
	"unicode/utf8"
)

// PromptOverride, if set, returns the stored system-prompt template for an agent
// key and whether one exists. The server wires it to the PG agent_prompts table.
// When nil or no override exists, agents use their built-in default prompt — so
// behavior is identical until a user edits a prompt in the UI.
var PromptOverride func(agentKey string) (string, bool)

// Prompt-variable structs — fields mirror each agent's catalog (docs §5a) so a
// user template referencing a catalog variable renders; referencing anything else
// fails template execution and falls back to the built-in default.
type PlannerVars struct{ Goal, Scope, AssetSummary, DataDir, Now string }
type WorkerVars struct{ ProxyAddr, WorkerName, DataDir, Now string }
type MainVars struct{ Goal, AssetSummary, FindingsSummary, DataDir, Now string }
type GoalsVars struct{ EngagementDescription, DataDir, Now string }

// nowStr is the server-local wall-clock string exposed as the universal {{.Now}}
// prompt variable. renderSystem runs on every agent turn/round, so this is fresh
// each run — a prompt can subtract it from a fixed start stamp to reason about
// elapsed time (e.g. a timed benchmark's "last N hours" window).
func nowStr() string { return time.Now().Format("2006-01-02 15:04:05 MST") }

// renderSystem returns the rendered system-prompt BODY (단락 [A]) for agentKey.
// Precedence: the DB-stored template (if any) over the built-in default template
// (def). BOTH are Go templates now — the built-in default is seeded into the DB
// verbatim, so the two paths render identically until a user edits the prompt.
// Rendering always runs (def used to be pre-substituted plain text; it is now a
// {{.Var}} template like the DB one). On any render error we fall back to the
// default template, then to the raw default string — an agent never starts with a
// half-rendered prompt. Callers append the code-owned tail (trafficTool / 중간 산출물
// 출력 규약) AFTER this, so those can't be edited away via the DB body.
// SkillIndexBlock(v0.4.60, 호스트 주입): 이 agent에 바인딩된 skill 인덱스 블록을
// system prompt에 덧붙인다. 도구 설명만이 아니라 반드시 prompt에 들어가야 하는 이유: Skill은 메타 도구라서 모델은
// 명시적으로 상기시키지 않으면 거의 스스로 호출하지 않는다(실측 56k회 호출 중 Skill 발동 8회, 작업 18은 0회.
// 예전에 호스트 도구를 "설치해 놓고 쓰지 않던" 것과 같은 병의 뿌리이며 해법도 같다: 목록을 system prompt에 넣는다).
// 빈 문자열 반환 = 이 agent에 바인딩된 스킬이 없으므로 블록을 붙이지 않는다.
var SkillIndexBlock func(agentKey string) string

// ProfilePrompt is the LLM-profile-scoped prompt segment applied to an agent's
// system prompt when that profile is in effect for the agent. Text is plain text
// (never rendered as a Go template); Mode is "prepend", "append" or "replace".
type ProfilePrompt struct {
	Text      string
	Mode      string
	ProfileID int64
	// Source reports why this overlay is active: agent_binding | conversation_pin |
	// task_chain | global_profile | preview_override | agent_override. Empty = no overlay.
	Source string
}

// Active reports whether this overlay should be injected.
func (p ProfilePrompt) Active() bool {
	if p.Text == "" {
		return false
	}
	switch p.Mode {
	case "prepend", "append", "replace":
		return true
	}
	return false
}

type profilePromptCtxKey struct{}

// WithProfilePrompt attaches a per-run overlay to ctx. Chat and goals read it
// back; planner/worker/mainagent use per-instance resolvers because they are
// long-lived task objects, while a chat turn belongs to one conversation.
func WithProfilePrompt(ctx context.Context, p ProfilePrompt) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, profilePromptCtxKey{}, p)
}

// ProfilePromptFrom returns the overlay attached to ctx, or the zero value.
func ProfilePromptFrom(ctx context.Context) ProfilePrompt {
	if ctx == nil {
		return ProfilePrompt{}
	}
	if p, ok := ctx.Value(profilePromptCtxKey{}).(ProfilePrompt); ok {
		return p
	}
	return ProfilePrompt{}
}

func renderSystem(agentKey, def string, vars any) string {
	return renderSystemWith(agentKey, def, vars, ProfilePrompt{})
}

// renderSystemWith renders the editable body, the host-injected skill index and
// the optional profile-scoped prompt. Ordering:
//
//	prepend: [P] + body + skills
//	append:  body + skills + [P]
//	replace: [P] + skills        (the original body is dropped, skills/tails kept)
//
// Without an active overlay the output is byte-for-byte identical to before.
func renderSystemWith(agentKey, def string, vars any, pp ProfilePrompt) string {
	segs, _ := renderSystemSegments(agentKey, def, vars, pp)
	return JoinPromptSegments(segs)
}

// renderSystemSegments is renderSystemWith's segment form. It also reports a
// non-empty warning when the selected template failed to render and the built-in
// default was used instead. The runtime text is unchanged by the warning.
func renderSystemSegments(agentKey, def string, vars any, pp ProfilePrompt) ([]PromptSegment, string) {
	tmpl := def
	bodySource := "builtin_default"
	if PromptOverride != nil {
		if t, ok := PromptOverride(agentKey); ok && t != "" {
			tmpl = t
			bodySource = "db_template"
		}
	}
	rendered := def
	warning := ""
	if out, err := renderTmpl(tmpl, vars); err == nil {
		rendered = out
	} else if bodySource == "db_template" {
		if alt, altErr := renderTmpl(def, vars); altErr == nil {
			rendered = alt
			warning = "DB 프롬프트 템플릿 렌더링 실패, 내장 기본 본문으로 대체함"
		} else {
			warning = "DB 프롬프트 템플릿과 내장 기본값 모두 렌더링 실패, 내장 기본 원문으로 대체함"
		}
		bodySource = "builtin_default"
	} else {
		warning = "내장 기본 프롬프트 템플릿 렌더링 실패, 원문으로 대체함"
	}

	skill := ""
	if SkillIndexBlock != nil {
		skill = SkillIndexBlock(agentKey)
	}

	var out []PromptSegment
	appendProfile := func(text string) {
		out = append(out, PromptSegment{
			Key: "profile_prompt", Title: "독립 프롬프트(LLM 설정)", Source: "profile_prompt",
			Present: true, Available: true, Text: text,
		})
	}
	bodySeg := PromptSegment{
		Key: "body", Title: "프롬프트 본문", Source: bodySource, Editable: true,
		Present: true, Available: true, Text: rendered,
	}
	skillSeg := PromptSegment{
		Key: "skill_index", Title: "스킬 요약(호스트 주입)", Source: "host",
		Gate: "이 Agent에 Skill이 연결됨", Present: skill != "", Available: true,
	}
	if skill != "" {
		skillSeg.Text = "\n\n" + skill
	} else {
		skillSeg.Reason = "이 Agent에 Skill이 연결되지 않음"
	}

	switch {
	case pp.Active() && pp.Mode == "replace":
		appendProfile(pp.Text)
		bodySeg.Present = false
		bodySeg.Text = ""
		bodySeg.OriginalChars = utf8.RuneCountInString(rendered)
		bodySeg.Reason = fmt.Sprintf("독립 프롬프트로 대체됨(원래 본문 %d자, 스킬 색인과 코드 고정 꼬리말은 유지)", bodySeg.OriginalChars)
		out = append(out, bodySeg, skillSeg)
	case pp.Active() && pp.Mode == "prepend":
		appendProfile(pp.Text + "\n\n")
		out = append(out, bodySeg, skillSeg)
	default:
		out = append(out, bodySeg, skillSeg)
		if pp.Active() && pp.Mode == "append" {
			appendProfile("\n\n" + pp.Text)
		}
	}
	return out, warning
}

func renderTmpl(tmpl string, vars any) (string, error) {
	t, err := template.New("p").Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := t.Execute(&b, vars); err != nil {
		return "", err
	}
	return b.String(), nil
}
