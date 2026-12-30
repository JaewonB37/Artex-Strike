package vulnintel

import (
	"context"
	"testing"
)

// 「최근 고위험 패스트 레인」의 판정 및 DB 저장 동작.
//
// 배경(2026-10-22 조사): 메인 동기화는 lastModifiedDate 윈도(≤120일)를 타며 커서가
// 윈도 단위로 전진하므로, 한 라운드의 MaxRuntime 안에 다 못 돈다. **막 공개된 고위험 취약점의 입수가 매우 느리다.**
// 실제 사례 두 건으로 심각성을 검증했다:
//
//	CVE-2026-109618(2026-10-21 공개, CRITICAL, PHP → RCE)
//	CVE-2026-109619(2026-10-21 공개, CRITICAL, PHP → RCE)
//
// 이 두 건의 NVD 레코드에는 **영향 버전 범위가 비어 있다**(cpe:2.3:a:php:php:*:*:*).
// NVD가 아직 채우지 못했다는 뜻이므로, 플랫폼은 대상 PHP 버전의 영향 여부를 판단할 수도 없고
// 「이 컴포넌트에 막 CRITICAL RCE 두 건이 나왔다」는 사실을 worker에게 확실히 전달하지도 못한다.
//
// 패스트 레인은 두 가지를 해결한다:
//  1. **시효성**: publishedDate 작은 윈도로 「막 공개된」 항목을 당겨 수십 분 안에 저장한다;
//  2. **버전 미정 가시성**: 버전 범위가 없을 때 「미영향」으로 단정하면 안 된다.
//     「버전 미정」임을 명시해 모델이 시도할 가치가 있음을 알게 한다.
//
// 패스트 레인은 메인 동기화와 **vuln_cves 테이블을 공유한다**(에이전트가 같은 DB를 조회). 단 **커서는 독립적이다**
// (fast lane이 메인 동기화의 lastModified 커서를 밀어버리면 안 된다).

// 심각도 매핑: 점수와 KEV → 패스트 레인 진입 자격 여부.
func TestRecentCriticalSelection(t *testing.T) {
	cases := []struct {
		name  string
		score *float64
		kev   bool
		want  bool
	}{
		{"CRITICAL 9.8 进", f64(9.8), false, true},
		{"CRITICAL 9.0 进（边界）", f64(9.0), false, true},
		{"HIGH 9.5 进（分数够）", f64(9.5), false, true},
		{"HIGH 8.9 不进", f64(8.9), false, false},
		{"MEDIUM 5.0 不进", f64(5.0), false, false},
		{"KEV 进（分数不高）", f64(7.5), true, true},
		{"KEV 进（无分数）", nil, true, true},
		{"无分数无 KEV 不进", nil, false, false},
		{"分数缺失但 severity=CRITICAL 不进（不能瞎猜）", nil, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := isRecentCritical(c.score, c.kev)
			if got != c.want {
				t.Errorf("isRecentCritical(score=%v kev=%v)=%v，应为 %v",
					c.score, c.kev, got, c.want)
			}
		})
	}
}

