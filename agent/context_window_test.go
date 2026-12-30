package agent

import "testing"

// 컨텍스트 창을 설정 안 하면 200K가 아닌 1M으로 계산해야 함.
//
// 회귀 배경: 이 플랫폼에서 흔히 쓰는 minimax-m3.1-flash-free의 원래 컨텍스트는 1M(모델 자체 보고
// 1000000)인데 profile의 context_window_k가 비면 코드가 200K(Claude 기본)로
// 압축 문턱을 계산. 그래서 상한에 한참 못 미쳐 압축이 발동 — 압축 자체에 LLM 호출이 추가로 들고
// （32768 출력 예산까지） 예산을 헛먹고 흐름을 늦춤.
//
// 문턱 수학은 1M에서 안전: effectiveWindow = 1M − 20K = 980K, buffer 50K,
// 자동 압축 문턱 930K(norma의 buffer 단계는 >= 800000 단계를 지원).
func TestDefaultContextWindowIs1Million(t *testing.T) {
	if defaultWindowK != 1000 {
		t.Errorf("默认上下文窗口 %dK，应为 1000K(1M)", defaultWindowK)
	}
	c := Config{}
	got := c.CompactionWindow()
	if got != 1_000_000 {
		t.Errorf("未设置时 CompactionWindow=%d，应为 1000000", got)
	}
}

// 명시 설정 값이 우선이며 [32K, 1M] 사이로 조임.
func TestCompactionWindowClamps(t *testing.T) {
	if got := (Config{ContextWindowK: 500}).CompactionWindow(); got != 500_000 {
		t.Errorf("显式 500K 应生效,得到 %d", got)
	}
	if got := (Config{ContextWindowK: 5}).CompactionWindow(); got != 32_000 {
		t.Errorf("低于下限应夹到 32K,得到 %d", got)
	}
	if got := (Config{ContextWindowK: 5000}).CompactionWindow(); got != 1_000_000 {
		t.Errorf("高于上限应夹到 1M,得到 %d", got)
	}
}
