package agent

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Autumn-27/norma/harness"
)

// 마무리 프롬프트(wrap-up / settlement prompt): agent가 【단계 소진(MaxTurns)】 또는
// 【시간 초과(run_seconds/MaxDuration)】로 종료될 때 SDK의 settlement 단계가 이 프롬프트를 주입하여,
// agent가 식별했지만 아직 기록하지 않은 내용을 먼저 저장하고 총결 한 문장을 출력하게 한다. 흐지부지 끝나는 일을 막는다.
//
// agent마다의 마무리 프롬프트는 관리 콘솔에서 필요에 따라 덮어쓸 수 있고(agents.wrapup_prompt에 저장) 비워 두면 여기의
// 내장 기본값을 쓴다. 【프롬프트 본문】만 편집할 수 있으며, 어떤 도구를 금지할지와 마무리 자체에 줄 라운드 예산은 코드에 고정된 정책이다.

// WrapupOverride, if set, returns the stored wrap-up prompt for an agent key and
// whether a non-empty one exists. Wired by the server to the agents table (like
// PromptOverride for system prompts). nil / empty → the built-in default is used.
var WrapupOverride func(agentKey string) (string, bool)

// WrapupMaxTurnsOverride, if set, returns the admin-configured turn budget for the
// wrap-up phase of an agent and whether a positive one exists. Wired to the agents
// table. nil / ≤0 → the built-in per-agent default (wrapupTurnDefaults) is used.
var WrapupMaxTurnsOverride func(agentKey string) (int, bool)

// 내장 기본 마무리 프롬프트이며 agent key로 인덱싱한다. worker는 예전부터 하드코딩된 settleWrapUpPrompt를 재사용하고
// (worker.go에 정의) planner/mainagent는 각자 한 벌씩 있다. 해당하지 않는 것(사용자 정의 agent)은 공용 폴백을 쓴다.
var wrapupDefaults = map[string]string{
	"worker":    settleWrapUpPrompt,
	"planner":   plannerWrapUpDefault,
	"mainagent": mainAgentWrapUpDefault,
}

// wrapupTurnDefaults: agent별 마무리 단계 【자체】의 라운드 예산 내장 기본값(관리 콘솔에서 >0으로 덮어쓸 수 있음).
// 모두 10라운드를 주어 마무리 단계에 저장할 단계 수가 충분하도록 한다. 해당하지 않으면 genericWrapupTurns를 쓴다.
var wrapupTurnDefaults = map[string]int{
	"worker":    10,
	"planner":   10,
	"mainagent": 10,
}

const genericWrapupTurns = 10

const plannerWrapUpDefault = "이번 라운드에 계획한 단계가 곧 소진됩니다 — 【이번 라운드】만 끝나는 것이며, 시스템은 이후 상황 변화에 따라 다시 당신을 깨워 계획을 이어 가게 하니 작업 종료가 아니며, 여기서 전체 계획을 마무리할 필요가 없습니다. 이번 라운드에 이미 명확히 정리한 결론을 반영해 라운드를 헛되이 보내지 마세요. 다만 【마무리를 위해 억지로 의도를 지어내지는 마세요】(이번 라운드 의도 0개도 완전히 정상적인 결과). (1) 【지금 바로 배정해야 할】 탐색 방향을 판단했으면 add_intent로 한 번에 일괄 제출하세요(정한 것을 묵혀 두지 마세요); (2) 어떤 발견/사실로 달성이 증명된 목표는 prove_goal로 met 표시(누락 금지); (3) 단계를 나눠야 하는 순차 익스플로잇 체인을 식별했으면 TodoWrite로 기록해 다음 깨어남에서 이어 배정하기 쉽게 하세요. 끝나면 바로 이번 라운드를 종료하고, 요약 텍스트를 출력할 필요는 없습니다."

const mainAgentWrapUpDefault = "단계가 곧 소진되어 이번 상호작용이 끝납니다. 더 이상 새 탐색/작업을 시작하지 마세요. **순수 텍스트 한 문장으로** 현재 진행 상황, 핵심 결론, 권장 다음 단계를 사용자에게 요약하세요."

