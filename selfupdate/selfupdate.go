// Package selfupdate는 POJUN의 페이지 원클릭 업데이트를 구현한다: GitHub Release에서 새
// 바이너리를 받아 검증, 임시 저장하고 다음 기동 때 원자적으로 교체한다.
//
// 전체 분담(start.sh / start.bat 참조):
//
//	기동 스크립트 = 바보 감시 루프. 「프로세스 종료 후 종료 코드에 따라 다시 띄울지」만 담당
//	이 패키지     = 틀리기 쉬운 모든 로직(다운로드 / SHA256 검증 / 스모크 / 교체 / 실패 롤백)
//
// 교체를 스크립트가 아닌 Go에 둔 것은 sha256 검증과 스모크 테스트를 sh와 bat에 두 벌
// (sha256sum / shasum / certutil) 써야 하는데, 이것이 가장 틀리면 안 되는 고리이기 때문이다 — 실행 못
// 하는 바이너리를 넣으면 감시 프로세스가 충실히 반복해 띄우고 사용자는 장비에 접속해 손으로 구해야 한다.
//
// 완전한 업그레이드 한 번은 세 번의 프로세스 기동을 거친다:
//
//	① 옛 server가 /api/update/apply를 받음 → 다운로드 검증 → pojun.new 임시 저장 → exit 75
//	② 스크립트가 옛 버전을 다시 띄움 → Bootstrap이 pojun.new 발견 → 검증+스모크 → 교체 → exit 75
//	③ 스크립트가 다시 띄움(이제 새 버전) → Bootstrap이 시도 한 번 기록 → 기동 성공 후 표시 제거
//
// 어느 단계든 실패하면 옛 버전으로: ②에서 검증 실패면 임시 파일을 지우고 옛 버전 계속. ③에서
// 연속 3회 표시 제거까지 못 살면(기동 즉시 크래시) 자동으로 pojun.old를 되돌린다.
package selfupdate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// ExitRestart는 「감시 프로세스에게 다시 띄워 달라」는 종료 코드(EX_TEMPFAIL). 기동 스크립트는 이를
// 보면 즉시 다시 실행하고 크래시 백오프에 안 넣는다. 0은 사용자 정상 중지(루프 종료), 나머지는 크래시.
const ExitRestart = 75

// maxAttempts는 교체 뒤 허용하는 기동 시도 횟수. 새 버전은 기동마다 카운트 +1, settleDelay를
// 살아남으면 표시 제거. maxAttempts번 연속 크래시면 아예 못 뜨는 것이므로 자동 롤백.
const maxAttempts = 3

// Paths는 업그레이드 한 번에 관여하는 모든 파일이며 **실행 파일이 있는 디렉터리** 아래에 둔다.
// 일부러 CWD를 안 쓴다: 서비스로 실행하면 작업 디렉터리가 /나 임의 경로일 수 있어 CWD를 쓰면 임시
// 파일이 다른 곳에 놓여 교체 로직이 바로 무효가 된다.
type Paths struct {
	Dir     string // 실행 파일이 있는 디렉터리
	Current string // 현재 실행 바이너리        pojun      / pojun.exe
	New     string // 임시 저장한 새 버전       pojun.new  / pojun.new.exe
	Sum     string // 새 버전의 sha256(hex)     pojun.new.sha256 / pojun.new.exe.sha256
	Old     string // 교체 전 백업한 옛 버전    pojun.old  / pojun.old.exe
	Marker  string // 업그레이드 상태 표시      pojun.upgrade.json
}

