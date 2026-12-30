package report

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"image"
	"image/png"
	"io"
	"os"
	"strings"
	"testing"
)

// HWPX 산출물: mimetype 첫 항목·무압축, 모든 XML 정형, 표/그림/글꼴 반영.
func TestEncodeHWPX(t *testing.T) {
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 40, 20))); err != nil {
		t.Fatal(err)
	}
	d := NewDocx()
	d.CoverLine("침투 테스트 보고서", 52, true)
	d.PageBreak()
	d.TOC()
	d.H1("1. 개요 <&>")
	d.PRich("본문 **굵게** `code`")
	d.Bullet("목록 항목")
	d.TableFills([]string{"심각도", "건수"}, [][]string{{"높음", "1"}}, []string{"FBE5D5"})
	d.Code("GET /a HTTP/1.1\n\tHost: example.com")
	if !d.Image(img.Bytes(), "증거 화면") {
		t.Fatal("image rejected")
	}

	var out bytes.Buffer
	if err := d.EncodeHWPX(&out); err != nil {
		t.Fatal(err)
	}
	if p := os.Getenv("HWPX_SAMPLE"); p != "" {
		_ = os.WriteFile(p, out.Bytes(), 0o600)
	}
	zr, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if zr.File[0].Name != "mimetype" || zr.File[0].Method != zip.Store {
		t.Fatalf("mimetype must be first and stored: %s", zr.File[0].Name)
	}
	parts := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		parts[f.Name] = string(b)
		if strings.HasSuffix(f.Name, ".xml") || strings.HasSuffix(f.Name, ".hpf") {
			dec := xml.NewDecoder(bytes.NewReader(b))
			for {
				if _, err := dec.Token(); err == io.EOF {
					break
				} else if err != nil {
					t.Fatalf("%s: %v", f.Name, err)
				}
			}
		}
	}
	sec := parts["Contents/section0.xml"]
	for _, want := range []string{"침투 테스트 보고서", "&lt;&amp;&gt;", "<hp:tbl ", "<hp:pic ", "<hp:secPr ", `pageBreak="1"`, "<hp:tab/>", "<hp:lineBreak/>"} {
		if !strings.Contains(sec, want) {
			t.Errorf("section0 missing %q", want)
		}
	}
	if strings.Contains(sec, "<!--TOC-->") {
		t.Error("TOC marker not replaced")
	}
	if !strings.Contains(parts["Contents/header.xml"], `face="맑은 고딕"`) || parts["BinData/image1.png"] == "" {
		t.Error("font or picture missing")
	}
}
