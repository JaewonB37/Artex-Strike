package selfupdate

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// 이 파일은 「릴리스 패키지 다운로드 및 검증 / 패키지에서 파일 하나 꺼내기」 두 원자 작업을 제공한다.
//
// 분리한 것은 **동반 바이너리**(pojun-hostd)가 같은 보안 검증을 재사용하기 위해서다: root 상주이며
// /usr/local/bin에 설치돼 주 서비스가 쓸 수 없어 스스로 교체해야 한다. 다운로드 검증 로직을 따로 쓰면
// 양쪽 중 한 곳에서 검증이 빠지는 일이 언젠가 생긴다.
//
// 검증 체인은 주 프로그램과 완전히 같다: Release 자산 이름 → SHA256SUMS에 수록된 다이제스트 → 실측 다이제스트 비교.

// FetchVerifiedZip은 rel에서 현재 플랫폼/아키텍처의 릴리스 패키지를 받아 SHA256SUMS로 검증한 뒤
// 로컬 경로를 반환한다. 반환된 파일 삭제는 호출 측 책임.
//
// mirrors는 미러 접두 후보(빌 수 있음): zip 자산은 「건강한 미러 우선 + 공식 대비」 후보 순환과
// 이어받기를 지원. SHA256SUMS는 항상 공식 출처(무결성 기준점은 미러를 안 거치며, 미러가 준 zip은
// 공식 다이제스트를 통과해야 하고 아니면 저장 거부).
//
// 파일은 /tmp가 아닌 dir 아래에 둔다: /tmp는 별도 마운트인 경우가 많아 장치를 넘는 rename은 실패한다.
// 다운로드가 끊기면 .part를 남겨 다음 업그레이드가 이어받고, SHA256 불일치(내용 손상)일 때만
// 삭제한다. 이어받기는 손상된 바이트를 고치지 못하기 때문.
func FetchVerifiedZip(ctx context.Context, c *http.Client, rel *Release, mirrors []string, dir string, prog Progress) (string, error) {
	if rel == nil {
		return "", fmt.Errorf("Release 정보가 없습니다")
	}
	if prog == nil {
		prog = func(Phase, int, string) {}
	}
	name := AssetName(rel.TagName, runtime.GOOS, runtime.GOARCH)
	asset, ok := rel.FindAsset(name)
	if !ok {
		return "", fmt.Errorf("이 버전은 %s/%s 배포 패키지를 제공하지 않습니다(%s 없음)", runtime.GOOS, runtime.GOARCH, name)
	}

	prog(PhaseDownload, 0, "체크섬 목록 가져오는 중…")
	sums, err := fetchSums(ctx, c, rel)
	if err != nil {
		return "", err
	}
	want, ok := sums[name]
	if !ok {
		return "", fmt.Errorf("%s에 %s이(가) 없음, 검증되지 않은 바이너리 설치를 거부함", sumsAsset, name)
	}

	zipPath := filepath.Join(dir, name+".part")
	urls := assetURLCandidates(ctx, c, mirrors, asset)
	prog(PhaseDownload, 0, fmt.Sprintf("%s 다운로드 중(%s)…", name, humanSize(asset.Size)))
	got, err := download(ctx, c, urls, asset, zipPath, prog)
	if err != nil {
		// 이어받기: 네트워크류 실패(길이 불일치 포함)는 모두 .part를 남겨 다음 업그레이드가 받은 바이트부터
		// 계속하며, 아래의 SHA256 검증 실패(내용 손상, 이어받기 무의미)일 때만 삭제한다.
		return "", err
	}

	prog(PhaseVerify, -1, "SHA256 검증 중…")
	if !strings.EqualFold(got, want) {
		_ = os.Remove(zipPath)
		return "", fmt.Errorf("SHA256 불일치: 기대 %s, 실제 %s(다운로드 손상 또는 변조됨)", short(want), short(got))
	}
	return zipPath, nil
}

