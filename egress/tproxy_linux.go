//go:build linux

package egress

import (
	"fmt"
	"net"
	"syscall"
	"unsafe"
)

// tproxySupported: Linux에서는 투명 TCP 전달 사용 가능.
const tproxySupported = true

// soOriginalDst 是 Linux <linux/netfilter_ipv4.h> 的 SO_ORIGINAL_DST。
const soOriginalDst = 80

// originalDstIPv4는 getsockopt(SOL_IP, SO_ORIGINAL_DST)로 iptables REDIRECT가 바꾸기 전의
// 원래 IPv4 목적지를 복원한다.
func originalDstIPv4(conn net.Conn) (net.IP, int, error) {
	if ta, ok := conn.LocalAddr().(*net.TCPAddr); ok && ta.IP != nil && ta.IP.To4() == nil {
		return nil, 0, ErrTransparentTCPIPv6Unsupported
	}
	sc, ok := conn.(syscall.Conn)
	if !ok {
		return nil, 0, fmt.Errorf("연결 유형 %T이(가) syscall.Conn을 노출하지 않음", conn)
	}
	rc, err := sc.SyscallConn()
	if err != nil {
		return nil, 0, fmt.Errorf("syscall 연결 가져오기 실패: %w", err)
	}
	var raw [sockaddrInSize]byte
	optlen := uint32(len(raw))
	var sockErr error
	if err := rc.Control(func(fd uintptr) {
		_, _, errno := syscall.Syscall6(
			syscall.SYS_GETSOCKOPT,
			fd,
			uintptr(syscall.SOL_IP),
			uintptr(soOriginalDst),
			uintptr(unsafe.Pointer(&raw[0])),
			uintptr(unsafe.Pointer(&optlen)),
			0,
		)
		if errno != 0 {
			sockErr = errno
		}
	}); err != nil {
		return nil, 0, fmt.Errorf("제어 fd 실패: %w", err)
	}
	if sockErr != nil {
		return nil, 0, fmt.Errorf("getsockopt(SO_ORIGINAL_DST) 실패: %w", sockErr)
	}
	if int(optlen) > len(raw) {
		optlen = uint32(len(raw))
	}
	return parseOriginalDstIPv4(raw[:optlen])
}
