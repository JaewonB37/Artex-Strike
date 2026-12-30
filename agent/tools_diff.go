package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	actool "github.com/Autumn-27/norma/tool"

	"github.com/chu0119/pojun/intercept"
)

// 응답 차분 도구: 두 HTTP 응답의 **구조적 차이**를 계산한다.
//
// ## 왜 필요한가
//
// vuln-hunting의 세 핵심 차원은 모두 같은 동작, 곧 **비교**에 의존한다:
//
//   - **권한 우회**: A 신원으로 객체 X에 접근하고 B 신원으로 객체 X에 접근해 응답 차이를 비교
//     (A는 200 + 데이터, B는 403/빈 값 → 권한 우회 성립)
//   - **열거 가능**: id=1..N을 하나씩 요청해 「존재」와 「부재」의 응답 차이를 비교
//     (상태 코드/길이/JSON 키 집합이 다름 → 열거 가능)
//   - **상태 머신**: 같은 인터페이스를 서로 다른 상태에서 호출해 응답 차이를 비교(선행 상태 미검증)
//
// 현재는 모델이 매번 **python으로 diff를 손수 작성**해야 한다. 정확히 써야 하고(JSON 키 순서, 빈 값,
// 중첩 구조, 타임스탬프 같은 노이즈를 모두 걸러야 함) token도 많이 들며, 작성한 것은 재사용할 수도 없다.
//
// ## 두 가지 사용법
//
//   A) **파일 모드**: 모델이 이미 curl로 두 응답을 파일로 저장해 둔 경우(작업 디렉터리 아래 상대 경로).
//      도구가 **파일을 직접 읽어 diff를 계산한다**. 네트워크도, 스크립트 작성도, 요청 전송도 없다.
//   B) **URL 모드**: 아직 응답을 가져오지 않은 경우. 도구가 **이번 run의 작업 디렉터리**에 차분 스크립트를 쓰고
//      「응답 두 개 가져오기 + 차분」 명령 하나를 반환해 Bash가 실행하게 한다.
//      Bash를 거치는 것은 의도적이다. 요청이 기록 프록시와 승인 통제를 거치고 흔적을 남겨, 플랫폼의 다른
//      외부 통신 동작과 같은 의미 체계를 따른다. 도구가 직접 요청을 보내면 통제 체인 전체를 우회한다.
//
// ## 판단 기준
//
// 차이 **자체는 취약점이 아니다**. 타임스탬프, 요청 id, 무작위 nonce, 길이의 미세한 차이는 모두 노이즈다.
// 도구가 하는 일은 **노이즈를 걸러 내고 구조적 차이만 남겨** 모델이 「이 차이가 의미 있는지」 판단하게 하는 것이다.
//
// 걸러 내는 것(명확한 노이즈 목록):
//   - 키 **순서**가 다름(JSON 의미는 동일)
//   - 값이 **비구조적 위치**에서만 다름: 타임스탬프, trace id, 요청 id, 무작위 문자열
//   - 키의 **추가/삭제**는 유지한다(가장 정보량이 많은 차이. 필드가 하나 더 있으면 권한 우회인 경우가 많음)
//
// 걸러 내지 않는 것: 상태 코드, JSON 키 집합, 값의 타입, 응답 본문 전체 길이.

// diffArgs는 도구 입력 인자다.
type diffArgs struct {
	FileA     string `json:"file_a"`
	FileB     string `json:"file_b"`
	URLA      string `json:"url_a"`
	URLB      string `json:"url_b"`
	HeaderA   string `json:"header_a"`
	HeaderB   string `json:"header_b"`
	UserAgent string `json:"user_agent"`
	StatusA   int    `json:"status_a"`
	StatusB   int    `json:"status_b"`
}

// responseDiff는 두 응답 사이의 구조적 차이다.
type responseDiff struct {
	// StatusA / StatusB는 두 응답의 HTTP 상태 코드다(0 = 알 수 없음).
	StatusA int `json:"status_a"`
	StatusB int `json:"status_b"`
	// StatusKnown이 true이면 상태 코드를 실제로 얻었다는 뜻이다(「양쪽 다 주지 않음」이 아님).
	// false이면 SameStatus는 의미가 없다. 0==0을 「상태 코드 동일」로 둔갑시켜서는 안 된다.
	StatusKnown bool `json:"status_known"`
	// SameStatus가 true이면 상태 코드가 같다는 뜻이다(StatusKnown이 true일 때만 의미 있음).
	SameStatus bool `json:"same_status"`
	// LenA / LenB는 응답 본문의 바이트 수다.
	LenA int `json:"len_a"`
	LenB int `json:"len_b"`
	// KeysOnlyInA / KeysOnlyInB는 한쪽에만 나타나는 JSON 최상위 키다.
	KeysOnlyInA []string `json:"keys_only_in_a"`
	KeysOnlyInB []string `json:"keys_only_in_b"`
	// SameShape가 true이면 양쪽의 JSON 최상위 키 집합이 완전히 같다는 뜻이다(구조 일치).
	SameShape bool `json:"same_shape"`
	// ValueDiffs는 같은 이름의 필드 중 값이 다른 항목이다(값 자체는 잘라냄).
	ValueDiffs []ValueDiff `json:"value_diffs"`
	// NoiseKeys는 노이즈로 판정되어(값이 타임스탬프/id/무작위 문자열처럼 생김) 건너뛴 필드다.
	NoiseKeys []string `json:"noise_keys"`
	// Enumerable이 true이면 이 차이들이 **「열거 가능」 판단을 뒷받침한다**는 뜻이다.
	// 상태 코드나 키 집합이 다르고, 단순한 길이 차이가 아닌 경우다.
	Enumerable bool `json:"enumerable"`
	// Note는 모델에 주는 한 문장 힌트다(무엇을 봐야 하는지).
	Note string `json:"note"`
}

