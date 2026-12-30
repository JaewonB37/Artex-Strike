package validators

import (
	"context"
	"net/http"
	"strings"
)

// RunXSS는 XSS 유형을 검증한다(v1=반사+컨텍스트 기계적 단언, 실행 확인은 브라우저 단계에 맡김):
//  1. 반사 프로브: 고유 표시가 든 SVG/onload payload를 주입하고, 응답에 「이스케이프되지 않은」
//     payload 핵심 조각이 있고(<svg가 그대로 나타남, &lt;svg는 제외) 표시와 함께 나타나는지 단언한다(정적 오매칭 배제).
//  2. CSP 확인: 엄격한 CSP(script-src/default-src가 있고 unsafe-inline이 없음)이면
//     verdict를 warn으로 낮춘다. 반사는 확인됐지만 실행은 차단될 가능성이 크다.
//
// verdict: 원본 반사+느슨한 CSP → pass, 원본 반사+엄격한 CSP → warn,
// 이스케이프된 반사만(&lt;svg) → fail(「이스케이프됨」 결론 포함), 반사 없음 → fail.
// XSSOptions는 XSS 검증의 선택 항목이다. Browser=true이면 반사 적중 후 헤드리스 브라우저
// 실행 단언을 자동으로 수행하고(로컬에 브라우저가 없으면 자동으로 건너뜀), ProxyURL은 브라우저 프로브가 플랫폼 출구를 거치게 한다(OPSEC).
type XSSOptions struct {
	Browser  bool
	ProxyURL string
}

func RunXSS(ctx context.Context, client *http.Client, targetURL, param, token string, opts ...XSSOptions) *Result {
	var xo XSSOptions
	for _, o := range opts {
		xo = o
	}
	marker := "px" + token // 프로브 표시(payload에 token을 내장해 응답에 우연히 같은 문자열이 있는 오매칭을 배제)
	payloads := []string{
		"\"><svg/onload=alert(1)>" + marker + "<",
		"'-alert(1)-'" + marker,
		"<img src=x onerror=alert(1)>" + marker,
	}
	var probes []ProbeResult
	rawReflection := false
	escapedReflection := false
	strict := false

	for _, v := range payloads {
		for _, u := range probeURLs(targetURL, param, []string{v}) {
			body, hdr, _, err := probeGet(ctx, client, u)
			name := "reflection_raw"
			if err != nil {
				probes = append(probes, ProbeResult{Name: name, Injected: v, Detail: "요청 실패: " + err.Error()})
				continue
			}
			if strings.Contains(body, marker) {
				if strings.Contains(body, "<svg/onload=alert(1)>") || strings.Contains(body, "<img src=x onerror=alert(1)>") {
					rawReflection = true
					csp := hdr.Get("Content-Security-Policy")
					strict = strictCSP(csp)
					probes = append(probes, ProbeResult{
						Name: name, Injected: v, Hit: !strict,
						Detail: verdictText(!strict,
							"payload가 이스케이프 없이 그대로 반사됨( "+marker+" 표시 포함); CSP "+cspNote(strict, csp),
							"payload가 이스케이프 없이 그대로 반사됨( "+marker+" 표시 포함)이지만 CSP가 엄격함("+csp+") — 인라인 실행이 막힐 가능성이 커서 verdict를 warn으로 낮춤",
						),
					})
				} else {
					escapedReflection = true
					probes = append(probes, ProbeResult{
						Name: name, Injected: v, Hit: false,
						Detail: "표시가 반사되었지만 payload가 HTML 이스케이프됨(&lt;svg 등) — 실행 불가",
					})
				}
			} else {
				probes = append(probes, ProbeResult{Name: name, Injected: v, Detail: "표시가 반사되지 않음"})
			}
		}
	}

	switch {
	case rawReflection && !strict:
		// 브라우저 실행 단언(v0.4.93 역량 영역 #14): 반사가 적중하면 헤드리스 브라우저로
		// alert()가 실제로 발동하는지 실측한다. 실행 수준 증거가 있으면 verdict를 바로 pass로 올린다.
		if xo.Browser {
			probeURL := ""
			for _, p := range probes {
				if p.Hit {
					continue
				}
			}
			if u, err := inject(targetURL, param, payloads[0]); err == nil {
				probeURL = u
			}
			if probeURL != "" {
				bres := ProbeBrowserExec(ctx, probeURL, xo.ProxyURL)
				probes = append(probes, ProbeResult{
					Name: "browser_exec", Injected: payloads[0], Hit: bres.Executed, Detail: bres.Detail,
				})
				if bres.Executed {
					return joinProbes("xss", token, probes, "브라우저 실행 단언 통과: alert()가 실제로 트리거됨, XSS 실행 수준 증거 완비.")
				}
				if bres.Skipped {
					r := joinProbes("xss", token, probes, "")
					r.Verdict = VerdictWarn
					r.Marker = ""
					r.Note = "반사는 확인되었으나 실행 단언 건너뜀(" + bres.Detail + "）。"
					return r
				}
				r := joinProbes("xss", token, probes, "")
				r.Verdict = VerdictFail
				r.Note = "반사는 확인되었으나 브라우저 실측에서 팝업이 트리거되지 않음 — payload가 실제 DOM에서 실행되지 않으므로 의심으로 강등."
				return r
			}
		}
		return joinProbes("xss", token, probes, "반사+컨텍스트 기계 검증 통과. 실행 수준 확인은 브라우저 MCP로 그 payload를 실행하거나 Browser 옵션을 켜는 것을 권장합니다.")
	case rawReflection && strict:
		r := joinProbes("xss", token, probes, "")
		r.Verdict = VerdictWarn
		r.Marker = "" // warn은 pass 표시를 발급하지 않음
		r.Note = "반사는 확인되었으나 CSP가 엄격함: 실행이 불확실하니 브라우저 MCP로 실측한 뒤 수동으로 등급을 정하세요."
		return r
	case escapedReflection:
		r := joinProbes("xss", token, probes, "")
		r.Note = "파라미터가 반향되지만 이스케이프됨 — 이 프로브 묶음으로는 XSS를 확인할 수 없음."
		return r
	}
	return joinProbes("xss", token, probes, "")
}

func cspNote(strict bool, csp string) string {
	if strict {
		return "엄격"
	}
	if csp == "" {
		return "없음(CSP 제한 없음)"
	}
	return "느슨함"
}
