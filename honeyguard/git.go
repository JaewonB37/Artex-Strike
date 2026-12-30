package honeyguard

import (
	"fmt"
	"os"
	"strings"
)

// Git 소독: 저장소의 config / hooks / filter / fsmonitor / ext 프로토콜처럼
// 「checkout 때 외부 프로그램을 자동 실행하는」 통로를 모두 닫는다.
//
// 근거 ArtexPot Class 1 「clone할 수 없는 저장소」: 대상 저장소의 .git/config는
// filter.<name>.smudge/clean/process, core.fsmonitor, core.hooksPath, ext:: 프로토콜 등
// 외부 프로그램을 선언할 수 있고 git clone/checkout 때 자동 실행된다. git-dumper의 정화기에는
// 패치되지 않은 우회가 있어(2026-11-28 공개) **서드파티 도구의 정화에 의존할 수 없으며**, 호출 쪽에서
// 직접 소독해야 한다.
//
// 소독 조합:
//   - GIT_CONFIG_NOSYSTEM=1: /etc/gitconfig를 읽지 않음(시스템 config 실행면);
//   - GIT_CONFIG_GLOBAL=<null>: 사용자 전역 config를 읽지 않음(~/.gitconfig가 오염될 수 있음);
//   - -c protocol.ext.allow=never: ext:: 프로토콜 금지(ext::command는 외부 프로그램을 직접 실행);
//   - -c core.hooksPath=<null>: hooks를 빈 디렉터리로 향하게 해 저장소 hooks가 실행되지 않음;
//   - -c core.fsmonitor=false: fsmonitor를 끔(config의 fsmonitor 명령이 시작되지 않음);
//   - --no-checkout + git archive: checkout이 filter/fsmonitor/hooks의 주 트리거이고 archive는
//     smudge filter를 돌리지 않는다 — 신뢰할 수 없는 저장소는 「clone 후 바로 checkout」 대신
//     「clone --no-checkout + archive 풀기」를 쓴다.
//
// 한계(문서에 기록): .gitattributes는 checkout 때 여전히 filter 드라이버를 지정하므로
// 「clone --no-checkout + git archive 풀기」가 완전한 방안이며, 위 파라미터는 두 번째 방어선이지 대체물이 아니다.

// GitSafeEnv는 git 실행용 안전 환경 변수(KEY=value 목록, cmd.Env에 추가)를 반환한다.
// keepGlobal=true는 사용자 전역 git config를 유지한다(설치 스크립트 상황: 사용자가 프록시를
// ~/.gitconfig에 적었을 수 있어 막으면 네트워크가 실패한다). 실행 중 **신뢰할 수 없는** 저장소에는 false를 넘긴다.
func GitSafeEnv(keepGlobal bool) []string {
	env := []string{
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_PROTOCOL_FROM_USER=0",
		"GIT_TERMINAL_PROMPT=0",
	}
	if !keepGlobal {
		env = append(env, "GIT_CONFIG_GLOBAL="+os.DevNull)
	}
	return env
}

// GitSafeConfigFlags는 하위 명령 앞에 넣는 -c 덮어쓰기 인자(전역 옵션 위치)를 반환한다.
func GitSafeConfigFlags() []string {
	return []string{
		"-c", "protocol.ext.allow=never",
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "core.fsmonitor=false",
	}
}

// GitSafeCloneArgs는 소독한 clone 한 번을 조립한다: 저장소를 **가져오되 checkout하지 않으며**,
// 작업 트리는 호출 측이 GitArchiveExtractCmd로 archive에서 푼다(smudge filter가 작동하지 않음).
//
//	repo는 원격 주소, dir은 로컬 대상 디렉터리.
func GitSafeCloneArgs(repo, dir string) []string {
	args := append([]string{}, GitSafeConfigFlags()...)
	args = append(args,
		"clone", "--no-checkout", "--quiet", "--depth", "1", "--single-branch",
		"--", repo, dir)
	return args
}

// GitArchiveExtractCmd는 clone(--no-checkout)한 저장소의 작업 트리를 푸는 shell 명령 문자열을
// 반환한다. archive는 filter/hooks/fsmonitor를 실행하지 않는다 — 「저장소 내용을 얻는」 깨끗한 통로다.
func GitArchiveExtractCmd(dir string) string {
	return fmt.Sprintf("git -C %s archive HEAD | tar -x -C %s", shellQuote(dir), shellQuote(dir))
}

// GitSafePrefix는 Bash에 바로 붙일 수 있는 git 소독 접두어를 반환한다(프롬프트/문서 참조용).
// 예: `env GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null git -c protocol.ext.allow=never -c core.hooksPath=/dev/null -c core.fsmonitor=false`
func GitSafePrefix() string {
	parts := []string{"env"}
	parts = append(parts, GitSafeEnv(false)...)
	parts = append(parts, "git")
	parts = append(parts, GitSafeConfigFlags()...)
	return strings.Join(parts, " ")
}

// shellQuote는 shell 인자를 작은따옴표로 감싼다(POSIX sh).
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
