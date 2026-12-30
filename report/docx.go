// Package report의 docx 하위 모듈: 손수 작성한 최소 OOXML(.docx) 생성기.
// 서드파티 문서 라이브러리를 들이지 않는다 — .docx는 본질적으로 zip + XML이며 보고서에 필요한 요소
// (제목 계층/단락/목록/표/쪽 나눔)는 작은 생성기로 충분하다. 그 대가로: 새 의존성 0, 단일 바이너리
// 철학 유지, 출력 구조 완전 통제(내장 보고서 템플릿의 글꼴/크기/표 테두리가 모두 styles.xml에 있음).
package report

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"strings"
	"time"
)

// Docx는 조립 중인 문서. 메서드가 순서대로 요소를 덧붙인다.
type Docx struct {
	buf        bytes.Buffer
	headerText string      // 머리글 텍스트(SetHeaderText. 비면 기본 「침투 테스트 보고서」)
	fonts      []docxFont  // 임베드 글꼴(EmbedFont. Encode 때 odttf로 난독화해 패키징)
	images     []docxImage // 보고서 그림(Image. Encode 때 word/media에 패키징)
	// artifactImage는 Markdown의 ![설명](artifact:<id>)를 해석한다(host 주입:
	// 작업 증거 첨부 저장소에서 이미지 바이트와 캡션을 가져옴). nil = 인라인 이미지 미지원.
	artifactImage func(id int64) (data []byte, caption string, ok bool)
}

// docxFont는 임베드할 글꼴 하나: OOXML 글꼴 이름 + TTF 원본 바이트.
type docxFont struct {
	name string
	ttf  []byte
}

// EmbedFont는 TTF를 문서에 등록하고 Encode 때 난독화해 패키징한다. 중국 공문서 3종 글꼴
// (仿宋_GB2312/楷体_GB2312/方正小标宋_GBK)은 최신 Windows, Linux에 기본 탑재되지 않아,
// 임베드하지 않으면 Word가 조용히 송체로 대체해 줄 상자와 자형이 모두 달라진다(사용자 실측
// 「행간이 전부 틀림」의 나머지 원인). 임베드하면 받는 쪽이 글꼴을 설치하지 않아도 그대로 렌더된다.
// (현재 보고서는 맑은 고딕으로 통일되어 이 임베드는 쓰지 않는다.)
func (d *Docx) EmbedFont(name string, ttf []byte) {
	d.fonts = append(d.fonts, docxFont{name: name, ttf: ttf})
}

// obfuscateFont는 ECMA-376 odttf 난독화본과 fontKey를 만든다: 무작위 GUID, TTF 앞 32바이트를
// GUID의 16바이트와 인덱스 15-(i%16) 역순으로 순환 XOR(docx4j / OpenXML SDK와 같은 알고리즘).
// Word/WPS가 열 때 fontKey로 복원한다. fontKey 형식은 {XXXXXXXX-...}.
func obfuscateFont(ttf []byte) (data []byte, key string) {
	var g [16]byte
	_, _ = rand.Read(g[:])
	g[6] = g[6]&0x0f | 0x40 // version 4
	g[8] = g[8]&0x3f | 0x80 // variant 10
	key = fmt.Sprintf("{%02X%02X%02X%02X-%02X%02X-%02X%02X-%02X%02X-%02X%02X%02X%02X%02X%02X}",
		g[0], g[1], g[2], g[3], g[4], g[5], g[6], g[7], g[8], g[9], g[10], g[11], g[12], g[13], g[14], g[15])
	out := make([]byte, len(ttf))
	copy(out, ttf)
	for i := 0; i < 32 && i < len(out); i++ {
		out[i] ^= g[15-i%16]
	}
	return out, key
}

// NewDocx는 빈 문서를 만든다(표지 뒤의 첫 제목도 호출 측이 제어).
func NewDocx() *Docx { return &Docx{} }

// SetArtifactImageResolver는 증거 첨부 이미지 해석기를 주입한다(v0.5.0).
func (d *Docx) SetArtifactImageResolver(fn func(id int64) ([]byte, string, bool)) {
	d.artifactImage = fn
}

var xmlEsc = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")

// esc는 XML을 이스케이프하고 입력을 정화한다: 잘못된 UTF-8과 XML 1.0이 금지하는 제어 문자는 Word가
// 「내용에 문제 있음」을 내거나 단락 전체가 이상하게 렌더되게 하므로 쓰기 전에 처리해야 한다(cleanText 참조).
func esc(s string) string { return xmlEsc.Replace(cleanText(s)) }

// H1/H2/H3 제목.
func (d *Docx) H1(text string) { d.heading(text, 1) }
func (d *Docx) H2(text string) { d.heading(text, 2) }
func (d *Docx) H3(text string) { d.heading(text, 3) }

func (d *Docx) heading(text string, level int) {
	fmt.Fprintf(&d.buf, `<w:p><w:pPr><w:pStyle w:val="Heading%d"/></w:pPr><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, level, esc(text))
}

// headingColored는 색이 있는 제목(심각도 색: critical 빨강/high 주황/medium 호박/low 파랑).
func (d *Docx) headingColored(text string, level int, hex string) {
	fmt.Fprintf(&d.buf, `<w:p><w:pPr><w:pStyle w:val="Heading%d"/></w:pPr><w:r><w:rPr><w:color w:val="%s"/></w:rPr><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, level, hex, esc(text))
}

