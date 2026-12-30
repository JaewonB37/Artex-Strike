package validators

import (
	"strconv"
	"strings"
)

// stringsContains는 strings.Contains의 패키지 내 별칭이다(각 runner 공용).
func stringsContains(body, sub string) bool { return strings.Contains(body, sub) }

// containsToken은 응답에 프로브 token이 포함되어 있는지 판단한다(대소문자 구분, token 자체가 무작위 문자열).
func containsToken(body, token string) bool { return strings.Contains(body, token) }

// verdictText는 Hit에 따라 짝을 이룬 결론을 고른다(hit=적중 문구 / miss=미적중 문구).
func verdictText(hit bool, hitText, missText string) string {
	if hit {
		return hitText
	}
	return missText
}

// strictCSP는 CSP 응답 헤더가 「인라인 스크립트 실행을 막는」 엄격한 정책인지 판단한다.
// 반사는 확인됐지만 CSP가 엄격하면 XSS verdict를 warn으로 낮춘다(실행이 차단될 가능성이 높음).
func strictCSP(csp string) bool {
	if csp == "" {
		return false
	}
	l := strings.ToLower(csp)
	if strings.Contains(l, "script-src") || strings.Contains(l, "default-src") {
		// unsafe-inline / 와일드카드 출처를 허용하는 정책은 엄격하다고 보지 않는다
		if strings.Contains(l, "unsafe-inline") || strings.Contains(l, "'*'") {
			return false
		}
		return true
	}
	return false
}

// itoa는 strconv.Itoa의 패키지 내 별칭이다(rce runner의 지연 명령 조립용).
func itoa(n int) string { return strconv.Itoa(n) }
