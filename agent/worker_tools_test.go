package agent

import (
	"strings"
	"testing"

	"github.com/JaewonB37/Artex-Strike/hosttools"
)

// worker의 system prompt에는 호스트 도구 목록이 있어야 함.
//
// 회귀 배경: 도구 목록이 원래 planner의 깨움 안내에만 들어감(「의도를 내려 수단 선택」용),
// 실제 손대는 worker는 못 봄 — 실측에서 새로 설치한 도구(dalfox/feroxbuster/
// chisel/gitleaks…)가 한 번도 안 쓰였고 agent는 python3 + curl + ssh만 씀.
func TestWorkerSystemIncludesHostTools(t *testing.T) {
	sys := workerSystem("127.0.0.1:8788", "", "/opt/artex_strike/data", "/tmp/run")
	if !strings.Contains(sys, "로컬 사용 가능 도구") {
		t.Fatal("worker 的 system prompt 里应注入宿主工具清单")
	}
}

// 목록이 prompt를 터뜨리면 안 됨 — worker run마다 system prompt에 있음.
func TestWorkerToolListStaysCompact(t *testing.T) {
	txt := hosttools.SummaryText()
	if txt == "" {
		t.Skip("本机没有可用工具,跳过体积断言")
	}
	if len(txt) > 4000 {
		t.Errorf("工具清单 %d 字节,太大（每轮都进 system prompt）", len(txt))
	}
	// 줄마다 용도를 달아야 함
	for _, line := range strings.Split(txt, "\n") {
		if !strings.HasPrefix(line, "✓ ") {
			continue
		}
		if !strings.Contains(line, "——") {
			t.Errorf("可用项应带用途: %q", line)
		}
	}
}

// mainagent도 Bash 도구가 있어 직접 확인하므로 역시 도구 목록이 필요.
func TestMainAgentSystemIncludesHostTools(t *testing.T) {
	sys := mainAgentSystem("拿下目标", "/opt/artex_strike/data", "/tmp/run")
	if !strings.Contains(sys, "로컬 사용 가능 도구") {
		t.Fatal("mainagent 的 system prompt 里应注入宿主工具清单")
	}
}
