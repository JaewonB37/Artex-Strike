// Package docpreview는 작업에서 얻은 Office / PDF 문서를 표본 렌더해 이미지로 만든다:
// Office(doc/xls/ppt/csv)는 LibreOffice로 PDF 변환한 뒤 poppler의 pdftoppm으로 앞 N페이지를
// JPEG로 렌더한다. 상태 없는 변환만 하며 저장/대기열은 호출 측이 맡는다.
package docpreview

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ErrSofficeMissing / ErrPdftoppmMissing은 호출 측이 “의존성 미설치”와 “문서 손상”을 구분하게 한다.
var (
	ErrSofficeMissing  = errors.New("LibreOffice(soffice)가 설치되지 않음")
	ErrPdftoppmMissing = errors.New("poppler-utils(pdftoppm)가 설치되지 않음")
)

// DefaultPages는 문서당 표본 페이지 상한.
const DefaultPages = 3

// 변환 한 번의 시간 상한: LibreOffice 콜드 스타트 + 큰 문서는 느릴 수 있지만 무한정 걸려서는 안 된다.
const convertTimeout = 120 * time.Second

// KindFor는 확장자로 문서 유형을 판단한다. 빈 문자열은 미리보기 미지원.
// Kubernetes와 무관하며 이름은 server의 artifact kind와 맞춘다: document/spreadsheet/
// presentation/pdf.
func KindFor(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".doc", ".docx", ".odt", ".rtf":
		return "document"
	case ".xls", ".xlsx", ".ods", ".csv":
		return "spreadsheet"
	case ".ppt", ".pptx", ".odp":
		return "presentation"
	case ".pdf":
		return "pdf"
	}
	return ""
}

// Supports는 파일의 미리보기 생성 가능 여부를 알려준다.
func Supports(name string) bool { return KindFor(name) != "" }

// Generate는 src를 outDir/page-1.jpg...로 렌더하며 최대 maxPages 페이지, 실제 페이지 수를 반환한다.
// outDir을 만든다(있으면 같은 이름 페이지 파일을 덮음). 임시 파일은 자동 정리.
func Generate(ctx context.Context, src, outDir string, maxPages int) (int, error) {
	if maxPages <= 0 {
		maxPages = DefaultPages
	}
	if st, err := os.Stat(src); err != nil || !st.Mode().IsRegular() {
		return 0, fmt.Errorf("원본 파일을 읽을 수 없음")
	}
	if !Supports(src) {
		return 0, fmt.Errorf("지원되지 않는 파일 유형: %s", filepath.Ext(src))
	}
	tmp, err := os.MkdirTemp("", "pojun-preview-")
	if err != nil {
		return 0, fmt.Errorf("임시 디렉터리 생성: %w", err)
	}
	defer os.RemoveAll(tmp)

	pdf := src
	if KindFor(src) != "pdf" {
		pdf, err = officeToPDF(ctx, src, tmp)
		if err != nil {
			return 0, err
		}
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return 0, fmt.Errorf("미리보기 디렉터리 생성: %w", err)
	}
	// 이전 페이지 파일을 지워 재시도 후 남는 페이지가 없게 한다.
	if olds, _ := filepath.Glob(filepath.Join(outDir, "page-*.jpg")); len(olds) > 0 {
		for _, f := range olds {
			_ = os.Remove(f)
		}
	}
	return pdfToJPEGs(ctx, pdf, outDir, maxPages)
}

// officeToPDF는 LibreOffice headless로 PDF 변환한다. UserInstallation을 격리해 동시 실행이 같은
// 사용자 profile을 다투지 않게 하고, HOME도 임시 디렉터리로 두어 서비스 사용자 홈에 쓰지 않는다.
func officeToPDF(ctx context.Context, src, tmp string) (string, error) {
	bin, err := findSoffice()
	if err != nil {
		return "", err
	}
	profile := filepath.ToSlash(filepath.Join(tmp, "lo-profile"))
	profileURL := "file://" + profile
	if !strings.HasPrefix(profile, "/") {
		profileURL = "file:///" + profile // Windows: file:///C:/...
	}
	runCtx, cancel := context.WithTimeout(ctx, convertTimeout)
	defer cancel()
	args := []string{
		"--headless", "--norestore", "--nologo", "--nolockcheck", "--nodefault",
		"-env:UserInstallation=" + profileURL,
		"--convert-to", "pdf", "--outdir", tmp, src,
	}
	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.Env = append(os.Environ(), "HOME="+tmp)
	// cwd는 접근 가능한 디렉터리여야 한다: soffice 래퍼 스크립트는 시작 디렉터리로 cd해 돌아간다
	// (root가 /root에서 시작하고 sudo -u pojun으로 실행하면 pojun이 /root에 못 들어가 바로 실패).
	cmd.Dir = tmp
	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 300 {
			msg = msg[:300] + "…"
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("LibreOffice 변환 타임아웃(%s)", convertTimeout)
		}
		if msg != "" {
			return "", fmt.Errorf("LibreOffice 변환 실패: %v(%s)", runErr, msg)
		}
		return "", fmt.Errorf("LibreOffice 변환 실패: %v", runErr)
	}
	matches, _ := filepath.Glob(filepath.Join(tmp, "*.pdf"))
	if len(matches) == 0 {
		return "", fmt.Errorf("LibreOffice가 PDF를 산출하지 않음")
	}
	// 같은 이름 PDF를 우선하고 없으면 첫 번째를 고른다(LibreOffice가 파일 이름을 정리할 수 있다).
	want := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src)) + ".pdf"
	for _, m := range matches {
		if strings.EqualFold(filepath.Base(m), want) {
			return m, nil
		}
	}
	return matches[0], nil
}

