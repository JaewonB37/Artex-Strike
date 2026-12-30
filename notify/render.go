package notify

import (
	"strings"
	"unicode/utf8"
)

const ellipsis = "…"

// TruncateBytes는 s를 max 바이트 이하로 자르되 유효한 UTF-8을 보장하고 문자를 끊지 않는다.
//
// 문자 경계로 잘라야 하는 이유: discord 그룹 봇의 markdown은 4096 **바이트** 강한 상한(문자 수 아님)이고
// 한글/중국어 한 글자는 3바이트다. 바이트로 바로 자르면 글자가 반으로 잘려 잘못된 UTF-8이 나온다 —
// 플랫폼이 전체를 거부하거나 깨진 사각형을 보인다. 여기서는 예산 위치에서 가장 가까운 rune 시작
// 바이트까지 물러난다(utf8.RuneStart로 연속 바이트 0b10xxxxxx 판정).
//
// max<=0은 제한 없음. 자른 뒤 말줄임표를 붙이되 max가 너무 작아 말줄임표도 못 담으면 붙이지 않는다.
func TruncateBytes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	budget := max - len(ellipsis)
	suffix := ellipsis
	if budget < 0 {
		// max가 말줄임표보다 짧음: 말줄임표를 포기하고 순수 절단해 결과가 max를 넘지 않게 한다.
		budget = max
		suffix = ""
	}
	cut := budget
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + suffix
}

// OneLine은 여러 줄 텍스트를 한 줄로 누른다: 모든 공백을 접고 문자 수로 자른다.
// IM 메시지의 제목 줄용 — 요약에 줄바꿈이 많아 표/제목에 바로 넣으면 레이아웃이 깨진다.
// max<=0은 길이 제한 없음.
func OneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	return TruncateRunes(s, max)
}

// TruncateRunes는 s를 max 문자(바이트 아님) 이하로 자르고 넘으면 말줄임표를 붙인다.
// max<=0은 제한 없음.
//
// TruncateBytes와의 차이는 플랫폼 기준이다: discord은 바이트, Telegram은 문자 수로 제한한다.
// 기준을 잘못 써도 오류는 안 나지만 메시지가 예상보다 훨씬 짧게 잘리므로(한 글자 = 3바이트라
// 4096바이트면 약 1365자) 두 함수를 모두 두고 채널에 따라 골라 쓴다.
func TruncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 1 {
		return string(runes[:max])
	}
	return string(runes[:max-1]) + ellipsis
}

// TruncateHTML은 HTML 조각을 문자 수로 자르되 반쪽 태그가 생기지 않게 한다.
//
// HTML을 문자로 바로 자르면 `<a href="htt` 같은 불완전 태그가 생겨, 플랫폼 파서가 전체를 거부하거나
// 뒤의 본문을 속성 값으로 삼킨다. 방법: 먼저 문자로 자른 뒤 끝에 닫히지 않은 `<`가 있으면 그 앞으로 물러난다.
//
// 태그 짝 맞추기(</b> 보충 등)는 하지 않는다: Telegram의 HTML 파서가 안 닫힌 태그를 자동으로 닫고,
// 직접 짝을 맞추려면 속성 안의 따옴표, 주석, 자기 닫힘 태그를 처리해야 해 복잡도와 이득이 맞지 않는다.
func TruncateHTML(s string, max int) string {
	if max <= 0 || len([]rune(s)) <= max {
		return s
	}
	cut := TruncateRunes(s, max)
	// 끝이 `<`로 시작하는 조각(마지막 `<` 뒤에 `>`가 없음)이면 `<` 앞으로 물러난다.
	if lt := strings.LastIndex(cut, "<"); lt >= 0 && !strings.Contains(cut[lt:], ">") {
		cut = cut[:lt]
	}
	// 끝이 잘린 HTML 엔티티(`&amp;`가 `&amp`로 잘림 등)면 역시 물러난다.
	// 엔티티만 인정하는 파서에서는 조각이 **메시지 전체**를 거부시킬 수 있다 — 길이 상한을 넘는 요약은
	// 흔하며 그 때문에 알림 전체를 잃을 가치가 없다.
	if amp := strings.LastIndex(cut, "&"); amp >= 0 && !strings.Contains(cut[amp:], ";") {
		cut = cut[:amp]
	}
	return cut
}

// packItemCount는 예산 안에 **온전히** 담을 수 있는 항목 수를 계산해 요약 메시지를 항목 단위로 담는다.
//
// 전체를 렌더하고 자르지 않고 항목 단위로 하는 이유: 절단하면 뒤쪽 항목이 사라지는데 전달 기록은
// 여전히 전달 완료로 표시된다 — 메시지에도 전달 이력에도 안 보여 취약점이 그냥 없어진다. 항목 단위면
// 못 담은 것은 DB에 남아 다음 배치가 되고, 호출 측이 받는 kept가 이 메시지에서 실제 전달된 건수다.
//
// 파라미터: maxSize<=0은 제한 없음, reserve는 머리/꼬리 예약분, size는 계량(플랫폼마다 다름: discord/slack은
// 바이트, Telegram은 문자 수 — 잘못 써도 오류가 안 나며 중국어 메시지가 상한보다 훨씬 작게 눌린다),
// render는 idx번째를 실제 텍스트로 렌더 — 길이는 내용에 따라 달라 추정할 수 없다.
//
// 최소 1을 반환한다(항목이 있으면). 항목 하나가 극단적으로 길어도 보내고 호출 측의 마지막 절단이
// 대비한다. 아니면 초장 취약점 하나가 배치 전체를 영원히 제자리에 묶는다.
func packItemCount(items []Item, maxSize, reserve int, footer string, size func(string) int, render func(Item, int) string) int {
	if maxSize <= 0 {
		return len(items)
	}
	budget := maxSize - reserve - size(footer)
	if budget < 0 {
		budget = 0
	}
	used := 0
	for i, it := range items {
		used += size(render(it, i))
		if used > budget && i > 0 {
			return i
		}
	}
	return len(items)
}

// byteSize / runeSize는 packItemCount의 두 계량 기준이다. 이름을 붙여 호출부에
// 맨 func(s string) int 클로저가 나타나지 않게 한다. 아니면 어느 기준인지 한눈에 알기 어렵다.
func byteSize(s string) int { return len(s) }
func runeSize(s string) int { return utf8.RuneCountInString(s) }

// assetLine은 자산 목록을 한 줄 표시 텍스트로 렌더하며 limit을 넘으면 나머지를 생략하고 총수를 적는다.
// 취약점 하나가 자산 수십 개에 앵커될 수 있어 모두 나열하면 메시지가 터진다.
func assetLine(assets []string, limit int) string {
	if len(assets) == 0 {
		return ""
	}
	if limit <= 0 || len(assets) <= limit {
		return strings.Join(assets, "、")
	}
	return strings.Join(assets[:limit], "、") + " 외 " + itoa(len(assets)) + " 개"
}

// itoa는 strconv.Itoa의 짧은 별칭이며 표시 텍스트 조립에만 쓰고 곳곳에서 strconv를 import하지 않게 한다.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