// ResolvePaths는 현재 실행 파일에서 모든 업그레이드 경로를 유도한다.
//
// Windows에서는 .new/.old에도 .exe 접미가 있어야 스모크 테스트와 교체 후 실행이 되므로,
// 접미를 먼저 떼고 조립해 두 플랫폼의 이름이 대칭이 되게 한다.
func ResolvePaths() (Paths, error) {
	exe, err := os.Executable()
	if err != nil {
		return Paths{}, fmt.Errorf("실행 파일 위치 찾기: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	name := filepath.Base(exe)
	ext := filepath.Ext(name) // Windows는 ".exe", Unix는 보통 빈 값
	stem := strings.TrimSuffix(name, ext)

	join := func(suffix string) string { return filepath.Join(dir, stem+suffix+ext) }
	return Paths{
		Dir:     dir,
		Current: exe,
		New:     join(".new"),
		Sum:     join(".new") + ".sha256",
		Old:     join(".old"),
		Marker:  filepath.Join(dir, stem+".upgrade.json"),
	}, nil
}

// marker는 교체 진행을 기록해 새 버전이 못 뜰 때 자동 롤백을 트리거하는 데 쓴다.
type marker struct {
	From     string `json:"from"`     // 업그레이드 전 버전
	To       string `json:"to"`       // 대상 버전
	Attempts int    `json:"attempts"` // 교체 후 기동을 시도한 횟수
	StagedAt int64  `json:"staged_at"`
}

func readMarker(path string) (marker, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return marker{}, false
	}
	var m marker
	if json.Unmarshal(b, &m) != nil {
		return marker{}, false
	}
	return m, true
}

func writeMarker(path string, m marker) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// cleanStaged는 임시 파일을 지운다. 교체 성공, 검증 실패, 사용자 취소 모두 이를 거쳐, 남은
// pojun.new가 다음 기동에 다시 시도되는 것을 피한다.
func cleanStaged(p Paths) {
	_ = os.Remove(p.New)
	_ = os.Remove(p.Sum)
}

// versionTagRe는 순수한 3단 버전 번호만 받는다(v 접두 가능).
var versionTagRe = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)

// ValidVersionTag는 문자열이 허용되는 버전 형태인지 알려준다. hostd의 /self-upgrade가 입력 검증에
// 쓰며 — 이 인자는 결국 GitHub API의 URL에 붙으므로 형태를 좁혀야 한다.
// 일부러 **TrimSpace를 안 한다**: 공백이 있는 입력은 조용히 고쳐 쓰지 않고 바로 거부.
func ValidVersionTag(s string) bool { return versionTagRe.MatchString(s) }

// CompareVersions는 두 버전을 비교해 -1/0/1(a<b / a==b / a>b)을 반환.
// ok=false는 적어도 한쪽이 비교 불가한 버전(로컬 개발 빌드의 "dev"나 git describe의
// "0.3.7-2-gabc1234-dirty" 등)이며, 이때 호출 측은 원클릭 업데이트를 꺼야 한다.
// 아니면 개발 중인 빌드가 정식판으로 「업그레이드」되어 커밋 안 한 변경을 덮는다.
func CompareVersions(a, b string) (int, bool) {
	av, aok := parseVersion(a)
	bv, bok := parseVersion(b)
	if !aok || !bok {
		return 0, false
	}
	for i := range 3 {
		if av[i] != bv[i] {
			if av[i] < bv[i] {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

// parseVersion은 "v0.3.7" / "0.3.7" 형식 버전을 [3]int로 해석.
//
// 순수한 3단만 받는다: build.sh는 tag 아닌 빌드에서 git describe로 "0.3.7-2-gabc1234" 같은 접미
// 버전을 만들며, 이는 0.3.7이 아니라 비교 불가로 판정해야 한다 — 아니면 개발 빌드가 「이미 최신」으로
// 오판되거나 정식판에 덮인다.
func parseVersion(s string) ([3]int, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return [3]int{}, false
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

// InDocker는 프로세스가 컨테이너에서 도는지 알려준다. Docker에서 교체는 컨테이너의 쓰기 계층에
// 쓰이며, `docker compose up -d`로 컨테이너를 재생성하면 이미지에 든 버전으로 돌아간다 — 예상된
// 동작(그때 사용자는 원래 새 이미지를 받는 중)이지만 프런트엔드가 이를 근거로 분명히 말할 수 있어야 한다.
func InDocker() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	b, err := os.ReadFile("/proc/1/cgroup")
	if err != nil {
		return false
	}
	s := string(b)
	return strings.Contains(s, "docker") || strings.Contains(s, "containerd")
}
