package report

import (
	"strings"
	"unicode/utf8"
)

// cleanText는 임의 출처의 텍스트를 UTF-8 산출물(Markdown / OOXML)에 안전히 쓸 수 있게 한다:
//   - 잘못된 UTF-8 바이트 시퀀스는 U+FFFD로 바꿔 하류가 인코딩을 추측할 때 전체가 깨지지 않게 함.
//   - XML 1.0이 허용하지 않는 제어 문자(\x00-\x08, \x0B, \x0C, \x0E-\x1F, \x7F) 제거.
//     아니면 Word가 「내용에 문제 있음」 경고를 내거나 글자를 조용히 버린다.
//
// 탭/줄바꿈/CR은 보존. 멱등.
func cleanText(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return r
		case r < 0x20 || r == 0x7f:
			return -1
		}
		return r
	}, s)
}

// truncateUTF8은 s를 maxBytes 바이트 이하로 자르되 멀티바이트 문자를 끊지 않는다.
// 바이트로 자르면 한자의 UTF-8 시퀀스가 반으로 갈려 잘못된 UTF-8이 된다 — zip이 UTF-8 플래그를
// 세우지 않아 Windows/WinRAR가 CP437/GBK로 해석해 깨진다(실측 86/192건 적중).
func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}