const genericWrapUpDefault = "예산 소진으로 곧 종료됩니다. 먼저 완료했지만 DB에 기록하지 않은 결과를 기록한 뒤, **순수 텍스트 한 문장으로** 무엇을 했고 어떤 핵심 결론을 얻었는지 요약하세요(이 문장이 이번 실행의 결과로 표시됨)."

// WrapupDefault returns the built-in default wrap-up prompt for an agent key —
// used by the admin UI as the "restore default" value and empty-field placeholder.
func WrapupDefault(agentKey string) string {
	if d, ok := wrapupDefaults[agentKey]; ok {
		return d
	}
	return genericWrapUpDefault
}

// WrapupTurnsDefault returns the built-in wrap-up turn budget for an agent key —
// used by the admin UI as the "0 = default N" hint.
func WrapupTurnsDefault(agentKey string) int {
	if n, ok := wrapupTurnDefaults[agentKey]; ok {
		return n
	}
	return genericWrapupTurns
}

// resolveWrapup returns the effective wrap-up prompt: the DB override (if set and
// non-empty) over the built-in default.
func resolveWrapup(agentKey string) string {
	if WrapupOverride != nil {
		if t, ok := WrapupOverride(agentKey); ok && strings.TrimSpace(t) != "" {
			return t
		}
	}
	return WrapupDefault(agentKey)
}

// resolveWrapupTurns returns the effective wrap-up turn budget: a positive DB
// override over the built-in per-agent default.
func resolveWrapupTurns(agentKey string) int {
	if WrapupMaxTurnsOverride != nil {
		if v, ok := WrapupMaxTurnsOverride(agentKey); ok && v > 0 {
			return v
		}
	}
	return WrapupTurnsDefault(agentKey)
}

// wrapupSettlement builds the settlement config for an agent's run. Prompt and the
// turn budget are admin-editable per agent; disabled tools are code-owned policy so
// a user can't edit away the "stop probing" guardrail. Resolved fresh each run
// (reads DB live), so edits apply on the next run without a restart.
// settlementFileWriteTools는 마무리 단계에서도 유지한다(배치 7 A1, 내부 버전 v0.12.71의 장점 도입): 이들은
// 납품물(보고서, PoC, 노트)을 작업 디렉터리에 쓰기만 하고 guard의 경로 범위 제약을 받으며, 코드를 실행하지도
// 대상을 건드리지도 않는다. 이들이 없으면 모델은 보고서 전체를 record_fact에 밀어 넣거나, 컨텍스트에서
// 이미 지워진 조각을 거듭 다시 읽을 수밖에 없다(내부 버전 작업 #110의 보고서 보완 인텐트는 읽기 59회 중 44회가 다시 읽기였다).
// Bash/NotebookEdit은 여기에 없다.
var settlementFileWriteTools = map[string]bool{
	"Write":     true,
	"Edit":      true,
	"MultiEdit": true,
}

// settlementDisabledTools는 마무리 단계에서 숨길 도구를 반환한다: Bash만 숨겨서는 부족하다. job_start,
// http_request, session_login, listener_*, payment_* 등은 모두 Bash를 우회해 계속 실행하거나 대상을 공격할 수 있어,
// 마무리 예산이 새 탐지에 먹히고 정작 record_fact/report_finding을 다 쓰지 못한다.
func settlementDisabledTools() []string {
	out := make([]string, 0, len(localExecToolNames)+12)
	for name := range localExecToolNames {
		if settlementFileWriteTools[name] {
			continue
		}
		out = append(out, name)
	}
	out = append(out,
		"Monitor", // SDK 백그라운드 작업: shell을 실행할 수 있음
		"shell_open", "shell_exec", "shell_input", "shell_close", "shell_list", "shell_write",
		// Bash를 우회하는 실행/대상 접촉 도구(주석에서 이름을 든 것은 모두 실제로 숨겨야 한다):
		"job_start", "job_stop", "job_status", "job_output",
		"http_request", "session_login", "session_request",
		"listener_start", "listener_stop", "listener_sessions",
		"payment_probe", "payment_verify",
		"run_script", "poc_scaffold", "http_probe", "diff_responses",
	)
	sort.Strings(out)
	return out
}

