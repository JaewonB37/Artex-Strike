// HWPX(한글 문서, OWPML) 생성기.
//
// 보고서 빌더(BuildTaskDocx/BuildFindingDocx)가 만든 WordprocessingML 본문을
// 다시 읽어 HWPX 문단/표/그림으로 옮긴다. 보고서 내용 로직을 한 곳에만 두기
// 위해서다. 지원 범위는 이 패키지가 실제로 생성하는 요소로 한정한다.
//
// 바이너리 .hwp 형식은 생성하지 않는다. 한글에서 .hwpx를 열어 .hwp로 저장할 수 있다.
package report

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
)

// ReportFont 는 모든 보고서(docx/hwpx)에 쓰는 글꼴이다.
const ReportFont = "맑은 고딕"

// HWPX 콘텐츠 타입.
const HWPXContentType = "application/hwp+zip"

// ---- WordprocessingML 읽기 모델 ----

type wVal struct {
	Val string `xml:"val,attr"`
}

type wRPr struct {
	RFonts *struct {
		EastAsia string `xml:"eastAsia,attr"`
	} `xml:"rFonts"`
	B     *wVal `xml:"b"`
	Color *wVal `xml:"color"`
	Sz    *wVal `xml:"sz"`
}

type wBr struct {
	Type string `xml:"type,attr"`
}

type wDrawing struct {
	Blip struct {
		Embed string `xml:"embed,attr"`
	} `xml:"inline>graphic>graphicData>pic>blipFill>blip"`
}

type wRun struct {
	RPr     wRPr      `xml:"rPr"`
	Text    []string  `xml:"t"`
	Br      []wBr     `xml:"br"`
	Drawing *wDrawing `xml:"drawing"`
}

type wPPr struct {
	Style *wVal `xml:"pStyle"`
	Jc    *wVal `xml:"jc"`
	Num   *struct {
		ID wVal `xml:"numId"`
	} `xml:"numPr"`
	Ind *struct {
		FirstLine string `xml:"firstLine,attr"`
	} `xml:"ind"`
}

type wP struct {
	PPr  wPPr   `xml:"pPr"`
	Runs []wRun `xml:"r"`
	Fld  []struct {
		Instr string `xml:"instr,attr"`
	} `xml:"fldSimple"`
}

type wTbl struct {
	TblGrid *struct {
		Cols []struct {
			W int `xml:"w,attr"`
		} `xml:"gridCol"`
	} `xml:"tblGrid"`
	Rows []struct {
		Cells []struct {
			Shd *struct {
				Fill string `xml:"fill,attr"`
			} `xml:"tcPr>shd"`
			Paras []wP `xml:"p"`
		} `xml:"tc"`
	} `xml:"tr"`
}

type wBlock struct {
	p   *wP
	tbl *wTbl
}

func parseBody(body string) ([]wBlock, error) {
	root := `<root xmlns:w="w" xmlns:r="r" xmlns:wp="wp" xmlns:a="a" xmlns:pic="pic">` + body + `</root>`
	dec := xml.NewDecoder(strings.NewReader(root))
	var out []wBlock
	depth := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("보고서 본문 해석: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch {
			case depth == 1 && t.Name.Local == "p":
				p := &wP{}
				if err := dec.DecodeElement(p, &t); err != nil {
					return nil, err
				}
				out = append(out, wBlock{p: p})
			case depth == 1 && t.Name.Local == "tbl":
				tbl := &wTbl{}
				if err := dec.DecodeElement(tbl, &t); err != nil {
					return nil, err
				}
				out = append(out, wBlock{tbl: tbl})
			default:
				depth++
			}
		case xml.EndElement:
			depth--
		}
	}
}

// ---- HWPX 쓰기 ----

const (
	hwpPageWidth   = 59528
	hwpPageHeight  = 84186
	hwpMarginLeft  = 7935
	hwpMarginRight = 7370
	hwpTextWidth   = hwpPageWidth - hwpMarginLeft - hwpMarginRight
	emuPerHwpUnit  = 127

	// borderFill id: 1 페이지(없음), 2 글자/문단 기본, 3 표 테두리
	bfPage  = 1
	bfNone  = 2
	bfTable = 3
)

// hwpxFonts preserves id="0" as "맑은 고딕" and adds the exact fonts from 템플릿.hwp.
var hwpxFonts = []string{"맑은 고딕", "함초롬바탕", "함초롬돋움", "HY헤드라인M"}

func hwpxFontID(face string) int {
	for i, f := range hwpxFonts {
		if f == face {
			return i
		}
	}
	return 0
}

