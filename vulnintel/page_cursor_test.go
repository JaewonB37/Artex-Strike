package vulnintel

import (
	"testing"
	"time"
)

// 페이지 단위 커서: NVD 동기화 윈도는 한 라운드에 못 끝낼 만큼 클 수 있다. 커서를 「윈도」 단위로만 전진시키면
// 윈도 내부에서 실패했을 때 전체 윈도를 다시 돌아야 해, 커서가 같은 윈도에 영원히 갇혀 매 라운드 헛돈다.
//
// 실측(2026-10-21): NVD 120일 윈도는 14만 건(71페이지 × 약 17초 + 속도 제한 지연)에 달해
// 한 라운드 30분 MaxRuntime 안에 못 끝냈다. 커서가 2026-06-10에 멈춰
// 마지막 윈도가 반복 타임아웃되었고, 40만 건 목록이 14만 건에서 더는 채워지지 않았다.
func TestPageCursorRoundTrip(t *testing.T) {
	winStart := time.Date(2026, 6, 9, 0, 0, 0, 0, time.UTC)
	raw := formatPageCursor(winStart, 10000)
	gotWin, gotIdx, ok := parsePageCursor(raw)
	if !ok {
		t.Fatalf("round trip failed: %q", raw)
	}
	if !gotWin.Equal(winStart) {
		t.Errorf("window = %v, want %v", gotWin, winStart)
	}
	if gotIdx != 10000 {
		t.Errorf("index = %d, want 10000", gotIdx)
	}
}

func TestParsePageCursorRejectsGarbage(t *testing.T) {
	cases := []string{
		"",
		"no-separator",
		"not-a-time|100",
		"2026-06-09T00:00:00Z|notanumber",
		"2026-06-09T00:00:00Z|-5",
		"|100",
	}
	for _, raw := range cases {
		if _, _, ok := parsePageCursor(raw); ok {
			t.Errorf("must reject %q", raw)
		}
	}
}

// 페이지 단위 커서의 윈도 시작점은 실제 윈도와 정확히 일치해야 한다 —— 조금이라도 다르면 이전 윈도의
// 진행 상황을 다음 윈도에 덮어씌우게 된다(페이지 건너뜀 = 데이터 누락).
func TestPageCursorWindowMustMatchExactly(t *testing.T) {
	winStart := time.Date(2026, 6, 9, 0, 0, 0, 0, time.UTC)
	raw := formatPageCursor(winStart, 2000)
	gotWin, _, ok := parsePageCursor(raw)
	if !ok {
		t.Fatal("parse failed")
	}
	other := winStart.AddDate(0, 0, 120)
	if gotWin.Equal(other) {
		t.Fatal("different windows must not compare equal")
	}
	// 같은 시각의 서로 다른 표현(UTC vs 로컬 타임존)도 일치해야 한다.
	local := winStart.In(time.FixedZone("CST", 8*3600))
	rawLocal := formatPageCursor(local, 2000)
	gotLocal, _, ok := parsePageCursor(rawLocal)
	if !ok {
		t.Fatal("parse failed for local-zone cursor")
	}
	if !gotLocal.Equal(winStart) {
		t.Errorf("same instant in another zone must compare equal: %v vs %v", gotLocal, winStart)
	}
}
