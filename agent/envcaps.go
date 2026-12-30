package agent

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// envCapNote는 '이 프로세스가 할 수 있는 특권 네트워크 작업'에 대한 코드 측 설명으로, Bash 도구의
// description에 덧붙인다(따라서 실제로 Bash를 가진 agent에게만 보인다). 프롬프트가 아니라 여기에 두는
// 이유는 실행 형태에 따라 달라지기 때문이다: Docker 이미지에서는 root이고, systemd 바이너리 배포에서는 비root + 케이퍼빌리티라서
// 두 경우에 모델이 입력해야 할 명령이 다르다. 판단은 모두 런타임 사실(euid + CapEff)에서 나오며 설정에 의존하지 않는다.
//
// 따로 한마디 할 가치가 있는 이유: agent가 구버전 샌드박스에서 'masscan이 왜 PF_PACKET not
// supported를 내는지', 'nmap -sS가 왜 root가 필요하다고 하는지' 알아내느라 십여 라운드를 태우고 결국 직접 짠 Python 스캐너로 물러났다.
// 이런 환경 사실은 한 번에 명확히 알려 주는 편이 모델이 거듭 떠보게 하는 것보다 훨씬 싸다.
var (
	envCapOnce sync.Once
	envCapText string
)

// EnvCapabilityNote returns the code-owned environment capability block (empty on
// non-Linux, where the /proc and capability model don't apply).
func EnvCapabilityNote() string {
	envCapOnce.Do(func() { envCapText = buildEnvCapNote() })
	return envCapText
}

// capBit reports whether the effective capability set includes the given CAP_* bit
// number (CAP_NET_RAW=13, CAP_NET_ADMIN=12, CAP_NET_BIND_SERVICE=10 on Linux).
func capBit(caps uint64, bit uint) bool { return caps&(1<<bit) != 0 }

// effectiveCaps parses CapEff out of /proc/self/status (hex, no 0x prefix).
// Returns 0 when unavailable — callers then just describe the degraded case.
func effectiveCaps() uint64 {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "CapEff:") {
			continue
		}
		v, err := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(line, "CapEff:")), 16, 64)
		if err != nil {
			return 0
		}
		return v
	}
	return 0
}

func buildEnvCapNote() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	caps := effectiveCaps()
	root := os.Geteuid() == 0
	raw := root || capBit(caps, 13)   // CAP_NET_RAW
	admin := root || capBit(caps, 12) // CAP_NET_ADMIN
	// 대상을 향한 이 머신의 역량 설명. 문구는 '먼저 결론, 그다음 대안' 순서로 쓴다. 모델이 읽는 것은
	// 권고가 아니라 지금 이 머신의 사실이다.
	var b strings.Builder
	b.WriteString("\n\n**로컬 네트워크 기능**(실행 환경 사실이므로 그대로 명령을 고르고, 반복해서 떠보지 마세요):\n")
	switch {
	case root:
		b.WriteString("- 현재 프로세스는 **root**로 실행 중입니다: `nmap -sS/-sU/-O/-PR`, `masscan`, `ping` 등 특권 스캔을 바로 쓸 수 있으며 `--privileged`나 sudo가 필요 없습니다.\n")
	case raw && admin:
		b.WriteString("- 현재 프로세스는 **root가 아니지만**(uid=" + strconv.Itoa(os.Geteuid()) + ") CAP_NET_RAW + CAP_NET_ADMIN이 부여되었습니다: raw socket을 쓸 수 있어 `masscan`, `ping`, `hping3` 등을 바로 실행할 수 있습니다.\n")
		b.WriteString("- **`nmap`은 예외**: 기능 비트가 아니라 euid로 권한을 판단하므로 `-sS`/`-sU`/`-O`/`-PR` 같은 특권 스캔에는 **반드시 `--privileged`를 명시**해야 합니다(예: `nmap --privileged -sS -Pn -n -p- <target>`). **sudo는 쓰지 마세요**(대화형 비밀번호가 없어 반드시 멈춥니다).\n")
	case raw:
		b.WriteString("- 현재 프로세스는 root가 아니며 CAP_NET_RAW만 부여되었습니다: `masscan`/`ping`은 쓸 수 있고, `nmap` 특권 스캔에는 `--privileged`를 명시해야 하며(euid로 판단) 원시 패킷을 정상 전송하려면 CAP_NET_ADMIN도 필요합니다. 실패하면 `-sT`를 쓰세요.\n")
	default:
		b.WriteString("- 현재 프로세스에 **CAP_NET_RAW가 없습니다**: `masscan`, `nmap -sS`, `nmap -sU`, ARP/`-PR` 스캔은 **사용할 수 없습니다**(PF_PACKET not supported 또는 requires root privileges 오류 발생).\n")
		b.WriteString("- 대안: `nmap -sT`(TCP connect 스캔, 비특권이며 결과도 똑같이 정확하고 느릴 뿐), 서비스 식별은 `nmap -sT -sV`. 우회하려고 스캐너를 새로 짜거나 sudo를 시도하지 **마세요**.\n")
	}
	b.WriteString("- `nuclei`, `sqlmap`, `httpx`, `curl` 등은 특권이 필요 없어 바로 쓸 수 있습니다.\n")
	return b.String()
}