type charKey struct {
	height int
	bold   bool
	color  string
	fontID int
}

type paraKey struct {
	align       string
	left        int
	indent      int
	lineSpacing int
	fill        string
}

type hwpxBuilder struct {
	chars  []charKey
	charID map[charKey]int
	paras  []paraKey
	paraID map[paraKey]int
	fills  []struct {
		color  string
		border bool
	} // id = bfTable+1+i
	fillID    map[string]int
	objSeq    int
	secDone   bool
	pageBreak bool
	images    map[string]docxImage // rid → 그림
	used      []docxImage
	headings  []tocEntry
}

type tocEntry struct {
	level int
	text  string
}

func (b *hwpxBuilder) char(k charKey) int {
	if k.color == "" {
		k.color = "#000000"
	}
	if id, ok := b.charID[k]; ok {
		return id
	}
	id := len(b.chars)
	b.chars = append(b.chars, k)
	b.charID[k] = id
	return id
}

func (b *hwpxBuilder) para(k paraKey) int {
	if id, ok := b.paraID[k]; ok {
		return id
	}
	id := len(b.paras)
	b.paras = append(b.paras, k)
	b.paraID[k] = id
	return id
}

// fill 은 배경색(과 표 테두리 여부)에 대한 borderFill id를 돌려준다.
func (b *hwpxBuilder) fill(color string, border bool) int {
	if color == "" || strings.EqualFold(color, "auto") {
		if border {
			return bfTable
		}
		return bfNone
	}
	key := color + strconv.FormatBool(border)
	if id, ok := b.fillID[key]; ok {
		return id
	}
	id := bfTable + 1 + len(b.fills)
	b.fills = append(b.fills, struct {
		color  string
		border bool
	}{color, border})
	b.fillID[key] = id
	return id
}

func attrNum(v *wVal, def int) int {
	if v == nil {
		return def
	}
	if n, err := strconv.Atoi(v.Val); err == nil {
		return n
	}
	return def
}

func hwpText(s string) string {
	s = esc(s)
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\t", "<hp:tab/>")
	s = strings.ReplaceAll(s, "\n", "<hp:lineBreak/>")
	return s
}

// styleInfo 는 Word 문단 스타일의 HWPX 대응값이다.
type styleInfo struct {
	styleID int
	level   int // 제목 수준(1~4), 본문 0
	size    int // 반(半)포인트
	bold    bool
	left    int
	indent  int
	spacing int
	fill    string
	align   string
}

func styleOf(p *wP) styleInfo {
	st := styleInfo{size: 32, indent: 3200, spacing: 160, align: "JUSTIFY"}
	name := ""
	if p.PPr.Style != nil {
		name = p.PPr.Style.Val
	}
	switch name {
	case "Heading1":
		st.styleID, st.level, st.bold = 1, 1, true
	case "Heading2":
		st.styleID, st.level, st.bold = 2, 2, true
	case "Heading3":
		st.styleID, st.level, st.size, st.bold = 3, 3, 24, true
	case "Heading4":
		st.styleID, st.level, st.size, st.bold = 4, 4, 24, true
	case "Code":
		st.size, st.left, st.indent, st.spacing, st.fill, st.align = 18, 1200, 0, 130, "F7F7F7", "LEFT"
	}
	if p.PPr.Ind != nil && p.PPr.Ind.FirstLine == "0" {
		st.indent = 0
	}
	if p.PPr.Jc != nil {
		switch p.PPr.Jc.Val {
		case "center":
			st.align, st.indent = "CENTER", 0
		case "left":
			st.align = "LEFT"
		case "right":
			st.align = "RIGHT"
		}
	}
	return st
}

