package i18n

// 역방향 위치 지정: DB에 저장했거나 이어 붙인 중국어 문구를 UI에 반환하기 전에 현재 인스턴스 언어로 번역한다.
//
// 구조: locales/zh-CN.json의 srv.* 키 값이 코드에 나온 중국어 리터럴이다(web/.i18n-sweep/harvest_srv.py가
// 수집). 실행 때 「중국어 리터럴 → 키」 역조회 표와 길이 내림차순 교대 정규식을 만든다. LocalizeZh는
// 메시지 전체에 부분 문자열 치환을 해 완전한 오류 문구와 fmt.Errorf로 이은 정적 조각 모두를 잡는다.
//
// srv.* 접두 키만 처리해 업무 사전의 짧은 문구(「取消」 등)가 사용자 데이터를 잘못 바꾸지 않게 한다.

import (
	"regexp"
	"sort"
	"strings"
	"sync"
)

const revPrefix = "srv."

var (
	revOnce sync.Once
	revMap  map[string]string // zh literal -> key
	revRe   *regexp.Regexp
)

func buildRev() {
	revMap = map[string]string{}
	src := dicts["zh-CN"]
	lits := make([]string, 0, len(src))
	for k, v := range src {
		if !strings.HasPrefix(k, revPrefix) || v == "" {
			continue
		}
		revMap[v] = k
		lits = append(lits, regexp.QuoteMeta(v))
	}
	if len(lits) == 0 {
		return
	}
	// 긴 것 우선: 「최장 일치」를 보장한다(조각 치환 때 짧은 단어가 먼저 먹지 않게).
	sort.Slice(lits, func(i, j int) bool { return len(lits[i]) > len(lits[j]) })
	revRe = regexp.MustCompile(strings.Join(lits, "|"))
}

var hanRe = regexp.MustCompile(`[一-鿿]`)

// LocalizeZh는 msg의 알려진 코드 중국어 문구를 locale 문구로 바꾼다. 모르거나 중국어가 없으면 그대로.
// locale이 비었거나 zh-CN이면 바로 반환(비용 0의 빠른 경로).
func LocalizeZh(locale, msg string) string {
	if msg == "" || !hanRe.MatchString(msg) {
		return msg
	}
	loc := NormalizeLocale(locale)
	if loc == "" || loc == "zh-CN" {
		return msg
	}
	if err := load(); err != nil {
		return msg
	}
	revOnce.Do(buildRev)
	if revRe == nil {
		return msg
	}
	return revRe.ReplaceAllStringFunc(msg, func(m string) string {
		return T(loc, revMap[m])
	})
}
