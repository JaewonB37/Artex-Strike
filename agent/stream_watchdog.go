package agent

import (
	"context"
	"iter"
	"sync"
	"time"

	"github.com/Autumn-27/norma/llm"
)

// 스트림 유휴 워치독(v0.4.96, 내부 버전 v0.9.50 대응): LLM 게이트웨이는 가끔 「연결은 살아 있는데 더 이상
// 바이트를 보내지 않는」 스트림 끊김을 일으킨다. SDK의 읽기 루프는 순수 블로킹이고, Artex Strike 측의 기존 동일 provider 재시도는 「출력 미제출」일
// 때만 작동하므로, 멈춘 스트림은 작업이 시간 초과될 때까지 계속 매달린다. 데코레이터가 산출 간격을 감시해
// idle을 넘도록 이벤트가 없으면 → 파생 context를 cancel해 하위 스트림을 끊음 → 오류가 재시도 가능한 일시적 장애로 올라가
// task_llm의 재시도 계층이 맡는다(norma fork 변경 없음).
//
// Complete는 장식할 필요가 없다. 전체 시간 초과와 동기 반환이 있어 「매달린 채 바이트를 주지 않는」 구간이 없다.

const defaultStreamIdleTimeout = 180 * time.Second

// WithStreamIdleWatchdog는 provider의 Stream 경로를 유휴 워치독으로 한 겹 감싼다.
// idle<=0이면 기본 180s를 쓴다. provider 구성 체인의 안쪽(Retry 아래)에 장식하며, 스트림 끊김 오류는
// 재시도 계층이 일시적 장애로 재실행한다.
func WithStreamIdleWatchdog(prov llm.Provider, idle time.Duration) llm.Provider {
	if idle <= 0 {
		idle = defaultStreamIdleTimeout
	}
	return &idleWatchdogProvider{inner: prov, idle: idle}
}

type idleWatchdogProvider struct {
	inner llm.Provider
	idle  time.Duration
}

func (w *idleWatchdogProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		// 워치독 ctx: cancel 후 하위 스트림 읽기는 즉시 오류를 내고 종료한다.
		wctx, wcancel := context.WithCancel(ctx)
		defer wcancel()

		var last activityStamp
		last.store(time.Now())
		done := make(chan struct{})
		var closeOnce sync.Once
		defer closeOnce.Do(func() { close(done) })

		go func() {
			ticker := time.NewTicker(w.idle / 4)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-wctx.Done():
					return
				case <-ticker.C:
					if time.Since(last.load()) >= w.idle {
						wcancel() // 하위 스트림 연결 끊기 → inner가 시간 초과 오류 반환
						return
					}
				}
			}
		}()

		inner := w.inner.Stream(wctx, req)
		for ev, err := range inner {
			last.store(time.Now())
			if !yield(ev, err) {
				return
			}
			if err != nil {
				return
			}
		}
	}
}

func (w *idleWatchdogProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return w.inner.Complete(ctx, req)
}

// activityStamp는 동시성에 안전한 최근 활동 타임스탬프다(watchdog goroutine과 스트림 소비 측이 각각 한쪽을 보유).
type activityStamp struct {
	mu sync.Mutex
	t  time.Time
}

func (a *activityStamp) store(t time.Time) {
	a.mu.Lock()
	a.t = t
	a.mu.Unlock()
}

func (a *activityStamp) load() time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.t
}
