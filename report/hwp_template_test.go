package report

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/chu0119/pojun/db"
)

func TestBuildTaskHWP(t *testing.T) {
	in := TaskDocxInput{
		TaskID:      1,
		Title:       "테스트 포털 모의해킹 결과보고서",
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
	for _, want := range []string{"(주)테스트기업", "Artex Strike", "‘26.12.28 ~ 26.12.30", "‘26.12.30", "타 사용자 개인정보 조회 (IDOR)", "JWT 서명 검증 누락"} {
		if !strings.Contains(asStr, want) {
			t.Errorf("Section0 missing %q", want)
		}
	}
	if strings.Contains(asStr, "테스트 포털 모의해킹 결과보고서") {
		t.Error("Section0 cover title should strip trailing duplicate report suffix")
	}
	for _, forbid := range []string{"에스케이쉴더스(주)", "20XX년", "XXX 선임"} {
		if strings.Contains(asStr, forbid) {
			t.Errorf("Section0 still contains placeholder %q", forbid)
		}
	}
	if got := strings.Count(asStr, "[이미지]"); got != 3 {
		t.Errorf("Section0 [이미지] count = %d, want 3 (cover image should be replaced with logo)", got)
	}

	binData, err := readOLEStream(b, "BIN0001.png")
	if err != nil {
		t.Fatalf("readOLEStream BIN0001.png: %v", err)
	}
	pfr := flate.NewReader(bytes.NewReader(binData))
	pngBytes, err := io.ReadAll(pfr)
	_ = pfr.Close()
	if err != nil {
		t.Fatalf("inflate BIN0001.png: %v", err)
	}
	if !bytes.HasPrefix(pngBytes, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}) {
		t.Fatal("BIN0001.png did not inflate to a valid PNG")
	}

	// Verify the 3x4 schedule table widths and merged single-line personnel cells.
	type rec struct {
		tag, level uint32
		body       []byte
	}
	var recs []rec
	pos = 0
	for pos+4 <= len(raw) {
		hdr := binary.LittleEndian.Uint32(raw[pos : pos+4])
		pos += 4
		tag := hdr & 0x3FF
		lvl := (hdr >> 10) & 0x3FF
		sz := (hdr >> 20) & 0xFFF
		if sz == 0xFFF {
			sz = binary.LittleEndian.Uint32(raw[pos : pos+4])
			pos += 4
		}
		if pos+int(sz) > len(raw) {
			break
		}
		recs = append(recs, rec{tag: tag, level: lvl, body: raw[pos : pos+int(sz)]})
		pos += int(sz)
	}
	foundTbl := false
	for i := 0; i < len(recs); i++ {
		if recs[i].tag == hwpTagTable && len(recs[i].body) >= 8 {
			rows := binary.LittleEndian.Uint16(recs[i].body[4:6])
			cols := binary.LittleEndian.Uint16(recs[i].body[6:8])
			if rows == 3 && cols == 4 && i+1 < len(recs) && recs[i+1].tag == hwpTagListHdr && len(recs[i+1].body) >= 34 {
				if binary.LittleEndian.Uint32(recs[i+1].body[16:20]) == 7902 {
					foundTbl = true
					tblLvl := recs[i].level
					for j := i + 1; j < len(recs) && recs[j].level >= tblLvl; j++ {
						if recs[j].tag != hwpTagListHdr || recs[j].level != tblLvl || len(recs[j].body) < 34 {
							continue
						}
						pc := binary.LittleEndian.Uint16(recs[j].body[0:2])
						col := binary.LittleEndian.Uint16(recs[j].body[8:10])
						row := binary.LittleEndian.Uint16(recs[j].body[10:12])
						w := binary.LittleEndian.Uint32(recs[j].body[16:20])
						switch col {
						case 1:
							if w != 15524 {
								t.Errorf("schedule table col1 width = %d, want 15524", w)
							}
						case 2:
							if w != 12239 {
								t.Errorf("schedule table col2 width = %d, want 12239", w)
							}
						case 3:
							if w != 9510 {
								t.Errorf("schedule table col3 width = %d, want 9510", w)
							}
							if (row == 1 || row == 2) && pc != 1 {
								t.Errorf("schedule table row=%d col=3 paraCount = %d, want 1", row, pc)
							}
						}
					}
					break
				}
			}
		}
	}
	if !foundTbl {
		t.Fatal("schedule 3x4 table not found in output Section0")
	}
}
