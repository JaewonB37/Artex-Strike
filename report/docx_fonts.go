package report

import "embed"

// 공문 3종 글꼴을 바이너리와 함께 배포(go:embed): Word로 내보낼 때 자동으로 문서에 임베드(odttf)해
// 받는 쪽이 글꼴을 설치하지 않아도 GB/T 9704대로 올바로 렌더된다. 글꼴 파일 이름은 ASCII —
// go:embed의 중국어 경로는 크로스 플랫폼 빌드/git checkout에서 불안정하다. TTF 내부 family 이름
// (docx에서 참조하는 것)은 여전히 仿宋_GB2312 / 楷体_GB2312 / 方正小标宋_GBK(fc-scan 실측).
// 저작권: 세 글꼴은 사용자가 제공한 공문 표준 글꼴 패키지이며 이 플랫폼이 내보내는 보고서에만 함께 배포.
//
//go:embed fonts/fangsong_gb2312.ttf fonts/kaiti_gb2312.ttf fonts/fzxiaobiaosong_gbk.ttf
var gongwenFontFS embed.FS

// embedGongwenFonts는 공문 3종 글꼴을 문서에 건다. 글꼴 하나의 로드 실패는 건너뛰고 오류를 내지 않는다 —
// 글꼴이 없으면 「글꼴 이름 참조」로 퇴화(받는 쪽에 글꼴이 있으면 정상)하며 내보내기 전체를 실패시키면 안 된다.
func embedGongwenFonts(d *Docx) {
	for _, e := range []struct{ name, file string }{
		{"仿宋_GB2312", "fonts/fangsong_gb2312.ttf"},
		{"楷体_GB2312", "fonts/kaiti_gb2312.ttf"},
		{"方正小标宋_GBK", "fonts/fzxiaobiaosong_gbk.ttf"},
	} {
		if b, err := gongwenFontFS.ReadFile(e.file); err == nil {
			d.EmbedFont(e.name, b)
		}
	}
}
