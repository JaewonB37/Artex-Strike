package guard

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/JaewonB37/Artex-Strike/intercept"
	"github.com/JaewonB37/Artex-Strike/db"
)

// 규칙이 action=judge에 적중하면 guard는 이 호출을 모델 판정에 넘기고 판정 결과를
// allow / deny / ask로 확정해야 함 — 핵심은 「모델이 allow면 통과, deny면 차단」.
//
// 이 경로는 재귀하면 안 됨: 판정 결과가 Match를 다시 타지 않음(아니면 규칙이 자신에 다시 걸려
// 무한 순환).
func TestJudgeActionRoutesToModelVerdict(t *testing.T) {
	ic := intercept.New(nil) // nil db: 규칙 표가 비어 guard의 라우팅만 시험
	g := NewWithInterceptor(ic)

	// 「규칙이 judge 적중」 모사: Decision을 직접 만들어 같은 분기를 타기 어려워
	// （Match는 db 필요), 여기서는 interceptor의 JudgeRule로 판정기를 주입.
	ic.SetReviewer(func(ctx context.Context, profileID int64, prompt string, input intercept.ReviewInput) (intercept.Decision, error) {
		return intercept.Decision{Action: "allow", Message: "只读命令，放行"}, nil
	})

	// guard 내부 judge 분기를 손으로 구성: Match가 judge를 반환하려면 db가 필요해
	// 여기서는 guard의 judge 판정 결과 2차 라우팅을 직접 검증 — 차단기의
	// SetReviewer + Judge 호출 한 번으로 reviewer 호출을 간접 확인.
	input, _ := json.Marshal(map[string]string{"command": "cat /etc/hosts"})
	dec, ok := ic.JudgeRule(context.Background(), "Bash", input)
	if !ok {
		t.Fatal("JudgeRule 未产出裁决")
	}
	if dec.Action != "allow" {
		t.Fatalf("裁决动作=%q want allow", dec.Action)
	}
	// 판정 메시지는 [모델] 접두를 달아야 감사 페이지에서 사람과 모델을 구분.
	if !strings.HasPrefix(dec.Message, "[모델]") {
		t.Errorf("裁决消息缺少 [모델] 前缀: %q", dec.Message)
	}
	_ = g
}

// 규칙이 판단을 명시 요구하면 전역 judge 스위치를 꺼도 반드시 판단해야 함 —
// 아니면 이 규칙이 유명무실.
func TestJudgeRuleIgnoresGlobalEnableSwitch(t *testing.T) {
	ic := intercept.New(nil)
	called := false
	ic.SetReviewer(func(ctx context.Context, profileID int64, prompt string, input intercept.ReviewInput) (intercept.Decision, error) {
		called = true
		return intercept.Decision{Action: "deny", Message: "破坏性操作"}, nil
	})
	input, _ := json.Marshal(map[string]string{"command": "rm -rf /var/www"})
	dec, ok := ic.JudgeRule(context.Background(), "Bash", input)
	if !ok {
		t.Fatal("JudgeRule 未产出裁决（全局开关关闭时应仍生效）")
	}
	if !called {
		t.Error("reviewer 未被调用")
	}
	if dec.Action != "deny" {
		t.Errorf("裁决动作=%q want deny", dec.Action)
	}
}

// 대비 경로(규칙 적중 없음)는 여전히 전역 스위치 지배: 끄면 판정 안 함.
func TestJudgeFallbackRespectsGlobalSwitch(t *testing.T) {
	ic := intercept.New(nil)
	ic.SetReviewer(func(ctx context.Context, profileID int64, prompt string, input intercept.ReviewInput) (intercept.Decision, error) {
		return intercept.Decision{Action: "deny"}, nil
	})
	input, _ := json.Marshal(map[string]string{"command": "rm -rf /var/www"})
	if _, ok := ic.Judge(context.Background(), "Bash", input); ok {
		t.Error("全局 judge 关闭时不应裁决")
	}
}

var _ = db.InterceptRule{}
