package report

import (
	"bytes"
	"compress/flate"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/JaewonB37/Artex-Strike/db"
)

//go:embed template.hwp
var hwpTemplateBytes []byte

// HWPContentType is the MIME type for native binary HWP5 documents.
const HWPContentType = "application/x-hwp"

const (
	oleFreeSect  uint32 = 0xFFFFFFFF
	oleEndOfChn  uint32 = 0xFFFFFFFE
	oleFatSect   uint32 = 0xFFFFFFFD
	oleDirEntSz     int    = 128
	hwpTagParaH     uint32 = 66
	hwpTagParaT     uint32 = 67
	hwpTagCharShape uint32 = 68
	hwpTagLineSg    uint32 = 69
	hwpTagListHdr   uint32 = 72
	hwpTagTable     uint32 = 77
)

// BuildTaskHWP fills the embedded 템플릿.hwp binary directly by patching only
// text inside BodyText/Section0 while keeping FileHeader, DocInfo (all fonts,
// sizes, borders, fills), PrvImage, and every table layout byte-for-byte intact.
func BuildTaskHWP(in TaskDocxInput, w io.Writer) error {
	repl, descBullets := buildHWPReplacements(in)
	origSec0, err := readOLEStream(hwpTemplateBytes, "Section0")
	if err != nil {
		return fmt.Errorf("read template Section0: %w", err)
	}
	patchedSec0, err := patchSection0Text(origSec0, repl, descBullets)
	if err != nil {
		return fmt.Errorf("patch Section0: %w", err)
	}
	outBytes, err := patchOLEStream(hwpTemplateBytes, "Section0", patchedSec0)
	if err != nil {
		return fmt.Errorf("patch OLE Section0: %w", err)
	}
	_, err = w.Write(outBytes)
	return err
}

var dateTokenRe = regexp.MustCompile(`(\d{4}|\d{2})[-./](\d{1,2})[-./](\d{1,2})`)

func cleanCoverSystemName(title string) string {
	s := strings.TrimSpace(title)
	suffixes := []string{
		"모의해킹 결과보고서",
		"모의해킹 결과 보고서",
		"취약점 진단 결과보고서",
		"침투 테스트 결과보고서",
		"침투 테스트 보고서",
		"결과보고서",
		"결과 보고서",
	}
	for {
		trimmed := strings.TrimSpace(s)
		removed := false
		for _, suf := range suffixes {
			if strings.HasSuffix(trimmed, suf) {
				trimmed = strings.TrimSpace(strings.TrimSuffix(trimmed, suf))
				removed = true
				break
			}
		}
		s = trimmed
		if !removed {
			break
		}
	}
	if s == "" {
		return "대상 시스템"
	}
	return s
}

func formatShortDate(t time.Time) string {
	return fmt.Sprintf("‘%02d.%02d.%02d", t.Year()%100, int(t.Month()), t.Day())
}

func formatShortDateRange(window string, fallback time.Time) string {
	matches := dateTokenRe.FindAllStringSubmatch(strings.TrimSpace(window), -1)
	if len(matches) >= 2 {
		y1, _ := strconv.Atoi(matches[0][1])
		m1, _ := strconv.Atoi(matches[0][2])
		d1, _ := strconv.Atoi(matches[0][3])
		y2, _ := strconv.Atoi(matches[1][1])
		m2, _ := strconv.Atoi(matches[1][2])
		d2, _ := strconv.Atoi(matches[1][3])
		return fmt.Sprintf("‘%02d.%02d.%02d ~ %02d.%02d.%02d", y1%100, m1, d1, y2%100, m2, d2)
	}
	if len(matches) == 1 {
		y1, _ := strconv.Atoi(matches[0][1])
		m1, _ := strconv.Atoi(matches[0][2])
		d1, _ := strconv.Atoi(matches[0][3])
		return fmt.Sprintf("‘%02d.%02d.%02d", y1%100, m1, d1)
	}
	return formatShortDate(fallback)
}

