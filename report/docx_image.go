package report

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"  // DecodeConfig 등록(gif도 허용, 원래 형식으로 저장)
	_ "image/jpeg" // DecodeConfig 등록
	_ "image/png"  // DecodeConfig 등록
)

// docxImage는 임베드할 인라인 이미지 하나(v0.5.0 보고서 스크린샷).
// OOXML에서 이미지는 독립 media 부품 + 관계 참조이며 크기 단위는 EMU(1pt=12700EMU,
// 96dpi에서 1px=9525EMU). 스크린샷이 페이지를 뚫지 않게 비율대로 판면 안으로 줄인다.
type docxImage struct {
	rid     string
	name    string // word/media/ 아래 파일 이름(image1.png)
	data    []byte
	cx, cy  int64 // EMU
	caption string
	seq     int
}

// 판면 크기(GB/T 9704: 156mm × 225mm). 이미지는 가장자리를 조금 남겨 너비 약 144mm를 넘지 않게.
const (
	maxImageWidthEMU  int64 = 5_200_000 // ≈144.4mm
	maxImageHeightEMU int64 = 7_000_000 // ≈194.4mm
	pxToEMU           int64 = 9525      // 96dpi
)

// Image는 이미지 하나를 임베드하고 「가운데 이미지 단락 + 가운데 캡션 단락」을 출력한다.
// Go 표준 라이브러리가 크기를 해석할 수 있는 형식(png/jpeg/gif)만 받고, 실패하면 false를 반환해
// 호출 측이 글 설명으로 강등할지 정한다(나쁜 이미지 하나로 보고서 전체를 실패시키지 않음).
func (d *Docx) Image(data []byte, caption string) bool {
	return d.ImageSized(data, caption, maxImageWidthEMU)
}

func (d *Docx) ImageSized(data []byte, caption string, maxWidthEMU int64) bool {
	if len(data) == 0 {
		return false
	}
	if maxWidthEMU <= 0 {
		maxWidthEMU = maxImageWidthEMU
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return false
	}
	ext := "png"
	switch format {
	case "jpeg":
		ext = "jpg"
	case "gif":
		ext = "gif"
	}
	w := int64(cfg.Width) * pxToEMU
	h := int64(cfg.Height) * pxToEMU
	if w > maxWidthEMU {
		h = h * maxWidthEMU / w
		w = maxWidthEMU
	}
	if h > maxImageHeightEMU {
		w = w * maxImageHeightEMU / h
		h = maxImageHeightEMU
	}
	n := len(d.images) + 1
	img := docxImage{
		rid: fmt.Sprintf("rIdImg%d", n), name: fmt.Sprintf("image%d.%s", n, ext),
		data: data, cx: w, cy: h, caption: caption, seq: n,
	}
	d.images = append(d.images, img)

	// 이미지 단락: 가운데, 첫 줄 들여쓰기 제거, 행간 auto(exact는 이미지를 자름).
	fmt.Fprintf(&d.buf,
		`<w:p><w:pPr><w:spacing w:before="120" w:after="60" w:line="240" w:lineRule="auto"/><w:ind w:firstLine="0"/><w:jc w:val="center"/></w:pPr>`+
			`<w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0">`+
			`<wp:extent cx="%d" cy="%d"/><wp:docPr id="%d" name="그림%d" descr="%s"/>`+
			`<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture">`+
			`<pic:pic><pic:nvPicPr><pic:cNvPr id="%d" name="%s"/><pic:cNvPicPr/></pic:nvPicPr>`+
			`<pic:blipFill><a:blip r:embed="%s"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill>`+
			`<pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%d" cy="%d"/></a:xfrm>`+
			`<a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr></pic:pic>`+
			`</a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`,
		img.cx, img.cy, img.seq, img.seq, esc(caption), img.seq, esc(img.name), img.rid, img.cx, img.cy)
	if caption != "" {
		// 캡션: 가운데, 10.5pt(5호), 28pt 행간.
		fmt.Fprintf(&d.buf,
			`<w:p><w:pPr><w:spacing w:before="0" w:after="120" w:line="560" w:lineRule="exact"/><w:ind w:firstLine="0"/><w:jc w:val="center"/></w:pPr>`+
				`<w:r><w:rPr><w:sz w:val="21"/><w:szCs w:val="21"/></w:rPr><w:t xml:space="preserve">그림 %d: %s</w:t></w:r></w:p>`,
			n, esc(caption))
	}
	return true
}