// H4 4단계 제목(취약점 상세 안의 소절: 보고서 본문의 ##는 여기까지 내려 평탄화하지 않음).
func (d *Docx) H4(text string) { d.heading(text, 4) }

// Run은 리치 텍스트 조각(PRich용).
type Run struct {
	Text string
	Bold bool
	Code bool // 인라인 코드(`x`): Consolas 글꼴로 구분
}

// PRich 리치 텍스트 단락: **굵게** 수준 지원(Markdown 리치 렌더 A5의 하부). \n은 여러 단락으로.
func (d *Docx) PRich(text string) {
	for _, line := range strings.Split(text, "\n") {
		d.buf.WriteString(`<w:p>`)
		d.buf.WriteString(runsXML(parseRich(line)))
		d.buf.WriteString(`</w:p>`)
	}
}

// parseRich는 **굵게** 위에 `인라인 코드`도 지원(Consolas 글꼴로 구분, v0.4.0):
// reporter 본문에 `POST /path`, `totalRows` 표기가 많아 백틱 원문 출력은 읽기 어렵다.
func parseRich(line string) []Run {
	var out []Run
	rest := line
	for {
		i := strings.Index(rest, "`")
		if i < 0 {
			break
		}
		if i > 0 {
			out = append(out, parseBold(rest[:i])...)
		}
		rest = rest[i+1:]
		j := strings.Index(rest, "`")
		if j < 0 {
			out = append(out, Run{Text: "`"})
			break
		}
		out = append(out, Run{Text: rest[:j], Code: true})
		rest = rest[j+1:]
	}
	if len(rest) > 0 || len(out) == 0 {
		out = append(out, parseBold(rest)...)
	}
	return out
}

// parseBold는 한 줄을 **bold** 기준으로 Run 순서열로 나눈다. 짝 안 맞는 **는 문자 그대로 처리.
func parseBold(line string) []Run {
	var runs []Run
	rest := line
	bold := false
	for {
		i := strings.Index(rest, "**")
		if i < 0 {
			break
		}
		if i > 0 {
			runs = append(runs, Run{Text: rest[:i], Bold: bold})
		}
		rest = rest[i+2:]
		bold = !bold
	}
	if rest != "" || len(runs) == 0 {
		runs = append(runs, Run{Text: rest, Bold: bold})
	}
	return runs
}

func runsXML(runs []Run) string {
	var b strings.Builder
	for _, r := range runs {
		var props []string
		if r.Bold {
			props = append(props, "<w:b/>")
		}
		if r.Code {
			props = append(props, `<w:rFonts w:ascii="맑은 고딕" w:hAnsi="맑은 고딕" w:eastAsia="맑은 고딕" w:cs="맑은 고딕"/>`)
		}
		rpr := ""
		if len(props) > 0 {
			rpr = "<w:rPr>" + strings.Join(props, "") + "</w:rPr>"
		}
		fmt.Fprintf(&b, `<w:r>%s<w:t xml:space="preserve">%s</w:t></w:r>`, rpr, esc(r.Text))
	}
	return b.String()
}

// P 본문 단락(\n으로 여러 단락 지원).
func (d *Docx) P(text string) {
	for _, line := range strings.Split(text, "\n") {
		fmt.Fprintf(&d.buf, `<w:p><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, esc(line))
	}
}

// Code 고정폭 코드 블록(증거/PoC용): 음영+왼쪽 세로선, Consolas, 공백 보존.
// 전체를 한 단락으로 합친다(줄 사이 w:br) — 줄마다 단락을 만들면 긴 JSON이 수백 개의 독립 단락으로
// 쪼개져 시각적으로 흩어진다(Kali 사용자 실측 「전부 뭉쳐 보임」의 주원인 중 하나).
func (d *Docx) Code(text string) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var b strings.Builder
	b.WriteString(`<w:p><w:pPr><w:pStyle w:val="Code"/></w:pPr>`)
	for i, line := range lines {
		if i > 0 {
			b.WriteString(`<w:r><w:br/></w:r>`)
		}
		fmt.Fprintf(&b, `<w:r><w:t xml:space="preserve">%s</w:t></w:r>`, esc(line))
	}
	b.WriteString(`</w:p>`)
	d.buf.WriteString(b.String())
}

// Hei1 공문 1단계 제목: 흑체 3호, 첫 줄 2자 들여쓰기(「一、평가 개요」 등).
func (d *Docx) Hei1(text string) {
	d.buf.WriteString(fmt.Sprintf(`<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, esc(text)))
}