// ValueDiff는 같은 이름 필드의 값 차이다.
type ValueDiff struct {
	Key string `json:"key"`
	// KindA / KindB는 값의 타입 이름이다(string/number/bool/null/object/array).
	KindA string `json:"kind_a"`
	KindB string `json:"kind_b"`
	// PreviewA / PreviewB는 잘라낸 값 미리보기다(v0.4.37부터 원래 값을 보존하며 민감 필드를 더 이상 지우지 않음).
	PreviewA string `json:"preview_a"`
	PreviewB string `json:"preview_b"`
	// Sensitive는 필드 이름이 자격 증명처럼 보임을 표시한다(힌트일 뿐 값을 더 이상 가리지 않음).
	Sensitive bool `json:"sensitive"`
}

// diffResponse는 두 응답의 구조적 차이를 계산한다.
func diffResponse(statusA, statusB int, bodyA, bodyB string) responseDiff {
	d := responseDiff{
		StatusA: statusA, StatusB: statusB,
		StatusKnown: statusA != 0 || statusB != 0,
		SameStatus:  statusA == statusB,
		LenA:        len(bodyA), LenB: len(bodyB),
	}
	objA, okA := parseJSONObject(bodyA)
	objB, okB := parseJSONObject(bodyB)

	if okA && okB {
		keysA := sortedKeys(objA)
		keysB := sortedKeys(objB)
		setA := map[string]bool{}
		for _, k := range keysA {
			setA[k] = true
		}
		setB := map[string]bool{}
		for _, k := range keysB {
			setB[k] = true
		}
		for _, k := range keysA {
			if !setB[k] {
				d.KeysOnlyInA = append(d.KeysOnlyInA, k)
			}
		}
		for _, k := range keysB {
			if !setA[k] {
				d.KeysOnlyInB = append(d.KeysOnlyInB, k)
			}
		}
		d.SameShape = len(d.KeysOnlyInA) == 0 && len(d.KeysOnlyInB) == 0

		// 키별로 값을 비교한다.
		for _, k := range keysA {
			if !setB[k] {
				continue
			}
			va, vb := objA[k], objB[k]
			if sameJSONValue(va, vb) {
				continue
			}
			if looksLikeNoise(va) && looksLikeNoise(vb) {
				d.NoiseKeys = append(d.NoiseKeys, k)
				continue
			}
			vd := ValueDiff{
				Key:       k,
				KindA:     jsonKind(va),
				KindB:     jsonKind(vb),
				PreviewA:  valuePreview(va),
				PreviewB:  valuePreview(vb),
				Sensitive: isSensitiveKey(k),
			}
			d.ValueDiffs = append(d.ValueDiffs, vd)
		}
	} else {
		// JSON이 아님(HTML/텍스트): 길이와 동일 여부만 비교할 수 있다.
		d.SameShape = strings.TrimSpace(bodyA) == strings.TrimSpace(bodyB)
	}

	sort.Strings(d.KeysOnlyInA)
	sort.Strings(d.KeysOnlyInB)
	sort.Strings(d.NoiseKeys)

	// 열거 가능 판정: 상태 코드가 다르거나 키 집합이 다름. 순수한 길이의 미세한 차이는 치지 않는다.
	// 상태 코드를 알 수 없으면 판정에 참여하지 않는다(0==0을 「상태 코드 동일」로 둔갑시켜서는 안 됨).
	d.Enumerable = (d.StatusKnown && !d.SameStatus) ||
		len(d.KeysOnlyInA) > 0 || len(d.KeysOnlyInB) > 0

	switch {
	case !d.StatusKnown:
		d.Note = "**상태 코드 알 수 없음**(제공되지 않았고 응답에 HTTP 헤더도 없음) — 먼저 키 집합 차이를 보세요." +
			"열거 가능 여부를 판단하려면 상태 코드를 넘기거나 curl -i로 전체 응답을 저장하세요."
	case !d.SameStatus:
		d.Note = "상태 코드가 다름 — 하나가 200이고 다른 하나가 403/404이며 **같은 신원**으로 접근한 것이라면," +
			"그 객체가 현재 신원에게 보이는 정도가 다르다는 뜻입니다(수평 권한 우회 또는 열거 가능)."
	case len(d.KeysOnlyInA) > 0 || len(d.KeysOnlyInB) > 0:
		d.Note = "키 집합이 다름 — 추가된 필드는 흔히 **원래 보면 안 되는 필드**입니다(권한 우회로 얻은 데이터)." +
			"추가된 키가 무엇인지 보세요."
	case len(d.ValueDiffs) > 0:
		d.Note = "구조는 같고 값이 다름 — 차이 필드가 권한/상태 유형(role/status/owner/level)이면," +
			"같은 인터페이스가 다른 객체에 다른 내용을 반환했다는 뜻입니다(권한 우회). 값이 비즈니스 데이터 자체라면 정상입니다."
	default:
		d.Note = "구조적 차이 없음(차이가 모두 잡음 필드에 있음) — 두 요청의 응답은 의미상 동등합니다."
	}
	return d
}

