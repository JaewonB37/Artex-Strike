package egress

import (
	"strings"
	"testing"
)

// TestBuildRedirectRules는 규칙 생성 검증: 루프백 면제, 사설망 면제, 상류 면제,
// TCP REDIRECT를 투명 리스너로, UDP/53 REDIRECT를 DNS 전달로.
func TestBuildRedirectRules(t *testing.T) {
	t.Parallel()
	cfg := TransparentConfig{
		ListenTCP:    "127.0.0.1:1081",
		ListenDNS:    "127.0.0.1:1053",
		Upstream:     "socks5://10.20.30.40:7890",
		ExcludeCIDRs: []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"},
	}
	rules := buildRedirectRules(cfg.withDefaults())

	has := func(chain string, args ...string) bool {
		for _, r := range rules {
			if r.Table != "nat" || r.Chain != chain {
				continue
			}
			if strings.Join(r.Args, " ") == strings.Join(args, " ") {
				return true
			}
		}
		return false
	}

	if !has("ARTEX_TPROXY", "-d 127.0.0.0/8 -j RETURN") {
		t.Fatalf("缺回环豁免，规则:\n%+v", rules)
	}
	for _, cidr := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"} {
		if !has("ARTEX_TPROXY", "-d "+cidr+" -j RETURN") {
			t.Fatalf("缺豁免网段 %s，规则:\n%+v", cidr, rules)
		}
	}
	if !has("ARTEX_TPROXY", "-d 10.20.30.40 -j RETURN") {
		t.Fatalf("缺上游主机豁免（防自环），规则:\n%+v", rules)
	}
	if !has("ARTEX_TPROXY", "-p tcp -j REDIRECT --to-ports 1081") {
		t.Fatalf("缺 TCP REDIRECT，规则:\n%+v", rules)
	}
	if !has("ARTEX_TPROXY", "-p udp --dport 53 -j REDIRECT --to-ports 1053") {
		t.Fatalf("缺 DNS REDIRECT，规则:\n%+v", rules)
	}
}

// TestBuildRedirectRulesUpstreamDomainNoExemption 상류가 도메인이면 호스트 면제를
// 정적으로 못 만듦(자기 순환 방지는 투명 리스너의 Drop 순환 감지에 맡김).
func TestBuildRedirectRulesUpstreamDomainNoExemption(t *testing.T) {
	t.Parallel()
	cfg := TransparentConfig{
		ListenTCP: "127.0.0.1:1081",
		ListenDNS: "127.0.0.1:1053",
		Upstream:  "socks5://proxy.example.com:7890",
	}
	rules := buildRedirectRules(cfg.withDefaults())
	for _, r := range rules {
		if strings.Contains(strings.Join(r.Args, " "), "proxy.example.com") {
			t.Fatal("域名上游不应生成静态主机豁免")
		}
	}
}

func TestNetnsSetupScriptShellSafe(t *testing.T) {
	t.Parallel()
	script := netnsSetupScript("artex-strike-agent", "10.99.0.1", "10.99.0.2")
	for _, want := range []string{
		"NS='artex-strike-agent'",
		`ip netns add "$NS"`,
		"HOST_IP='10.99.0.1'",
		"ip addr add \"$HOST_IP/24\" dev veth-po0",
		"ip route add default via \"$HOST_IP\"",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("脚本缺少 %q:\n%s", want, script)
		}
	}
}
