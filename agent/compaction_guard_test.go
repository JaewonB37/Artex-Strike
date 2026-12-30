package agent

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 전역 세마포어: 동시 acquire가 용량을 안 넘음. release 후 재사용 가능.
func TestCompactionGuardSemaphoreCapsConcurrency(t *testing.T) {
	g := newCompactionGuard(3)
	ctx := context.Background()
	var cur, peak int32
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := g.acquire(ctx); err != nil {
				t.Error(err)
				return
			}
			defer g.release()
			n := atomic.AddInt32(&cur, 1)
			mu.Lock()
			if n > peak {
				peak = n
			}
			mu.Unlock()
			time.Sleep(5 * time.Millisecond)
			atomic.AddInt32(&cur, -1)
		}()
	}
	wg.Wait()
	if peak > 3 {
		t.Fatalf("peak concurrency=%d, want <=3", peak)
	}
	if peak < 2 {
		t.Fatalf("peak=%d, 并发根本没发生（信号量或统计有 bug）", peak)
	}
}

// ctx 취소 때 acquire는 오류 반환(호출 측은 블록 전체 실패로 처리).
func TestCompactionGuardAcquireCanceled(t *testing.T) {
	g := newCompactionGuard(1)
	ctx, cancel := context.WithCancel(context.Background())
	if err := g.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	defer g.release()
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	if err := g.acquire(ctx); err == nil {
		t.Fatal("canceled acquire should error")
		g.release()
	}
}

// 블록 수준 실패 예산: 연속 3번 실패하면 건너뛰기 기간 진입. 성공하면 0. 만료 후 복구.
func TestCompactionGuardBlockFailBudget(t *testing.T) {
	g := newCompactionGuard(2)
	sig := "test-block-sig-1"
	for i := 1; i <= 2; i++ {
		if ok, _ := g.blockAllowed(sig); !ok {
			t.Fatalf("第 %d 次失败前不应跳过", i)
		}
		g.noteBlockResult(sig, false)
	}
	if ok, _ := g.blockAllowed(sig); !ok {
		t.Fatal("2 次失败仍在预算内")
	}
	g.noteBlockResult(sig, false) // 3번째 → 건너뜀
	if ok, rem := g.blockAllowed(sig); ok || rem <= 0 {
		t.Fatalf("3 连败后应跳过: ok=%v rem=%v", ok, rem)
	}
	// 건너뛰기 기간이 지나면 복구(실제 타이머 없이 skipUntil을 직접 당김).
	g.mu.Lock()
	g.blockSkipUntil[sig] = time.Now().Add(-time.Second)
	g.mu.Unlock()
	if ok, _ := g.blockAllowed(sig); !ok {
		t.Fatal("跳过期过后应恢复")
	}
	// 성공하면 카운트 0.
	g.noteBlockResult(sig, false)
	g.noteBlockResult(sig, false)
	g.noteBlockResult(sig, true)
	if ok, _ := g.blockAllowed(sig); !ok {
		t.Fatal("成功后应清零失败计数")
	}
}

// 건강 강등: 샘플 ≥10이고 실패율 ≥60% → 전역 일시 중지. 중지 중 attemptAllowed=false.
func TestCompactionGuardHealthPause(t *testing.T) {
	g := newCompactionGuard(2)
	if ok, _, _ := g.attemptAllowed(); !ok {
		t.Fatal("初始应允许")
	}
	// 7패 3승 = 실패율 70%, 샘플 10 → 발동.
	for i := 0; i < 7; i++ {
		g.noteAttempt(false)
	}
	for i := 0; i < 3; i++ {
		g.noteAttempt(true)
	}
	ok, wait, reason := g.attemptAllowed()
	if ok {
		t.Fatal("高失败率后应暂停")
	}
	if wait <= 0 || wait > compactionHealthPause || reason == "" {
		t.Fatalf("wait=%v reason=%q", wait, reason)
	}
	// 중지가 끝나면 복구.
	g.mu.Lock()
	g.pauseUntil = time.Now().Add(-time.Second)
	g.mu.Unlock()
	if ok, _, _ := g.attemptAllowed(); !ok {
		t.Fatal("暂停结束后应恢复")
	}
	// 복구 후 샘플이 비워져 성공 몇 건이 다시 중지를 발동하지 않아야 함.
	for i := 0; i < 5; i++ {
		g.noteAttempt(true)
	}
	g.noteAttempt(false)
	if ok, _, _ := g.attemptAllowed(); !ok {
		t.Fatal("恢复期少量失败不应再次触发暂停（样本已清）")
	}
}

// 낮은 실패율(<60%)은 중지를 발동 안 함.
func TestCompactionGuardHealthNoPauseBelowThreshold(t *testing.T) {
	g := newCompactionGuard(2)
	for i := 0; i < 5; i++ {
		g.noteAttempt(false)
	}
	for i := 0; i < 6; i++ {
		g.noteAttempt(true)
	}
	if ok, _, _ := g.attemptAllowed(); !ok {
		t.Fatal("45% 失败率不应触发暂停")
	}
}

// 동시성 조정: 확장은 즉시 적용. 축소는 실행 중 호출을 막지 않고 대기자가 옛 channel에 버려지지 않음.
func TestCompactionGuardResizeConcurrency(t *testing.T) {
	g := newCompactionGuard(2)
	ctx := context.Background()
	if err := g.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	g.resize(1)
	// 1로 축소: 이미 1개가 실행 중이면 새 acquire는 교착하지 않고 대기해야 함.
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- g.acquire(waitCtx) }()
	select {
	case err := <-done:
		t.Fatalf("缩容后在跑调用未释放就获得槽位: %v", err)
	case <-time.After(80 * time.Millisecond):
	}
	g.release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("释放后等待者获取失败: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("释放后等待者未被唤醒")
	}
	g.resize(4)
	// 확장 후 최대 4개 동시 허용.
	for i := 0; i < 3; i++ {
		if err := g.acquire(ctx); err != nil {
			t.Fatal(err)
		}
	}
	extraCtx, extraCancel := context.WithCancel(ctx)
	defer extraCancel()
	go func() {
		time.Sleep(80 * time.Millisecond)
		extraCancel()
	}()
	if err := g.acquire(extraCtx); err == nil {
		t.Fatal("超过新容量的 acquire 应等待直到 ctx 取消")
	}
	g.release()
	g.release()
	g.release()
	g.release()
}
