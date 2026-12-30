package agent

import (
	"fmt"
	"strings"

	"github.com/chu0119/pojun/resource"
)

// ResourceCapabilityNote는 현재 적용 중인 자원 계획을 모델이 볼 명령 파라미터 권고로 옮겨
// Bash 도구 설명에 덧붙인다. EnvCapabilityNote와 달리 호출할 때마다 계획을 다시 읽으며
// (설정 페이지 수정/매시간 재계산 후 재시작 불필요), 계획이 꺼져 있으면 빈 문자열을 반환한다. 기본 배포의
// Bash 설명은 업그레이드 전과 글자 하나까지 같다.
//
// 여기서는 「권고」만 하고 명령을 고쳐 쓰지 않는다. 공개 버전에는 내부 버전의 opsec 명령 재작성 계층이 없어, 사용자가
// 직접 입력한 명령을 강제로 고치면 감사와 재현성에 영향을 주고 도구 파라미터를 망가뜨리기도 쉽다. 실제로 강제되는 게이트는
// job_start의 전역/작업별 상한(resource.AcquireJob)과 scan_with_nuclei가
// 자동으로 붙이는 -rate-limit이다.
func ResourceCapabilityNote() string {
	p := resource.PlanNow()
	if !p.Enabled {
		return ""
	}
	var lines []string
	if p.MaxJobs > 0 {
		lines = append(lines, fmt.Sprintf(
			"백그라운드 작업 상한: 전역 %d개, 작업당 %d개. 넘으면 job_start가 대기열에 들어가므로 긴 작업을 여러 병렬 job으로 쪼개지 마세요.",
			p.MaxJobs, p.JobMaxPerTask))
	}
	if p.JobRuntimeS > 0 {
		lines = append(lines, fmt.Sprintf("단일 백그라운드 작업의 벽시계 상한은 약 %d분이며, 넘으면 종료되고 종료 코드가 기록됩니다.", p.JobRuntimeS/60))
	}
	if scale := resource.ScannerScaleNow(); scale < 0.999 {
		if rl := resource.NucleiRateLimit(150); rl > 0 {
			lines = append(lines, fmt.Sprintf(
				"스캔 속도 제한: 수동 nuclei에는 `-rate-limit %d`를 붙이고(scan_with_nuclei는 자동으로 붙임), ffuf는 `-rate %d -t 10`을 쓰며 높은 동시성을 열지 마세요.",
				rl, rl))
		}
	}
	if p.CrackerWorkload > 0 && p.CrackerRuntimeS > 0 {
		lines = append(lines, fmt.Sprintf(
			"오프라인 크래킹 저부하 파라미터: hashcat은 `-w %d --runtime %d`, john은 `--max-run-time=%d`. CPU/GPU를 오래 꽉 채우지 마세요.",
			p.CrackerWorkload, p.CrackerRuntimeS, p.CrackerRuntimeS))
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n\n**자원 적응**(현재 머신의 용량 계획, 적용 중):\n- " + strings.Join(lines, "\n- ")
}
