package report

import (
	"bytes"
	"compress/flate"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/chu0119/pojun/db"
)

func TestBuildTaskHWP(t *testing.T) {
	in := TaskDocxInput{
		TaskID:      1,
		Title:       "테스트 포털",
		Goal:        "웹 서비스 및 API의 인증·권한 취약점을 점검하여 보고합니다.",
		GeneratedAt: time.Date(2026, 12, 30, 14, 0, 0, 0, time.UTC),
		Customer:    "(주)테스트기업",
		TestWindow:  "2026-12-28 ~ 2026-12-30",
		AssetNames:  map[int64]string{1: "portal.example.com"},
		Findings: []*db.DBFinding{
			{
				ID:       1,
				Name:     "타 사용자 개인정보 조회 (IDOR)",
				Severity: "critical",
				Summary:  "주문 번호 변경만으로 타인의 개인정보가 조회됩니다.",
				AssetIDs: []int64{1},
				Report:   "## 대응 방안\n- 소유권 검증 조건을 추가하세요.",
			},
			{
				ID:       2,
				Name:     "JWT 서명 검증 누락",
				Severity: "high",
				Summary:  "alg:none 토큰으로 관리자 API 접근이 가능합니다.",
			},
		},
	}

	var out bytes.Buffer
	if err := BuildTaskHWP(in, &out); err != nil {
		t.Fatalf("BuildTaskHWP failed: %v", err)
	}
	b := out.Bytes()
	if !bytes.Equal(b[:8], []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}) {
		t.Fatal("output is not a valid OLE2 HWP file")
	}

	sec0, err := readOLEStream(b, "Section0")
	if err != nil {
		t.Fatalf("readOLEStream Section0: %v", err)
	}
	fr := flate.NewReader(bytes.NewReader(sec0))
	raw, err := io.ReadAll(fr)
	_ = fr.Close()
	if err != nil {
		t.Fatalf("inflate Section0: %v", err)
	}

	// Parse actual HWPTAG_PARA_TEXT records so UTF-16LE alignment matches Hangul.
	var sb strings.Builder
	pos := 0
	for pos+4 <= len(raw) {
		hdr := uint32(raw[pos]) | uint32(raw[pos+1])<<8 | uint32(raw[pos+2])<<16 | uint32(raw[pos+3])<<24
		pos += 4
		tag := hdr & 0x3FF
		sz := (hdr >> 20) & 0xFFF
		if sz == 0xFFF {
			sz = uint32(raw[pos]) | uint32(raw[pos+1])<<8 | uint32(raw[pos+2])<<16 | uint32(raw[pos+3])<<24
			pos += 4
		}
		if pos+int(sz) > len(raw) {
			break
		}
		if tag == hwpTagParaT {
			sb.WriteString(decodeUTF16LE(raw[pos : pos+int(sz)]))
			sb.WriteByte('\n')
		}
		pos += int(sz)
	}
	asStr := sb.String()
	for _, want := range []string{"(주)테스트기업", "Artex Strike", "타 사용자 개인정보 조회 (IDOR)", "JWT 서명 검증 누락"} {
		if !strings.Contains(asStr, want) {
			t.Errorf("Section0 missing %q", want)
		}
	}
	for _, forbid := range []string{"에스케이쉴더스(주)", "20XX년"} {
		if strings.Contains(asStr, forbid) {
			t.Errorf("Section0 still contains placeholder %q", forbid)
		}
	}
}
