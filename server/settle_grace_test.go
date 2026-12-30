package server

import (
	"testing"
	"time"
)

// 작업 수준 타임아웃의 마무리 윈도우는 **각** worker가 settlement를 마칠 만큼 충분해야 한다.
//
// 회귀 배경(2026-10-21 운영 실측): 작업 3의 worker 12개가 13:42:23 작업 타임아웃 시점에
// 동시에 돌고 있었는데, 13:43:53(90초 후)에 drain 타임아웃으로 강제 cancel되어 각 worker가
// 사실 1~3건만 겨우 기록하고 작성 중이던 성과가 그대로 사라졌다.
//
// worker는 **병렬로** 마무리하므로 윈도우에 worker 수를 곱할 필요는 없다; 하지만 각 worker의
// settlement에는 최소 1라운드의 LLM 호출(성과 기록 + 마무리 요약)이 필요하고, 추론형 모델
// (minimax-m3.1)은 한 라운드에 30~60초가 걸린다——90초는 「LLM 1라운드 + 약간의 여유」뿐이라
// 조금만 느려져도 잘린다.
//
// 300초는 「LLM 2라운드(기록 + 요약) + 여유」 기준이며, worker 12개가 병렬로 기록하기에 충분하다.
func TestSettleDrainGraceCoversOneSettlementRound(t *testing.T) {
	// settlement 1라운드의 최악 소요 시간: 성과 기록 1라운드 + 마무리 요약 1라운드, 라운드당 60초.
	const perSettlement = 120 * time.Second
	if settleDrainGrace < perSettlement {
		t.Errorf("settleDrainGrace = %v，至少要能跑完一轮完整 settlement（%v）",
			settleDrainGrace, perSettlement)
	}
	// 반대로 너무 길어도 안 된다: drain 윈도우는 작업 마무리의 총 시간 상한이므로 너무 길면 사용자가
	// 하염없이 기다리게 된다(작업이 만료됐는데 상태가 계속 안 바뀜). 10분이 상한이다.
	const maxGrace = 10 * time.Minute
	if settleDrainGrace > maxGrace {
		t.Errorf("settleDrainGrace = %v 过长，任务收尾不该等这么久（上限 %v）",
			settleDrainGrace, maxGrace)
	}
}
