package pocrunner

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
)

// DockerAvailable은 docker CLI가 PATH에 있는지만 본다(싸게). 실제 데몬 접근 가능 여부는
// Run 시점에 드러나며 그때 RunResult.Err로 보고한다. CI는 PG는 있지만 docker-in-docker는
// 없으므로, 실행 경로는 반드시 이 게이트로 보호해야 한다(NucleiInstalled과 같은 패턴).
func DockerAvailable() bool {
	_, err := exec.LookPath("docker")
	return err == nil
}

// DockerSandbox는 PoC를 외부와 격리된 일회성 컨테이너에서 실행한다.
//
// 격리 불변식(hardenedRunArgs에서 강제):
//   - 네트워크: 기본 none(외부 egress 불가). 대상 연동 시에만 내부 전용망 이름을 지정한다.
//   - 파일시스템 read-only + tmpfs /tmp(쓰기는 휘발).
//   - 모든 capability drop + no-new-privileges + 비루트 UID.
//   - pids/메모리/CPU 상한 + --rm(흔적 제거). 벽시계 상한은 context로 건다.
type DockerSandbox struct {
	// RunnerImage는 PoC 러너가 들어있는 이미지다(nuclei/python 등 포함). 비면 "artex-strike/pocrunner:latest".
	RunnerImage string
	// Network는 컨테이너 네트워크 모드다. 비면 "none"(egress 차단). 대상 연동 시 내부 전용망 이름.
	Network string
	// Docker는 docker 바이너리 경로다(테스트 주입용). 비면 "docker".
	Docker string
}

func (d DockerSandbox) Available() bool { return DockerAvailable() }

func (d DockerSandbox) image() string {
	if strings.TrimSpace(d.RunnerImage) == "" {
		return "artex-strike/pocrunner:latest"
	}
	return d.RunnerImage
}

func (d DockerSandbox) network() string {
	if strings.TrimSpace(d.Network) == "" {
		return "none"
	}
	return d.Network
}

func (d DockerSandbox) bin() string {
	if strings.TrimSpace(d.Docker) == "" {
		return "docker"
	}
	return d.Docker
}

// Run은 후보를 격리 실행한다. 러너 명령은 runnerCommand가 구성한다.
func (d DockerSandbox) Run(ctx context.Context, spec RunSpec) (RunResult, error) {
	runCtx, cancel := context.WithTimeout(ctx, spec.Timeout)
	defer cancel()

	args := hardenedRunArgs(d.image(), d.network(), spec)
	cmd := exec.CommandContext(runCtx, d.bin(), args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	res := RunResult{
		Stdout:   capStr(stdout.String()),
		Stderr:   capStr(stderr.String()),
		ExitCode: exitCode(err),
	}
	// 마커/매처는 출력에서 관측한다. OAST는 호출 측(리스너 확인)이 주입하므로 여기서 건드리지 않는다.
	res.MarkerSeen = spec.Marker != "" && strings.Contains(res.Stdout, spec.Marker)
	res.MatcherHit = matcherHit(spec.Candidate.Runner, res.Stdout)

	// context 초과/도커 자체 실패와 러너 실패(exit!=0)를 구분한다. 전자만 샌드박스 오류.
	if runCtx.Err() != nil {
		res.Err = "실행 시간 초과"
		return res, nil
	}
	if err != nil && res.ExitCode < 0 {
		// 프로세스를 시작조차 못함(도커 없음/데몬 불가 등) → 샌드박스 오류로 error 반환.
		return res, err
	}
	return res, nil
}

// hardenedRunArgs는 docker run 인자를 구성하는 순수 함수다(테스트 가능). 격리 불변식을 한곳에서 강제한다.
func hardenedRunArgs(image, network string, spec RunSpec) []string {
	args := []string{
		"run", "--rm",
		"--network", network,
		"--read-only",
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--pids-limit", "256",
		"--memory", "512m",
		"--memory-swap", "512m", // 스왑 금지(= memory)
		"--cpus", "1",
		"--user", "10001:10001",
		"--tmpfs", "/tmp:rw,size=64m,noexec,nosuid",
		"-w", "/work",
		"-e", "PJ_MARKER=" + spec.Marker,
	}
	args = append(args, image)
	args = append(args, runnerCommand(spec)...)
	return args
}

// runnerCommand는 러너 종류별 컨테이너 내부 실행 명령을 만든다.
//   - nuclei: 템플릿(payload=상대 경로)을 대상에 대해 실행하고 JSON으로 출력(매처 판정용).
//   - script: payload를 stdin 없이 파일로 넘기는 대신, 러너 이미지의 진입 스크립트에 위임한다.
//     (MVP는 nuclei 경로를 우선 검증 대상으로 한다. script 경로의 본문 주입은 다음 단계에서 강화.)
func runnerCommand(spec RunSpec) []string {
	c := spec.Candidate
	switch c.Runner {
	case RunnerNuclei:
		cmd := []string{"nuclei", "-duc", "-jsonl", "-silent", "-t", c.Payload}
		if c.TargetImage == "" && c.URL != "" {
			// 대상 비의존(원격 URL) — MVP에서는 격리망 밖을 때리지 않도록 호출 측이 target을 준다.
			// 여기서는 템플릿 자체 self-contained 가정. URL은 전달하지 않는다(egress 차단과 모순 방지).
		}
		return cmd
	default:
		// script 등 미지원 러너: 러너 이미지의 기본 진입점에 맡긴다(payload는 env/마운트로 전달받는 설계).
		return nil
	}
}

// matcherHit은 러너 출력에서 매처 적중 신호를 찾는다. nuclei -jsonl은 매칭 1건당 JSON 1줄을 낸다.
func matcherHit(runner Runner, stdout string) bool {
	if runner != RunnerNuclei {
		return false
	}
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		// nuclei jsonl 한 줄은 "matched-at"/"template-id"를 포함한다. 보수적으로 둘 다 요구.
		if strings.HasPrefix(line, "{") && strings.Contains(line, `"template-id"`) && strings.Contains(line, `"matched-at"`) {
			return true
		}
	}
	return false
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if ok := asExitError(err, &ee); ok {
		return ee.ExitCode()
	}
	return -1 // 시작 실패 등
}

func asExitError(err error, target **exec.ExitError) bool {
	if ee, ok := err.(*exec.ExitError); ok {
		*target = ee
		return true
	}
	return false
}

const outputCap = 16 * 1024

func capStr(s string) string {
	if len(s) > outputCap {
		return s[:outputCap] + "\n…(절단됨)"
	}
	return s
}
