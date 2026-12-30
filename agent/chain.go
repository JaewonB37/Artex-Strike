package agent

// 공격 체인 자동 연장(v0.7.0): report_finding이 성공하면 취약점 유형에 따라
// 「계속 뚫고 들어가는」 인텐트를 자동으로 하나 배정해 「취약점 존재」를 「영향 확보」까지 밀고 간다.
//
// ## 왜 필요한가
//
// 고객이 지적한 핵심 결함은 「병목에 부딪히면 포기하고, 스스로 익스플로잇 방법을 찾지 않는다」는 것이다. 현장 사실:
// worker는 취약점을 확인할 수 있지만(report_finding 267회), 확인 후 **다음 단계가 없다**.
// planner가 다음 라운드에 보는 것은 「이미 취약점 있음」이라, 활용하기보다 커버리지를 채우는 쪽으로 돌아서기 쉽다.
//
// 여기서는 결정적으로 연장한다. 고위험 취약점이 DB에 저장되면 즉시 후속 인텐트(차원=다음 홉)를 만들어
// 해당 finding 노드에 앵커한다. 플래너는 여전히 전체를 장악하지만(steer/kill/편성 변경 가능),
// 「존재에서 영향으로」 가는 이 단계는 더 이상 모델이 떠올리는지에 좌우되지 않는다.

import (
	"encoding/json"
	"fmt"
	"strings"
)

// chainNext는 어떤 차원에 대응하는 다음 홉 차원과 목표 설명을 반환한다(빈 값=연장하지 않음).
func chainNext(dim string) (string, string) {
	switch dim {
	case dimInjection:
		return dimDataExport, "확인된 인젝션 지점으로 데이터/자격 증명을 추출(읽기 전용 증거 수집): 납품 가능한 DB 테이블, 계정 또는 설정 증거를 확보하고 영향 범위를 평가"
	case dimUpload, dimRCE:
		return dimCredReuse, "확인된 명령 실행/업로드 지점을 이용해 대상 호스트에서 자격 증명과 설정을 수집(읽기 전용)하고, 권한 수준과 내부망 도달 범위를 확인"
	case dimAuthz:
		return dimDataExport, "확인된 권한 우회 지점으로 타인 데이터를 다시 읽고(증명에 필요한 만큼만), 상태 변경/가격 변경의 비즈니스 영향을 검증"
	case dimSSRF:
		return dimRecon, "SSRF로 내부망 서비스와 클라우드 메타데이터를 탐지해 다음 단계로 공격할 수 있는 서비스를 찾기"
	case dimCredReuse:
		return dimLateral, "획득한 자격 증명으로 다음 시스템으로의 측면 이동을 시도(먼저 인가 경계 내 대상인지 확인)"
	case dimPayment:
		return dimDataExport, "결제/주문 상태 머신이 변조된 뒤 실제 영향이 얼마나 생기는지 검증(테스트 주문, 금액, 콜백)하고 증거 확보 후 중지"
	case dimPrivesc:
		return dimDataExport, "권한 상승 후 읽기 전용 증거 수집: 접근 가능한 민감 데이터와 지속성 위치를 확인하며 파괴적 작업은 하지 않음"
	default:
		return "", ""
	}
}

// dispatchChainIntent는 후속 인텐트를 생성한다. (intentID, note)를 반환하며, intentID<=0이면 note가 이유를 설명한다.
// missing은 SRC 증거 심사가 나열한 공백이다. 공백이 있으면 연장 목표는 막연한 “더 뚫기”가 아니라 영향 증명 보완을 우선한다.
func (t *ToolSet) dispatchChainIntent(vulnclass, name, summary, severity string, assetIDs []int64, findingNodeID, intentID int64, missing []string) (int64, string) {
	sev := strings.ToLower(strings.TrimSpace(severity))
	if sev != "critical" && sev != "high" {
		return 0, ""
	}
	dim := inferDimension(vulnclass + " " + name + " " + summary)
	nextDim, goal := chainNext(dim)
	if nextDim == "" {
		if len(missing) == 0 {
			return 0, ""
		}
		// 차원이 연장 표에 없지만(예: 정보 노출/알 수 없는 유형) 증거 공백이 명확한 경우:
		// 그래도 데이터 확보/영향 증명 인텐트를 배정해, 고위험 finding이 존재성 단계에 머물지 않게 한다.
		nextDim = dimDataExport
		goal = "이 취약점의 완전한 피해 증거를 보완"
	}
	// 증거 공백 우선: 고위험/심각 취약점에 “존재성”만 있으면 연장의 첫 목표는 피해 증명을 보완하는 것이다.
	if len(missing) > 0 {
		goal = "이 취약점의 완전한 피해 증거를 보완: " + strings.Join(missing, "、") +
			". 원본 요청/응답, 실제 데이터 건수와 민감 필드, 권한 매트릭스 또는 직접 만든 테스트 객체에 대한 쓰기 테스트 후 다시 읽기가 필요하며 마스킹하지 않습니다. 보완할 수 없으면 차단 원인을 명확히 기록하세요."
	}
	// 요약은 구체적이어야 한다. 취약점 이름과 차원을 넣어 다른 인텐트와 겹쳐 dedupe되는 것을 피한다.
	// name은 비어 있을 수 있다(모델이 summary만 준 경우). 그때는 summary 앞 40자로 폴백한다.
	label := strings.TrimSpace(name)
	if label == "" {
		label = trimForSummary(strings.TrimSpace(summary), 40)
	}
	sum := fmt.Sprintf("「%s」를 이용해 계속 공략: %s", trimForSummary(label, 40), goal)
	it := intentItem{Summary: sum, Dimension: nextDim, Priority: 8}
	for _, id := range assetIDs {
		if raw, err := json.Marshal(id); err == nil {
			it.AssetIDs = append(it.AssetIDs, raw)
		}
	}
	if findingNodeID > 0 {
		if raw, err := json.Marshal(findingNodeID); err == nil {
			it.ParentIDs = append(it.ParentIDs, raw)
		}
	}
	id, err := t.addOneIntent(it)
	if err != nil {
		return 0, "공격 체인 후속 단계 미배정: " + err.Error()
	}
	return id, fmt.Sprintf("후속 의도 #%d(차원=%s)를 자동 배정했습니다: 「취약점 존재」에서 「영향 확보」로 진행합니다.", id, nextDim)
}

func trimForSummary(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