// Kai2 공문 2단계 제목: 해서 3호, 첫 줄 2자 들여쓰기(「(一) 재현 절차」 등).
func (d *Docx) Kai2(text string) {
	d.buf.WriteString(fmt.Sprintf(`<w:p><w:pPr><w:pStyle w:val="Heading2"/></w:pPr><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, esc(text)))
}

// Bullet 순서 없는 목록 항목.
func (d *Docx) Bullet(text string) {
	// ind firstLine=0: Normal의 공문 첫 줄 들여쓰기를 지우고 들여쓰기는 numbering 정의에 맡김
	fmt.Fprintf(&d.buf, `<w:p><w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr><w:ind w:firstLine="0"/><w:jc w:val="both"/></w:pPr><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, esc(text))
}

// Table 머리행이 있는 표. rows와 header의 열 수가 다르면 짧은 쪽에 맞춰 채움.
func (d *Docx) Table(header []string, rows [][]string) {
	d.TableFills(header, rows, nil)
}

// TableFills 행 배경색이 있는 표: fills[i]는 i번째 데이터 행의 배경색 hex(빈 문자열 또는 범위 밖 = 배경 없음).
// 맑은 고딕 유지 + 연한 헤더(#DEEAF6) + 줄바꿈(\n) 다중 문단 지원.
func (d *Docx) TableFills(header []string, rows [][]string, fills []string) {
	var b strings.Builder
	b.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="5000" w:type="pct"/>` +
		`<w:tblCellMar><w:top w:w="80" w:type="dxa"/><w:bottom w:w="80" w:type="dxa"/><w:left w:w="120" w:type="dxa"/><w:right w:w="120" w:type="dxa"/></w:tblCellMar>` +
		`</w:tblPr><w:tblGrid>`)
	for range header {
		b.WriteString(`<w:gridCol w:w="1800"/>`)
	}
	b.WriteString(`</w:tblGrid>`)
	cell := func(text, fill string, isHeader bool) {
		sty := ""
		if fill != "" {
			sty = fmt.Sprintf(`<w:shd w:val="clear" w:fill="%s"/>`, fill)
		}
		rpr := `<w:sz w:val="20"/><w:szCs w:val="20"/>`
		if isHeader {
			rpr += `<w:b/><w:color w:val="000000"/>`
		}
		lines := strings.Split(text, "\n")
		fmt.Fprintf(&b, `<w:tc><w:tcPr>%s</w:tcPr>`, sty)
		for _, ln := range lines {
			jc := ""
			if isHeader {
				jc = `<w:jc w:val="center"/>`
			}
			fmt.Fprintf(&b, `<w:p><w:pPr><w:spacing w:line="260" w:lineRule="auto"/><w:ind w:firstLine="0"/>%s</w:pPr><w:r><w:rPr>%s</w:rPr><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, jc, rpr, esc(ln))
		}
		b.WriteString(`</w:tc>`)
	}
	b.WriteString(`<w:tr>`)
	for _, h := range header {
		cell(h, "DEEAF6", true)
	}
	b.WriteString(`</w:tr>`)
	for ri, r := range rows {
		b.WriteString(`<w:tr>`)
		fill := ""
		if ri < len(fills) {
			fill = fills[ri]
		}
		for i := range header {
			v := ""
			if i < len(r) {
				v = r[i]
			}
			cell(v, fill, false)
		}
		b.WriteString(`</w:tr>`)
	}
	b.WriteString(`</w:tbl>`)
	// OOXML은 표 뒤에 빈 단락을 요구
	b.WriteString(`<w:p/>`)
	d.buf.WriteString(b.String())
}

// PageBreak 쪽 나눔.
func (d *Docx) PageBreak() {
	d.buf.WriteString(`<w:p><w:r><w:br w:type="page"/></w:r></w:p>`)
}

// StyledP writes a paragraph with explicit font, half-point size, bold, hex color, and alignment.
func (d *Docx) StyledP(text, font string, halfPt int, bold bool, color, align string) {
	if align == "" {
		align = "left"
	}
	rpr := fmt.Sprintf(`<w:rFonts w:ascii="%s" w:hAnsi="%s" w:eastAsia="%s" w:cs="%s"/>`, esc(font), esc(font), esc(font), esc(font))
	if halfPt > 0 {
		rpr += fmt.Sprintf(`<w:sz w:val="%d"/><w:szCs w:val="%d"/>`, halfPt, halfPt)
	}
	if bold {
		rpr += `<w:b/>`
	} else {
		rpr += `<w:b w:val="0"/>`
	}
	if color != "" {
		rpr += fmt.Sprintf(`<w:color w:val="%s"/>`, color)
	}
	fmt.Fprintf(&d.buf, `<w:p><w:pPr><w:spacing w:line="260" w:lineRule="auto"/><w:ind w:firstLine="0"/><w:jc w:val="%s"/></w:pPr><w:r><w:rPr>%s</w:rPr><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, align, rpr, esc(text))
}

// TOCLine emits a Word native right-aligned dotted tab-leader table-of-contents line.
func (d *Docx) TOCLine(label, page, font string, halfPt int, bold bool) {
	rpr := fmt.Sprintf(`<w:rFonts w:ascii="%s" w:hAnsi="%s" w:eastAsia="%s" w:cs="%s"/>`, esc(font), esc(font), esc(font), esc(font))
	if halfPt > 0 {
		rpr += fmt.Sprintf(`<w:sz w:val="%d"/><w:szCs w:val="%d"/>`, halfPt, halfPt)
	}
	if bold {
		rpr += `<w:b/>`
	} else {
		rpr += `<w:b w:val="0"/>`
	}
	rpr += `<w:color w:val="000000"/>`
	fmt.Fprintf(&d.buf,
		`<w:p><w:pPr><w:tabs><w:tab w:val="right" w:leader="dot" w:pos="8800"/></w:tabs><w:spacing w:line="320" w:lineRule="auto"/><w:ind w:firstLine="0"/></w:pPr>`+
			`<w:r><w:rPr>%s</w:rPr><w:t xml:space="preserve">%s</w:t></w:r>`+
			`<w:r><w:rPr>%s</w:rPr><w:tab/><w:t>%s</w:t></w:r></w:p>`,
		rpr, esc(label), rpr, esc(page))
}

func (d *Docx) writeCellLines(b *strings.Builder, text, font string, halfPt int, bold bool, color, fill, align string) {
	sty := ""
	if fill != "" {
		sty = fmt.Sprintf(`<w:shd w:val="clear" w:fill="%s"/>`, fill)
	}
	rpr := fmt.Sprintf(`<w:rFonts w:ascii="%s" w:hAnsi="%s" w:eastAsia="%s" w:cs="%s"/><w:sz w:val="%d"/><w:szCs w:val="%d"/>`,
		esc(font), esc(font), esc(font), esc(font), halfPt, halfPt)
	if bold {
		rpr += `<w:b/>`
	}
	if color != "" {
		rpr += fmt.Sprintf(`<w:color w:val="%s"/>`, color)
	}
	fmt.Fprintf(b, `<w:tc><w:tcPr>%s</w:tcPr>`, sty)
	for _, ln := range strings.Split(text, "\n") {
		fmt.Fprintf(b, `<w:p><w:pPr><w:spacing w:line="260" w:lineRule="auto"/><w:ind w:firstLine="0"/><w:jc w:val="%s"/></w:pPr><w:r><w:rPr>%s</w:rPr><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, align, rpr, esc(ln))
	}
	b.WriteString(`</w:tc>`)
}

