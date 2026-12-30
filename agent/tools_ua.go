package agent

import (
	"fmt"
	"strings"

	"github.com/chu0119/pojun/opsec"
)

// toolUserAgentMaxBytes는 선택적 user_agent 파라미터의 상한이다.
//
// 실제 모바일 webview UA는 약 540바이트에 이를 수 있다. 1024는 일반적인 HTTP 헤더의 8KB
// 상한보다 여전히 훨씬 낮고, URL이 최대 40개인 http_probe 명령에도 여유를 남긴다.
const toolUserAgentMaxBytes = 1024

// DefaultTargetUserAgent는 네이티브 HTTP 실행기(http_request / session_login)에
// user_agent를 명시하지 않았을 때 쓰는 플랫폼 기본 UA다. 권위 있는 값은 opsec.DefaultUserAgent에 있고
// (OPSEC 2차 배치: 프롬프트/실행기/guard 주입 세 계층의 출처 통일) 이 상수는 그 별칭이다.
// tools_http.go에는 여전히 같은 값의 리터럴을 남겨 둔다(js_audit UA 테스트가 소스에서 이 리터럴을 직접 읽어
// 교차 단언함). 각 위치가 조용히 어긋나지 않게 하는 것은 TestDefaultTargetUserAgentMatchesToolsHTTP가 맡는다.
const DefaultTargetUserAgent = opsec.DefaultUserAgent

// normalizeToolUserAgent는 curl 계열 도구의 선택적 user_agent를 정규화하고 검증한다.
//
// 두 상태의 의미:
//   - 생략 / 빈 문자열 / 공백만 → ("", nil)을 반환하며, 호출 측은 어떤 인자도 주입해서는 안 된다.
//   - 비어 있지 않음 → 앞뒤 공백을 제거한 뒤 전부 인쇄 가능한 ASCII(0x20-0x7E)여야 하고
//     toolUserAgentMaxBytes바이트를 넘지 않아야 한다.
//
// 인쇄 가능한 ASCII만 허용하는 이유:
//   - curl -A는 CR/LF를 새 요청 헤더로 취급한다(CWE-113). Go net/http는 전송 시점에
//     잘못된 헤더 값을 거부하지만, 이 네 도구는 shell-out이라 그 보호를 받지 못하므로 직접 거부해야 한다.
//   - js_audit의 Python urllib는 요청 헤더를 latin-1로 인코딩한다. ASCII가 아니면
//     UnicodeEncodeError를 내거나 바이트를 다른 값으로 바꿔 버려, 네 도구가 같은 의미를 유지할 수 없다.
//   - ASCII-only는 ESC(0x1B) 등 제어 문자가 로그와 transcript에 들어가는 것도 함께 막는다.
//
// 유일한 정규화는 앞뒤 공백 제거이고 나머지 바이트는 그대로 보존한다. 오류 메시지는 위치와 바이트 값만 주고
// UA 원문을 반향하지 않아, 악의적인 내용이 로그에 기록되는 것을 막는다.
func normalizeToolUserAgent(raw string) (string, error) {
	ua := strings.TrimSpace(raw)
	if ua == "" {
		return "", nil
	}
	if len(ua) > toolUserAgentMaxBytes {
		return "", fmt.Errorf("user_agent가 너무 깁니다: %d바이트, 상한 %d바이트", len(ua), toolUserAgentMaxBytes)
	}
	for i := 0; i < len(ua); i++ {
		if b := ua[i]; b < 0x20 || b > 0x7e {
			return "", fmt.Errorf(
				"user_agent의 바이트 오프셋 %d(0-based)이 0x%02X입니다: 출력 가능한 ASCII(0x20-0x7E)만 허용되며 CR/LF/NUL 등 제어 문자와 비ASCII는 금지됩니다",
				i, b)
		}
	}
	return ua, nil
}

// normalizeHeaderValue는 curl -H의 추가 값을 검증한다(v0.4.97, issue #52):
// normalizeToolUserAgent와 같은 문자 집합 규칙(인쇄 가능한 ASCII, ≤1024바이트)이며, 추가로
// @로 시작하는 값을 거부한다. curl -H @file은 로컬 파일의 줄들을 요청 헤더로 대상에 보내기 때문이다(로컬 파일
// 읽기 유출).
func normalizeHeaderValue(raw string) (string, error) {
	ua := strings.TrimSpace(raw)
	if ua == "" {
		return "", nil
	}
	if strings.HasPrefix(ua, "@") {
		return "", fmt.Errorf("header 값이 @로 시작합니다: curl이 로컬 파일의 줄을 요청 헤더로 대상에 보냅니다(로컬 파일 읽기 유출). 키-값 쌍을 직접 넘기세요")
	}
	return normalizeToolUserAgent(ua)
}