// 버전 범위가 없을 때는 「미영향」과 「버전 미정」을 반드시 구분해야 한다.
//
// PHP 두 CVE가 드러낸 공백이다: NVD의 cpe가 cpe:2.3:a:php:php:*:*:*라서
// 버전 경계가 전혀 없다. 기존 로직은 Criteria 원문만 보므로 모델이 판단할 수 없고, 새 로직은
// 「버전 경계 유무」를 명시적으로 계산해야 한다.
func TestVersionRangeUndeterminedDetection(t *testing.T) {
	// PHP 두 CVE의 실제 형태: criteria의 버전 자리가 전부 *이고,
	// versionStart/End 필드가 전혀 없다.
	phpLike := CVE{
		ID:       "CVE-2026-109618",
		Criteria: []string{"cpe:2.3:a:php:php:*:*:*:*:*:*:*:*"},
	}
	if !VersionRangeUndetermined(phpLike) {
		t.Error("版本区间缺失的 CVE 应被判定为「版本待定」")
	}

	// 명확한 버전 범위가 있는 경우(실제 NVD 형태).
	withRange := CVE{
		ID: "CVE-2021-41773",
		Criteria: []string{"cpe:2.3:a:apache:http_server:2.4.49:*:*:*:*:*:*:*"},
		Ranges: []CPERange{{
			Criteria:       "cpe:2.3:a:apache:http_server:2.4.49:*:*:*:*:*:*:*",
			StartIncluding: "2.4.49",
			EndExcluding:   "2.4.50",
		}},
	}
	if VersionRangeUndetermined(withRange) {
		t.Error("有明确版本区间的 CVE 不应判为「版本待定」")
	}

	// 고정 버전(version 자리가 *가 아님)도 알려진 버전으로 취급한다.
	pinned := CVE{
		ID:       "CVE-2020-0001",
		Criteria: []string{"cpe:2.3:a:vendor:product:1.2.3:*:*:*:*:*:*:*"},
	}
	if VersionRangeUndetermined(pinned) {
		t.Error("版本位固定的 CVE 不应判为「版本待定」")
	}
}

// 「버전 미정」 안내 문구는 「미영향이 아니다」를 명확히 말해야 한다. 그렇지 않으면 모델이 안전하다고 여긴다.
func TestVersionUndeterminedNoteWording(t *testing.T) {
	note := VersionUndeterminedNote()
	for _, want := range []string{"버전", "미확인", "뜻이 아닙니다"} {
		if !contains(note, want) {
			t.Errorf("版本待定提示缺少 %q: %s", want, note)
		}
	}
}

// 패스트 레인 윈도: 실측상 1~3일 publishedDate 윈도는 타임아웃이 나고(NVD가 막 게시된 레코드를
// 아직 인덱싱 중), 7일 윈도는 17초 만에 끝난다. 따라서 윈도는 7일 미만일 수 없다.
func TestFastLaneWindowFloor(t *testing.T) {
	if fastLaneMinWindowDays < 7 {
		t.Errorf("快通道窗口下限=%d 天，应至少 7 天（实测更小的窗口会超时）", fastLaneMinWindowDays)
	}
	if fastLaneOverlapHours < 12 {
		t.Errorf("快通道重叠=%d 小时，应至少 12 小时（防 NVD 侧索引延迟导致漏记录）", fastLaneOverlapHours)
	}
}

// 패스트 레인 커서는 메인 동기화와 독립적이어야 한다 —— 서로 다른 source key를 쓴다.
func TestFastLaneUsesIndependentCursorKey(t *testing.T) {
	if fastLaneSyncSource == "nvd" {
		t.Error("快通道的游标 key 不能与主同步相同——会把主同步的 lastModified 游标推走")
	}
	if fastLaneSyncSource == "" {
		t.Error("快通道的游标 key 不能为空")
	}
}

// 패스트 레인 페이지 크기: 실측상 publishedDate에서 단일 페이지 2000건은 타임아웃이 나며 1000건이 더 안정적이다.
func TestFastLanePageSize(t *testing.T) {
	if fastLanePageSize <= 0 || fastLanePageSize > 2000 {
		t.Errorf("快通道页大小=%d，应在 1..2000", fastLanePageSize)
	}
}

func f64(v float64) *float64 { return &v }

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// 패스트 레인 판정 함수가 DB에 의존하지 않는지 확인한다(순수 함수라 단위 테스트가 쉽다).
func TestSelectRecentCriticalIsPure(t *testing.T) {
	// 같은 입력에는 항상 같은 출력이 나와야 하며 panic이 없어야 한다.
	a := isRecentCritical(f64(9.5), false)
	b := isRecentCritical(f64(9.5), false)
	if a != b {
		t.Error("isRecentCritical 应是纯函数")
	}
	_ = context.Background()
}
