package server

// 녹화 프록시 자기 순환 방어(내부 565570fe 이식): 프록시 풀 항목/전역 프록시/sing-box 포트가
// 녹화 프록시 자신을 가리키면 「녹화 프록시 → 자신」 요청 순환이 생겨 502 / 트래픽 미기록으로 나타남.
// 저장과 시작 두 경로 모두 이런 설정을 거부.

import (
	"net"
	"net/url"
	"strings"
)

// proxyHostPort는 프록시 주소를 「소문자 호스트:포트」로 정규화. 맨 host:port는 http로 보충.
// 「녹화 프록시 자신을 가리키는지」 비교에만 쓰며 완전한 검증은 안 함.
func proxyHostPort(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || host == "::1" {
		host = "127.0.0.1"
	}
	port := u.Port()
	if port == "" {
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	return host + ":" + port, true
}

// sameProxyEndpoint는 a, b가 같은 로컬 루프백 host:port를 가리키는지 판정.
// 녹화 프록시는 로컬 루프백에서 리슨하므로 풀 항목이나 전역 프록시를 자신에게 향하게 하면 요청 순환
// (녹화 프록시 → 자신)이 생겨 502 / 트래픽 미기록이 된다.
func sameProxyEndpoint(a, b string) bool {
	ha, oka := proxyHostPort(a)
	hb, okb := proxyHostPort(b)
	if !oka || !okb || ha != hb {
		return false
	}
	host, _, err := net.SplitHostPort(ha)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// proxyLoopsToRecorder reports whether raw points at the recording proxy itself.
func (s *Server) proxyLoopsToRecorder(raw string) bool {
	if s == nil || s.m == nil {
		return false
	}
	rec := s.m.RecorderAddr()
	return rec != "" && sameProxyEndpoint(raw, rec)
}
