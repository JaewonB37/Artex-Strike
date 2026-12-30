package agent

import (
	"encoding/json"
	"strconv"
	"unicode/utf8"
)

// payloadClipMaxBytes는 node_detail 등 상세 조회 도구에서 문자열 필드 하나를 자르는 임계값이다.
// 대조 실험(docs/capability-control-experiment-dvwa-2026-12-16.md) 실측에서 worker 입력 token의 45%가
// 도구 결과에서 나왔고, 그중 >8KB인 큰 덩어리는 모두 그래프 메타 도구(node_detail/list_findings/
// list_artifacts)의 전체 payload였다. 증거 원문 한 건이 걸핏하면 수만 자인데 통째로 되돌아왔다. 임계값은
// 6KB로 잡는다: 완전한 증거 사슬 하나의 요점을 담기에 충분하고, 잘려 나가는 것은 "페이지 응답 원문 전체를 payload에 넣는"
// 극단적인 경우다. 전체 원문은 여전히 DB/트래픽 인덱스에 있어 필요할 때 가져올 수 있다.
const payloadClipMaxBytes = 6 * 1024

// clipPayloadStrings walks a decoded JSON value and truncates any string longer
// than max bytes (rune-safe), appending a marker so the model knows the field
// was cut: "…[잘림: 전체 원문 N바이트, 필요하면 해당 조회 도구의 페이지 넘기기로 가져오세요]". Returns the
// re-encoded payload and whether anything was clipped. Non-string scalars,
// arrays and nested objects are walked recursively; keys are never modified.
func clipPayloadStrings(raw json.RawMessage, max int) (json.RawMessage, bool) {
	if len(raw) == 0 {
		return raw, false
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw, false // JSON이 아니면(이론상 불가능) 원래대로 반환한다
	}
	changed := false
	var walk func(x any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case string:
			if len(t) <= max {
				return t
			}
			changed = true
			cut := runeSafeCut(t, max)
			return cut + "…[잘림: 전체 원문 " + strconv.Itoa(len(t)) + "바이트, 필요하면 node_detail/list_facts 페이지 넘기기나 트래픽 색인으로 가져오세요]"
		case []any:
			for i, e := range t {
				t[i] = walk(e)
			}
			return t
		case map[string]any:
			for k, e := range t {
				t[k] = walk(e)
			}
			return t
		default:
			return x
		}
	}
	out := walk(v)
	if !changed {
		return raw, false
	}
	b, err := json.Marshal(out)
	if err != nil {
		return raw, false
	}
	return b, true
}

// runeSafeCut cuts s to at most max bytes without splitting a UTF-8 rune.
func runeSafeCut(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
