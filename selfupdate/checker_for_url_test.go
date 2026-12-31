package selfupdate

import (
	"context"
	"testing"
)

// issue #161: 탐지 정렬 때 미러 요청은 mirrorChecker를 달아(미러 host 통과 + 내장 GitHub
// 원 주소는 화이트리스트 통과), 다운로드가 여전히 기본 GitHub 전용 검증이면 정상 미러가 요청 전에
// 오거부(「비GitHub 도메인 거부: gh-proxy.com」)돼 탐지와 다운로드가 모순.
// checkerForURL이 양쪽 기준을 통일: 공식은 직통, 미러 경유 통과(내장 주소는 화이트리스트 필수),
// 내장 없는 비화이트리스트 주소는 계속 거부(경유 SSRF 방지 의미 불변).
func TestCheckerForURLMirrorPassThrough(t *testing.T) {
	mirror := "https://gh-proxy.com/https://github.com/JaewonB37/Artex-Strike/releases/download/v0.4.139/artex-strike-0.4.139-linux-amd64.zip"

	// 공식 화이트리스트 주소: 직통(ctx에 추가 검증기 없어도 통과).
	ctx, err := checkerForURL(context.Background(), "https://github.com/JaewonB37/Artex-Strike/releases/download/v0.4.139/artex-strike-0.4.139-linux-amd64.zip")
	if err != nil {
		t.Fatalf("official url must pass: %v", err)
	}
	if err := checkURLCtx(ctx, mustURL(t, "https://objects.githubusercontent.com/x")); err != nil {
		t.Fatalf("official object store must pass: %v", err)
	}

	// 미러 경유 주소: 기본 검증은 반드시 거부(issue #161 원 오류 재현), mirrorChecker를
	// 달면 통과.
	defCtx := context.Background()
	if err := checkURLCtx(defCtx, mustURL(t, mirror)); err == nil {
		t.Fatalf("mirror host must fail under default check (the reported bug)")
	}
	mCtx, err := checkerForURL(context.Background(), mirror)
	if err != nil {
		t.Fatalf("mirror url should get a mirror checker: %v", err)
	}
	if err := checkURLCtx(mCtx, mustURL(t, mirror)); err != nil {
		t.Fatalf("mirror url must pass with its checker: %v", err)
	}

	// 미러 host지만 내장 GitHub 주소 없음(임의 호스트로 경유): 계속 거부.
	evil := "https://gh-proxy.com/https://evil.example/payload.zip"
	if _, err := checkerForURL(context.Background(), evil); err == nil {
		t.Fatalf("borrowed non-github target must stay rejected")
	}

	// 비화이트리스트 host이며 미러 형태도 아님: 계속 거부.
	if _, err := checkerForURL(context.Background(), "https://downloads.example/artex_strike.zip"); err == nil {
		t.Fatalf("plain non-allowlisted host must stay rejected")
	}
}