// secRun 은 첫 문단에 한 번만 들어가는 구역 설정(용지·여백·쪽 번호)이다.
func (b *hwpxBuilder) secRun() string {
	if b.secDone {
		return ""
	}
	b.secDone = true
	note := func(tag, length, place string) string {
		return `<hp:` + tag + `><hp:autoNumFormat type="DIGIT" userChar="" prefixChar="" suffixChar=")" supscript="0"/>` +
			`<hp:noteLine length="` + length + `" type="SOLID" width="0.12 mm" color="#000000"/>` +
			`<hp:noteSpacing betweenNotes="283" belowLine="567" aboveLine="850"/>` +
			`<hp:numbering type="CONTINUOUS" newNum="1"/><hp:placement place="` + place + `" beneathText="0"/></hp:` + tag + `>`
	}
	border := func(typ string) string {
		return `<hp:pageBorderFill type="` + typ + `" borderFillIDRef="1" textBorder="PAPER" headerInside="0" footerInside="0" fillArea="PAPER">` +
			`<hp:offset left="1417" right="1417" top="1417" bottom="1417"/></hp:pageBorderFill>`
	}
	return `<hp:run charPrIDRef="0"><hp:secPr id="" textDirection="HORIZONTAL" spaceColumns="1134" tabStop="8000" tabStopVal="4000" tabStopUnit="HWPUNIT" outlineShapeIDRef="1" memoShapeIDRef="0" textVerticalWidthHead="0" masterPageCnt="0">` +
		`<hp:grid lineGrid="0" charGrid="0" wonggojiFormat="0"/><hp:startNum pageStartsOn="BOTH" page="0" pic="0" tbl="0" equation="0"/>` +
		`<hp:visibility hideFirstHeader="0" hideFirstFooter="0" hideFirstMasterPage="0" border="SHOW_ALL" fill="SHOW_ALL" hideFirstPageNum="0" hideFirstEmptyLine="0" showLineNumber="0"/>` +
		`<hp:lineNumberShape restartType="0" countBy="0" distance="0" startNumber="0"/>` +
		fmt.Sprintf(`<hp:pagePr landscape="WIDELY" width="%d" height="%d" gutterType="LEFT_ONLY"><hp:margin header="4252" footer="4252" gutter="0" left="%d" right="%d" top="5668" bottom="4960"/></hp:pagePr>`,
			hwpPageWidth, hwpPageHeight, hwpMarginLeft, hwpMarginRight) +
		note("footNotePr", "-1", "EACH_COLUMN") + note("endNotePr", "14692344", "END_OF_DOCUMENT") +
		border("BOTH") + border("EVEN") + border("ODD") +
		`</hp:secPr><hp:ctrl><hp:colPr id="" type="NEWSPAPER" layout="LEFT" colCount="1" sameSz="1" sameGap="0"/></hp:ctrl>` +
		`<hp:ctrl><hp:pageNum pos="BOTTOM_CENTER" formatType="DIGIT" sideChar="-"/></hp:ctrl></hp:run>`
}

func (b *hwpxBuilder) open(paraPr, styleID int) string {
	brk := 0
	if b.pageBreak {
		brk, b.pageBreak = 1, false
	}
	return fmt.Sprintf(`<hp:p id="0" paraPrIDRef="%d" styleIDRef="%d" pageBreak="%d" columnBreak="0" merged="0">`, paraPr, styleID, brk) + b.secRun()
}

func (b *hwpxBuilder) textPara(text string, st styleInfo, color string) string {
	pid := b.para(paraKey{st.align, st.left, st.indent, st.spacing, st.fill})
	cid := b.char(charKey{st.size * 50, st.bold, color, 0})
	return b.open(pid, st.styleID) + fmt.Sprintf(`<hp:run charPrIDRef="%d"><hp:t>%s</hp:t></hp:run></hp:p>`, cid, hwpText(text))
}