// BannerTable emits a 1x2 colored section banner table matching 템플릿.hwp (10% / 90%).
func (d *Docx) BannerTable(num, title, font string, halfPt int, bold bool, bgHex string) {
	var b strings.Builder
	b.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="5000" w:type="pct"/>` +
		`<w:tblCellMar><w:top w:w="100" w:type="dxa"/><w:bottom w:w="100" w:type="dxa"/><w:left w:w="120" w:type="dxa"/><w:right w:w="120" w:type="dxa"/></w:tblCellMar>` +
		`</w:tblPr><w:tblGrid><w:gridCol w:w="900"/><w:gridCol w:w="8100"/></w:tblGrid><w:tr>`)
	d.writeCellLines(&b, num, font, halfPt, true, "FFFFFF", bgHex, "center")
	d.writeCellLines(&b, title, font, halfPt, bold, "FFFFFF", bgHex, "left")
	b.WriteString(`</w:tr></w:tbl><w:p/>`)
	d.buf.WriteString(b.String())
}

// KeyValueTable emits a headerless Nx2 table matching 템플릿.hwp (20% label / 80% value).
func (d *Docx) KeyValueTable(rows [][2]string, labelFont, valFont, labelBg, valColor string) {
	var b strings.Builder
	b.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="5000" w:type="pct"/>` +
		`<w:tblCellMar><w:top w:w="80" w:type="dxa"/><w:bottom w:w="80" w:type="dxa"/><w:left w:w="120" w:type="dxa"/><w:right w:w="120" w:type="dxa"/></w:tblCellMar>` +
		`</w:tblPr><w:tblGrid><w:gridCol w:w="1800"/><w:gridCol w:w="7200"/></w:tblGrid>`)
	for _, r := range rows {
		b.WriteString(`<w:tr>`)
		d.writeCellLines(&b, r[0], labelFont, 20, false, "000000", labelBg, "center")
		d.writeCellLines(&b, r[1], valFont, 20, false, valColor, "FFFFFF", "left")
		b.WriteString(`</w:tr>`)
	}
	b.WriteString(`</w:tbl><w:p/>`)
	d.buf.WriteString(b.String())
}

