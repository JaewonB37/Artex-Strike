package server

import (
	"fmt"
	"sort"
	"strings"
)

// 여기는 DB CHECK 제약의 선행 검사.
//
// DB 오류를 기다리지 않고 선행 검사하는 이유: DB 제약 위반은 500 + SQLSTATE 23514로 사용자에게
// 던져지며 프런트엔드는 「format 값이 틀림」이 아닌 「서버 내부 오류」를 본다. 계약 테스트도 이를 드러냈다 —
// POST /api/llm/profiles와 POST /api/mcp가 빈 인자에 5xx를 반환했고, 호출 측이 처리할 수 있는 답은 4xx다.
//
// 유효 값은 db/schema.sql의 CHECK와 일치해야 함:
//   llm_profiles_format_check     CHECK (format IN ('openai','anthropic','openai-responses'))
//   mcp_servers_transport_check   CHECK (transport IN ('stdio','http','sse'))

// validLLMProfileFormats 与 llm_profiles_format_check 一致。
var validLLMProfileFormats = map[string]bool{
	"openai":           true,
	"anthropic":        true,
	"openai-responses": true,
}

// validMCPTransports 与 mcp_servers_transport_check 一致。
var validMCPTransports = map[string]bool{
	"stdio": true,
	"http":  true,
	"sse":   true,
}

// checkEnum은 통과면 빈 문자열, 아니면 사용자에게 바로 보일 중국어 원인.
func checkEnum(field, value string, allowed map[string]bool) string {
	v := strings.TrimSpace(value)
	if v == "" {
		return fmt.Sprintf("%s은(는) 비어 있을 수 없습니다", field)
	}
	if !allowed[v] {
		keys := make([]string, 0, len(allowed))
		for k := range allowed {
			keys = append(keys, k)
		}
		// 고정 순서로 오류 문구가 매번 달라지지 않게.
		sort.Strings(keys)
		return fmt.Sprintf("%s 값이 잘못됨: %q, 사용 가능한 값: %s", field, value, strings.Join(keys, ", "))
	}
	return ""
}
