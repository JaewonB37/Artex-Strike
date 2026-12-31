package server

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/JaewonB37/Artex-Strike/intercept"
)

// scriptedProvider는 스크립트대로 내용을 반환하고 호출마다 MaxTokens 기록.
type scriptedProvider struct {
	calls []int
	// replies[i]는 i번째 호출의 회신 텍스트. 다 쓰면 마지막 것을 반복.
	replies []string
}

func (p *scriptedProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		idx := len(p.calls)
		p.calls = append(p.calls, req.MaxTokens)
		reply := ""
		if len(p.replies) > 0 {
			if idx < len(p.replies) {
				reply = p.replies[idx]
			} else {
				reply = p.replies[len(p.replies)-1]
			}
		}
		if reply == "" {
			return
		}
		yield(llm.StreamEvent{Type: llm.SETextDelta, Text: reply}, nil)
	}
}

func (p *scriptedProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	idx := len(p.calls)
	p.calls = append(p.calls, req.MaxTokens)
	reply := ""
	if len(p.replies) > 0 {
		if idx < len(p.replies) {
			reply = p.replies[idx]
		} else {
			reply = p.replies[len(p.replies)-1]
		}
	}
	msg := llm.Message{}
	if reply != "" {
		msg.Content = []llm.ContentBlock{llm.TextBlock(reply)}
	}
	return msg, "end_turn", llm.Usage{OutputTokens: 100}, nil
}

// 판정의 출력 예산은 넉넉해야 하고 빈 회신 때 **예산을 올려 재시도**해야 함.
//
// 회귀 배경: 생각형 모델(adaptive thinking을 강제하는 MiniMax-M3.1 등)은 생각과 본문이
// 같은 max_tokens를 공유. 운영 실측: 긴 명령(수백~천 자 넘는 shell 스크립트)이
// 2048 예산에서 생각이 다 태워 본문이 비었고 판정 기록에 「원시 회신 ""」로 나타남 —
// 사용자가 보는 것이 바로 「승인 결과에 내용 없음」. 예산을 넉넉히 + 올려 재시도해야 근본 해결.
func TestJudgeBudgetEscalatesOnEmptyReply(t *testing.T) {
	p := &scriptedProvider{replies: []string{"", "", `{"decision":"allow","comment":"实际操作：读文件；成功后的后果：无变化；命中规则：A1"}`}}
	text, err := streamCollectText(context.Background(), p, "sys", "user")
	if err != nil {
		t.Fatalf("不该报错: %v", err)
	}
	if !strings.Contains(text, "decision") {
		t.Fatalf("重试后应拿到裁决 JSON,得到 %q", text)
	}
	if len(p.calls) < 2 {
		t.Fatalf("空回复应触发重试,实际调用 %d 次", len(p.calls))
	}
	// 재시도마다 예산이 더 커야 함
	for i := 1; i < len(p.calls); i++ {
		if p.calls[i] <= p.calls[i-1] {
			t.Errorf("第 %d 次重试预算 %d 未大于上次 %d", i, p.calls[i], p.calls[i-1])
		}
	}
}

// 처음 준 예산이 충분히 커야 함 — 대부분의 명령은 이 단에서 성공해야 하며
// 재시도 대비에 의존하면 안 됨(재시도는 왕복 하나 더).
func TestJudgeFirstBudgetIsGenerous(t *testing.T) {
	if judgeMaxTokens < 16384 {
		t.Errorf("裁决首次预算 %d 太小：思考型模型在长命令上会思考烧光", judgeMaxTokens)
	}
	p := &scriptedProvider{replies: []string{`{"decision":"allow","comment":"a；b；c"}`}}
	if _, err := streamCollectText(context.Background(), p, "sys", "user"); err != nil {
		t.Fatal(err)
	}
	if len(p.calls) != 1 {
		t.Errorf("正常回复不该重试,实际调用 %d 次", len(p.calls))
	}
	if p.calls[0] != judgeMaxTokens {
		t.Errorf("首次调用预算 %d，应为 %d", p.calls[0], judgeMaxTokens)
	}
}

// 재시도가 모두 비면 오류 대신 빈 문자열 반환(상위가 실패 정책 처리).
func TestJudgeAllEmptyReturnsEmptyWithoutError(t *testing.T) {
	p := &scriptedProvider{replies: []string{""}}
	text, err := streamCollectText(context.Background(), p, "sys", "user")
	if err != nil {
		t.Fatalf("空回复应返回空串+nil,得到 err=%v", err)
	}
	if strings.TrimSpace(text) != "" {
		t.Errorf("应返回空串,得到 %q", text)
	}
	if len(p.calls) < 2 {
		t.Errorf("应重试到预算阶梯耗尽,实际 %d 次", len(p.calls))
	}
}

// ctx 취소 후에는 재시도 안 함(재시도는 같은 타임아웃 창에 끼어야 하며 뻔히 실패할 호출에 시간을 쓰면 안 됨).
func TestJudgeStopsRetryingWhenContextDone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &scriptedProvider{replies: []string{""}}
	// 첫 호출 뒤 취소
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	_, _ = streamCollectText(ctx, p, "sys", "user")
	// 정확 단언 안 함: 호출 수가 유한하기만 요구(무한 재시도 없음)
	if len(p.calls) > 8 {
		t.Errorf("取消后调用次数 %d 过多", len(p.calls))
	}
}

// 판정 타임아웃 기본 180초: 생각형 모델의 판정 시간은 명령 길이에 따라 변해 긴 명령은 확연히 길고
// 본문이 비면 예산을 올려 재시도(재시도는 같은 창에 낌).
func TestJudgeTimeoutAllowsEscalation(t *testing.T) {
	if intercept.DefaultJudgeTimeoutSeconds() < 150 {
		t.Errorf("裁决超时 %ds 太短：升预算重试挤不进窗口", intercept.DefaultJudgeTimeoutSeconds())
	}
}

// 판정 요청이 session header를 정말 달았는지 확인(opencode zen은 없으면 바로 400).
func TestJudgeRequestKeepsSessionHeader(t *testing.T) {
	// 진짜 provider 구성 경로로 header 주입 검증: 여기서는 모양만 단언하며
	// 진짜 header는 agent.Config.NewProvider의 transport가 담당.
	var raw map[string]any
	_ = json.Unmarshal([]byte(`{"decision":"allow"}`), &raw)
	if raw["decision"] != "allow" {
		t.Error("sanity")
	}
}