// paragraph 는 Word 문단 하나를 HWPX 문단으로 바꾼다. width 는 그림의 최대 폭이다.
func (b *hwpxBuilder) paragraph(p *wP, width int, inCell bool) string {
	if len(p.Fld) > 0 && strings.Contains(p.Fld[0].Instr, "TOC") {
		return b.toc()
	}
	st := styleOf(p)
	if inCell {
		st.indent, st.spacing, st.align = 0, 130, "LEFT"
	}
	if p.PPr.Num != nil {
		st.left, st.indent = 1800, -900
	}
	// 쪽 나눔 문단은 다음 문단에 pageBreak 를 세운다.
	for _, r := range p.Runs {
		for _, br := range r.Br {
			if br.Type == "page" {
				b.pageBreak = true
				return ""
			}
		}
	}
	var runs strings.Builder
	var plain strings.Builder
	if p.PPr.Num != nil {
		fmt.Fprintf(&runs, `<hp:run charPrIDRef="%d"><hp:t>• </hp:t></hp:run>`, b.char(charKey{st.size * 50, false, "", 0}))
	}
	for _, r := range p.Runs {
		bold := st.bold
		if r.RPr.B != nil {
			bold = r.RPr.B.Val != "0" && r.RPr.B.Val != "false"
		}
		color := ""
		if r.RPr.Color != nil && r.RPr.Color.Val != "" {
			color = "#" + r.RPr.Color.Val
		}
		size := attrNum(r.RPr.Sz, st.size)
		fid := 0
		if r.RPr.RFonts != nil && r.RPr.RFonts.EastAsia != "" {
			fid = hwpxFontID(r.RPr.RFonts.EastAsia)
		}
		cid := b.char(charKey{size * 50, bold, color, fid})
		if r.Drawing != nil {
			if img, ok := b.images[r.Drawing.Blip.Embed]; ok {
				fmt.Fprintf(&runs, `<hp:run charPrIDRef="%d">%s<hp:t/></hp:run>`, cid, b.picture(img, width))
			}
			continue
		}
		text := strings.Join(r.Text, "") + strings.Repeat("\n", len(r.Br))
		if text == "" {
			continue
		}
		plain.WriteString(text)
		fmt.Fprintf(&runs, `<hp:run charPrIDRef="%d"><hp:t>%s</hp:t></hp:run>`, cid, hwpText(text))
	}
	if st.level > 0 && st.level <= 3 && plain.Len() > 0 {
		b.headings = append(b.headings, tocEntry{st.level, plain.String()})
	}
	if runs.Len() == 0 {
		fmt.Fprintf(&runs, `<hp:run charPrIDRef="%d"><hp:t/></hp:run>`, b.char(charKey{st.size * 50, st.bold, "", 0}))
	}
	pid := b.para(paraKey{st.align, st.left, st.indent, st.spacing, st.fill})
	return b.open(pid, st.styleID) + runs.String() + `</hp:p>`
}

// tocMarker 는 본문을 모두 읽은 뒤 목차로 치환할 자리표시자다.
const tocMarker = "<!--TOC-->"

func (b *hwpxBuilder) toc() string { return tocMarker }

func (b *hwpxBuilder) tocXML() string {
	var out strings.Builder
	for _, h := range b.headings {
		st := styleInfo{size: 24, spacing: 140, align: "LEFT", left: (h.level - 1) * 1500}
		out.WriteString(b.textPara(h.text, st, ""))
	}
	return out.String()
}

func (b *hwpxBuilder) table(t *wTbl) string {
	cols := 0
	for _, r := range t.Rows {
		if len(r.Cells) > cols {
			cols = len(r.Cells)
		}
	}
	if cols == 0 {
		return ""
	}
	pid := b.para(paraKey{"LEFT", 0, 0, 100, ""})
	// 바깥 문단을 먼저 연다(구역 설정·쪽 나눔이 표 앞에 오도록).
	head := b.open(pid, 0)
	colWidths := make([]int, cols)
	if t.TblGrid != nil && len(t.TblGrid.Cols) == cols {
		sum := 0
		for _, gc := range t.TblGrid.Cols {
			if gc.W > 0 {
				sum += gc.W
			}
		}
		if sum > 0 {
			used := 0
			for i := 0; i < cols; i++ {
				if i == cols-1 {
					colWidths[i] = hwpTextWidth - used
				} else {
					colWidths[i] = hwpTextWidth * t.TblGrid.Cols[i].W / sum
					used += colWidths[i]
				}
			}
		}
	}
	if colWidths[0] == 0 {
		w := hwpTextWidth / cols
		for i := range colWidths {
			colWidths[i] = w
		}
	}
	const rowH = 1800
	var rows strings.Builder
	for ri, r := range t.Rows {
		rows.WriteString(`<hp:tr>`)
		for ci := 0; ci < cols; ci++ {
			cw := colWidths[ci]
			fill := ""
			var paras strings.Builder
			if ci < len(r.Cells) {
				c := r.Cells[ci]
				if c.Shd != nil {
					fill = c.Shd.Fill
				}
				for i := range c.Paras {
					paras.WriteString(b.paragraph(&c.Paras[i], cw-1020, true))
				}
			}
			if paras.Len() == 0 {
				paras.WriteString(b.textPara("", styleInfo{size: 20, spacing: 130, align: "LEFT"}, ""))
			}
			header := 0
			if ri == 0 {
				header = 1
			}
			fmt.Fprintf(&rows,
				`<hp:tc name="" header="%d" hasMargin="0" protect="0" editable="0" dirty="0" borderFillIDRef="%d">`+
					`<hp:subList id="" textDirection="HORIZONTAL" lineWrap="BREAK" vertAlign="CENTER" linkListIDRef="0" linkListNextIDRef="0" textWidth="0" textHeight="0" hasTextRef="0" hasNumRef="0">%s</hp:subList>`+
					`<hp:cellAddr colAddr="%d" rowAddr="%d"/><hp:cellSpan colSpan="1" rowSpan="1"/>`+
					`<hp:cellSz width="%d" height="%d"/><hp:cellMargin left="510" right="510" top="141" bottom="141"/></hp:tc>`,
				header, b.fill(fill, true), paras.String(), ci, ri, cw, rowH)
		}
		rows.WriteString(`</hp:tr>`)
	}
	b.objSeq++
	tbl := fmt.Sprintf(
		`<hp:tbl id="%d" zOrder="%d" numberingType="TABLE" textWrap="TOP_AND_BOTTOM" textFlow="BOTH_SIDES" lock="0" dropcapstyle="None" pageBreak="CELL" repeatHeader="1" rowCnt="%d" colCnt="%d" cellSpacing="0" borderFillIDRef="%d" noAdjust="0">`+
			`<hp:sz width="%d" widthRelTo="ABSOLUTE" height="%d" heightRelTo="ABSOLUTE" protect="0"/>`+
			`<hp:pos treatAsChar="1" affectLSpacing="0" flowWithText="1" allowOverlap="0" holdAnchorAndSO="0" vertRelTo="PARA" horzRelTo="COLUMN" vertAlign="TOP" horzAlign="LEFT" vertOffset="0" horzOffset="0"/>`+
			`<hp:outMargin left="0" right="0" top="283" bottom="283"/><hp:inMargin left="510" right="510" top="141" bottom="141"/>`,
		1000+b.objSeq, b.objSeq, len(t.Rows), cols, bfTable, hwpTextWidth, rowH*len(t.Rows))
	cid := b.char(charKey{1000, false, "", 0})
	return head + fmt.Sprintf(`<hp:run charPrIDRef="%d">%s%s</hp:tbl><hp:t/></hp:run></hp:p>`, cid, tbl, rows.String())
}

