package selfupdate

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"runtime"
	"strings"
	"time"
)

// sumsAsset은 release.yml이 만드는 체크섬 목록이며 Release의 모든 zip을 덮는다.
const sumsAsset = "SHA256SUMS"

// maxBinarySize는 압축 해제한 바이너리 크기를 제한해 기형 zip이 디스크를 채우는 것을 막는다.
const maxBinarySize = 512 << 20 // 512 MiB

// Phase는 업그레이드 과정의 단계이며 SSE 이벤트의 phase 필드로 바로 쓴다.
type Phase string

const (
	PhaseIdle     Phase = "idle"
	PhaseDownload Phase = "downloading"
	PhaseVerify   Phase = "verifying"
	PhaseExtract  Phase = "extracting"
	PhaseStaged   Phase = "staged"
	PhaseFailed   Phase = "failed"
)

// Progress는 호출 측이 제공하며 진행을 프런트엔드에 밀어준다. pct는 다운로드 단계에서만 의미 있고(0-100)
// 나머지 단계는 -1.
type Progress func(ph Phase, pct int, msg string)

// Stage는 지정 Release의 현재 플랫폼 패키지를 받아 검증 후 새 바이너리를 pojun.new로 임시 저장.
//
// 맨 바이너리가 아닌 전체 zip을 거치는 이유 둘: 기존 Release의 SHA256SUMS가 원래 zip만 덮어
// zip을 쓰면 CI를 안 바꿔도 되고 이미 배포한 과거 버전과도 호환. zip에는 skills/도 있어 나중에
// 내장 skill 동기화의 여지가 있다. 대가는 skills 몇백 KB를 더 받는 것뿐.
//
// mirrors는 미러 접두 후보(빌 수 있음=순수 공식). zip은 건강 미러 우선 후보 순환,
// SHA256SUMS는 항상 공식. 함수 반환은 임시 저장 완료이며 호출 측은 이어서 우아하게 닫고
// ExitRestart로 종료.
func Stage(ctx context.Context, c *http.Client, rel *Release, mirrors []string, currentVersion string, prog Progress) error {
	if prog == nil {
		prog = func(Phase, int, string) {}
	}
	p, err := ResolvePaths()
	if err != nil {
		return err
	}
	if err := checkWritable(p.Dir); err != nil {
		return err
	}

	binPath := p.New + ".part"
	defer func() { _ = os.Remove(binPath) }()

	// 다운로드와 검증은 공용 구현(bundle.go): 동반 바이너리 pojun-hostd의 자기 교체도 같은 로직을 써
	// 양쪽에 따로 써서 언젠가 검증이 빠지는 것을 피한다.
	// 임시 파일은 프로그램 디렉터리에 둬 마지막 rename이 같은 파일 시스템 내 원자 작업이 되게 한다.
	zipPath, err := FetchVerifiedZip(ctx, c, rel, mirrors, p.Dir, prog)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(zipPath) }()

	prog(PhaseExtract, -1, "압축 해제 및 스모크 테스트 중…")
	if err := extractBinary(zipPath, binPath); err != nil {
		return err
	}
	if err := smokeTest(binPath); err != nil {
		return fmt.Errorf("새 버전을 현재 시스템에서 실행할 수 없음: %w", err)
	}

	// 임시 파일 자체의 sha256을 따로 저장: 다음 기동의 교체 전에 한 번 더 검증해, 임시 저장 후 재시작
	// 전 사이에 파일이 바뀌거나 깨지는 것을 막는다.
	binSum, err := fileSHA256(binPath)
	if err != nil {
		return fmt.Errorf("새 바이너리 체크섬 계산: %w", err)
	}
	if err := os.WriteFile(p.Sum, []byte(binSum), 0o644); err != nil {
		return fmt.Errorf("체크섬 쓰기: %w", err)
	}
	if err := os.Rename(binPath, p.New); err != nil {
		_ = os.Remove(p.Sum)
		return fmt.Errorf("새 버전 준비: %w", err)
	}

	if err := writeMarker(p.Marker, marker{
		From:     currentVersion,
		To:       strings.TrimPrefix(rel.TagName, "v"),
		StagedAt: time.Now().Unix(),
	}); err != nil {
		// 표시는 자동 롤백 능력에만 영향을 주며 임시 파일은 이미 제자리이므로 업그레이드를 중단하지 않음.
		prog(PhaseStaged, -1, "경고: 업그레이드 마커 쓰기 실패, 이번 업그레이드는 자동 롤백 보호가 없습니다")
	}

	prog(PhaseStaged, 100, "새 버전이 준비됨, 재시작 중…")
	return nil
}

