package report

import (
	"bytes"
	"compress/flate"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf16"

	"github.com/chu0119/pojun/db"
)

//go:embed template.hwp
var hwpTemplateBytes []byte

// HWPContentType is the MIME type for native binary HWP5 documents.
const HWPContentType = "application/x-hwp"

const (
	oleFreeSect  uint32 = 0xFFFFFFFF
	oleEndOfChn  uint32 = 0xFFFFFFFE
	oleFatSect   uint32 = 0xFFFFFFFD
	oleDirEntSz  int    = 128
	hwpTagParaH  uint32 = 66
	hwpTagParaT  uint32 = 67
	hwpTagLineSg uint32 = 69
)

// BuildTaskHWP fills the embedded 템플릿.hwp binary directly by patching only
// text inside BodyText/Section0 while keeping FileHeader, DocInfo (all fonts,
// sizes, borders, fills), PrvImage, and every table layout byte-for-byte intact.
func BuildTaskHWP(in TaskDocxInput, w io.Writer) error {
	repl := buildHWPReplacements(in)
	origSec0, err := readOLEStream(hwpTemplateBytes, "Section0")
	if err != nil {
		return fmt.Errorf("read template Section0: %w", err)
	}
	patchedSec0, err := patchSection0Text(origSec0, repl)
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

func buildHWPReplacements(in TaskDocxInput) func(string) string {
	customer := nz(in.Customer, "고객사")
	systemName := nz(in.Title, "대상 시스템")
	yearStr := fmt.Sprintf("%d년", in.GeneratedAt.Year())
	monthStr := in.GeneratedAt.Format("2006. 01.")
	dateFullStr := in.GeneratedAt.Format("2006년 01월 02일")
	testWin := nz(in.TestWindow, in.GeneratedAt.Format("2006-01-02"))
	repDate := in.GeneratedAt.Format("2006-01-02")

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

	if len(sorted) >= 1 {
		f0 := sorted[0]
		exactPairs = append(exactPairs,
			[2]string{"기능 수준 권한 부여 미흡(BFLA)", findingTitle(f0)},
			[2]string{"사용자 개인정보(이름,이메일,전화번호) 탈취", firstSentence(f0.Summary, 60)},
		)
		if strings.TrimSpace(f0.Summary) != "" {
			exactPairs = append(exactPairs,
				[2]string{"API 서버에서 요청자의 역할 및 권한을 적절히 검증하지 않아, 일반 사용자가 관리자 전용 기능 등 권한 범위를 벗어난 기능을 실행할 수 있음.", strings.TrimSpace(f0.Summary)},
				[2]string{"화면에서 해당 기능을 숨기더라도 서버에서 권한 검증을 수행하지 않을 경우 API를 통해 기능을 실행할 수 있음.", ""},
				[2]string{"허용되지 않은 기능의 종류에 따라 민감정보 조회·다운로드, 데이터 변경·삭제 또는 사용자 권한 변경이 가능할 수 있음.", ""},
			)
		}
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
	}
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

func patchSection0Text(raw []byte, replacer func(string) string) ([]byte, error) {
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
	var outRecs []hwpRec
	for _, r := range recs {
		if r.tag == hwpTagParaH {
			paraModified = false
			lastParaHeaderIdx = len(outRecs)
			outRecs = append(outRecs, r)
			continue
		}
		if r.tag == hwpTagLineSg && paraModified {
			// Drop stale line-segment cache so Hangul recalculates wrapping cleanly.
			continue
		}
		if r.tag == hwpTagParaT && len(r.body) >= 2 {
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