// parseJSONObject는 body를 JSON 객체로 파싱해 본다.
func parseJSONObject(body string) (map[string]any, bool) {
	body = strings.TrimSpace(body)
	if body == "" || (body[0] != '{' && body[0] != '[') {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		return nil, false
	}
	return m, true
}

// sortedKeys는 정렬된 키를 반환한다.
func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// sameJSONValue는 두 JSON 값이 같은지 판단한다.
//
// **타입에 민감하다**: 숫자 1과 문자열 "1"은 같지 않다(fmt.Sprintf로 비교하면 같다고 판정하는데
// 이는 잘못이며, 모델이 「필드 타입이 바뀜」이라는 구조적 차이를 놓치게 된다). 객체/배열은 DeepEqual을 쓴다
// (map의 fmt 출력 순서는 무작위라 바이트 단위로 비교하면 오판한다).
func sameJSONValue(a, b any) bool {
	if jsonKind(a) != jsonKind(b) {
		return false
	}
	switch av := a.(type) {
	case float64:
		bv, ok := b.(float64)
		return ok && av == bv
	case nil:
		return true
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	default:
		return reflect.DeepEqual(a, b)
	}
}

// noiseValuePatterns는 「값이 노이즈처럼 생겼는지」의 판단 기준이다.
//
// 키 이름이 아니라 **값의 형태**를 매칭한다. 타임스탬프/id류 필드는 키 이름이 제각각이라
// (created_at / ts / requestId / _id / trace…) 키 이름으로 걸러 내면 빠뜨린다.
var noiseValuePatterns = []string{
	`^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}`, // ISO 타임스탬프
	`^\d{10,13}$`, // 밀리초/초 단위 타임스탬프
	`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`, // UUID
	`^[0-9a-f]{16,}$`,            // 긴 16진수(trace id / hash)
	`^[A-Za-z0-9+/]{20,}={0,2}$`, // base64 문자열
}

// noiseValueRe는 noiseValuePatterns를 컴파일한 것이다(패키지 수준 초기화로 호출마다 재컴파일하지 않음).
var noiseValueRe = func() []*regexp.Regexp {
	out := make([]*regexp.Regexp, 0, len(noiseValuePatterns))
	for _, p := range noiseValuePatterns {
		if re, err := regexp.Compile(p); err == nil {
			out = append(out, re)
		}
	}
	return out
}()

