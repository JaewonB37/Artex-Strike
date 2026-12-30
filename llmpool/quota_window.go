package llmpool

import (
	"regexp"
	"strconv"
	"time"
)

// 요금제 사용량 창(v0.12.71): 구독형 게이트웨이의 5시간 / 주 / 월 사용량 상한은 429(전송 계층이
// 402로 정규화) 본문에 재설정 시각을 준다. 예:
//
//	OpenCode Go usage limit reached (5-hour, resets in 3h 12m).
//	You've reached your weekly usage limit for your plan. Your limit resets at 2025-12-25T13:32:45.000Z.
//
// 창이 회복되기 전의 탐침은 매번 반드시 실패하는 요청이므로, 1/5/30분 단계마다 다시 부딪치지 않고
// 차단을 재설정 시각까지 유지한다.
const (
	// quotaResetMargin은 차단 창이 재설정 시각보다 더 두는 여유(시계 편차, 게이트웨이 반올림).
	quotaResetMargin = time.Minute
	// quotaWindowMin: 재설정 시각이 최소 이만큼 멀어야 이번 실패를 「창 할당량」으로 보고 소프트 임계값을
	// 건너뛰어 즉시 차단한다. 일반 속도 제한도 「resets in 20s」 같은 안내를 주며 그것은 여전히 일시 실패다.
	quotaWindowMin = 5 * time.Minute
	// quotaResetMax: 이를 넘는 재설정 시각은 믿을 수 없어(해석 오류나 단위 이상) 모르는 것으로 처리.
	quotaResetMax = 32 * 24 * time.Hour
)

var (
	// resetInRe는 "resets in 3h 12m" / "resets in 4d 8h" / "resets in 30m" /
	// "resets in 2m 30s"를 매칭하며 풀어 쓴 "3 hours 12 minutes"도 받는다.
	resetInRe = regexp.MustCompile(`(?i)resets?\s+in\s+(?:(\d+)\s*d(?:ay)?s?\s*)?(?:(\d+)\s*h(?:our|r)?s?\s*)?(?:(\d+)\s*m(?:in(?:ute)?)?s?\s*)?(?:(\d+)\s*s(?:ec(?:ond)?)?s?\b)?`)
	// resetAtRe는 "resets at <ISO-8601 시각>"을 매칭.
	resetAtRe = regexp.MustCompile(`(?i)resets?\s+at\s+(\d{4}-\d{2}-\d{2}T[0-9:.]+(?:Z|[+-]\d{2}:?\d{2}))`)
)

// QuotaResetAt은 오류 본문에서 할당량 재설정 시각을 해석한다(절대 시각. now 기준으로 「얼마 후」를
// 환산). 해석 못 하거나 이미 지났거나 믿기 어려울 만큼 길면 영값.
func QuotaResetAt(msg string, now time.Time) time.Time {
	if m := resetAtRe.FindStringSubmatch(msg); m != nil {
		if ts, err := time.Parse(time.RFC3339, m[1]); err == nil && ts.Sub(now) > 0 && ts.Sub(now) <= quotaResetMax {
			return ts
		}
		return time.Time{}
	}
	m := resetInRe.FindStringSubmatch(msg)
	if m == nil {
		return time.Time{}
	}
	d := time.Duration(0)
	for i, unit := range []time.Duration{24 * time.Hour, time.Hour, time.Minute, time.Second} {
		if m[i+1] == "" {
			continue
		}
		n, _ := strconv.Atoi(m[i+1])
		d += time.Duration(n) * unit
	}
	if d <= 0 || d > quotaResetMax {
		return time.Time{}
	}
	return now.Add(d)
}

// isPlanUsageWindow는 이번 실패에 「최소 quotaWindowMin 뒤에야 재설정」 안내가 있는지 알려준다:
// 창 할당량이므로 소프트 임계값을 기다릴 필요가 없다.
func isPlanUsageWindow(err error, now time.Time) bool {
	if err == nil {
		return false
	}
	return QuotaResetAt(err.Error(), now).Sub(now) >= quotaWindowMin
}
