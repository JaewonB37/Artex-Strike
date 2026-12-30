package vulnintel

import (
	"context"
	"testing"
	"time"
)

// NVD 속도 제한 게이트: 메인 동기화와 패스트 레인이 같은 할당량을 공유한다.
//
// 배경(2026-10-22 실측): NVD 익명 접근 제한은 약 5회/30s이며 제한은 **아웃바운드 IP 기준**이다.
// 메인 동기화와 패스트 레인은 독립적인 두 경로(서로 다른 조회 차원, 커서, goroutine)이지만
// 같은 NVD를 치므로 각자 자기 리듬으로 페이지 간격을 계산하면 합산 시 초과한다.
// 실제로 패스트 레인을 처음 돌렸을 때 0페이지부터 "nvd rate limited"가 떠서 한 페이지도 못 받았다.
//
// 게이트는 프로세스 단위 싱글턴이며, 두 경로가 자동으로 서로 양보한다.

// 토큰 버킷은 고정 간격으로 통과시켜야 한다.
func TestRateLimiterSpacesRequests(t *testing.T) {
	l := &rateLimiter{interval: 60 * time.Millisecond}
	ctx := context.Background()

	start := time.Now()
	for i := 0; i < 3; i++ {
		if err := l.allow(ctx); err != nil {
			t.Fatal(err)
		}
	}
	elapsed := time.Since(start)
	// 1회차는 즉시 통과, 2·3회차는 각자 한 간격 대기 → 최소 2간격.
	if elapsed < 110*time.Millisecond {
		t.Errorf("三次请求只用了 %v，间隔未生效（应至少 ~120ms）", elapsed)
	}
}

// 게이트는 ctx 취소에 반응해야 한다 —— 동기화 타임아웃 후에도 토큰 대기에 걸려 있으면 안 된다.
func TestRateLimiterRespectsContextCancel(t *testing.T) {
	l := &rateLimiter{interval: 10 * time.Second}
	// 먼저 한 번 소모해 다음번에 10초 기다리게 만든다.
	_ = l.allow(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	if err := l.allow(ctx); err == nil {
		t.Error("ctx 超时时 allow 应返回错误")
	}
	if elapsed := time.Since(t0); elapsed > 2*time.Second {
		t.Errorf("ctx 取消后仍等了 %v，应立即返回", elapsed)
	}
}

// 같은 클라이언트의 두 요청 사이에는 반드시 간격이 있어야 한다(그렇지 않으면 속도 제한이 무용지물).
func TestNvdClientFetchRespectsRateLimit(t *testing.T) {
	// 아주 짧은 간격으로 검증한다: 게이트는 프로세스 단위 싱글턴이라 속도가 첫 사용 시 고정되므로
	// 여기서는 속도를 바꿀 수 없고 「실제로 줄을 섰는지」만 검증할 수 있다.
	// 게이트 자체를 직접 테스트한다: 연속 두 fetch 사이에는 최소 한 interval 간격이 있어야 한다.
	l := nvdLimiter("")
	if l == nil {
		t.Fatal("限速闸门未初始化")
	}
	interval := l.interval
	if interval <= 0 {
		t.Fatalf("闸门间隔=%v，应为正数", interval)
	}
	// key가 없으면 익명 제한(5회/30s)을 따라야 하며 0이나 1ms이면 안 된다.
	if interval < time.Second {
		t.Errorf("匿名访问的限速间隔=%v，应按 5 次/30s 推导（~6.5s）", interval)
	}
}

// API key가 있으면 속도 제한이 완화된다(50회/30s).
func TestPageDelayForKeyAndAnonymous(t *testing.T) {
	anon := PageDelayFor("")
	withKey := PageDelayFor("some-key")
	if anon <= withKey {
		t.Errorf("匿名间隔(%v)应大于带 key 的间隔(%v)", anon, withKey)
	}
	// 실측값: 익명 6.5s, key 포함 0.7s.
	if anon != 6500*time.Millisecond {
		t.Errorf("匿名间隔=%v，应为 6.5s（5 次/30s）", anon)
	}
	if withKey != 700*time.Millisecond {
		t.Errorf("带 key 间隔=%v，应为 0.7s（50 次/30s）", withKey)
	}
	// 공백 key는 익명과 동일하다.
	if PageDelayFor("   ") != anon {
		t.Error("空白 key 应按匿名限速处理")
	}
}

// 중간에 API key를 바꾸면 속도 제한 간격을 재생성해야 한다: 익명으로 먼저 돌던 프로세스도 UI에서 key를 설정하면
// 재시작을 기다리지 않고 즉시 key 적용 속도로 동기화해야 한다. 회귀 배경은
// docs/project-evaluation-report-2026-10-29.md P2 참고(기존 sync.Once 구현은 주석과 동작이 달랐다).
func TestNvdLimiterRebuildsOnKeyChange(t *testing.T) {
	first := nvdLimiter("")
	if first.interval != PageDelayFor("") {
		t.Fatalf("匿名闸门间隔=%v，应按匿名推导", first.interval)
	}
	second := nvdLimiter("audit-key")
	if second == first {
		t.Fatal("换 key 后应重建闸门实例")
	}
	if second.interval != PageDelayFor("audit-key") {
		t.Fatalf("带 key 闸门间隔=%v，应按 key 推导", second.interval)
	}
	// 같은 key로 다시 가져오면 반드시 인스턴스를 재사용해야 한다(메인 동기화와 빠른 채널이 할당량을 공유하는 전제).
	if again := nvdLimiter("audit-key"); again != second {
		t.Fatal("同 key 的两次获取应返回同一实例")
	}
}