// looksLikeNoise는 값이 「노이즈처럼 생겼는지」 판단한다.
//
// **양쪽 모두** 노이즈처럼 생겨야 노이즈 차이로 친다(한쪽만 노이즈 같으면 다른 쪽 값은 의미가 있다는 뜻).
func looksLikeNoise(v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for _, re := range noiseValueRe {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// sensitiveWords는 「이 단어만으로 자격 증명이라 판정하기에 충분한」 단어다.
//
// `key`와 `session`은 일부러 **포함하지 않는다**:
//   - 단독 `key`는 대개 업무 필드다(cache_key / sort_key / object_key / key_id)
//   - 단독 `session`도 마찬가지다(session_count / session_duration)
//
// 오판의 대가는 **해롭다**. 실제 값이 지워지고, 모델은 차이 내용을 볼 수 없어 판단을 내리지 못한다.
// 이 두 단어는 아래의 한정 규칙으로 처리한다(api_key / session_id).
var sensitiveWords = map[string]bool{
	"token": true, "jwt": true, "password": true, "passwd": true, "pwd": true,
	"passphrase": true, "secret": true, "credential": true, "credentials": true,
	"cookie": true, "authorization": true,
	// 전체 대문자 붙여쓰기 형태(APIKEY / SECRETKEY). 분해하면 한 단어가 된다.
	"apikey": true, "secretkey": true, "privatekey": true, "accesskey": true,
	"authkey": true, "sessionkey": true, "clientsecret": true,
}

// keyQualifiers는 「key 앞에 이 단어가 붙어야 자격 증명으로 치는」 한정어다.
var keyQualifiers = map[string]bool{
	"api": true, "secret": true, "private": true, "access": true,
	"encryption": true, "signing": true, "master": true, "client": true,
	"app": true, "csrf": true, "xsrf": true, "auth": true,
}

// sensitiveSuffixes는 「session/auth 뒤에 이 단어가 붙어야 자격 증명으로 치는」 접미어다.
// session_count / session_duration은 포함하지 않는다. 업무 집계이지 자격 증명이 아니다.
var sensitiveSuffixes = map[string]bool{
	"id": true, "key": true, "token": true, "value": true,
	"secret": true, "header": true, "credential": true,
}

// isSensitiveKey는 키 이름이 자격 증명류처럼 보이는지 판단한다.
func isSensitiveKey(k string) bool {
	words := splitKeyWords(k)
	for i, w := range words {
		if sensitiveWords[w] {
			return true
		}
		if w == "key" && i > 0 && keyQualifiers[words[i-1]] {
			return true
		}
		if (w == "session" || w == "auth") && i+1 < len(words) && sensitiveSuffixes[words[i+1]] {
			return true
		}
	}
	return false
}

// splitKeyWords는 키 이름 하나를 소문자 단어들로 나눈다.
//
// 분할 지점은 세 종류이며 하나도 빠져서는 안 된다:
//   - 구분자: access_token → [access, token]
//   - 카멜 표기 전환: accessToken → [access, token]
//   - 대문자열 끝에 소문자가 이어짐: APIKey → [api, key]
//
// 끝의 숫자는 떼어 낸다(token2 → token). 필드에 번호를 붙이는 백엔드가 많다.
func splitKeyWords(k string) []string {
	var parts []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			parts = append(parts, strings.TrimRight(string(cur), "0123456789"))
			cur = cur[:0]
		}
	}
	runes := []rune(k)
	for i, ch := range runes {
		if ch == '_' || ch == '-' || ch == '.' || ch == ' ' {
			flush()
			continue
		}
		if unicode.IsUpper(ch) && len(cur) > 0 {
			prev := cur[len(cur)-1]
			var next rune
			if i+1 < len(runes) {
				next = runes[i+1]
			}
			// 대문자열 뒤에 소문자가 옴 → 현재 글자 앞에서 끊는다(APIKey → API | Key)
			if unicode.IsUpper(prev) && unicode.IsLower(next) {
				flush()
			} else if !unicode.IsUpper(prev) {
				// 일반적인 카멜 표기(accessToken → access | Token)
				flush()
			}
		}
		cur = append(cur, ch)
	}
	flush()
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		out = append(out, strings.ToLower(p))
	}
	return out
}

// jsonKind는 JSON 값의 타입 이름을 반환한다.
func jsonKind(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "bool"
	case nil:
		return "null"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	default:
		return "unknown"
	}
}

// valuePreview는 값의 미리보기를 만든다(60자로 자름).
func valuePreview(v any) string {
	s := fmt.Sprintf("%v", v)
	if len(s) > 60 {
		return s[:60] + "…"
	}
	return s
}

