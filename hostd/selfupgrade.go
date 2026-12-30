package hostd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chu0119/pojun/selfupdate"
)

// ValidVersionTag는 tag가 허용되는 버전 형태인지 알려준다. 검사 구현은 selfupdate에 두어
// 「버전으로 Release 가져오기」 로직과 함께 있어 두 곳의 규칙이 어긋나지 않는다.
func ValidVersionTag(tag string) bool { return selfupdate.ValidVersionTag(tag) }

// sanitizeMirrors는 주 프로그램이 넘긴 미러 접두 목록을 정리한다: https 접두만, 공백 제거, 중복 제거,
// 최대 5개. 미러는 다운로드 경로에만 영향(내용은 공식 SHA256SUMS가 보장)하며, 여기서 막는 것은
// 내용 변조가 아니라 형태 남용이다.
func sanitizeMirrors(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, m := range in {
		m = strings.TrimRight(strings.TrimSpace(m), "/")
		if m == "" || !strings.HasPrefix(m, "https://") || seen[m] {
			continue
		}
		if len(m) > 128 {
			continue
		}
		seen[m] = true
		out = append(out, m)
		if len(out) >= 5 {
			break
		}
	}
	return out
}

// UpgradeSelf는 도우미 자신을 지정한 Release 버전으로 교체한다.
//
// 도우미가 직접 해야 하는 이유: root 소유의 /usr/local/bin에 설치되어 있고 주 서비스는
// ProtectSystem=strict 때문에 쓸 수 없다.
//
// 「주 서비스가 넘긴 파일을 받기」가 아니라 「직접 다운로드」인 이유: 주 서비스는 실행 업무 사용자 권한으로
// 돌 뿐이라, 장악되면 도우미가 지정한 임의 바이너리를 설치하게 하는 것은 root 실행권을 넘기는 것과 같다.
// 여기서는 공식 Release에서 직접 받고 SHA256SUMS로 직접 검사하고 직접 스모크 테스트한다. 주 서비스는
// 「어느 배포 버전을 설치할지」만 정할 수 있고 「어떤 내용을 설치할지」는 정할 수 없다.
func (s *Server) UpgradeSelf(ctx context.Context, tag, proxy string, mirrors []string) error {
	tag = strings.TrimSpace(tag)
	if !ValidVersionTag(tag) {
		return fmt.Errorf("버전 번호 형식이 잘못됨: %q", tag)
	}
	if s.SelfPath == "" {
		return fmt.Errorf("자신의 경로를 알 수 없어 교체할 수 없음")
	}
	dir := filepath.Dir(s.SelfPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("대상 디렉터리 %s 준비: %w", dir, err)
	}

	c := selfupdate.NewClient(proxy)
	rel, err := selfupdate.FetchByTag(ctx, c, tag)
	if err != nil {
		return err
	}
	// zip과 임시 바이너리는 모두 대상 디렉터리에 둔다: 파일 시스템 간 rename은 실패하고
	// /tmp는 흔히 별도 마운트다. mirrors는 다운로드 경로에만 영향을 주며 내용은 공식 SHA256SUMS가 보장한다.
	zipPath, err := selfupdate.FetchVerifiedZip(ctx, c, rel, mirrors, dir, nil)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(zipPath) }()

	tmp := filepath.Join(dir, ".pojun-hostd.new")
	defer func() { _ = os.Remove(tmp) }()
	if err := selfupdate.ExtractMember(zipPath, "pojun-hostd", tmp); err != nil {
		return fmt.Errorf("배포 패키지에 pojun-hostd가 없음: %w", err)
	}
	if err := selfupdate.SmokeTestBinary(tmp, "-version"); err != nil {
		return fmt.Errorf("새 버전을 현재 시스템에서 실행할 수 없음: %w", err)
	}
	if err := selfupdate.ReplaceBinary(tmp, s.SelfPath); err != nil {
		return err
	}
	return nil
}