// pdfToJPEGs는 앞 maxPages 페이지를 렌더한다. 출력 파일 이름은 page-1.jpg...로 정규화해
// pdftoppm이 총 페이지 수에 따라 0을 채워(page-01.jpg) 프런트엔드 URL이 불안정해지는 것을 막는다.
//
// pdftoppm은 먼저 outDir 안의 임시 하위 디렉터리에 쓰고 rename한다: /tmp와 데이터 디스크가 같은
// 파일 시스템이 아닌 경우가 많아 장치 간 rename은 EXDEV로 실패한다(Kali 실측).
func pdfToJPEGs(ctx context.Context, pdf, outDir string, maxPages int) (int, error) {
	bin, err := findPdftoppm()
	if err != nil {
		return 0, err
	}
	stage, err := os.MkdirTemp(outDir, ".stage-")
	if err != nil {
		return 0, fmt.Errorf("미리보기 임시 디렉터리 생성: %w", err)
	}
	defer os.RemoveAll(stage)
	prefix := filepath.Join(stage, "page")
	runCtx, cancel := context.WithTimeout(ctx, convertTimeout)
	defer cancel()
	args := []string{
		"-jpeg", "-jpegopt", "quality=82", "-r", "110", "-scale-to", "1600",
		"-f", "1", "-l", strconv.Itoa(maxPages), pdf, prefix,
	}
	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.Dir = stage
	out, runErr := cmd.CombinedOutput()
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return 0, fmt.Errorf("PDF 렌더링 타임아웃(%s)", convertTimeout)
	}
	if runErr != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 300 {
			msg = msg[:300] + "…"
		}
		if msg != "" {
			return 0, fmt.Errorf("PDF 렌더링 실패: %v(%s)", runErr, msg)
		}
		return 0, fmt.Errorf("PDF 렌더링 실패: %v", runErr)
	}
	files, _ := filepath.Glob(prefix + "-*.jpg")
	if len(files) == 0 {
		return 0, fmt.Errorf("PDF가 페이지 이미지를 산출하지 않음(파일이 암호화되었거나 손상되었을 수 있음)")
	}
	sort.Slice(files, func(i, j int) bool {
		return pageNo(files[i]) < pageNo(files[j])
	})
	if len(files) > maxPages {
		files = files[:maxPages]
	}
	for i, f := range files {
		dst := filepath.Join(outDir, fmt.Sprintf("page-%d.jpg", i+1))
		if err := os.Rename(f, dst); err != nil {
			return 0, fmt.Errorf("미리보기 페이지 쓰기: %w", err)
		}
		_ = os.Chmod(dst, 0o644) // maint를 root로 돌려도 서비스 사용자가 읽을 수 있게 한다
	}
	return len(files), nil
}

func pageNo(path string) int {
	base := strings.TrimSuffix(filepath.Base(path), ".jpg")
	i := strings.LastIndex(base, "-")
	if i < 0 {
		return 0
	}
	n, _ := strconv.Atoi(base[i+1:])
	return n
}

func findSoffice() (string, error) {
	if p, err := lookFirst([]string{"soffice", "libreoffice"},
		`C:\Program Files\LibreOffice\program\soffice.exe`,
		`C:\Program Files (x86)\LibreOffice\program\soffice.exe`,
		"/Applications/LibreOffice.app/Contents/MacOS/soffice",
	); err == nil {
		return p, nil
	}
	return "", ErrSofficeMissing
}

func findPdftoppm() (string, error) {
	if p, err := lookFirst([]string{"pdftoppm"},
		`C:\Program Files\poppler\Library\bin\pdftoppm.exe`,
		`C:\Program Files\poppler\bin\pdftoppm.exe`,
		"/opt/homebrew/bin/pdftoppm",
	); err == nil {
		return p, nil
	}
	return "", ErrPdftoppmMissing
}

// lookFirst는 PATH를 먼저, 다음 흔한 설치 경로를 찾는다(Windows/macOS의 GUI 설치기는 보통
// PATH를 바꾸지 않는다).
func lookFirst(names []string, candidates ...string) (string, error) {
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("not found")
}

// Available은 두 의존성이 모두 있는지 알려준다(호스트 환경 페이지/문제 해결용).
func Available() (soffice, pdftoppm bool) {
	_, err1 := findSoffice()
	_, err2 := findPdftoppm()
	return err1 == nil, err2 == nil
}
