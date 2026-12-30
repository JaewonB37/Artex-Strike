package agent

// reporterMinMaxTokens는 보고서 작성 세션의 라운드당 출력 하한이다. 보고서 전문은
// update_finding_report의 JSON 도구 인자로 한 번에 출력해야 하는데, 기본값 8192는 사고형 모델에서
// thinking + 본문으로 함께 차기 쉽다. SSE가 인자 중간에 잘리면 SDK는 빈 입력 {}만 받아
// 보고서 Agent가 missing required property를 반복해서 받으면서도 보고서를 쓰지 못한다(내부 버전 작업 #117 실측,
// v0.12.68의 장점 도입). reporter에만 하한을 올리고 다른 agent의 profile 상한 설정은 건드리지 않는다.
const reporterMinMaxTokens = 16384

func effectiveMaxTokens(agentKey string, configured int) int {
	if agentKey == "reporter" && configured > 0 && configured < reporterMinMaxTokens {
		return reporterMinMaxTokens
	}
	return configured
}