// BoxTable emits a 1x1 shaded box matching 템플릿.hwp ([Request] gray box #E5E5E5).
func (d *Docx) BoxTable(text, font string, halfPt int, bgHex string) {
	var b strings.Builder
	b.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="5000" w:type="pct"/>` +
		`<w:tblCellMar><w:top w:w="90" w:type="dxa"/><w:bottom w:w="90" w:type="dxa"/><w:left w:w="140" w:type="dxa"/><w:right w:w="140" w:type="dxa"/></w:tblCellMar>` +
		`</w:tblPr><w:tblGrid><w:gridCol w:w="9000"/></w:tblGrid><w:tr>`)
	d.writeCellLines(&b, text, font, halfPt, false, "000000", bgHex, "left")
	b.WriteString(`</w:tr></w:tbl><w:p/>`)
	d.buf.WriteString(b.String())
}

// TemplateTable emits a multi-column table with exact column widths and #DEE5F6 header fill.
func (d *Docx) TemplateTable(header []string, rows [][]string, colWidths []int) {
	var b strings.Builder
	b.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="5000" w:type="pct"/>` +
		`<w:tblCellMar><w:top w:w="80" w:type="dxa"/><w:bottom w:w="80" w:type="dxa"/><w:left w:w="110" w:type="dxa"/><w:right w:w="110" w:type="dxa"/></w:tblCellMar>` +
		`</w:tblPr><w:tblGrid>`)
	for i := range header {
		w := 1800
		if i < len(colWidths) && colWidths[i] > 0 {
			w = colWidths[i]
		}
		fmt.Fprintf(&b, `<w:gridCol w:w="%d"/>`, w)
	}
	b.WriteString(`</w:tblGrid><w:tr>`)
	for _, h := range header {
		d.writeCellLines(&b, h, "함초롬바탕", 20, true, "000000", "DEE5F6", "center")
	}
	b.WriteString(`</w:tr>`)
	for _, r := range rows {
		b.WriteString(`<w:tr>`)
		for i := range header {
			v := ""
			if i < len(r) {
				v = r[i]
			}
			align := "left"
			if i == 0 || (len(header) == 4 && i == 2) {
				align = "center"
			}
			d.writeCellLines(&b, v, "함초롬바탕", 20, false, "000000", "FFFFFF", align)
		}
		b.WriteString(`</w:tr>`)
	}
	b.WriteString(`</w:tbl><w:p/>`)
	d.buf.WriteString(b.String())
}

// coverLineSpacing 표지 줄 간격: 2호 글자(≥20pt, 표지 문서 제목)는 35pt —
// 28pt exact는 2호 글자를 담지 못해 Word/LibreOffice가 자형 위아래를 잘라낸다(사용자 실측
// 「행간이 전부 틀림」의 주원인 중 하나, GB/T 9704 실무 확정: 제목 행간 35pt). 나머지는 28pt.
func coverLineSpacing(sz int) string {
	line := 560
	if sz >= 40 {
		line = 700
	}
	return fmt.Sprintf(`<w:spacing w:before="120" w:after="0" w:line="%d" w:lineRule="exact"/>`, line)
}

// CoverLine 표지 줄: 가운데 정렬, 반포인트 글자 크기(sz)와 색 지정 가능. 빈 텍스트는 빈 줄(지면 채우기용).
func (d *Docx) CoverLine(text string, sz int, bold bool) {
	// Normal의 양쪽 정렬/첫 줄 들여쓰기/28pt 행간을 덮어씀 — 표지 줄은 가운데 정렬, 행간은 독립 제어.
	spacing := coverLineSpacing(sz)
	if text == "" {
		spacing = `<w:spacing w:before="0" w:after="0" w:line="720" w:lineRule="exact"/>`
	}
	pPr := fmt.Sprintf(`<w:pPr>%s<w:ind w:firstLine="0"/><w:jc w:val="center"/></w:pPr>`, spacing)
	if text == "" {
		fmt.Fprintf(&d.buf, `<w:p>%s</w:p>`, pPr)
		return
	}
	rpr := "<w:rPr>"
	if bold {
		rpr += `<w:rFonts w:ascii="맑은 고딕" w:hAnsi="맑은 고딕" w:eastAsia="맑은 고딕" w:cs="맑은 고딕"/><w:b/>`
	}
	if sz > 0 {
		rpr += fmt.Sprintf(`<w:sz w:val="%d"/><w:szCs w:val="%d"/>`, sz, sz)
	}
	rpr += "</w:rPr>"
	fmt.Fprintf(&d.buf, `<w:p>%s<w:r>%s<w:t xml:space="preserve">%s</w:t></w:r></w:p>`, pPr, rpr, esc(text))
}

// CoverLineColored 색이 있는 표지 줄(단일 취약점 표지의 심각도 색칠용).
func (d *Docx) CoverLineColored(text string, sz int, hex string, bold bool) {
	// CoverLine과 같은 판식(가운데/들여쓰기 제거/행간 덮어쓰기, 2호 제목 35pt). 공문 제목은
	// 굵게 아님, 글꼴은 맑은 고딕으로 통일.
	boldXML := ""
	if bold {
		boldXML = `<w:rFonts w:ascii="맑은 고딕" w:hAnsi="맑은 고딕" w:eastAsia="맑은 고딕" w:cs="맑은 고딕"/><w:b w:val="0"/>`
	} else {
		boldXML = `<w:rFonts w:ascii="맑은 고딕" w:hAnsi="맑은 고딕" w:eastAsia="맑은 고딕" w:cs="맑은 고딕"/><w:b w:val="0"/>`
	}
	szXML := ""
	if sz > 0 {
		szXML = fmt.Sprintf(`<w:sz w:val="%d"/><w:szCs w:val="%d"/>`, sz, sz)
	}
	fmt.Fprintf(&d.buf,
		`<w:p><w:pPr>%s<w:ind w:firstLine="0"/><w:jc w:val="center"/></w:pPr><w:r><w:rPr>%s<w:color w:val="%s"/>%s</w:rPr><w:t xml:space="preserve">%s</w:t></w:r></w:p>`,
		coverLineSpacing(sz), boldXML, hex, szXML, esc(text))
}