// ExtractMember는 릴리스 패키지에서 **기본 이름**이 baseName인 파일을 꺼내 dst에 쓴다(0755).
//
// 전체 경로를 조립하지 않고 기본 이름으로 매칭한다: 패키지 안 디렉터리 이름에 버전이 있어 한 글자만
// 틀려도 전부 실패한다. 기본 이름 검색이 변경에 강하고 여분의 계층에도 영향받지 않는다.
func ExtractMember(zipPath, baseName, dst string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("배포 패키지 열기: %w", err)
	}
	defer zr.Close()

	for _, entry := range zr.File {
		if entry.FileInfo().IsDir() || !strings.EqualFold(path.Base(entry.Name), baseName) {
			continue
		}
		rc, err := entry.Open()
		if err != nil {
			return fmt.Errorf("%s 읽기: %w", entry.Name, err)
		}
		defer rc.Close()

		f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			return fmt.Errorf("%s 쓰기: %w", baseName, err)
		}
		defer f.Close()

		n, err := io.Copy(f, io.LimitReader(rc, maxBinarySize+1))
		if err != nil {
			return fmt.Errorf("%s 압축 해제: %w", entry.Name, err)
		}
		if n > maxBinarySize {
			return fmt.Errorf("배포 패키지 내 %s이(가) %s을(를) 초과, 압축 해제 거부", baseName, humanSize(maxBinarySize))
		}
		if n == 0 {
			return fmt.Errorf("배포 패키지 내 %s이(가) 빈 파일", baseName)
		}
		return f.Sync()
	}
	return fmt.Errorf("배포 패키지에서 %s을(를) 찾지 못함", baseName)
}

// ReplaceBinary는 newPath를 target에 원자적으로 설치(옛 버전은 target+".prev"로 보존).
//
// 동반 바이너리의 자기 교체용: 같은 디렉터리 rename은 원자적이며 옛 버전을 하나 남겨 설치 후 못 뜨면 손으로 되돌릴 수 있다.
func ReplaceBinary(newPath, target string) error {
	prev := target + ".prev"
	_ = os.Remove(prev)
	if _, err := os.Stat(target); err == nil {
		if err := os.Rename(target, prev); err != nil {
			return fmt.Errorf("현재 버전 백업: %w", err)
		}
	}
	if err := os.Rename(newPath, target); err != nil {
		// 설치에 실패하면 옛 것을 되돌린다. 아니면 다음 재시작에 실행 파일이 없다.
		if rerr := os.Rename(prev, target); rerr != nil {
			return fmt.Errorf("새 버전 설치 실패(%v), 이전 버전 복구도 실패: %w", err, rerr)
		}
		return fmt.Errorf("새 버전 설치: %w", err)
	}
	_ = os.Chmod(target, 0o755)
	return nil
}

// SmokeTestBinary는 -h로 바이너리를 띄워 현재 시스템에서 정말 실행되는지 확인.
// 다운로드 잘림, 아키텍처 오류(exec format error), 동적 라이브러리 누락 같은 문제를 막는다.
func SmokeTestBinary(bin string, args ...string) error {
	if len(args) == 0 {
		args = []string{"-h"}
	}
	return smokeTestWithArgs(bin, args)
}

// SmokeTestBinary가 재사용하는 타임아웃 상수.
const smokeTimeout = 30 * time.Second

// smokeTestWithArgs는 스모크 테스트의 구현이며 호출 측이 탐지 인자를 지정할 수 있다
// (pojun은 -h, pojun-hostd는 -version — -h도 exit 0이지만 출력이 더 짧아서).
func smokeTestWithArgs(bin string, args []string) error {
	if err := os.Chmod(bin, 0o755); err != nil {
		return fmt.Errorf("실행 권한 부여: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), smokeTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), smokeEnv+"=1")
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return fmt.Errorf("스모크 테스트 타임아웃(새 바이너리가 무응답)")
	}
	if err != nil {
		snippet := strings.TrimSpace(string(out))
		if len(snippet) > 300 {
			snippet = snippet[:300] + "…"
		}
		return fmt.Errorf("스모크 테스트 실패: %v: %s", err, snippet)
	}
	return nil
}