// diffResponses는 diff 명령 하나를 조립해(또는 바로 diff를 계산해) 모델에 넘긴다.
//
// **명령 조립/파일 읽기만 하고 직접 요청을 보내지 않는다**. scan_with_nuclei, auth_request와 같은
// 패턴이다. 요청은 모두 Bash가 보내므로 트래픽 녹화, 승인 통제, 감사가 모두 자동으로 적용된다.
// 플랫폼이 직접 요청을 보내면 통제 체인 전체를 우회한다.
//
// 두 가지 모드:
//
//	a) 파일 모드(file_a/file_b): 도구가 파일을 읽어 바로 계산한다. 네트워크 0, 스크립트 0.
//	b) URL 모드(url_a/url_b): 도구가 작업 디렉터리에 차분 스크립트를 쓰고
//	   「응답 두 개 가져오기 + 차분」 명령 하나를 반환한다.
func (t *ToolSet) diffResponses() actool.CoreTool {
	return readTool(
		"diff_responses",
		"두 HTTP 응답의 **구조적 차이**를 비교합니다(권한 우회/열거 가능/상태 머신 세 가지 판단의 공통 기반).\n"+
			"사용법은 둘 중 하나:\n"+
			"  A) 두 응답을 이미 파일로 저장함 → file_a / file_b를 줌(작업 디렉터리 기준 상대 경로,"+
			"절대 경로도 허용. curl -i로 저장한 전체 응답은 HTTP 헤더를 자동으로 떼고 상태 코드를 추출)\n"+
			"  B) 아직 가져오지 않음 → url_a / url_b(+ 선택적 header_a/header_b)를 주면 도구가"+
			"「두 응답을 가져와 차분하는」 명령을 생성해 Bash에 넘깁니다\n"+
			"출력: 상태 코드 동일 여부, JSON 최상위 키 집합의 차집합(**한쪽에만 있는 키가 흔히 권한 우회로 얻은 필드**),"+
			"같은 이름 필드의 값 차이(타임스탬프/id처럼 보이는 값은 잡음으로 표시해 생략, 자격 증명 필드의 값은 삭제),"+
			"그리고 「이 차이가 열거 가능을 뒷받침하는지」 판단.\n"+
			"**차이 자체는 취약점이 아닙니다** — 도구가 타임스탬프/trace id/무작위 문자열 같은 잡음을 걸렀으니, 남은 것은 의미를 보고 판단하세요.",
		obj(map[string]any{
			"file_a":     str("응답 A 파일 경로(이미 가져온 응답 본문; 상대 경로는 이번 run의 작업 디렉터리 기준)"),
			"file_b":     str("응답 B 파일 경로"),
			"url_a":      str("응답 A의 URL(응답을 아직 가져오지 않았을 때)"),
			"url_b":      str("응답 B의 URL"),
			"header_a":   str("요청 A의 인증 헤더(예: 'Authorization: Bearer xxx', 선택)"),
			"header_b":   str("요청 B의 인증 헤더(선택)"),
			"user_agent": str("사용자 정의 User-Agent(선택. 생략하면 curl 기본 UA. URL 모드(url_a/url_b)에서만 적용되며 A, B 두 요청에 동시에 적용됨. 양쪽 UA가 달라야 하면 header_a/header_b로 User-Agent를 각각 넘기세요 — -H가 -A보다 우선. User-Agent 헤더만 덮어쓰며 다른 헤더는 바꾸지 않음. 출력 가능한 ASCII만, ≤1024바이트)"),
			"status_a":   intp("응답 A의 상태 코드(알면 입력, 선택)"),
			"status_b":   intp("응답 B의 상태 코드(선택)"),
		}),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var a diffArgs
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("파라미터 파싱 실패: " + err.Error()), nil
			}
			ua, uaErr := normalizeToolUserAgent(a.UserAgent)
			if uaErr != nil {
				return actool.Errorf(uaErr.Error()), nil
			}

			hasFiles := strings.TrimSpace(a.FileA) != "" && strings.TrimSpace(a.FileB) != ""
			hasURLs := strings.TrimSpace(a.URLA) != "" && strings.TrimSpace(a.URLB) != ""
			if !hasFiles && !hasURLs {
				return actool.Errorf("file_a+file_b(기존 응답 파일) 또는 url_a+url_b(아직 가져오지 않음)를 주세요"), nil
			}

			workDir := intercept.ReviewWorkingDirectory(ctx)

			if hasFiles {
				// 파일이 이미 손에 있음: 파일을 바로 읽어 diff를 계산한다(네트워크도 스크립트 작성도 없음).
				bodyA, statusA, err := readResponseFile(workDir, a.FileA)
				if err != nil {
					return actool.Errorf("응답 A 읽기 실패: " + err.Error()), nil
				}
				bodyB, statusB, err := readResponseFile(workDir, a.FileB)
				if err != nil {
					return actool.Errorf("응답 B 읽기 실패: " + err.Error()), nil
				}
				// 모델이 상태 코드를 명시했으면 그것을 기준으로 한다(파일 헤더의 값은 중간 계층이 고쳐 썼을 수 있음).
				if a.StatusA != 0 {
					statusA = a.StatusA
				}
				if a.StatusB != 0 {
					statusB = a.StatusB
				}
				d := diffResponse(statusA, statusB, bodyA, bodyB)
				return jsonResult(map[string]any{
					"diff":   d,
					"source": fmt.Sprintf("파일 %s / %s 읽음", a.FileA, a.FileB),
					"note": "출력은 JSON입니다: 상태 코드, 키 집합 차집합, 값 차이(잡음 필터링, 자격 증명 삭제)," +
						"열거 가능 여부. **차이 자체는 취약점이 아닙니다** — 의미를 보고 판단하세요" +
						"(추가된 키는 흔히 권한 우회로 얻은 데이터).",
				})
			}

			// 아직 응답을 가져오지 않음: 차분 스크립트를 둘 작업 디렉터리가 필요하다.
			if workDir == "" {
				return actool.Errorf("이번 run에 작업 디렉터리가 연결되지 않아 차분 스크립트를 쓸 수 없습니다 —" +
					"파일 모드로 바꾸세요(먼저 Bash로 두 응답을 가져와 파일로 저장한 뒤 file_a/file_b를 줌)"), nil
			}
			if err := os.MkdirAll(workDir, 0o755); err != nil {
				return actool.Errorf("작업 디렉터리 생성 실패: " + err.Error()), nil
			}
			scriptPath, err := WriteDiffScript(workDir)
			if err != nil {
				return actool.Errorf("차분 스크립트 쓰기 실패: " + err.Error()), nil
			}
			a.UserAgent = ua
			cmd := buildDiffScript(a, scriptPath, workDir)
			return jsonResult(map[string]any{
				"run_with_bash": cmd,
				"script_path":   scriptPath,
				"note": "Bash 도구로 위 명령을 실행하세요(응답을 두 번 가져와 구조적 차분을 함). 출력은 JSON입니다." +
					"**차이 자체는 취약점이 아닙니다** — 의미를 보고 판단하세요.",
			})
		},
	)
}

