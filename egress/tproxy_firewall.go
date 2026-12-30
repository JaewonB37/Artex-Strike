package egress

// iptables REDIRECT 규칙의 실행과 netns 스크립트(크로스 플랫폼 컴파일. Linux에서만
// Transparent가 tproxySupported 가드 아래 호출하며 다른 플랫폼은 닿지 않는다).

import (
	"fmt"
	"os/exec"
	"strings"
)

// applyRedirectRules는 체인을 만들고 규칙을 건다(멱등: 옛 연결과 체인을 먼저 지우고 다시 만든다).
// netns가 비어 있지 않으면 `ip netns exec <netns> iptables ...`로 그 네임스페이스에 적용한다.
func applyRedirectRules(rules []IPTablesRule, netns string) error {
	if err := checkIPTables(netns); err != nil {
		return err
	}
	run := func(args ...string) error {
		return runIPTables(netns, args...)
	}
	// 옛 연결을 먼저 떼고 옛 체인을 비워 삭제한다(없을 때의 오류는 무시 가능).
	_ = run("-t", "nat", "-D", "OUTPUT", "-j", "POJUN_TPROXY")
	_ = run("-t", "nat", "-F", "POJUN_TPROXY")
	_ = run("-t", "nat", "-X", "POJUN_TPROXY")
	if err := run("-t", "nat", "-N", "POJUN_TPROXY"); err != nil {
		return fmt.Errorf("nat 체인 POJUN_TPROXY 생성 실패: %w", err)
	}
	for _, r := range rules {
		args := append([]string{"-t", r.Table, "-A", r.Chain}, r.Args...)
		if err := run(args...); err != nil {
			removeRedirectRules(rules, netns)
			return fmt.Errorf("규칙 %v 추가 실패: %w", r.Args, err)
		}
	}
	if err := run("-t", "nat", "-I", "OUTPUT", "1", "-j", "POJUN_TPROXY"); err != nil {
		removeRedirectRules(rules, netns)
		return fmt.Errorf("OUTPUT 체인 연결 실패: %w", err)
	}
	return nil
}

// removeRedirectRules는 연결을 떼고 POJUN_TPROXY 체인을 지운다(best-effort, 종료 경로용).
func removeRedirectRules(rules []IPTablesRule, netns string) {
	run := func(args ...string) error {
		return runIPTables(netns, args...)
	}
	_ = run("-t", "nat", "-D", "OUTPUT", "-j", "POJUN_TPROXY")
	_ = run("-t", "nat", "-F", "POJUN_TPROXY")
	_ = run("-t", "nat", "-X", "POJUN_TPROXY")
}

// checkIPTables는 iptables 사용 가능 여부와 권한(root/CAP_NET_ADMIN 필요)을 확인한다.
func checkIPTables(netns string) error {
	if err := runIPTables(netns, "-t", "nat", "-L", "OUTPUT", "-n"); err != nil {
		return fmt.Errorf("iptables를 사용할 수 없음(투명 REDIRECT는 root/CAP_NET_ADMIN과 iptables 설치가 필요): %w", err)
	}
	return nil
}

func runIPTables(netns string, args ...string) error {
	var cmd *exec.Cmd
	if strings.TrimSpace(netns) != "" {
		full := append([]string{"netns", "exec", netns, "iptables"}, args...)
		cmd = exec.Command("ip", full...)
	} else {
		cmd = exec.Command("iptables", args...)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// netnsSetupScript는 「agent 프로세스를 프록시만 통하는 netns에 가두는」 전체 스크립트를 만든다.
// 원리: agent용 독립 네트워크 네임스페이스를 만들어 기본 경로를 veth로 플랫폼 호스트에 두고,
// REDIRECT 규칙을 applyRedirectRules(..., netns)로 그 네임스페이스의 OUTPUT 체인에 적용한다(위
// runIPTables의 netns 분기). 그러면 netns 안의 어떤 프로세스의 맨 TCP/DNS도 프록시 체인을 우회할 수
// 없고 플랫폼 자체 프로세스에는 영향이 없다.
//
// 사용 전제: 투명 프록시 수신기 셋이 veth 상대 IP에 바인드되어야 한다(ListenSocks5/
// ListenTCP/ListenDNS를 모두 10.99.0.1:port로 바꾸는 식). 그래야 netns 안의 프로세스가 연결할 수 있다.
func netnsSetupScript(ns, vethHostIP, vethAgentIP string) string {
	return `# 선택 강화: agent 프로세스를 "프록시로만 나갈 수 있는" netns에 가둠(Linux, root)
set -e
NS=` + shellQuote(ns) + `
HOST_IP=` + shellQuote(vethHostIP) + `
AGENT_IP=` + shellQuote(vethAgentIP) + `
ip netns add "$NS" 2>/dev/null || true
ip link add veth-po0 type veth peer name veth-po1 2>/dev/null || true
ip link set veth-po1 netns "$NS"
ip addr add "$HOST_IP/24" dev veth-po0 2>/dev/null || true
ip netns exec "$NS" ip addr add "$AGENT_IP/24" dev veth-po1 2>/dev/null || true
ip link set veth-po0 up
ip netns exec "$NS" ip link set veth-po1 up
ip netns exec "$NS" ip link set lo up
ip netns exec "$NS" ip route add default via "$HOST_IP" 2>/dev/null || true
sysctl -w net.ipv4.ip_forward=1
# agent 프로세스 시작 방법:
#   ip netns exec "$NS" <cmd>...
`
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