func extractFindingDescBullets(f *db.DBFinding) []string {
	if f == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		s := strings.TrimSpace(raw)
		for _, prefix := range []string{"• ", "- ", "* "} {
			s = strings.TrimSpace(strings.TrimPrefix(s, prefix))
		}
		if s == "" || seen[s] || len(out) >= 3 {
			return
		}
		seen[s] = true
		out = append(out, s)
	}

	// 1. Split Summary into sentences (up to 3).
	if sum := strings.TrimSpace(strings.ReplaceAll(f.Summary, "\r\n", "\n")); sum != "" {
		sum = strings.ReplaceAll(sum, "\n", " ")
		for _, part := range splitKoreanSentences(sum) {
			add(part)
		}
	}

	// 2. If fewer than 3 bullets, pull explanation/cause/steps lines from Report before remediation heading.
	if len(out) < 3 && strings.TrimSpace(f.Report) != "" {
		for _, ln := range strings.Split(strings.ReplaceAll(f.Report, "\r\n", "\n"), "\n") {
			t := strings.TrimSpace(ln)
			if t == "" {
				continue
			}
			if strings.HasPrefix(t, "#") {
				low := strings.ToLower(t)
				if strings.Contains(low, "조치") || strings.Contains(low, "대응") || strings.Contains(low, "수정") || strings.Contains(low, "권고") || strings.Contains(low, "remediation") {
					break
				}
				continue
			}
			add(t)
			if len(out) >= 3 {
				break
			}
		}
	}

	// 3. If still fewer than 2 bullets, add brief business impact description.
	if len(out) < 2 {
		if imp := strings.TrimSpace(businessImpactBrief(f.Severity)); imp != "" {
			add(imp)
		}
	}
	return out
}

func splitKoreanSentences(s string) []string {
	var parts []string
	var buf strings.Builder
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		buf.WriteRune(rs[i])
		if rs[i] == '.' && i+1 < len(rs) && rs[i+1] == ' ' {
			part := strings.TrimSpace(buf.String())
			if part != "" {
				parts = append(parts, part)
			}
			buf.Reset()
		}
	}
	if tail := strings.TrimSpace(buf.String()); tail != "" {
		parts = append(parts, tail)
	}
	return parts
}

