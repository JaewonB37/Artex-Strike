package server

import (
	"net/url"
	"strings"
)

// attachmentDisposition은 옛 클라이언트가 해석할 수 있으면서 중국어/한국어 이름도 올바로 담는
// Content-Disposition 헤더를 만든다. filename=에는 ASCII 대비만(비 ASCII는 _),
// 원래 이름은 RFC 5987의 filename*(UTF-8 퍼센트 인코딩)로 보내 다운로드 이름이 깨지지 않게 한다.
func attachmentDisposition(name string) string {
	if name == "" {
		name = "download"
	}
	ascii := strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	if ascii == "" || ascii == "_" {
		ascii = "download"
	}
	if ascii == name {
		return `attachment; filename="` + ascii + `"`
	}
	return `attachment; filename="` + ascii + `"; filename*=UTF-8''` + url.PathEscape(name)
}
