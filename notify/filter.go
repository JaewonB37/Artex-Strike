package notify

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Filter는 notification_channels.filter JSONB 열의 계약이다: 채널 인스턴스의 필터 조건.
// 모든 필드가 선택이며 없으면 「거르지 않음」 — 이것이 깨진 설정의 대비 의미이기도 하다. ParseFilter 참조.
type Filter struct {
	// MinSeverity는 최저 등급 문턱(low/medium/high/critical). 비면 문턱 없음.
	MinSeverity string `json:"min_severity"`
	// TaskIDs / AssetIDs가 빈 배열이면 제한 없음. 비어 있지 않으면 이벤트와 교집합이 있어야 한다.
	TaskIDs  []int64 `json:"task_ids"`
	AssetIDs []int64 `json:"asset_ids"`
	// VulnClassInclude가 비면 전부 수용. 비어 있지 않으면 vulnclass가 키워드 중 하나에 맞아야 한다.
	// VulnClassExclude는 하나라도 맞으면 제외(제외가 포함보다 우선).
	// 매칭은 대소문자 무시 부분 문자열 — 정규식보다 안전: 잘못된 정규식 때문에 채널이 조용히 무효가 되지 않는다.
	VulnClassInclude []string `json:"vulnclass_include"`
	VulnClassExclude []string `json:"vulnclass_exclude"`
	// OnStatusChange는 채널이 취약점 상태 변경 이벤트를 받을지 정한다(realtime 모드에서만 의미).
	OnStatusChange bool `json:"on_status_change"`
}

// ParseFilter는 채널 필터 설정을 해석한다.
//
// **절대 error를 반환하지 않는다.** 의도적 설계다: 필터 설정이 깨지면 모두 영값 Filter
// (= 거르지 않음 = 전부 매칭)로 퇴화한다. 취약점 알림 시스템에서는 **하나 더 보내는 것이 고위험 하나를
// 조용히 빠뜨리는 것보다 훨씬 낫다**. 해석 실패를 「알림 안 함」으로 만들면 설정된 듯 보이지만
// 실제로는 아무것도 안 보내는 채널이 된다 — 가장 나쁜 실패 방식이다.
func ParseFilter(raw []byte) Filter {
	var f Filter
	if len(raw) == 0 {
		return f
	}
	// 해석 실패 시 f는 영값 유지, 즉 거르지 않음.
	_ = json.Unmarshal(raw, &f)
	return f
}

// ValidMinSeverity는 s가 유효한 등급 문턱인지 알려준다(빈 문자열은 문턱 없음).
func ValidMinSeverity(s string) bool {
	if s == "" {
		return true
	}
	_, ok := severityRank[s]
	return ok
}

// Validate는 필터 설정에서 **값이 제한된** 필드를 검사하며 채널 저장 때 호출한다.
//
// 쓰기 시점에 막아야 하는 이유: Match는 모르는 문턱을 `rank >= 0`으로 판정해 항상 참이다 —
// min_severity를 한 글자 잘못 쓰면("hgih") 필터가 **조용히 무효**가 되어 「전부 알림」이 된다.
// 「빠뜨리지 않는다」는 이 패키지의 방향과는 맞지만, 사용자는 등급별 알림을 한다고 생각하면서 모든
// 취약점을 그룹에 쏟아붓고 잘못 설정했다는 흔적도 없다. 이런 「조용한 강등」은 입구에서 막아야 한다.
//
// Validate는 **쓰기** 경로에만 쓴다. 읽기 경로는 ParseFilter의 관대한 의미를 유지해,
// 과거 데이터의 나쁜 값 때문에 채널 전체를 못 읽는 일이 없게 한다.
func (f Filter) Validate() error {
	if !ValidMinSeverity(f.MinSeverity) {
		return fmt.Errorf("최저 레벨 %q이(가) 잘못됨, 선택: low / medium / high / critical, 또는 비우면 제한 없음", f.MinSeverity)
	}
	return nil
}

// Match는 이벤트가 이 필터의 채널에 전달돼야 하는지 판정한다.
//
// **절대 error를 반환하지 않는다**(ParseFilter와 같은 이유): 내부 이상은 모두 「매칭」으로 처리.
// 판정 순서: 이벤트 유형 → 등급 문턱 → 작업/자산 범위 → 취약점 유형 키워드.
func Match(f Filter, s Snapshot) bool {
	// 상태 변경 이벤트는 명시로 켠 채널만 받는다. 기본 끔: 대부분의 사용자는 「알림」을 「새 취약점 발견」으로
	// 기대하며 모든 상태 전이를 장부처럼 따라가길 원하지 않는다.
	if s.Kind == EventFindingStatusChanged && !f.OnStatusChange {
		return false
	}
	if !AtLeast(s.Severity, f.MinSeverity) {
		return false
	}
	if len(f.TaskIDs) > 0 && !slices.Contains(f.TaskIDs, s.TaskID) {
		return false
	}
	if len(f.AssetIDs) > 0 && !intersectsInt(f.AssetIDs, s.AssetIDs) {
		return false
	}
	// 제외 우선: 제외 키워드 하나라도 맞으면 탈락(포함 목록에도 맞아도).
	if len(f.VulnClassExclude) > 0 && containsAnyFold(s.VulnClass, f.VulnClassExclude) {
		return false
	}
	if len(f.VulnClassInclude) > 0 && !containsAnyFold(s.VulnClass, f.VulnClassInclude) {
		return false
	}
	return true
}

func intersectsInt(a, b []int64) bool {
	// 작은 집합이라 선형 탐색이면 충분하다. 양쪽 규모가 「사람이 체크한 수십 개」라
	// map을 만드는 비용이 이득보다 크다.
	for _, v := range b {
		if slices.Contains(a, v) {
			return true
		}
	}
	return false
}

// containsAnyFold는 s에 keywords 중 하나라도 포함되는지 알려준다(대소문자 무시).
func containsAnyFold(s string, keywords []string) bool {
	lower := strings.ToLower(s)
	for _, kw := range keywords {
		kw = strings.ToLower(strings.TrimSpace(kw))
		if kw != "" && strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}
