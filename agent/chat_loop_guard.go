package agent

// 채팅 세션 루프 가드(v0.12.74). 작업 레인에는 loop_nudge(인텐트 마무리 시 교정 주입)가 있지만
// 채팅 레인에는 지금까지 아무 보호도 없었다. 작업 #111의 메인 Agent(auto)는 세션에서 같은 key로
// create_custom_tool을 반복했고(생성에 성공해도 이번 라운드의 도구 목록은 이미 고정되어 모델이 호출할 수 없었고,
// 이를 실패로 오판해 30회 넘게 다시 만들었다), 41라운드 동안 113.8만 input token을 태운 끝에 사용자가 수동으로 중지했다.
//
// 여기서는 '이번 라운드 세션' 단위로 두 겹의 보호를 더한다:
//   - 소프트 임계값(같은 key 호출 / 같은 도구의 같은 오류가 연속 3번째): 도구 결과 뒤에 강한 안내를 덧붙여
//     모델에게 반복을 멈추고 방법을 바꾸거나 사용자에게 설명하라고 알린다;
//   - 하드 임계값(연속 8번째): 종료 상태 오류를 반환하고 이번 라운드 세션 실행을 취소한다(terminalreason이
//     '플랫폼이 반복 루프를 감지함'으로 렌더링). 사용자가 메시지를 다시 보내면 이어 갈 수 있다(세션 기록은 유지).
//
// 의미는 '연속'이다: 모델이 인자나 도구를 바꾸면 카운트가 0으로 돌아가므로 정상적인 반복 재시도에는 영향이 없다.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
)

const (
	chatLoopSoft = 3
	chatLoopHard = 8
)

// chatLoopExempt는 SDK 메타 도구를 나열한다: 모델이 같은 인자로 반복 호출하는 것이 정상 작업 흐름이므로
// (TodoWrite가 같은 목록을 저장, TaskOutput 폴링) 가드를 발동시키면 안 된다.
func chatLoopExempt(tool string) bool {
	switch tool {
	case "TodoWrite", "TodoRead", "TaskList", "TaskOutput", "TaskStop":
		return true
	}
	return false
}

// normalizeLoopInput은 입력 인자 JSON을 key가 정렬된 텍스트로 정규화한다: 모델은 재시도할 때 필드 순서를
// 섞거나 공백을 넣고 빼는 일이 잦아, 바이트 단위로 비교하면 놓친다.
func normalizeLoopInput(in json.RawMessage) string {
	var v any
	if err := json.Unmarshal(in, &v); err != nil {
		return strings.TrimSpace(string(in))
	}
	b, err := json.Marshal(v)
	if err != nil {
		return strings.TrimSpace(string(in))
	}
	return string(b)
}

type chatLoopState struct {
	mu         sync.Mutex
	lastKey    string
	keyRepeat  int
	lastErrKey string
	errRepeat  int
	aborted    bool
}

func (st *chatLoopState) recordCall(key string) int {
	st.mu.Lock()
	defer st.mu.Unlock()
	if key == st.lastKey {
		st.keyRepeat++
	} else {
		st.lastKey, st.keyRepeat = key, 1
	}
	return st.keyRepeat
}

func (st *chatLoopState) recordError(key string) int {
	st.mu.Lock()
	defer st.mu.Unlock()
	if key == st.lastErrKey {
		st.errRepeat++
	} else {
		st.lastErrKey, st.errRepeat = key, 1
	}
	return st.errRepeat
}

// wrapChatLoopGuard는 이번 라운드 세션의 도구마다 루프 감지를 씌운다. abort는 하드 임계값에서
// 이번 라운드 실행을 취소할 때 쓴다(context.CancelCauseFunc를 전달하며 cause는 AbortChatLoopGuard로 고정).
func wrapChatLoopGuard(tools []actool.CoreTool, abort context.CancelCauseFunc) []actool.CoreTool {
	if abort == nil {
		return tools
	}
	st := &chatLoopState{}
	for i, t := range tools {
		tools[i] = &chatLoopGuardTool{CoreTool: t, st: st, abort: abort}
	}
	return tools
}

type chatLoopGuardTool struct {
	actool.CoreTool
	st    *chatLoopState
	abort context.CancelCauseFunc
}

// AcceptsRawInput forwards the wrapped tool's opt-out (see untrustedTool).
func (g *chatLoopGuardTool) AcceptsRawInput() bool {
	if r, ok := g.CoreTool.(interface{ AcceptsRawInput() bool }); ok {
		return r.AcceptsRawInput()
	}
	return false
}

func (g *chatLoopGuardTool) Call(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
	name := g.Name()
	exempt := chatLoopExempt(name)
	callKey := name + "\x00" + normalizeLoopInput(in)
	res, err := g.CoreTool.Call(ctx, in, tc)
	if exempt {
		return res, err
	}
	repeat := g.st.recordCall(callKey)
	errRepeat := 0
	if err == nil && res.IsError {
		errRepeat = g.st.recordError(name + "\x00" + res.Flatten())
	} else if err != nil {
		errRepeat = g.st.recordError(name + "\x00" + err.Error())
	}
	if repeat >= chatLoopHard || errRepeat >= chatLoopHard {
		g.st.mu.Lock()
		already := g.st.aborted
		g.st.aborted = true
		g.st.mu.Unlock()
		if !already {
			g.abort(AbortChatLoopGuard)
		}
		return actool.Errorf(fmt.Sprintf(
			"플랫폼이 이번 대화를 중단했습니다: %s이(가) 거의 같은 파라미터로 연속 %d회 호출되었습니다(또는 같은 오류가 연속 %d회 발생)."+
				"계속 재시도해도 결과는 바뀌지 않습니다. 재시도를 멈추고 현재 진행 상황과 막힌 지점을 사용자에게 요약한 뒤 새 지시를 기다리세요.",
			name, repeat, errRepeat)), nil
	}
	if repeat >= chatLoopSoft {
		res = appendLoopNotice(res, fmt.Sprintf(
			"【플랫폼 루프 알림】이번 라운드에서 같은 파라미터로 %d번째 연속 %s 호출입니다. 결과는 바뀌지 않습니다. 이 호출 반복을 멈추고 파라미터, 방법, 도구를 바꾸거나 사용자에게 막힌 지점을 직접 설명하세요.",
			repeat, name))
	}
	if errRepeat >= chatLoopSoft {
		res = appendLoopNotice(res, fmt.Sprintf(
			"【플랫폼 루프 알림】%s이(가) 연속 %d회 같은 오류를 반환했습니다 — 이 경로는 막혔고 재시도는 무의미합니다. 다른 방법을 쓰거나 사용자에게 막힌 지점을 설명하세요.",
			name, errRepeat))
	}
	return res, err
}

func appendLoopNotice(res actool.Result, notice string) actool.Result {
	res.Content = append(res.Content, llm.TextBlock("\n\n"+notice))
	return res
}