func buildHWPReplacements(in TaskDocxInput) (func(string) string, []string) {
	customer := nz(in.Customer, "고객사")
	systemName := cleanCoverSystemName(in.Title)
	yearStr := fmt.Sprintf("%d년", in.GeneratedAt.Year())
	monthStr := in.GeneratedAt.Format("2006. 01.")
	dateFullStr := in.GeneratedAt.Format("2006년 01월 02일")
	testWin := formatShortDateRange(in.TestWindow, in.GeneratedAt)
	repDate := formatShortDate(in.GeneratedAt)

	sorted := append([]*db.DBFinding(nil), in.Findings...)
	sort.SliceStable(sorted, func(i, j int) bool { return sevRankKey(sorted[i]) < sevRankKey(sorted[j]) })

	_, riskSummary := overallRiskRating(sorted)

	exactPairs := [][2]string{
		{"에스케이쉴더스(주)", "Artex Strike"},
		{"20XX년 XX월 XX일", dateFullStr},
		{"20XX년", yearStr},
		{"고객사명", customer},
		{"시스템명", systemName},
		{"2026. 12.", monthStr},
		{"‘26.12.10 ~ 26.12.15", testWin},
		{"‘26.12.14 ~ 26.12.15", repDate},
		{"XXX 책임", "Artex Strike"},
		{"XXX 선임", ""},
		{"발견된 취약점은 총 2개의 취약점이며 아래와 같습니다.", fmt.Sprintf("발견된 취약점은 총 %d개의 취약점이며 아래와 같습니다.", len(sorted))},
	}

	if g := strings.TrimSpace(in.Goal); g != "" {
		exactPairs = append(exactPairs, [2]string{
			"대외 공개 API 서비스에 대해 OWASP API Security Top 10 기반의 취약점 점검을 수행하고, 식별된 취약점을 활용하여 타 사용자 계정정보 탈취, 관리자 권한 획득 및 중요정보에 대한 비인가 접근 가능 여부를 검증하는 것을 모의해킹의 최종 목표로 선정",
			g,
		})
	}
	exactPairs = append(exactPairs, [2]string{
		"서비스명 대상 모의해킹 수행 결과 사용자 개인정보(이름,이메일,전화번호)약 1만 8천 건 탈취가 가능하였고 확보한 usrId를 통해 비밀번호 초기화 후 계정 탈취가 가능하였습니다.",
		riskSummary,
	})

	var descBullets []string
	if len(sorted) >= 1 {
		f0 := sorted[0]
		descBullets = extractFindingDescBullets(f0)
		exactPairs = append(exactPairs,
			[2]string{"기능 수준 권한 부여 미흡(BFLA)", findingTitle(f0)},
			[2]string{"사용자 개인정보(이름,이메일,전화번호) 탈취", firstSentence(f0.Summary, 60)},
		)
		if len(f0.AssetIDs) > 0 {
			exactPairs = append(exactPairs,
				[2]string{"url:", "url: " + assetNames(f0.AssetIDs, in.AssetNames)},
			)
		}
		if rem := extractRemediationBullets(f0.Report, f0.Severity); rem != "" {
			firstRem := strings.TrimSpace(strings.TrimPrefix(strings.Split(rem, "\n")[0], "• "))
			if firstRem != "" {
				exactPairs = append(exactPairs,
					[2]string{"역할별로 허용되는 API 기능을 정의하고, 기능 실행 전 서버에서 요청자의 권한을 검증하도록 조치 권고.", firstRem},
				)
			}
		}
	}
	if len(sorted) >= 2 {
		f1 := sorted[1]
		exactPairs = append(exactPairs,
			[2]string{"인증 체계 미흡", findingTitle(f1)},
			[2]string{"임의 사용자 비밀번호 초기화 및 재설정 가능", firstSentence(f1.Summary, 60)},
		)
	}

	return func(s string) string {
		out := s
		for _, pair := range exactPairs {
			if strings.Contains(out, pair[0]) {
				out = strings.ReplaceAll(out, pair[0], pair[1])
			}
		}
		return out
	}, descBullets
}

// isHWPExtendedChar reports whether a UTF-16 code unit in HWP5 PARA_TEXT
// is an extended/inline control consuming 8 uint16 units (16 bytes total).
func isHWPExtendedChar(ch uint16) bool {
	switch ch {
	case 1, 2, 3, 4, 5, 6, 7, 8, 9, 11, 12, 14, 15, 16, 17, 18, 21, 22, 23:
		return true
	default:
		return false
	}
}

