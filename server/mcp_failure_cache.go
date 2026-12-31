// MCP 연결 실패의 단기 차단.
//
// wireAgentAugment는 agent run마다 「enabled이며 이 agent에게 보이는」 MCP를 한 번 연결한다. 못 붙는 MCP
// (browser를 `npx @playwright/mcp`로 띄우는데 호스트에 Node가 없는 경우)가 **worker 시작마다** 오류를 찍어
// 수십 라운드 뒤 로그가 거의 이것뿐이라 진짜 문제가 묻히고, 매번 프로세스를 fork해 실패를 기다린다.
//
// MCP 이름별로 「최근 실패 시각」을 기억해 실패 뒤 한동안 바로 건너뛴다. 성공하면 지우고 다음 라운드부터
// 정상 재연결(npx를 설치한 뒤 서비스 재시작 없이 최대 창 하나만 기다리면 됨).
// v0.12.78 장점(공학 검토 1차 A4): 고정 10분을 **연속 실패 지수 백오프**
// (10min→20→40→80, 상한 1h)로. 자원이 빠듯한 인스턴스에서 browser/shodan이 10분마다
// `artex-strike mcp-runner` 체인을 fork해 EAGAIN과 프로세스 수 압박이 반복됐다. 연속 실패는 10분 안에 자가 회복
// 안 된다는 뜻이라 간격을 지수로 늘리면 fork도 아끼고 로그도 드물어진다.
package server

import (
	"sync"
	"time"
)

const (
	defaultMCPFailureCooldown = 10 * time.Minute
	maxMCPFailureCooldown     = time.Hour
)

var (
	mcpFailMu    sync.Mutex
	mcpFailures  = map[string]time.Time{}
	mcpFailCount = map[string]int{}
)

// markMCPFailed records a connection failure; the MCP is skipped until the
// cooldown expires. Consecutive failures back off exponentially: the given
// cooldown is the floor, each additional consecutive failure doubles it up to
// maxMCPFailureCooldown. clearMCPFailure resets the streak.
func markMCPFailed(name string, cooldown time.Duration) {
	if name == "" {
		return
	}
	if cooldown <= 0 {
		cooldown = defaultMCPFailureCooldown
	}
	mcpFailMu.Lock()
	defer mcpFailMu.Unlock()
	d := cooldown
	for i := 0; i < mcpFailCount[name]; i++ {
		d *= 2
		if d >= maxMCPFailureCooldown {
			d = maxMCPFailureCooldown
			break
		}
	}
	if d < cooldown {
		d = cooldown
	}
	mcpFailCount[name]++
	mcpFailures[name] = time.Now().Add(d)
}

// mcpFailedUntil reports the cooldown deadline for a previously failed MCP.
// The second return is false when there is no recorded failure (or it expired).
func mcpFailedUntil(name string) (time.Time, bool) {
	mcpFailMu.Lock()
	defer mcpFailMu.Unlock()
	until, ok := mcpFailures[name]
	if !ok || time.Now().After(until) {
		if ok {
			// 냉각이 끝났지만 아직 재연결 성공 전: 실패 카운트를 유지해 재연결이 또 실패하면 더 긴 간격으로 백오프.
			delete(mcpFailures, name)
		}
		return time.Time{}, false
	}
	return until, true
}

// clearMCPFailure forgets a recorded failure so the next run reconnects at once.
func clearMCPFailure(name string) {
	mcpFailMu.Lock()
	delete(mcpFailures, name)
	delete(mcpFailCount, name)
	mcpFailMu.Unlock()
}

// mcpFailureStreak는 현재 연속 실패 횟수를 알려줌(테스트와 진단용).
func mcpFailureStreak(name string) int {
	mcpFailMu.Lock()
	defer mcpFailMu.Unlock()
	return mcpFailCount[name]
}