// maxResponseFileBytes는 차분 파일 모드의 파일당 읽기 상한이다(16MB).
const maxResponseFileBytes = 16 << 20

// readResponseFile은 응답 파일 하나를 읽어 (응답 본문, 상태 코드)를 반환한다.
//
// 오류 허용: 파일이 `curl -i`로 저장한 전체 응답(HTTP 헤더 포함)이면 헤더를 떼어 내고
// 상태 줄에서 상태 코드를 얻는다. 모델이 상태 코드를 명시했으면 그것을 기준으로 한다.
func readResponseFile(workDir, p string) (string, int, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", 0, fmt.Errorf("경로가 비어 있습니다")
	}
	full := p
	if !filepath.IsAbs(p) {
		if workDir == "" {
			return "", 0, fmt.Errorf("작업 디렉터리가 연결되지 않아 상대 경로 %q을(를) 해석할 수 없습니다. 절대 경로를 주세요", p)
		}
		full = filepath.Join(workDir, p)
	}
	// 먼저 Stat으로 종류를 판별한 뒤 연다. 쓰기 쪽이 없는 FIFO를 open(2)하면 쓰기 쪽이 나타날 때까지 블로킹되어
	// Stat이 영영 실행되지 않는다. 멈춤 방지 검사는 반드시 열기 전에 해야 한다.
	if st, err := os.Stat(full); err == nil && !st.Mode().IsRegular() {
		return "", 0, fmt.Errorf("%q은(는) 일반 파일이 아니어서 읽기를 거부합니다", p)
	}
	f, err := os.Open(full)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if !st.Mode().IsRegular() {
		return "", 0, fmt.Errorf("%q은(는) 일반 파일이 아니어서 읽기를 거부합니다", p)
	}
	if st.Size() > maxResponseFileBytes {
		return "", 0, fmt.Errorf("응답 파일이 너무 큽니다(%d바이트, 상한 %d): 관련 부분만 잘라 비교하세요", st.Size(), maxResponseFileBytes)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxResponseFileBytes+1))
	if err != nil {
		return "", 0, err
	}
	if len(b) > maxResponseFileBytes {
		return "", 0, fmt.Errorf("응답 파일이 %d바이트 상한을 넘습니다", maxResponseFileBytes)
	}
	body, status := stripHTTPHeader(string(b))
	return body, status, nil
}

// stripHTTPHeader는 응답 파일 앞부분의 HTTP 헤더를 떼어 내고 (응답 본문, 상태 코드)를 반환한다.
//
// 상태 코드를 얻지 못하면 0(= 알 수 없음)을 반환하고 추측하지 않는다.
func stripHTTPHeader(raw string) (string, int) {
	trimmed := strings.TrimLeft(raw, " \t\r\n")
	if !strings.HasPrefix(trimmed, "HTTP/") {
		return raw, 0
	}
	// 상태 줄: HTTP/1.1 200 OK
	firstNL := strings.IndexAny(trimmed, "\r\n")
	if firstNL < 0 {
		return raw, 0
	}
	statusLine := trimmed[:firstNL]
	fields := strings.Fields(statusLine)
	status := 0
	if len(fields) >= 2 {
		if n, err := strconv.Atoi(fields[1]); err == nil {
			status = n
		}
	}
	rest := trimmed[firstNL:]
	// 헤더와 본문의 구분(빈 줄)을 찾는다
	for _, sep := range []string{"\r\n\r\n", "\n\n", "\r\r"} {
		if i := strings.Index(rest, sep); i >= 0 {
			return rest[i+len(sep):], status
		}
	}
	return raw, status
}

// diffScriptName은 Agent 작업 디렉터리에 있는 차분 스크립트의 파일 이름이다.
//
// 스크립트는 플랫폼이 런타임에 쓰고(WriteDiffScript 참고) agent는 실행만 한다.
const diffScriptName = "resp_diff.py"

