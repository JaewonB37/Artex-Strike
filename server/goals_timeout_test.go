package server

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 목표 분해는 자체 벽시계가 있어야 함: 작업에 timeout_seconds 미설정이면 execContextFor에
// deadline이 없어 상류 정지 때 작업이 영구히 created에 멈췄음(2026-10-30 Kali 실측).
// v0.12.75 장점(7묶음 A13): 총 창 8분, 단일 시도 2분 — 상류 지연 응답
// （#114 실측 MiMo 저녁 피크 latency 299998ms가 창 전체 소진)은 2분 안에 죽음 판정,
// 창이 충분히 남으면 한 번 더 시도해 「한 번 5분 대기」보다 평균 3분 빨리 실행 상태.
// 이 테스트는 상수 기준과 DeadlineExceeded의 상위 가시성을 검증(startTaskEngine의
// 폴백 판정이 errors.Is(DeadlineExceeded)에 의존).
func TestGoalsDecomposeTimeoutConstant(t *testing.T) {
	if goalsDecomposeTimeout != 8*time.Minute {
		t.Fatalf("goalsDecomposeTimeout=%v，应为 8 分钟总窗（含一次重试）",
			goalsDecomposeTimeout)
	}
	if goalsDecomposeAttemptTimeout != 2*time.Minute {
		t.Fatalf("goalsDecomposeAttemptTimeout=%v，应为 2 分钟单次尝试",
			goalsDecomposeAttemptTimeout)
	}
	if goalsDecomposeAttemptTimeout >= goalsDecomposeTimeout {
		t.Fatal("单次尝试必须小于总窗，否则重试永远没有机会触发")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Millisecond)
	defer cancel()
	deadline := time.Now().Add(100 * time.Millisecond)
	for errors.Is(ctx.Err(), context.Canceled) || ctx.Err() == nil {
		if time.Now().After(deadline) {
			t.Fatal("超时 ctx 应能被 errors.Is(DeadlineExceeded) 识别（100ms 内未触发）")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("ctx.Err()=%v，应为 DeadlineExceeded", ctx.Err())
	}
}