func (b *hwpxBuilder) picture(img docxImage, width int) string {
	w, h := int(img.cx/emuPerHwpUnit), int(img.cy/emuPerHwpUnit)
	if w > width && w > 0 {
		h, w = h*width/w, width
	}
	b.used = append(b.used, img)
	b.objSeq++
	id := strings.TrimSuffix(img.name, path.Ext(img.name))
	identity := `e1="1" e2="0" e3="0" e4="0" e5="1" e6="0"`
	return fmt.Sprintf(
		`<hp:pic id="%d" zOrder="%d" numberingType="PICTURE" textWrap="TOP_AND_BOTTOM" textFlow="BOTH_SIDES" lock="0" dropcapstyle="None" href="" groupLevel="0" instid="%d" reverse="0">`,
		1000+b.objSeq, b.objSeq, 2000+b.objSeq) +
		fmt.Sprintf(`<hp:offset x="0" y="0"/><hp:orgSz width="%d" height="%d"/><hp:curSz width="%d" height="%d"/><hp:flip horizontal="0" vertical="0"/>`, w, h, w, h) +
		fmt.Sprintf(`<hp:rotationInfo angle="0" centerX="%d" centerY="%d" rotateimage="1"/>`, w/2, h/2) +
		`<hp:renderingInfo><hc:transMatrix ` + identity + `/><hc:scaMatrix ` + identity + `/><hc:rotMatrix ` + identity + `/></hp:renderingInfo>` +
		fmt.Sprintf(`<hp:imgRect><hc:pt0 x="0" y="0"/><hc:pt1 x="%d" y="0"/><hc:pt2 x="%d" y="%d"/><hc:pt3 x="0" y="%d"/></hp:imgRect>`, w, w, h, h) +
		fmt.Sprintf(`<hp:imgClip left="0" right="%d" top="0" bottom="%d"/><hp:inMargin left="0" right="0" top="0" bottom="0"/><hp:imgDim dimwidth="%d" dimheight="%d"/>`, w, h, w, h) +
		`<hc:img binaryItemIDRef="` + id + `" bright="0" contrast="0" effect="REAL_PIC" alpha="0"/><hp:effects/>` +
		fmt.Sprintf(`<hp:sz width="%d" widthRelTo="ABSOLUTE" height="%d" heightRelTo="ABSOLUTE" protect="0"/>`, w, h) +
		`<hp:pos treatAsChar="1" affectLSpacing="0" flowWithText="1" allowOverlap="0" holdAnchorAndSO="0" vertRelTo="PARA" horzRelTo="COLUMN" vertAlign="TOP" horzAlign="LEFT" vertOffset="0" horzOffset="0"/>` +
		`<hp:outMargin left="0" right="0" top="0" bottom="0"/></hp:pic>`
}

