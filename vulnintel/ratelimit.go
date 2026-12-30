package vulnintel

import (
	"context"
	"sync"
	"time"
)

// NVD 속도 제한 게이트: 주 동기화와 고속 차선이 같은 할당량을 **공유**.
//
// ## 필요한 이유
//
// NVD의 속도 제한은 클라이언트가 아닌 **출구 IP별**: 익명 약 5회/30s, key 있으면
// 약 50회/30s. 주 동기화와 고속 차선은 독립한 두 경로(다른 조회 차원, 다른
// 커서, 다른 goroutine)지만 **같은 NVD**를 침 — 각자 자기 박자로
// 페이지 간격을 계산하면 합쳐서 넘침.
//
// 실측(2026-10-22, 고속 차선 첫 실행): 주 동기화 90s 시작, 고속 차선 120s 시작으로
// 30초 차이 → 고속 차선 0페이지에서 바로 "nvd rate limited", 한 페이지도 못 당김.
//
// 시작 시각을 어긋나게 하면 완화일 뿐 근치가 아님(주 동기화 한 라운드 30분, 고속 차선 30분마다라
// 언젠가 다시 부딪힘). 해결해야 하는 것은 「두 경로의 할당량 공유」 자체.
//
// ## 메커니즘
//
// 프로세스 수준 토큰 버킷: PageDelay 밀리초마다 토큰 하나를 내보내고 요청 전에 하나 가져감.
// 버킷 속도는 API key에서 유도(key 있으면 50회/30s, 없으면 5회/30s).
//
// 두 경로가 같은 버킷 인스턴스를 써 자동으로 서로 양보 — 조정 로직이 필요 없음.

// rateLimiter는 단순한 토큰 버킷(고정 간격으로 내보냄).
type rateLimiter struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

// allow는 요청 하나를 내보낼 수 있을 때까지 블록.
func (l *rateLimiter) allow(ctx context.Context) error {
	l.mu.Lock()
	now := time.Now()
	if l.next.IsZero() || l.next.Before(now) {
		l.next = now
	}
	wait := l.next.Sub(now)
	l.next = l.next.Add(l.interval)
	l.mu.Unlock()
	if wait <= 0 {
		return nil
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// nvdLimiter는 프로세스 수준의 NVD 속도 제한 게이트.
//
// 속도는 **현재 유효한 API key**에서 유도: 주 동기화와 고속 차선이 요청마다 각자의
// client에서 같은 key(같은 설정)를 가져오며 key가 안 바뀌면 같은 게이트 인스턴스를 재사용 —
// 두 경로가 자연히 서로 양보. key가 바뀌면(익명으로 돌다가 UI에서 key를 설정한 경우 등)
// 새 key로 다시 만듦(프로세스 재시작 후 상태와 같음).
//
// 재생성은 간격만 교체: 옛 인스턴스에서 대기 중인 요청은 옛 타이머로 자연히 끝나고 안 끊김.
var (
	nvdLimiterMu   sync.Mutex
	nvdLimiterKey  string
	nvdLimiterInst *rateLimiter
)

// nvdLimiter returns the process-wide NVD rate limiter, rebuilding it when
// the configured API key changes.
func nvdLimiter(apiKey string) *rateLimiter {
	nvdLimiterMu.Lock()
	defer nvdLimiterMu.Unlock()
	if nvdLimiterInst == nil || nvdLimiterKey != apiKey {
		nvdLimiterKey = apiKey
		nvdLimiterInst = &rateLimiter{interval: PageDelayFor(apiKey)}
	}
	return nvdLimiterInst
}

// waitNvdSlot blocks until this request may proceed under the shared NVD
// rate limit.
//
// 이 대기는 **요청마다 직전**에 일어나므로 주 동기화와 고속 차선이 자연히 서로 양보.
func (c *NvdClient) waitNvdSlot(ctx context.Context) error {
	return nvdLimiter(c.APIKey).allow(ctx)
}
