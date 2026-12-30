package egress

// iptables REDIRECT 규칙 생성(크로스 플랫폼 순수 함수, Windows에서 테스트 가능).
// 규칙의 실제 적용/정리(exec iptables)는 Linux에만 있으며(tproxy_linux.go),
// Transparent.Open/Close가 tproxySupported 가드 아래 호출한다.

import (
	"net"
	"net/url"
	"strings"
)

// IPTablesRule은 iptables 규칙 하나다(생성, 적용, 정리 공용).
type IPTablesRule struct {
	Table string   // nat
	Chain string   // OUTPUT / POJUN_TPROXY
	Args  []string // 如 {"-p","tcp","-j","REDIRECT","--to-ports","1081"}
}

// buildRedirectRules는 맨 TCP와 UDP/53을 투명 프록시로 강제 가로채는 nat 규칙 묶음을 만든다.
// 규칙은 자체 체인 POJUN_TPROXY에 두며(OUTPUT의 다른 규칙을 오염시키지 않음), 적용 함수가
// OUTPUT 1번째에 삽입한다(Docker 등의 규칙보다 먼저 실행).
//
// 고리 방지 설계(3중):
//  1. 루프백과 면제 대역 RETURN — 플랫폼 자체와 사용자가 지정한 내부망 대상의 직접 연결은 영향 없음;
//  2. 상위 호스트 RETURN — 프록시 체인 다이얼이 자기 자신에게 걸리지 않음(상위가 IP 리터럴일 때);
//  3. 최후 대비: 규칙이 빠져도 투명 수신기의 Drop 고리 검사가 상위로 되돌아가는 연결을 버린다.
func buildRedirectRules(cfg TransparentConfig) []IPTablesRule {
	rules := []IPTablesRule{
		{Table: "nat", Chain: "POJUN_TPROXY", Args: []string{"-d", "127.0.0.0/8", "-j", "RETURN"}},
	}
	for _, cidr := range cfg.ExcludeCIDRs {
		cidr = strings.TrimSpace(cidr)
		if cidr == "" {
			continue
		}
		rules = append(rules, IPTablesRule{Table: "nat", Chain: "POJUN_TPROXY", Args: []string{"-d", cidr, "-j", "RETURN"}})
	}
	if ip := upstreamHostIP(cfg.Upstream); ip != nil {
		rules = append(rules, IPTablesRule{Table: "nat", Chain: "POJUN_TPROXY", Args: []string{"-d", ip.String(), "-j", "RETURN"}})
	}
	// 맨 TCP(nmap half-open SYN 포함) → 투명 TCP 수신.
	rules = append(rules, IPTablesRule{Table: "nat", Chain: "POJUN_TPROXY", Args: []string{"-p", "tcp", "-j", "REDIRECT", "--to-ports", portOf(cfg.ListenTCP)}})
	// DNS(UDP 53) → 로컬 DNS 전달기(전달기가 다시 프록시 체인으로 TCP DNS, 원격 해석).
	rules = append(rules, IPTablesRule{Table: "nat", Chain: "POJUN_TPROXY", Args: []string{"-p", "udp", "--dport", "53", "-j", "REDIRECT", "--to-ports", portOf(cfg.ListenDNS)}})
	return rules
}

// portOf는 host:port에서 포트를 뽑는다(해석 실패 시 원문을 반환해 iptables가 읽을 수 있는 오류를 내게 한다).
func portOf(addr string) string {
	_, p, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return strings.TrimSpace(addr)
	}
	return p
}

// upstreamHostIP는 상위 설정에서 IP 리터럴 호스트를 뽑는다(socks5://10.0.0.1:7890 또는
// 맨 10.0.0.1:7890). 도메인/키워드(예 "sing-box")는 nil — 정적 규칙으로 면제할 수 없으면
// 고리 방지는 투명 수신기의 Drop 검사에 맡긴다.
func upstreamHostIP(raw string) net.IP {
	raw = strings.TrimSpace(raw)
	hostPort := raw
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		hostPort = u.Host
	}
	host, _, err := net.SplitHostPort(hostPort)
	if err != nil {
		return nil
	}
	return net.ParseIP(strings.Trim(host, "[]"))
}