// TOC 목차 필드: Word가 열 때 updateFields 설정에 따라 자동 새로 고침(settings.xml에
// updateFields 설정됨, Encode 참조). \o "1-3"은 Heading1-3 수록 — H4(취약점 상세 소절)는 목차에 안 들어감.
func (d *Docx) TOC() {
	d.buf.WriteString(`<w:p><w:fldSimple w:instr=" TOC \o &quot;1-3&quot; \h \z \u ">` +
		`<w:r><w:t>(Word에서 F9 또는 인쇄 미리보기로 목차를 새로 고칠 수 있습니다)</w:t></w:r></w:fldSimple></w:p>`)
}

// Encode는 .docx 바이트 스트림으로 패키징한다.
func (d *Docx) Encode(w io.Writer) error {
	// 머리글/바닥글 참조는 r: 네임스페이스(headerReference/footerReference의 r:id).
	// 페이지 설정은 공문 참고본에 맞춤: 여백 위2098/오른쪽1474/아래1984/왼쪽1587, docGrid 360.
	// 공문은 머리글 없음 — headerReference를 제거했고 쪽 번호는 바닥글 「— N —」.
	document := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"><w:body>` +
		d.buf.String() +
		`<w:sectPr>` +
		`<w:footerReference w:type="default" r:id="rIdFtr"/>` +
		`<w:pgSz w:w="11906" w:h="16838"/>` +
		`<w:pgMar w:top="2098" w:right="1474" w:bottom="1984" w:left="1587" w:header="720" w:footer="720" w:gutter="0"/>` +
		// docGrid 580: GB/T 9704 판면 225mm ÷ 면당 22줄 ≈ 29pt/줄의 줄 격자
		// (참고본의 360은 Word 기본 18pt 격자로 22줄 규격과 다름).
		`<w:cols w:space="720"/><w:docGrid w:linePitch="580"/>` +
		`</w:sectPr></w:body></w:document>`

	contentTypes := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>
<Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/>
<Override PartName="/word/settings.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.settings+xml"/>
<Override PartName="/word/footer1.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.footer+xml"/>`
	if len(d.images) > 0 {
		contentTypes += `
<Default Extension="png" ContentType="image/png"/>
<Default Extension="jpg" ContentType="image/jpeg"/>
<Default Extension="gif" ContentType="image/gif"/>`
	}
	if len(d.fonts) > 0 {
		// odttf의 content type: 공식 MIME(Word가 만든 임베드 문서와 동일) —
		// application/octet-stream으로 쓰면 Word가 「파일 손상」으로 열기를 거부한다.
		contentTypes += `
<Default Extension="odttf" ContentType="application/vnd.openxmlformats-officedocument.obfuscatedFont"/>
<Override PartName="/word/fontTable.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.fontTable+xml"/>`
	}
	contentTypes += "\n</Types>"

	rels := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>`

	// numbering.xml: Bullet이 numId=1을 참조 — 예전에는 패키지에 이 부품이 없어 Word에서 글머리표가
	// 조용히 렌더되지 않았다(v0.3.93 A1, 보고서 품질의 눈에 띄는 bug).
	// styles.xml의 relationship도 예전에 빠져 있었다 — Word가 스타일 부품을 못 얻어 공문 스타일 체계
	// 전체(본문 글꼴/첫 줄 들여쓰기/28pt 고정 행간/제목 글꼴)가 한 번도 적용되지 않고 Word 기본
	// 글꼴로 렌더됐다(사용자 실측 「행간이 전부 틀림」의 근본 원인, v0.4.4에서 수정).
	documentRels := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/numbering" Target="numbering.xml"/>
<Relationship Id="rIdSty" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>
<Relationship Id="rIdFtr" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/footer" Target="footer1.xml"/>
<Relationship Id="rIdSet" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/settings" Target="settings.xml"/>`
	for _, img := range d.images {
		documentRels += fmt.Sprintf(`
<Relationship Id="%s" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/%s"/>`, img.rid, img.name)
	}
	if len(d.fonts) > 0 {
		documentRels += `
<Relationship Id="rIdFT" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/fontTable" Target="fontTable.xml"/>`
	}
	documentRels += "\n</Relationships>"

	// settings.xml: embedTrueTypeFonts는 내장 글꼴 선언. updateFields는 Word가 문서를 열 때
	// TOC/PAGE 등의 필드를 자동 새로 고치게 한다.(schema 순서상 embedTrueTypeFonts가 updateFields 앞에
	// 있어야 하며, 순서가 틀리면 Word가 문서 손상을 보고한다.)
	settings := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:settings xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
` + func() string {
		if len(d.fonts) > 0 {
			return "<w:embedTrueTypeFonts/>"
		}
		return ""
	}() + `
<w:updateFields w:val="true"/>
</w:settings>`

	// 공문 쪽 번호: 바닥글 가운데 「— N —」(4호 반각 숫자, 양옆 일자선), 머리글 없음.
	footer := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:ftr xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
<w:p><w:pPr><w:jc w:val="center"/></w:pPr>
<w:r><w:rPr><w:sz w:val="28"/><w:szCs w:val="28"/></w:rPr><w:t xml:space="preserve">— </w:t></w:r>
<w:r><w:fldChar w:fldCharType="begin"/></w:r>
<w:r><w:instrText xml:space="preserve"> PAGE </w:instrText></w:r>
<w:r><w:fldChar w:fldCharType="end"/></w:r>
<w:r><w:rPr><w:sz w:val="28"/><w:szCs w:val="28"/></w:rPr><w:t xml:space="preserve"> —</w:t></w:r>
</w:p>
</w:ftr>`

	zw := zip.NewWriter(w)
	files := []struct{ name, body string }{
		{"[Content_Types].xml", contentTypes},
		{"_rels/.rels", rels},
		{"word/document.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + document},
		{"word/_rels/document.xml.rels", documentRels},
		{"word/styles.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + docxStyles},
		{"word/numbering.xml", numbering()},
		{"word/settings.xml", settings},
		{"word/footer1.xml", footer},
	}
	// 보고서 그림: word/media/imageN.ext(관계는 이미 document.xml.rels에 있음).
	for _, img := range d.images {
		fw, err := zw.Create("word/media/" + img.name)
		if err != nil {
			return err
		}
		if _, err := fw.Write(img.data); err != nil {
			return err
		}
	}
	// 임베드 글꼴: fontTable.xml(글꼴 이름 → odttf 관계 + fontKey)과 글꼴별
	// word/fonts/fontN.odttf(관계표는 word/_rels/fontTable.xml.rels).
	if len(d.fonts) > 0 {
		var fontDecls, fontRels strings.Builder
		for i, f := range d.fonts {
			data, key := obfuscateFont(f.ttf)
			fw, err := zw.Create(fmt.Sprintf("word/fonts/font%d.odttf", i+1))
			if err != nil {
				return err
			}
			if _, err := fw.Write(data); err != nil {
				return err
			}
			rid := fmt.Sprintf("rIdF%d", i+1)
			fontDecls.WriteString(fmt.Sprintf(
				`<w:font w:name="%s"><w:charset w:val="86"/><w:family w:val="auto"/><w:pitch w:val="variable"/><w:embedRegular r:id="%s" w:fontKey="%s"/></w:font>`,
				esc(f.name), rid, key))
			fmt.Fprintf(&fontRels,
				`<Relationship Id="%s" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/font" Target="fonts/font%d.odttf"/>`,
				rid, i+1)
		}
		files = append(files,
			struct{ name, body string }{"word/fontTable.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:fonts xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` + fontDecls.String() + `</w:fonts>`},
			struct{ name, body string }{"word/_rels/fontTable.xml.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + fontRels.String() + `</Relationships>`},
		)
	}
	for _, f := range files {
		fw, err := zw.Create(f.name)
		if err != nil {
			return err
		}
		if _, err := io.Copy(fw, strings.NewReader(f.body)); err != nil {
			return err
		}
	}
	return zw.Close()
}

// SetHeaderText 머리글 텍스트 지정(고객명/보고서명). Encode 전에 호출해야 한다.
func (d *Docx) SetHeaderText(text string) { d.headerText = text }

// numbering numbering.xml 부품: numId=1 → bullet 글머리표(Bullet 메서드가 참조).
func numbering() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
<w:abstractNum w:abstractNumId="0">
<w:multiLevelType w:val="hybridMultilevel"/>
<w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="bullet"/><w:lvlText w:val="&#8226;"/><w:lvlJc w:val="left"/>
<w:pPr><w:ind w:left="720" w:hanging="360"/></w:pPr>
<w:rPr><w:rFonts w:ascii="맑은 고딕" w:hAnsi="맑은 고딕" w:eastAsia="맑은 고딕" w:cs="맑은 고딕" w:hint="default"/></w:rPr></w:lvl>
<w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="bullet"/><w:lvlText w:val="o"/><w:lvlJc w:val="left"/>
<w:pPr><w:ind w:left="1440" w:hanging="360"/></w:pPr></w:lvl>
<w:lvl w:ilvl="2"><w:start w:val="1"/><w:numFmt w:val="bullet"/><w:lvlText w:val="&#9642;"/><w:lvlJc w:val="left"/>
<w:pPr><w:ind w:left="2160" w:hanging="360"/></w:pPr></w:lvl>
</w:abstractNum>
<w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num>
</w:numbering>`
}

// docxNum 부품은 필요 시 패키징. headerText는 Docx 필드로 전달.

// docxStyles 내장 공문풍 스타일(GB/T 9704 방식의 취사선택):
// 본문 3호(16pt), 첫 줄 2자 들여쓰기, 고정 행간 28pt.
// 1단계 제목 3호, 2단계 4호, 3/4단계 소4호.
// 글꼴은 모두 맑은 고딕. 코드는 Consolas 소5호 촘촘+음영. Heading1 개요 수준 0(Word 탐색 창에 표시).
const docxStyles = `<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
<w:docDefaults><w:rPrDefault><w:rPr>
<w:rFonts w:ascii="맑은 고딕" w:hAnsi="맑은 고딕" w:eastAsia="맑은 고딕" w:cs="맑은 고딕"/>
<w:b w:val="0"/><w:color w:val="000000"/>
<w:sz w:val="32"/><w:szCs w:val="32"/>
</w:rPr></w:rPrDefault></w:docDefaults>
<w:style w:type="paragraph" w:styleId="Normal" w:default="1"><w:name w:val="Normal"/>
<w:pPr><w:spacing w:before="0" w:after="0" w:line="560" w:lineRule="exact"/>
<w:ind w:firstLine="640"/><w:jc w:val="both"/></w:pPr></w:style>
<w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:basedOn w:val="Normal"/>
<w:pPr><w:outlineLvl w:val="0"/><w:spacing w:before="120" w:after="0" w:line="560" w:lineRule="exact"/><w:ind w:firstLine="640"/><w:jc w:val="both"/></w:pPr>
<w:rPr><w:rFonts w:ascii="맑은 고딕" w:hAnsi="맑은 고딕" w:eastAsia="맑은 고딕" w:cs="맑은 고딕"/><w:b/><w:color w:val="000000"/><w:sz w:val="32"/><w:szCs w:val="32"/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="Heading2"><w:name w:val="heading 2"/><w:basedOn w:val="Normal"/>
<w:pPr><w:outlineLvl w:val="1"/><w:spacing w:before="0" w:after="0" w:line="560" w:lineRule="exact"/><w:ind w:firstLine="640"/><w:jc w:val="both"/></w:pPr>
<w:rPr><w:rFonts w:ascii="맑은 고딕" w:hAnsi="맑은 고딕" w:eastAsia="맑은 고딕" w:cs="맑은 고딕"/><w:b/><w:color w:val="000000"/><w:sz w:val="32"/><w:szCs w:val="32"/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="Heading3"><w:name w:val="heading 3"/><w:basedOn w:val="Normal"/>
<w:pPr><w:outlineLvl w:val="2"/><w:spacing w:before="0" w:after="0" w:line="560" w:lineRule="exact"/><w:ind w:firstLine="640"/><w:jc w:val="both"/></w:pPr>
<w:rPr><w:rFonts w:ascii="맑은 고딕" w:hAnsi="맑은 고딕" w:eastAsia="맑은 고딕" w:cs="맑은 고딕"/><w:b/><w:color w:val="000000"/><w:sz w:val="24"/><w:szCs w:val="24"/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="Heading4"><w:name w:val="heading 4"/><w:basedOn w:val="Normal"/>
<w:pPr><w:outlineLvl w:val="3"/><w:spacing w:before="0" w:after="0" w:line="560" w:lineRule="exact"/><w:ind w:firstLine="640"/><w:jc w:val="both"/></w:pPr>
<w:rPr><w:rFonts w:ascii="맑은 고딕" w:hAnsi="맑은 고딕" w:eastAsia="맑은 고딕" w:cs="맑은 고딕"/><w:b/><w:color w:val="000000"/><w:sz w:val="24"/><w:szCs w:val="24"/></w:rPr></w:style>
<w:style w:type="paragraph" w:styleId="Code"><w:name w:val="Code"/><w:basedOn w:val="Normal"/>
<w:pPr><w:spacing w:before="60" w:after="60" w:line="240" w:lineRule="auto"/>
<w:ind w:left="240" w:firstLine="0"/><w:jc w:val="left"/>
<w:shd w:val="clear" w:fill="F7F7F7"/>
<w:pBdr><w:left w:val="single" w:sz="12" w:space="4" w:color="BFBFBF"/></w:pBdr></w:pPr>
<w:rPr><w:rFonts w:ascii="맑은 고딕" w:hAnsi="맑은 고딕" w:eastAsia="맑은 고딕" w:cs="맑은 고딕"/><w:sz w:val="18"/><w:szCs w:val="18"/></w:rPr></w:style>
<w:style w:type="table" w:styleId="TableGrid"><w:name w:val="Table Grid"/>
<w:tblPr><w:tblBorders>
<w:top w:val="single" w:sz="4" w:color="999999"/><w:left w:val="single" w:sz="4" w:color="999999"/>
<w:bottom w:val="single" w:sz="4" w:color="999999"/><w:right w:val="single" w:sz="4" w:color="999999"/>
<w:insideH w:val="single" w:sz="4" w:color="999999"/><w:insideV w:val="single" w:sz="4" w:color="999999"/>
</w:tblBorders></w:tblPr></w:style>
</w:styles>`

// SeverityHex 심각도 주색(제목/표 배경용, A2).
func SeverityHex(sev string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return "C00000" // 진한 빨강
	case "high":
		return "ED7D31" // 주황
	case "medium":
		return "BF9000" // 호박색
	case "low":
		return "5B9BD5" // 파랑
	default:
		return ""
	}
}

// SeverityHexSoft 심각도 연한 배경색(표 행 배경용, 주색보다 옅음).
func SeverityHexSoft(sev string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return "F8CBCC"
	case "high":
		return "FBE5D5"
	case "medium":
		return "FFF2CC"
	case "low":
		return "DEEAF6"
	default:
		return ""
	}
}

// SeverityCN 심각도 한글 매핑(보고서용).
func SeverityCN(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "critical":
		return "심각(critical)"
	case "high":
		return "높음(high)"
	case "medium":
		return "중간(medium)"
	case "low":
		return "낮음(low)"
	default:
		return s
	}
}

// FormatTimeUTC 통일 시간 표시(UTC. 보고서에서 시간대 모호성 방지).
func FormatTimeUTC(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04 UTC")
}