const hwpxNS = `xmlns:ha="http://www.hancom.co.kr/hwpml/2011/app" xmlns:hp="http://www.hancom.co.kr/hwpml/2011/paragraph" ` +
	`xmlns:hs="http://www.hancom.co.kr/hwpml/2011/section" xmlns:hc="http://www.hancom.co.kr/hwpml/2011/core" ` +
	`xmlns:hh="http://www.hancom.co.kr/hwpml/2011/head" xmlns:hpf="http://www.hancom.co.kr/schema/2011/hpf" ` +
	`xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf/"`

const xmlDecl = `<?xml version="1.0" encoding="UTF-8" standalone="yes" ?>`

var hwpxLangs = []string{"HANGUL", "LATIN", "HANJA", "JAPANESE", "OTHER", "SYMBOL", "USER"}

func perLang(tag, v string) string {
	return fmt.Sprintf(`<hh:%s hangul="%s" latin="%s" hanja="%s" japanese="%s" other="%s" symbol="%s" user="%s"/>`, tag, v, v, v, v, v, v, v)
}

func borderFillXML(id int, border bool, color string) string {
	typ, line := "NONE", "#000000"
	if border {
		typ, line = "SOLID", "#999999"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<hh:borderFill id="%d" threeD="0" shadow="0" centerLine="NONE" breakCellSeparateLine="0">`, id)
	b.WriteString(`<hh:slash type="NONE" Crooked="0" isCounter="0"/><hh:backSlash type="NONE" Crooked="0" isCounter="0"/>`)
	for _, side := range []string{"leftBorder", "rightBorder", "topBorder", "bottomBorder"} {
		fmt.Fprintf(&b, `<hh:%s type="%s" width="0.12 mm" color="%s"/>`, side, typ, line)
	}
	b.WriteString(`<hh:diagonal type="SOLID" width="0.1 mm" color="#000000"/>`)
	if color != "" {
		fmt.Fprintf(&b, `<hc:fillBrush><hc:winBrush faceColor="#%s" hatchColor="#999999" alpha="0"/></hc:fillBrush>`, color)
	}
	b.WriteString(`</hh:borderFill>`)
	return b.String()
}

// header 는 본문에서 수집한 글꼴/문단/테두리 정의를 담은 header.xml 을 만든다.
func (b *hwpxBuilder) header() string {
	// 문단 배경색이 새 borderFill 을 만들 수 있으므로 문단 속성을 먼저 직렬화한다.
	var paras strings.Builder
	for i, p := range b.paras {
		bf := b.fill(p.fill, false)
		margin := fmt.Sprintf(`<hh:margin><hc:intent value="%d" unit="HWPUNIT"/><hc:left value="%d" unit="HWPUNIT"/><hc:right value="0" unit="HWPUNIT"/><hc:prev value="0" unit="HWPUNIT"/><hc:next value="0" unit="HWPUNIT"/></hh:margin>`, p.indent, p.left) +
			fmt.Sprintf(`<hh:lineSpacing type="PERCENT" value="%d" unit="HWPUNIT"/>`, p.lineSpacing)
		fmt.Fprintf(&paras,
			`<hh:paraPr id="%d" tabPrIDRef="0" condense="0" fontLineHeight="0" snapToGrid="1" suppressLineNumbers="0" checked="0" textDir="LTR">`+
				`<hh:align horizontal="%s" vertical="BASELINE"/><hh:heading type="NONE" idRef="0" level="0"/>`+
				`<hh:breakSetting breakLatinWord="KEEP_WORD" breakNonLatinWord="KEEP_WORD" widowOrphan="0" keepWithNext="0" keepLines="0" pageBreakBefore="0" lineWrap="BREAK"/>`+
				`<hh:autoSpacing eAsianEng="0" eAsianNum="0"/>%s`+
				`<hh:border borderFillIDRef="%d" offsetLeft="0" offsetRight="0" offsetTop="0" offsetBottom="0" connect="0" ignoreMargin="0"/></hh:paraPr>`,
			i, p.align, margin, bf)
	}

	var h strings.Builder
	h.WriteString(xmlDecl + `<hh:head ` + hwpxNS + ` version="1.5" secCnt="1">`)
	h.WriteString(`<hh:beginNum page="1" footnote="1" endnote="1" pic="1" tbl="1" equation="1"/><hh:refList>`)

	fmt.Fprintf(&h, `<hh:fontfaces itemCnt="%d">`, len(hwpxLangs))
	for _, lang := range hwpxLangs {
		fmt.Fprintf(&h, `<hh:fontface lang="%s" fontCnt="%d">`, lang, len(hwpxFonts))
		for fi, face := range hwpxFonts {
			fmt.Fprintf(&h, `<hh:font id="%d" face="%s" type="TTF" isEmbedded="0"/>`, fi, face)
		}
		h.WriteString(`</hh:fontface>`)
	}
	h.WriteString(`</hh:fontfaces>`)

	fmt.Fprintf(&h, `<hh:borderFills itemCnt="%d">`, bfTable+len(b.fills))
	h.WriteString(borderFillXML(bfPage, false, "") + borderFillXML(bfNone, false, "") + borderFillXML(bfTable, true, ""))
	for i, f := range b.fills {
		h.WriteString(borderFillXML(bfTable+1+i, f.border, f.color))
	}
	h.WriteString(`</hh:borderFills>`)

	fmt.Fprintf(&h, `<hh:charProperties itemCnt="%d">`, len(b.chars))
	for i, c := range b.chars {
		fmt.Fprintf(&h, `<hh:charPr id="%d" height="%d" textColor="%s" shadeColor="none" useFontSpace="0" useKerning="0" symMark="NONE" borderFillIDRef="%d">`, i, c.height, c.color, bfNone)
		h.WriteString(perLang("fontRef", strconv.Itoa(c.fontID)) + perLang("ratio", "100") + perLang("spacing", "0") + perLang("relSz", "100") + perLang("offset", "0"))
		if c.bold {
			h.WriteString(`<hh:bold/>`)
		}
		h.WriteString(`<hh:underline type="NONE" shape="SOLID" color="#000000"/><hh:strikeout shape="NONE" color="#000000"/><hh:outline type="NONE"/><hh:shadow type="NONE" color="#C0C0C0" offsetX="10" offsetY="10"/></hh:charPr>`)
	}
	h.WriteString(`</hh:charProperties>`)

	h.WriteString(`<hh:tabProperties itemCnt="1"><hh:tabPr id="0" autoTabLeft="0" autoTabRight="0"/></hh:tabProperties>`)
	h.WriteString(`<hh:numberings itemCnt="1"><hh:numbering id="1" start="0"><hh:paraHead start="1" level="1" align="LEFT" useInstWidth="1" autoIndent="1" widthAdjust="0" textOffsetType="PERCENT" textOffset="50" numFormat="DIGIT" charPrIDRef="4294967295" checkable="0">^1.</hh:paraHead></hh:numbering></hh:numberings>`)

	fmt.Fprintf(&h, `<hh:paraProperties itemCnt="%d">%s</hh:paraProperties>`, len(b.paras), paras.String())

	styles := []struct{ name, eng string }{{"바탕글", "Normal"}, {"개요 1", "Outline 1"}, {"개요 2", "Outline 2"}, {"개요 3", "Outline 3"}, {"개요 4", "Outline 4"}}
	fmt.Fprintf(&h, `<hh:styles itemCnt="%d">`, len(styles))
	for i, s := range styles {
		fmt.Fprintf(&h, `<hh:style id="%d" type="PARA" name="%s" engName="%s" paraPrIDRef="0" charPrIDRef="0" nextStyleIDRef="%d" langID="1042" lockForm="0"/>`, i, s.name, s.eng, i)
	}
	h.WriteString(`</hh:styles></hh:refList><hh:compatibleDocument targetProgram="HWP201X"><hh:layoutCompatibility/></hh:compatibleDocument>`)
	h.WriteString(`<hh:docOption><hh:linkinfo path="" pageInherit="0" footnoteInherit="0"/></hh:docOption></hh:head>`)
	return h.String()
}

// EncodeHWPX 는 문서를 .hwpx 바이트 스트림으로 쓴다.
func (d *Docx) EncodeHWPX(w io.Writer) error {
	blocks, err := parseBody(d.buf.String())
	if err != nil {
		return err
	}
	b := &hwpxBuilder{
		charID: map[charKey]int{}, paraID: map[paraKey]int{}, fillID: map[string]int{},
		images: map[string]docxImage{},
	}
	for _, img := range d.images {
		b.images[img.rid] = img
	}
	// id 0 은 바탕글 기본값.
	b.char(charKey{1000, false, "", 0})
	b.para(paraKey{"JUSTIFY", 0, 0, 160, ""})

	var body, preview strings.Builder
	for _, blk := range blocks {
		if blk.tbl != nil {
			body.WriteString(b.table(blk.tbl))
			continue
		}
		body.WriteString(b.paragraph(blk.p, hwpTextWidth, false))
		for _, r := range blk.p.Runs {
			preview.WriteString(strings.Join(r.Text, ""))
		}
		preview.WriteString("\r\n")
	}
	if !b.secDone {
		body.WriteString(b.textPara("", styleInfo{size: 20, spacing: 160, align: "LEFT"}, ""))
	}
	content := strings.Replace(body.String(), tocMarker, b.tocXML(), 1)
	section := xmlDecl + `<hs:sec ` + hwpxNS + `>` + content + `</hs:sec>`
	header := b.header() // 본문을 모두 만든 뒤에 호출해야 정의가 빠지지 않는다

	var manifest strings.Builder
	manifest.WriteString(`<opf:item id="header" href="Contents/header.xml" media-type="application/xml"/>`)
	manifest.WriteString(`<opf:item id="section0" href="Contents/section0.xml" media-type="application/xml"/>`)
	manifest.WriteString(`<opf:item id="settings" href="settings.xml" media-type="application/xml"/>`)
	var pictures []docxImage
	seen := map[string]bool{}
	for _, img := range b.used {
		if seen[img.name] {
			continue
		}
		seen[img.name] = true
		pictures = append(pictures, img)
		ext := strings.TrimPrefix(path.Ext(img.name), ".")
		if ext == "jpg" {
			ext = "jpeg"
		}
		fmt.Fprintf(&manifest, `<opf:item id="%s" href="BinData/%s" media-type="image/%s" isEmbeded="1"/>`,
			strings.TrimSuffix(img.name, path.Ext(img.name)), img.name, ext)
	}

	files := []struct{ name, body string }{
		{"version.xml", xmlDecl + `<hv:HCFVersion xmlns:hv="http://www.hancom.co.kr/hwpml/2011/version" tagetApplication="WORDPROCESSOR" major="5" minor="1" micro="1" buildNumber="0" os="1" xmlVersion="1.5" application="Hancom Office Hangul" appVersion="13, 0, 0, 1408 WIN32LEWindows_10"/>`},
		{"Contents/header.xml", header},
		{"Contents/section0.xml", section},
		{"Contents/content.hpf", xmlDecl + `<opf:package ` + hwpxNS + ` version="" unique-identifier="" id=""><opf:metadata><opf:title/><opf:language>ko</opf:language></opf:metadata>` +
			`<opf:manifest>` + manifest.String() + `</opf:manifest><opf:spine><opf:itemref idref="header" linear="yes"/><opf:itemref idref="section0" linear="yes"/></opf:spine></opf:package>`},
		{"Preview/PrvText.txt", cleanText(truncateRunes(preview.String(), 1000))},
		{"settings.xml", xmlDecl + `<ha:HWPApplicationSetting xmlns:ha="http://www.hancom.co.kr/hwpml/2011/app" xmlns:config="urn:oasis:names:tc:opendocument:xmlns:config:1.0"><ha:CaretPosition listIDRef="0" paraIDRef="0" pos="0"/></ha:HWPApplicationSetting>`},
		{"META-INF/container.xml", xmlDecl + `<ocf:container xmlns:ocf="urn:oasis:names:tc:opendocument:xmlns:container" xmlns:hpf="http://www.hancom.co.kr/schema/2011/hpf"><ocf:rootfiles>` +
			`<ocf:rootfile full-path="Contents/content.hpf" media-type="application/hwpml-package+xml"/><ocf:rootfile full-path="Preview/PrvText.txt" media-type="text/plain"/></ocf:rootfiles></ocf:container>`},
		{"META-INF/manifest.xml", xmlDecl + `<odf:manifest xmlns:odf="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0"/>`},
	}

	zw := zip.NewWriter(w)
	// mimetype 은 첫 항목이고 압축하지 않아야 한다.
	mt, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	if err != nil {
		return err
	}
	if _, err := io.WriteString(mt, HWPXContentType); err != nil {
		return err
	}
	for _, f := range files {
		fw, err := zw.Create(f.name)
		if err != nil {
			return err
		}
		if _, err := io.Copy(fw, bytes.NewBufferString(f.body)); err != nil {
			return err
		}
	}
	for _, img := range pictures {
		fw, err := zw.Create("BinData/" + img.name)
		if err != nil {
			return err
		}
		if _, err := fw.Write(img.data); err != nil {
			return err
		}
	}
	return zw.Close()
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}
