package server

// Host 화이트리스트의 항목 해석, 요청 Host 정규화와 매칭(issue #34).
//
// tlsmgr의 정규화 의미(export한 NormalizeHost)만 재사용하고 hostAllowed는 재사용하지 않는다:
// 후자는 정확 일치와 *. 두 가지뿐이고 IP/CIDR이 없다. 여기서 IP/CIDR을 보충하며 「Host 값으로
// 루프백을 허용하지 않음」을 명확히 한다 — nginx 기본이 원본 Host를 127.0.0.1:8787로 쓰므로 값으로
// 허용하면 화이트리스트 전체가 무효가 된다. 유일한 루프백 예외는 「루프백 출처의 /api/health 헬스 체크」.

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/chu0119/pojun/tlsmgr"
)

type hostRuleKind int

const (
	hostRuleExact hostRuleKind = iota
	hostRuleWildcard
	hostRuleIP
	hostRuleCIDR
)

type hostRule struct {
	raw    string
	kind   hostRuleKind
	value  string // 정확한 도메인 또는 와일드카드 접미 ".example.com"
	addr   netip.Addr
	prefix netip.Prefix
}

const (
	maxHostRules     = 64
	maxHostListBytes = 8 << 10
)

func parseHostAllowlist(raw string) ([]hostRule, error) {
	if len(raw) > maxHostListBytes {
		return nil, fmt.Errorf("Host 화이트리스트가 %d바이트를 초과합니다", maxHostListBytes)
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	out := make([]hostRule, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(out) >= maxHostRules {
			return nil, fmt.Errorf("Host 화이트리스트는 최대 %d개입니다", maxHostRules)
		}
		r, err := parseHostRule(line)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", line, err)
		}
		out = append(out, r)
	}
	return out, nil
}

func parseHostRule(item string) (hostRule, error) {
	if item == "*" {
		return hostRule{}, errors.New("*는 허용되지 않습니다. 전체 허용하려면 스위치를 끄세요")
	}
	if len(item) > 253 {
		return hostRule{}, errors.New("항목이 253자를 초과합니다")
	}
	for _, r := range item {
		if r > 127 {
			return hostRule{}, errors.New("ASCII 도메인만 허용됩니다(CJK 도메인은 punycode를 쓰세요)")
		}
	}
	if strings.Contains(item, "/") {
		p, err := netip.ParsePrefix(item)
		if err != nil {
			return hostRule{}, errors.New("CIDR 형식이 잘못되었습니다")
		}
		return hostRule{raw: item, kind: hostRuleCIDR, prefix: p.Masked()}, nil
	}
	if ip, err := netip.ParseAddr(item); err == nil {
		return hostRule{raw: item, kind: hostRuleIP, addr: ip.Unmap()}, nil
	}
	if strings.Contains(item, ":") {
		return hostRule{}, errors.New("항목에 포트나 콜론을 넣을 수 없습니다")
	}
	host := strings.ToLower(strings.TrimSuffix(item, "."))
	if strings.HasPrefix(host, "*.") {
		rest := strings.TrimSuffix(host[2:], ".")
		if err := validateDomainName(rest); err != nil {
			return hostRule{}, err
		}
		return hostRule{raw: item, kind: hostRuleWildcard, value: "." + rest}, nil
	}
	if strings.Contains(host, "*") {
		return hostRule{}, errors.New("와일드카드는 *.example.com만 지원합니다(가장 왼쪽 레이블만)")
	}
	if err := validateDomainName(host); err != nil {
		return hostRule{}, err
	}
	return hostRule{raw: item, kind: hostRuleExact, value: host}, nil
}

func validateDomainName(host string) error {
	if host == "" || len(host) > 253 {
		return errors.New("도메인 길이가 잘못되었습니다")
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if label == "" || len(label) > 63 {
			return errors.New("도메인 레이블 길이가 잘못되었습니다")
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return errors.New("도메인 레이블은 -로 시작하거나 끝날 수 없습니다")
		}
		for _, r := range label {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
				continue
			}
			return errors.New("도메인에 허용되지 않는 문자가 있습니다")
		}
	}
	return nil
}

// normalizeRequestHost는 요청의 Host를 비교 가능한 형식으로 정규화(포트, 대괄호, 대소문자, 끝 점 제거.
// IP는 netip.Unmap). 대괄호 없는 맨 IPv6은 문법이 모호해 거부.
func normalizeRequestHost(host string) (string, bool) {
	host = strings.TrimSpace(host)
	if host == "" {
		return "", false
	}
	if strings.Count(host, ":") > 1 && !strings.HasPrefix(host, "[") {
		return "", false
	}
	h := tlsmgr.NormalizeHost(host)
	if h == "" || strings.ContainsAny(h, "/\\ \t") {
		return "", false
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.Unmap().String(), true
	}
	if err := validateDomainName(strings.TrimSuffix(h, ".")); err != nil {
		return "", false
	}
	return h, true
}

// effectiveRequestHost는 이번 요청의 유효 Host를 취한다.
// 출처가 trusted_proxies에 해당할 때만 X-Forwarded-Host를 믿고 마지막 비어 있지 않은 값을 취한다
// (Rails와 동일: 가장 오른쪽은 가장 가까운 신뢰 리버스 프록시가 씀).
func (s *Server) effectiveRequestHost(r *http.Request) (string, bool) {
	raw := ""
	if xfh := r.Header.Get("X-Forwarded-Host"); xfh != "" && s.remoteIsTrustedProxy(r) {
		for _, part := range strings.Split(xfh, ",") {
			if v := strings.TrimSpace(part); v != "" {
				raw = v
			}
		}
	}
	if raw == "" {
		raw = r.Host
	}
	return normalizeRequestHost(raw)
}

// remoteIsTrustedProxy는 이 출처가 쓴 X-Forwarded-Host를 믿을지 판단.
// 공개판(v0.4.135)에는 trusted_proxies 설정 테이블이 없어 루프백 출처만 신뢰 — 같은 장비 리버스
// 프록시(127.0.0.1에서 듣는 nginx/caddy)가 주류 배치다. 원격 직접 클라이언트가 위조한 XFH는 거부.
// 장비를 넘는 리버스 프록시는 나중에 trusted_proxies 설정을 이식한 뒤 열어야 한다.
func (s *Server) remoteIsTrustedProxy(r *http.Request) bool {
	addr, err := netip.ParseAddr(remoteHost(r))
	return err == nil && addr.Unmap().IsLoopback()
}

func remoteHost(r *http.Request) string {
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.TrimSpace(host)
}

func isLoopbackRequest(r *http.Request) bool {
	addr, err := netip.ParseAddr(remoteHost(r))
	return err == nil && addr.Unmap().IsLoopback()
}

func (p adminPolicy) allowsHost(host string) bool {
	for _, rule := range p.Hosts {
		if rule.matches(host) {
			return true
		}
	}
	return false
}

func (r hostRule) matches(host string) bool {
	switch r.kind {
	case hostRuleExact:
		return host == r.value
	case hostRuleWildcard:
		return len(host) > len(r.value) && strings.HasSuffix(host, r.value)
	case hostRuleIP:
		ip, err := netip.ParseAddr(host)
		return err == nil && ip.Unmap() == r.addr
	case hostRuleCIDR:
		ip, err := netip.ParseAddr(host)
		return err == nil && r.prefix.Contains(ip.Unmap())
	}
	return false
}