// IsSettlementAllowedTool은 hard 예산 모드(v0.4.92)에서 이 도구를 허용할지 알려 준다:
// settlement에서 금지되는 실행류 도구는 모두 차단하고, 결과 기록/답변류는 허용한다.
func IsSettlementAllowedTool(name string) bool {
	for _, d := range settlementDisabledTools() {
		if d == name {
			return false
		}
	}
	return true
}

func wrapupSettlement(agentKey string, disabledTools []string) *harness.Settlement {
	return &harness.Settlement{
		Prompt:        resolveWrapup(agentKey),
		DisabledTools: disabledTools,
		MaxTurns:      resolveWrapupTurns(agentKey),
	}
}

// ---------- 작업 단위 시간 초과 마무리 문구(docs/任务级超时与收尾设计.md 참고)----------
//
// per-run 마무리 문구와는 【별개의 두 벌】이다: per-run은 "너의 이번 run 예산이 다 됐다"이고, 작업 시간 초과는
// "작업 전체가 시간이 다 되어 곧 끝난다"이다. 의미가 흔히 상반된다(특히 planner: per-run은 "멈추지 말고 계속 계획하라",
// 작업 시간 초과는 "시간이 다 됐으니 계획을 멈추고 최종 판정을 하라"고 말한다). worker/planner에만 설정한다.

// WrapupTaskTimeoutOverride / …TurnsOverride: 작업 시간 초과 마무리 문구와 라운드 수의 DB 덮어쓰기
// (agents.task_timeout_wrapup_prompt / _max_turns에 연결, worker/planner만).
var (
	WrapupTaskTimeoutOverride      func(agentKey string) (string, bool)
	WrapupTaskTimeoutTurnsOverride func(agentKey string) (int, bool)
)

var taskTimeoutWrapupDefaults = map[string]string{
	"worker":  workerTaskTimeoutDefault,
	"planner": plannerTaskTimeoutDefault,
}

const workerTaskTimeoutDefault = "**작업 전체가 타임아웃 상한에 도달해 곧 종료됩니다**(이번 run의 예산이 아니라 전체 탐색이 끝에 도달함). 마지막 기회입니다: (1) 이미 식별했지만 아직 기록하지 않은 내용을 【전부】 DB에 기록하세요 — 새 자산 insert_assets, 탐색 결론/사실 record_fact, 확인된 취약점 report_finding; (2) 더 이상 새 명령/탐지를 시작하지 마세요; (3) **마지막에 순수 텍스트 한 문장으로** 이 의도에 대한 핵심 결론을 요약하세요."

const plannerTaskTimeoutDefault = "**작업 전체가 타임아웃 상한에 도달해 곧 종료됩니다**(이번 라운드가 아니라 작업 전체 종료). 현재 【전부】의 사실과 발견을 바탕으로 마지막 목표 판정을 하세요: 증거로 달성이 증명된 목표는 prove_goal로 met 표시(누락 금지). **더 이상 새 의도를 생성하지 마세요**(이 시점에 의도를 배정해도 실행되지 않음). 판정을 마치면 종료하며, 요약 텍스트를 출력할 필요는 없습니다."

const plannerAutoFinishDefault = "**작업 전체가 자동 마무리 정책에 따라 종료되었습니다**(원인: %s). 타임아웃도, 이번 라운드 예산 소진도 아닙니다. 현재 【전부】의 사실과 발견을 바탕으로 마지막 목표 판정을 하세요: 증거로 달성이 증명된 목표는 prove_goal로 met 표시(누락 금지); **더 이상 새 의도를 생성하지 마세요**(이 시점에 의도를 배정해도 실행되지 않음). 마지막으로 이번 작업의 주요 산출물과 미커버 범위를 한 문장으로 요약하세요."