// buildDiffScript는 「응답 두 개 가져오기 + 차분」 shell 명령을 생성한다.
//
// 핵심 세 가지:
//   - 응답 본문은 **작업 디렉터리** 아래 파일에 저장한다(/tmp가 아님. 플랫폼 규약: 중간 산출물은 /tmp에 두지 않는다).
//   - 상태 코드는 curl의 -w '%{http_code}'로 얻어 스크립트 인자로 전달한다.
//   - URL/인증 헤더는 모두 POSIX 작은따옴표로 이스케이프한다. 인증 헤더에는 따옴표가 흔히 들어 있다.
func buildDiffScript(a diffArgs, scriptPath, workDir string) string {
	// issue #52: header 값은 normalizeHeaderValue를 거쳐(인쇄 가능한 ASCII + @ 접두사 거부)
	// CRLF 헤더 인젝션과 curl @file을 통한 로컬 파일 읽기 유출을 막는다.
	if a.HeaderA != "" {
		if _, err := normalizeHeaderValue(a.HeaderA); err != nil {
			return "echo ERROR: header_a " + fmt.Sprintf("%q", err.Error())
		}
	}
	if a.HeaderB != "" {
		if _, err := normalizeHeaderValue(a.HeaderB); err != nil {
			return "echo ERROR: header_b " + fmt.Sprintf("%q", err.Error())
		}
	}
	bodyA := filepath.Join(workDir, "resp_a_body")
	bodyB := filepath.Join(workDir, "resp_b_body")
	fetch := func(url, header, out string) string {
		parts := []string{"curl", "-sS", "--max-time", "20"}
		if a.UserAgent != "" {
			parts = append(parts, "-A", quoteShell(a.UserAgent))
		}
		parts = append(parts, "-o", quoteShell(out), "-w", "%{http_code}", quoteShell(url))
		if strings.TrimSpace(header) != "" {
			parts = append(parts, "-H", quoteShell(header))
		}
		return strings.Join(parts, " ")
	}
	return fmt.Sprintf(
		"S=$(%s) ; T=$(%s) ; python3 %s %s %s \"$S\" \"$T\"",
		fetch(a.URLA, a.HeaderA, bodyA),
		fetch(a.URLB, a.HeaderB, bodyB),
		quoteShell(scriptPath), quoteShell(bodyA), quoteShell(bodyB))
}