func patchSection0Text(raw []byte, replacer func(string) string, descBullets []string) ([]byte, error) {
	fr := flate.NewReader(bytes.NewReader(raw))
	defer fr.Close()
	data, err := io.ReadAll(fr)
	if err != nil {
		return nil, fmt.Errorf("inflate Section0: %w", err)
	}

	type hwpRec struct {
		tag   uint32
		level uint32
		body  []byte
	}
	var recs []hwpRec
	pos := 0
	for pos+4 <= len(data) {
		hdr := binary.LittleEndian.Uint32(data[pos : pos+4])
		pos += 4
		tag := hdr & 0x3FF
		level := (hdr >> 10) & 0x3FF
		size := (hdr >> 20) & 0xFFF
		if size == 0xFFF {
			if pos+4 > len(data) {
				break
			}
			size = binary.LittleEndian.Uint32(data[pos : pos+4])
			pos += 4
		}
		end := pos + int(size)
		if end > len(data) {
			break
		}
		cp := make([]byte, int(size))
		copy(cp, data[pos:end])
		recs = append(recs, hwpRec{tag: tag, level: level, body: cp})
		pos = end
	}

	lastParaHeaderIdx := -1
	paraModified := false
	inScheduleTbl := false
	schedTblLevel := uint32(0)
	schedCellListIdx := -1
	schedCellParaIdx := -1
	schedDropPara := false
	schedNormalizeCS := false
	schedWidths := [4]uint32{7902, 15524, 12239, 9510}

	inFindingSumTbl := false
	findingSumLevel := uint32(0)
	inDescCell := false
	descCellParaIdx := -1
	descDropPara := false
	descKeep := len(descBullets)
	if descKeep > 3 {
		descKeep = 3
	}

	var outRecs []hwpRec
	for i := 0; i < len(recs); i++ {
		r := recs[i]

		// Detect the "진단 일정 및 수행 인력" 3x4 table (col 0 width == 7902).
		if r.tag == hwpTagTable && len(r.body) >= 8 {
			rows := binary.LittleEndian.Uint16(r.body[4:6])
			cols := binary.LittleEndian.Uint16(r.body[6:8])
			if rows == 3 && cols == 4 && i+1 < len(recs) && recs[i+1].tag == hwpTagListHdr && len(recs[i+1].body) >= 34 {
				w0 := binary.LittleEndian.Uint32(recs[i+1].body[16:20])
				if w0 == 7902 {
					inScheduleTbl = true
					schedTblLevel = r.level
					schedCellListIdx = -1
					schedCellParaIdx = -1
					schedDropPara = false
					schedNormalizeCS = false
				}
			}
			// Detect the Section III 3x2 finding summary table (col 0 width == 7364).
			if rows == 3 && cols == 2 && i+1 < len(recs) && recs[i+1].tag == hwpTagListHdr && len(recs[i+1].body) >= 34 {
				w0 := binary.LittleEndian.Uint32(recs[i+1].body[16:20])
				if w0 == 7364 {
					inFindingSumTbl = true
					findingSumLevel = r.level
					inDescCell = false
					descCellParaIdx = -1
					descDropPara = false
				}
			}
			outRecs = append(outRecs, r)
			continue
		}

		// Exit the finding summary table once we step back up above the table level.
		if inFindingSumTbl && r.level < findingSumLevel {
			inFindingSumTbl = false
			inDescCell = false
			descCellParaIdx = -1
			descDropPara = false
		}

		if inFindingSumTbl && r.tag == hwpTagListHdr && r.level == findingSumLevel && len(r.body) >= 34 {
			col := binary.LittleEndian.Uint16(r.body[8:10])
			row := binary.LittleEndian.Uint16(r.body[10:12])
			pc := binary.LittleEndian.Uint16(r.body[0:2])
			if row == 0 && col == 1 && pc == 3 && descKeep > 0 {
				binary.LittleEndian.PutUint16(r.body[0:2], uint16(descKeep))
				inDescCell = true
				descCellParaIdx = -1
				descDropPara = false
			} else {
				inDescCell = false
				descDropPara = false
			}
			outRecs = append(outRecs, r)
			continue
		}

		// Exit the schedule table once we step back up to or above the table level.
		if inScheduleTbl && r.level < schedTblLevel {
			inScheduleTbl = false
			schedCellListIdx = -1
			schedCellParaIdx = -1
			schedDropPara = false
			schedNormalizeCS = false
		}

		if inScheduleTbl && r.tag == hwpTagListHdr && r.level == schedTblLevel && len(r.body) >= 34 {
			col := binary.LittleEndian.Uint16(r.body[8:10])
			row := binary.LittleEndian.Uint16(r.body[10:12])
			pc := binary.LittleEndian.Uint16(r.body[0:2])
			if col < 4 {
				binary.LittleEndian.PutUint32(r.body[16:20], schedWidths[col])
			}
			if col == 2 || col == 3 {
				binary.LittleEndian.PutUint16(r.body[24:26], 85)
				binary.LittleEndian.PutUint16(r.body[26:28], 85)
			}
			schedDropPara = false
			schedNormalizeCS = false
			schedCellParaIdx = -1
			if col == 3 && (row == 1 || row == 2) && pc == 2 {
				binary.LittleEndian.PutUint16(r.body[0:2], 1)
				schedNormalizeCS = true
			}
			schedCellListIdx = len(outRecs)
			outRecs = append(outRecs, r)
			continue
		}

		if r.tag == hwpTagParaH {
			if inFindingSumTbl && inDescCell && r.level == findingSumLevel {
				descCellParaIdx++
				if descCellParaIdx >= descKeep {
					// Drop unused bullet paragraphs completely (zero empty bullets).
					descDropPara = true
					continue
				}
				descDropPara = false
				if len(r.body) >= 4 {
					orig := binary.LittleEndian.Uint32(r.body[0:4])
					if descCellParaIdx == descKeep-1 {
						binary.LittleEndian.PutUint32(r.body[0:4], orig|0x80000000)
					} else {
						binary.LittleEndian.PutUint32(r.body[0:4], orig&0x7FFFFFFF)
					}
				}
			}
			if inScheduleTbl && r.level == schedTblLevel && schedCellListIdx >= 0 {
				schedCellParaIdx++
				if schedNormalizeCS && schedCellParaIdx == 1 {
					// Drop the entire second paragraph ("XXX 선임") inside col 3 data cells.
					schedDropPara = true
					continue
				}
				schedDropPara = false
				if schedNormalizeCS && schedCellParaIdx == 0 && len(r.body) >= 4 {
					orig := binary.LittleEndian.Uint32(r.body[0:4])
					binary.LittleEndian.PutUint32(r.body[0:4], orig|0x80000000)
				}
			}
			paraModified = false
			lastParaHeaderIdx = len(outRecs)
			outRecs = append(outRecs, r)
			continue
		}

		if (inScheduleTbl && schedDropPara && r.level > schedTblLevel) ||
			(inFindingSumTbl && inDescCell && descDropPara && r.level > findingSumLevel) {
			continue
		}

		if r.tag == hwpTagLineSg && (paraModified || inScheduleTbl || (inFindingSumTbl && inDescCell)) {
			// Drop stale line-segment cache so Hangul recalculates wrapping cleanly.
			continue
		}

		if r.tag == hwpTagCharShape &&
			((inScheduleTbl && schedNormalizeCS && schedCellParaIdx == 0) ||
				(inFindingSumTbl && inDescCell && descCellParaIdx >= 0 && descCellParaIdx < descKeep)) &&
			len(r.body) > 8 {
			// Normalize multi-run CHAR_SHAPE to a single run (0, firstCharShapeID).
			csID := binary.LittleEndian.Uint32(r.body[4:8])
			single := make([]byte, 8)
			binary.LittleEndian.PutUint32(single[0:4], 0)
			binary.LittleEndian.PutUint32(single[4:8], csID)
			r.body = single
		}

		if r.tag == hwpTagParaT && len(r.body) >= 2 {
			if inFindingSumTbl && inDescCell && descCellParaIdx >= 0 && descCellParaIdx < descKeep {
				line := "• " + descBullets[descCellParaIdx] + "\r"
				enc := utf16.Encode([]rune(line))
				nb := make([]byte, len(enc)*2)
				for idxU, u := range enc {
					binary.LittleEndian.PutUint16(nb[idxU*2:idxU*2+2], u)
				}
				r.body = nb
				paraModified = true
				if lastParaHeaderIdx >= 0 && len(outRecs[lastParaHeaderIdx].body) >= 4 {
					orig := binary.LittleEndian.Uint32(outRecs[lastParaHeaderIdx].body[0:4])
					flag := orig & 0x80000000
					binary.LittleEndian.PutUint32(outRecs[lastParaHeaderIdx].body[0:4], flag|uint32(len(enc)))
				}
			} else {
				newBody, nchars, changed := replaceParaText(r.body, replacer)
				if changed {
					r.body = newBody
					paraModified = true
					if lastParaHeaderIdx >= 0 && len(outRecs[lastParaHeaderIdx].body) >= 4 {
						orig := binary.LittleEndian.Uint32(outRecs[lastParaHeaderIdx].body[0:4])
						flag := orig & 0x80000000
						binary.LittleEndian.PutUint32(outRecs[lastParaHeaderIdx].body[0:4], flag|uint32(nchars))
					}
				}
			}
		}
		outRecs = append(outRecs, r)
	}

	var rawOut bytes.Buffer
	for _, r := range outRecs {
		sz := uint32(len(r.body))
		if sz < 0xFFF {
			hdr := (r.tag & 0x3FF) | ((r.level & 0x3FF) << 10) | (sz << 20)
			_ = binary.Write(&rawOut, binary.LittleEndian, hdr)
		} else {
			hdr := (r.tag & 0x3FF) | ((r.level & 0x3FF) << 10) | (0xFFF << 20)
			_ = binary.Write(&rawOut, binary.LittleEndian, hdr)
			_ = binary.Write(&rawOut, binary.LittleEndian, sz)
		}
		rawOut.Write(r.body)
	}

	var comp bytes.Buffer
	fw, err := flate.NewWriter(&comp, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(rawOut.Bytes()); err != nil {
		_ = fw.Close()
		return nil, err
	}
	if err := fw.Close(); err != nil {
		return nil, err
	}
	return comp.Bytes(), nil
}

func replaceParaText(body []byte, replacer func(string) string) ([]byte, int, bool) {
	// Parse into alternating control-bytes and plain-text chunks so controls survive intact.
	type seg struct {
		isCtrl bool
		raw    []byte
		text   string
	}
	var segs []seg
	var textBuf []uint16
	flushText := func() {
		if len(textBuf) > 0 {
			segs = append(segs, seg{isCtrl: false, text: string(utf16.Decode(textBuf))})
			textBuf = nil
		}
	}
	i := 0
	for i+2 <= len(body) {
		ch := binary.LittleEndian.Uint16(body[i : i+2])
		if isHWPExtendedChar(ch) && i+16 <= len(body) {
			flushText()
			segs = append(segs, seg{isCtrl: true, raw: body[i : i+16]})
			i += 16
			continue
		}
		if ch == 10 || ch == 13 || ch == 24 || ch == 30 || ch == 31 {
			flushText()
			segs = append(segs, seg{isCtrl: true, raw: body[i : i+2]})
			i += 2
			continue
		}
		textBuf = append(textBuf, ch)
		i += 2
	}
	flushText()

	changed := false
	for idx := range segs {
		if segs[idx].isCtrl {
			continue
		}
		rep := replacer(segs[idx].text)
		if rep != segs[idx].text {
			segs[idx].text = rep
			changed = true
		}
	}
	if !changed {
		return body, len(body) / 2, false
	}

	var out bytes.Buffer
	nchars := 0
	for _, s := range segs {
		if s.isCtrl {
			out.Write(s.raw)
			nchars += len(s.raw) / 2
		} else {
			enc := utf16.Encode([]rune(s.text))
			for _, u := range enc {
				_ = binary.Write(&out, binary.LittleEndian, u)
			}
			nchars += len(enc)
		}
	}
	return out.Bytes(), nchars, true
}

// --- Minimal pure-Go OLE2 stream reader/patcher ---

func readOLEStream(ole []byte, targetName string) ([]byte, error) {
	if len(ole) < 512 || !bytes.Equal(ole[:8], []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}) {
		return nil, errors.New("not a valid OLE2 file")
	}
	secSize := 1 << binary.LittleEndian.Uint16(ole[30:32])
	dirStart := binary.LittleEndian.Uint32(ole[48:52])
	miniCutoff := binary.LittleEndian.Uint32(ole[56:60])

	secSlice := func(n uint32) []byte {
		off := int(n+1) * secSize
		if off+secSize > len(ole) {
			return nil
		}
		return ole[off : off+secSize]
	}

	var fat []uint32
	for i := 0; i < 109; i++ {
		fs := binary.LittleEndian.Uint32(ole[76+i*4 : 80+i*4])
		if fs >= oleFatSect {
			break
		}
		s := secSlice(fs)
		for j := 0; j+4 <= len(s); j += 4 {
			fat = append(fat, binary.LittleEndian.Uint32(s[j:j+4]))
		}
	}

	chain := func(start uint32) []byte {
		var out []byte
		cur := start
		seen := map[uint32]bool{}
		for cur < uint32(len(fat)) && !seen[cur] {
			seen[cur] = true
			out = append(out, secSlice(cur)...)
			cur = fat[cur]
		}
		return out
	}

	dirBytes := chain(dirStart)
	for i := 0; i+oleDirEntSz <= len(dirBytes); i += oleDirEntSz {
		e := dirBytes[i : i+oleDirEntSz]
		nlen := int(binary.LittleEndian.Uint16(e[64:66]))
		if nlen < 2 || nlen > 64 {
			continue
		}
		name := decodeUTF16LE(e[:nlen-2])
		if name == targetName && e[66] == 2 {
			start := binary.LittleEndian.Uint32(e[116:120])
			sz := binary.LittleEndian.Uint32(e[120:124])
			if sz < miniCutoff {
				return nil, fmt.Errorf("stream %s is in mini-stream (unsupported)", targetName)
			}
			data := chain(start)
			if int(sz) > len(data) {
				return nil, fmt.Errorf("stream %s truncated", targetName)
			}
			return data[:sz], nil
		}
	}
	return nil, fmt.Errorf("stream %s not found", targetName)
}

