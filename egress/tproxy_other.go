//go:build !linux

package egress

import "net"

// tproxySupported: Linux가 아니면 SO_ORIGINAL_DST와 iptables가 없어 투명 TCP 전달을 쓸 수 없다.
// 전체가 「로컬 SOCKS5 + DNS 전달」 모드로 퇴화한다(transparent.go Open 참조).
const tproxySupported = false

// originalDstIPv4는 Linux가 아닌 플랫폼에서 스텁 오류를 반환한다(투명 TCP 수신은 시작하지 않으며
// 이 경로는 방어용으로만 있다).
func originalDstIPv4(_ net.Conn) (net.IP, int, error) {
	return nil, 0, ErrTransparentTCPNotLinux
}