func autoFinishReasonText(reason string) string {
	switch reason {
	case "auto_idle":
		return "여러 라운드 연속으로 새 사실/발견/테스트한 자산이 없어 한계 수익이 0이 되었습니다"
	case "auto_coverage":
		return "자산 커버리지가 설정 임계값에 도달했습니다"
	case "auto_rounds":
		return "최대 계획 라운드 상한에 도달했습니다"
	default:
		return reason
	}
}

// AutoFinishWrapup은 자동 마무리용 planner 최종 문구를 반환한다(내장이며 Agent 페이지에서 덮어쓸 수 없음).
func AutoFinishWrapup(agentKey, reason string) string {
	if agentKey != "planner" {
		return ""
	}
	return fmt.Sprintf(plannerAutoFinishDefault, autoFinishReasonText(reason))
}

// TaskTimeoutWrapupDefault는 어떤 agent의 작업 시간 초과 내장 기본 마무리 문구를 반환한다(관리 콘솔의 자리표시/기본값 복원용).
func TaskTimeoutWrapupDefault(agentKey string) string {
	return taskTimeoutWrapupDefaults[agentKey] // 설정되지 않은 것(mainagent/chat)은 빈 문자열을 반환
}

// resolveTaskTimeoutWrapup: DB 덮어쓰기(비어 있지 않음) > 내장 기본값. 빈 문자열은 해당 agent에 작업 시간 초과 문구가 없음을 뜻하며
// (worker/planner가 아님) 이때 호출자는 per-run 문구로 물러나야 한다.
func resolveTaskTimeoutWrapup(agentKey string) string {
	if WrapupTaskTimeoutOverride != nil {
		if t, ok := WrapupTaskTimeoutOverride(agentKey); ok && strings.TrimSpace(t) != "" {
			return t
		}
	}
	return TaskTimeoutWrapupDefault(agentKey)
}

func resolveTaskTimeoutTurns(agentKey string) int {
	if WrapupTaskTimeoutTurnsOverride != nil {
		if v, ok := WrapupTaskTimeoutTurnsOverride(agentKey); ok && v > 0 {
			return v
		}
	}
	return resolveWrapupTurns(agentKey) // 기본은 per-run 라운드 수를 따른다
}

// wrapupSettlementForTask builds settlement for a worker/planner run that is aware
// of the task deadline. See §5 of the design doc:
//   - clamped=true  → 이번 run이 작업 deadline에 맞춰 줄어듦: Timeout으로 마무리=작업 시간 만료→작업 시간 초과 문구;
//     MaxTurns로 마무리=줄어든 창 안에서 단계가 먼저 소진되고 작업은 몇 분 남음→per-run 문구로 폴백.
//   - clamped=false → 작업에 아직 여유가 있음: 두 reason 모두 per-run 문구를 쓴다(즉 wrapupSettlement로 퇴화).
//
// harness의 PromptByReason에 맡겨 마무리할 때 【실제】 reason에 따라 그 자리에서 고르므로 build 시점의 어긋남이 없다.
func wrapupSettlementForTask(agentKey string, disabledTools []string, clamped bool) *harness.Settlement {
	perRun := resolveWrapup(agentKey)
	st := &harness.Settlement{
		Prompt:        perRun, // 폴백(clamped가 아닐 때 두 reason의 값이기도 하다)
		DisabledTools: disabledTools,
		MaxTurns:      resolveWrapupTurns(agentKey),
	}
	if clamped {
		if tt := resolveTaskTimeoutWrapup(agentKey); tt != "" {
			st.PromptByReason = map[harness.TerminalReason]string{
				harness.ReasonTimeout:  tt,     // 작업 시간 만료
				harness.ReasonMaxTurns: perRun, // 단계가 먼저 소진되고 작업에는 시간이 남음
			}
			st.MaxTurns = resolveTaskTimeoutTurns(agentKey)
		}
	}
	return st
}