// fetchSums는 SHA256SUMS를 받아 해석해 파일 이름 → 16진 다이제스트를 반환.
func fetchSums(ctx context.Context, c *http.Client, rel *Release) (map[string]string, error) {
	asset, ok := rel.FindAsset(sumsAsset)
	if !ok {
		return nil, fmt.Errorf("이 Release에 %s이(가) 없어 무결성을 검증할 수 없음, 업그레이드 거부", sumsAsset)
	}
	body, err := get(ctx, c, asset.URL)
	if err != nil {
		return nil, fmt.Errorf("%s 다운로드: %w", sumsAsset, err)
	}
	defer body.Close()

	raw, err := io.ReadAll(io.LimitReader(body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%s 읽기: %w", sumsAsset, err)
	}
	out := parseSums(string(raw))
	if len(out) == 0 {
		return nil, fmt.Errorf("%s 내용이 비었거나 형식을 인식할 수 없음", sumsAsset)
	}
	return out, nil
}

// parseSums는 sha256sum 형식 목록을 해석해 파일 이름 → 16진 다이제스트를 반환.
//
// 첫 필드가 64자리 16진일 때만 수록. 「필드가 정확히 둘」만으로는 부족하다 —
// 두 단어인 설명 줄이 모두 유효 항목으로 취급되어 쓰레기 값이 다이제스트 표에 들어가고,
// 진짜 자산이 오히려 틀린 다이제스트에 매칭될 수 있다.
func parseSums(raw string) map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(raw) {
		// 형식은 "<sha256>  <filename>"(sha256sum은 공백 둘, shasum의 바이너리 모드는 파일 이름에 * 접두).
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) != 2 || !isHexSHA256(fields[0]) {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name == "" {
			continue
		}
		out[name] = strings.ToLower(fields[0])
	}
	return out
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}

// download는 자산을 dst에 쓰고(이어받기 + 다중 후보 순환 + 백오프 재시도) 전체 파일의 SHA256을
// 반환. urls[0]은 공식 주소이며 뒤는 탐지 건강 미러 접두(mirror.go 참조).
func download(ctx context.Context, c *http.Client, urls []string, a Asset, dst string, prog Progress) (string, error) {
	return downloadResilient(ctx, c, urls, dst, a.Size, prog, a.Name)
}

// get은 화이트리스트 제약 GET을 보낸다(작은 파일: 네트워크류 실패는 백오프로 3회 재시도). 응답 body 반환.
func get(ctx context.Context, c *http.Client, rawURL string) (io.ReadCloser, error) {
	return getWithRetry(ctx, c, rawURL)
}

// extractBinary는 릴리스 패키지에서 pojun 실행 파일을 꺼낸다.
//
// 패키지 구조는 pojun-<버전>-<os>-<arch>/pojun이지만 전체 경로 조립이 아니라 **기본 이름**으로 매칭:
// 버전이 패키지 이름에 한 번 나타나는데 한 글자만 틀려도 업그레이드 전체가 실패하므로 기본 이름 검색이 강하다.
func extractBinary(zipPath, dst string) error {
	want := "pojun"
	if runtime.GOOS == "windows" {
		want = "pojun.exe"
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("배포 패키지 열기: %w", err)
	}
	defer zr.Close()

	for _, entry := range zr.File {
		if entry.FileInfo().IsDir() || !strings.EqualFold(path.Base(entry.Name), want) {
			continue
		}
		rc, err := entry.Open()
		if err != nil {
			return fmt.Errorf("%s 읽기: %w", entry.Name, err)
		}
		defer rc.Close()

		f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			return fmt.Errorf("새 바이너리 쓰기: %w", err)
		}
		defer f.Close()

		n, err := io.Copy(f, io.LimitReader(rc, maxBinarySize+1))
		if err != nil {
			return fmt.Errorf("%s 압축 해제: %w", entry.Name, err)
		}
		if n > maxBinarySize {
			return fmt.Errorf("배포 패키지 내 실행 파일이 %s을(를) 초과, 압축 해제 거부", humanSize(maxBinarySize))
		}
		if n == 0 {
			return fmt.Errorf("배포 패키지 내 %s이(가) 빈 파일", want)
		}
		return f.Sync()
	}
	return fmt.Errorf("배포 패키지에서 %s을(를) 찾지 못함", want)
}

// checkWritable은 디렉터리 쓰기 가능 여부를 미리 확인. 이 단계가 없으면 root 아닌 실행이나 바이너리가
// 시스템 디렉터리에 있을 때 수십 MB를 받은 뒤 교체 순간에야 실패한다.
func checkWritable(dir string) error {
	probe, err := os.CreateTemp(dir, ".pojun-update-probe-*")
	if err != nil {
		return fmt.Errorf("프로그램 디렉터리 %s에 쓸 수 없어 자동 업데이트 불가(권한을 확인하거나 수동 업그레이드를 쓰세요): %w", dir, err)
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return nil
}

// humanSize는 바이트 수를 사람이 읽는 형태로 바꾼다(진행 문구와 오류 메시지 공용).
func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}

func short(sum string) string {
	if len(sum) > 12 {
		return sum[:12] + "…"
	}
	return sum
}
