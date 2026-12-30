package validators

import (
	"context"
	"net/http"
	"time"
)

// RunRCE는 명령 인젝션/RCE 유형을 검증한다. 프로브는 두 묶음이다.
//  1. 반향형: echo <token>의 흔한 연결 기호 변형을 주입하고 응답에 token이 포함되는지 단언한다.
//  2. 지연형: sleep 7을 주입하고 기준선 지연과의 차이가 ≥5s이면 적중으로 판정한다(블라인드형 RCE의 기계적 신호).
//
// verdict: 반향 적중 → pass, 지연만 적중 → pass(「블라인드 인젝션」 note 포함), 모두 미적중 → fail.
//
// sleep 초 수와 지연 임계값은 패키지 내 변수다(테스트는 짧은 값으로 덮어쓰고 운영은 기본값 사용).
var (
	rceSleepSeconds    = 7
	rceTimingThreshold = 5 * time.Second
)

func RunRCE(ctx context.Context, client *http.Client, targetURL, param, token string) *Result {
	echoProbes := []string{
		";echo " + token,
		"|echo " + token,
		"$(echo " + token + ")",
		"&&echo " + token,
		"\necho " + token,
	}
	var probes []ProbeResult
	base := baselineElapsed(ctx, client, targetURL)

	for _, v := range echoProbes {
		for _, u := range probeURLs(targetURL, param, []string{v}) {
			body, _, _, err := probeGet(ctx, client, u)
			name := "echo_token"
			if err != nil {
				probes = append(probes, ProbeResult{Name: name, Injected: v, Detail: "요청 실패: " + err.Error()})
				continue
			}
			hit := containsToken(body, token)
			probes = append(probes, ProbeResult{
				Name: name, Injected: v, Hit: hit,
				Detail: verdictText(hit, "응답에 프로브 token이 반향됨(명령 연결 동작)", "응답에 프로브 token이 없음"),
			})
			if hit {
				return joinProbes("rce", token, probes, "")
			}
		}
	}

	// 지연형: sleep N(이어 붙이기 변형은 가장 흔한 두 가지), 기준선과의 차이 ≥임계값이면 적중으로 판정.
	sleepCmd := ";sleep " + itoa(rceSleepSeconds)
	altCmd := "|sleep " + itoa(rceSleepSeconds)
	for _, v := range []string{sleepCmd, altCmd} {
		for _, u := range probeURLs(targetURL, param, []string{v}) {
			_, _, el, err := probeGet(ctx, client, u)
			diff := el - base
			hit := err == nil && diff >= rceTimingThreshold
			probes = append(probes, ProbeResult{
				Name: "sleep_timing", Injected: v, Hit: hit,
				Detail: verdictText(hit,
					"지연 차이 "+diff.Truncate(time.Millisecond).String()+"(기준선 "+base.Truncate(time.Millisecond).String()+"), 블라인드형 실행 신호",
					"지연 차이 부족("+diff.Truncate(time.Millisecond).String()+")",
				),
			})
			if hit {
				return joinProbes("rce", token, probes, "블라인드형 일치: 반향 없음, 지연으로 판정. 대역 외(OOB) 프로브로 증거를 보강하는 것을 권장합니다.")
			}
		}
	}
	return joinProbes("rce", token, probes, "")
}
