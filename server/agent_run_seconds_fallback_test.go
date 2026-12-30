package server

import (
	"testing"
)

// agentRunSeconds가 DB/행을 못 읽을 때의 대비 값은 1200(= 씨앗 기본)이어야 하며
// 3600이면 안 됨.
//
// 회귀 배경(2026-10-21): 대비 값이 3600이었음. DB 읽기 실패 때 모든 agent의 단일
// run 예산이 함께 1시간으로 늘어남 — 3600s 실측 결과가 바로 「의도 4개가 1시간을 채워
// 4.1시간 머신 시간에 사실 산출 0」. 대비 값의 역할은 「DB 문제 때 일을 더
// 나쁘게 하지 않음」이라 씨앗 기본을 따라야지 「누가 한 번 바꾼 값」을 따르면 안 됨.
func TestAgentRunSecondsFallbackMatchesSeedDefault(t *testing.T) {
	// DB 없는 Server: 설정을 전혀 못 읽음 → 대비로.
	s := &Server{}
	got := s.agentRunSeconds("worker")
	if got != 1200 {
		t.Errorf("agentRunSeconds 兜底 = %d, want 1200（必须与种子默认一致）", got)
	}
	// 대비 값이 「무제한」이어도 안 됨 — 예산을 통째로 끄는 것.
	if got == 0 {
		t.Error("兜底值不能是 0（不限时）")
	}
}