// quoteShell은 값 하나를 POSIX 작은따옴표로 감싼다(내부 작은따옴표는 '\”로 이스케이프).
func quoteShell(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// WriteDiffScript는 차분 스크립트를 작업 디렉터리에 쓰고 스크립트 경로를 반환한다.
//
// 스크립트는 표준 라이브러리 json을 쓰며(서드파티 의존 없음) Go 측 diffResponse와 같은 일을 한다:
// 상태 코드/키 집합 차집합/값 차이를 계산하고, 노이즈 필드를 걸러 내고, 자격 증명류 필드의 값을 지운다.
//
// 두 구현은 반드시 등가여야 한다. agent/tools_diff_test.go에 python을 실제로 실행하는 대조 테스트가 있다.
func WriteDiffScript(dir string) (string, error) {
	path := filepath.Join(dir, diffScriptName)
	if err := os.WriteFile(path, []byte(diffScriptSource), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// diffScriptSource는 차분 스크립트의 소스 코드다(Go 측 로직과 등가).
const diffScriptSource = `#!/usr/bin/env python3
"""응답 구조적 차분(diff_responses 도구의 실행부).

사용법: resp_diff.py <파일A> <파일B> [상태코드A] [상태코드B]
파일 내용은 응답 본문(또는 curl -i의 전체 응답이며 헤더는 자동 제거). 상태 코드는 선택.
출력 JSON: 상태 코드, 키 집합 차집합, 값 차이(타임스탬프/id 같은 잡음 제거, 자격 증명 필드 삭제), 열거 가능 여부.
"""
import json, re, sys

NOISE = [
    re.compile(r"^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}"),
    re.compile(r"^\d{10,13}$"),
    re.compile(r"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$"),
    re.compile(r"^[0-9a-f]{16,}$"),
    re.compile(r"^[A-Za-z0-9+/]{20,}={0,2}$"),
]
SENSITIVE_WORDS = {
    "token", "jwt", "password", "passwd", "pwd", "passphrase", "secret",
    "credential", "credentials", "cookie", "authorization",
    "apikey", "secretkey", "privatekey", "accesskey", "authkey",
    "sessionkey", "clientsecret",
}
KEY_QUALIFIERS = {
    "api", "secret", "private", "access", "encryption", "signing",
    "master", "client", "app", "csrf", "xsrf", "auth",
}
SENSITIVE_SUFFIXES = {
    "id", "key", "token", "value", "secret", "header", "credential",
}


def split_words(k):
    """키 이름을 소문자 단어로 분리: 구분자 / 카멜 케이스 전환 / 대문자 뒤 소문자가 모두 경계."""
    parts, cur = [], []

    def flush():
        if cur:
            parts.append("".join(cur).rstrip("0123456789"))
            del cur[:]

    runes = list(k)
    for i, ch in enumerate(runes):
        if ch in "_-. ":
            flush()
            continue
        if ch.isupper() and cur:
            prev = cur[-1]
            nxt = runes[i + 1] if i + 1 < len(runes) else ""
            if prev.isupper() and nxt.islower():
                flush()
            elif not prev.isupper():
                flush()
        cur.append(ch)
    flush()
    return [p.lower() for p in parts if p]


def is_sensitive_key(k):
    words = split_words(k)
    for i, w in enumerate(words):
        if w in SENSITIVE_WORDS:
            return True
        if w == "key" and i > 0 and words[i - 1] in KEY_QUALIFIERS:
            return True
        if w in ("session", "auth") and i + 1 < len(words) and words[i + 1] in SENSITIVE_SUFFIXES:
            return True
    return False


def load(p):
    try:
        with open(p, "rb") as f:
            return f.read().decode("utf-8", "replace")
    except OSError:
        return ""


def strip_http_header(raw):
    t = raw.lstrip(" \t\r\n")
    if not t.startswith("HTTP/"):
        return raw, 0
    i = t.find("\n")
    if i < 0:
        return raw, 0
    fields = t[:i].split()
    status = 0
    if len(fields) >= 2:
        try:
            status = int(fields[1])
        except ValueError:
            status = 0
    rest = t[i:]
    for sep in ("\r\n\r\n", "\n\n", "\r\r"):
        j = rest.find(sep)
        if j >= 0:
            return rest[j + len(sep):], status
    return raw, status


def as_obj(s):
    s = s.strip()
    if not s or s[0] not in "{[":
        return None
    try:
        v = json.loads(s)
    except ValueError:
        return None
    return v if isinstance(v, dict) else None


def kind(v):
    if v is None: return "null"
    if isinstance(v, bool): return "bool"
    if isinstance(v, (int, float)): return "number"
    if isinstance(v, str): return "string"
    if isinstance(v, dict): return "object"
    if isinstance(v, list): return "array"
    return "unknown"


def same_value(a, b):
    if kind(a) != kind(b):
        return False
    if kind(a) == "number":
        return float(a) == float(b)
    return a == b


def is_noise(v):
    if not isinstance(v, str):
        return False
    s = v.strip()
    if not s:
        return False
    return any(r.match(s) for r in NOISE)


def preview(v, limit=60):
    s = str(v)
    return s if len(s) <= limit else s[:limit] + "…"


def main():
    if len(sys.argv) < 3:
        print(json.dumps({"error": "사용법: resp_diff.py <파일A> <파일B> [상태코드A] [상태코드B]"}))
        return 1
    sa = int(sys.argv[3]) if len(sys.argv) > 3 else 0
    sb = int(sys.argv[4]) if len(sys.argv) > 4 else 0
    raw_a, raw_b = load(sys.argv[1]), load(sys.argv[2])
    a, st_a = strip_http_header(raw_a)
    b, st_b = strip_http_header(raw_b)
    if sa == 0:
        sa = st_a
    if sb == 0:
        sb = st_b
    status_known = sa != 0 or sb != 0
    out = {
        "status_a": sa, "status_b": sb,
        "status_known": status_known,
        "same_status": sa == sb,
        "len_a": len(a), "len_b": len(b),
        "keys_only_in_a": [], "keys_only_in_b": [],
        "same_shape": False, "value_diffs": [], "noise_keys": [],
    }
    oa, ob = as_obj(a), as_obj(b)
    if oa is not None and ob is not None:
        ka, kb = set(oa), set(ob)
        out["keys_only_in_a"] = sorted(ka - kb)
        out["keys_only_in_b"] = sorted(kb - ka)
        out["same_shape"] = not out["keys_only_in_a"] and not out["keys_only_in_b"]
        for k in sorted(ka & kb):
            va, vb = oa[k], ob[k]
            if same_value(va, vb):
                continue
            if is_noise(va) and is_noise(vb):
                out["noise_keys"].append(k)
                continue
            d = {"key": k, "kind_a": kind(va), "kind_b": kind(vb),
                 "preview_a": preview(va), "preview_b": preview(vb),
                 "sensitive": is_sensitive_key(k)}
            out["value_diffs"].append(d)
    else:
        out["same_shape"] = a.strip() == b.strip()
    out["enumerable"] = ((status_known and not out["same_status"])
                         or bool(out["keys_only_in_a"]) or bool(out["keys_only_in_b"]))
    if not status_known:
        out["note"] = "상태 코드 알 수 없음 — 먼저 키 집합 차이를 보세요. 열거 가능 여부를 판단하려면 상태 코드를 넘기거나 curl -i로 전체 응답을 저장하세요"
    elif not out["same_status"]:
        out["note"] = "상태 코드가 다름 — 같은 신원으로 다른 객체에 접근한 것이면 권한 우회 또는 열거 가능일 수 있음"
    elif out["keys_only_in_a"] or out["keys_only_in_b"]:
        out["note"] = "키 집합이 다름 — 추가된 필드는 흔히 보면 안 되는 데이터(권한 우회)"
    elif out["value_diffs"]:
        out["note"] = "구조는 같고 값이 다름 — 차이 필드가 권한/상태 유형인지 확인"
    else:
        out["note"] = "구조적 차이 없음"
    print(json.dumps(out, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
`
