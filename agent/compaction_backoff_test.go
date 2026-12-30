package agent

import (
	"testing"
	"time"
)

// 연속 실패하는 압축은 반드시 백오프해야 함. 아니면 「분마다 5분짜리를 태우는」 무의미한 루프가 됨.
//
// 배경: 실패한 압축 하나가 LLM 시간 수백 초를 태우는데(실측 사고형 모델은 긴 입력에서
// 300초 넘게 생각하다 포기) 기본 냉각은 60초뿐. 압축 실패는 주 흐름을 막지 않음
// （digest가 없으면 planner가 원본 노드를 직접 봄）이라 백오프는 자원 절약일 뿐.
func TestCompactionBackoffOnRepeatedFailure(t *testing.T) {
	c := NewCompactor(&fakeProvider{}, "m")
	base := c.cooldown

	if got := c.cooldownFor(1); got != base {
		t.Fatalf("初始冷却应为 %v,得到 %v", base, got)
	}

	// 연속 실패: 냉각이 지수적으로 증가
	want := []time.Duration{base * 2, base * 4, base * 8}
	for i, w := range want {
		c.recordResult(1, false)
		if got := c.cooldownFor(1); got != w {
			t.Errorf("第 %d 次失败后冷却应为 %v,得到 %v", i+1, w, got)
		}
	}

	// 한 번 성공하면 0으로
	c.recordResult(1, true)
	if got := c.cooldownFor(1); got != base {
		t.Errorf("成功后冷却应回到 %v,得到 %v", base, got)
	}
}

// 백오프에는 상한(30분)이 있어 무한히 안 늘어남.
func TestCompactionBackoffIsCapped(t *testing.T) {
	c := NewCompactor(&fakeProvider{}, "m")
	for i := 0; i < 20; i++ {
		c.recordResult(7, false)
	}
	if got := c.cooldownFor(7); got > 30*time.Minute {
		t.Errorf("退避应封顶 30 分钟,得到 %v", got)
	}
}

// 서로 다른 탐색은 영향 없음.
func TestCompactionBackoffIsPerExploration(t *testing.T) {
	c := NewCompactor(&fakeProvider{}, "m")
	base := c.cooldown
	c.recordResult(1, false)
	c.recordResult(1, false)
	if got := c.cooldownFor(2); got != base {
		t.Errorf("探索 2 的冷却不应受探索 1 影响,得到 %v", got)
	}
}