func patchOLEStream(orig []byte, targetName string, newData []byte) ([]byte, error) {
	buf := make([]byte, len(orig))
	copy(buf, orig)
	secSize := 1 << binary.LittleEndian.Uint16(buf[30:32])
	dirStart := binary.LittleEndian.Uint32(buf[48:52])
	miniCutoff := binary.LittleEndian.Uint32(buf[56:60])

	if uint32(len(newData)) < miniCutoff {
		// Pad with zeros only if compressed stream shrank below miniCutoff? No, keep as regular stream
		// by ensuring size >= miniCutoff isn't strictly required by Hangul if padded, OR return error.
		// HWP5 Section0 for this template is ~6KB; deflated output stays well above 4KB.
		return nil, fmt.Errorf("patched stream %s too small (%d < %d)", targetName, len(newData), miniCutoff)
	}

	var fatSectors []uint32
	for i := 0; i < 109; i++ {
		fs := binary.LittleEndian.Uint32(buf[76+i*4 : 80+i*4])
		if fs >= oleFatSect {
			break
		}
		fatSectors = append(fatSectors, fs)
	}
	entriesPerFAT := secSize / 4
	fat := make([]uint32, 0, len(fatSectors)*entriesPerFAT)
	for _, fs := range fatSectors {
		off := int(fs+1) * secSize
		for j := 0; j < entriesPerFAT; j++ {
			fat = append(fat, binary.LittleEndian.Uint32(buf[off+j*4:off+j*4+4]))
		}
	}

	totalSectors := func() int { return (len(buf) - secSize) / secSize }

	// Locate target directory entry and record its physical byte offset inside buf.
	dirSec := dirStart
	foundDirOff := -1
	var oldStart uint32
	seenDir := map[uint32]bool{}
	for dirSec < uint32(len(fat)) && !seenDir[dirSec] {
		seenDir[dirSec] = true
		base := int(dirSec+1) * secSize
		for off := 0; off+oleDirEntSz <= secSize; off += oleDirEntSz {
			e := buf[base+off : base+off+oleDirEntSz]
			nlen := int(binary.LittleEndian.Uint16(e[64:66]))
			if nlen < 2 || nlen > 64 {
				continue
			}
			if decodeUTF16LE(e[:nlen-2]) == targetName && e[66] == 2 {
				foundDirOff = base + off
				oldStart = binary.LittleEndian.Uint32(e[116:120])
				break
			}
		}
		if foundDirOff >= 0 {
			break
		}
		dirSec = fat[dirSec]
	}
	if foundDirOff < 0 {
		return nil, fmt.Errorf("stream %s not found in directory", targetName)
	}

	// Free old sector chain.
	cur := oldStart
	seenOld := map[uint32]bool{}
	for cur < uint32(len(fat)) && !seenOld[cur] {
		seenOld[cur] = true
		next := fat[cur]
		fat[cur] = oleFreeSect
		cur = next
	}

	// Allocate sectors needed for newData.
	needed := (len(newData) + secSize - 1) / secSize
	alloc := make([]uint32, 0, needed)
	for i := 0; i < totalSectors() && len(alloc) < needed; i++ {
		if i < len(fat) && fat[i] == oleFreeSect {
			alloc = append(alloc, uint32(i))
		}
	}
	for len(alloc) < needed {
		newIdx := uint32(totalSectors())
		buf = append(buf, make([]byte, secSize)...)
		if int(newIdx) >= len(fat) {
			// Allocate a new FAT sector and register it in DIFAT header.
			if len(fatSectors) >= 109 {
				return nil, errors.New("OLE2 DIFAT full")
			}
			fatSecIdx := newIdx
			fatSectors = append(fatSectors, fatSecIdx)
			binary.LittleEndian.PutUint32(buf[76+(len(fatSectors)-1)*4:80+(len(fatSectors)-1)*4], fatSecIdx)
			binary.LittleEndian.PutUint32(buf[44:48], uint32(len(fatSectors)))
			for j := 0; j < entriesPerFAT; j++ {
				fat = append(fat, oleFreeSect)
			}
			fat[fatSecIdx] = oleFatSect
			// Now append another sector for data.
			newIdx = uint32(totalSectors())
			buf = append(buf, make([]byte, secSize)...)
		}
		alloc = append(alloc, newIdx)
	}

	// Write newData into allocated sectors and chain them in FAT.
	for i, sidx := range alloc {
		srcStart := i * secSize
		srcEnd := srcStart + secSize
		if srcEnd > len(newData) {
			srcEnd = len(newData)
		}
		dst := int(sidx+1) * secSize
		copy(buf[dst:dst+secSize], make([]byte, secSize))
		copy(buf[dst:], newData[srcStart:srcEnd])
		if i == len(alloc)-1 {
			fat[sidx] = oleEndOfChn
		} else {
			fat[sidx] = alloc[i+1]
		}
	}

	// Flush FAT back to all FAT sectors.
	for fi, fs := range fatSectors {
		off := int(fs+1) * secSize
		for j := 0; j < entriesPerFAT; j++ {
			idx := fi*entriesPerFAT + j
			v := oleFreeSect
			if idx < len(fat) {
				v = fat[idx]
			}
			binary.LittleEndian.PutUint32(buf[off+j*4:off+j*4+4], v)
		}
	}

	// Update directory entry start sector and size.
	binary.LittleEndian.PutUint32(buf[foundDirOff+116:foundDirOff+120], alloc[0])
	binary.LittleEndian.PutUint32(buf[foundDirOff+120:foundDirOff+124], uint32(len(newData)))
	return buf, nil
}

func decodeUTF16LE(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[i*2 : i*2+2])
	}
	return string(utf16.Decode(u))
}
