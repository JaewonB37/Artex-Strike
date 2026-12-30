package egress

// 상위 프록시 체인 다이얼러: 투명 프록시 전달의 유일한 출구.
//
// 로컬 SOCKS5 / 투명 TCP REDIRECT / DNS 전달기가 받은 모든 트래픽은 결국 여기를 거쳐 아웃바운드
// 연결을 연다: 먼저 사용자 프록시 풀의 입구(로컬 sing-box mixed-port 또는 외부 SOCKS5 서버)에
// 연결한 뒤 RFC 1928 CONNECT로 대상을 상위에 넘긴다.
//
// socks5h 의미: 대상이 도메인이면 ATYP=0x03으로 그대로 상위에 넘겨 상위가 해석한다 —
// 로컬 프로세스는 DNS 질의를 절대 보내지 않아 DNS 누출면이 0이다. socks5://와 socks5h://는 여기서
// 동작이 같고(둘 다 원격 해석) 두 표기를 모두 받아 사용자의 기존 설정에 맞추기 쉽게 한다.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// upstreamChain은 「상위 SOCKS5 서버」 출구 체인 하나다.
type upstreamChain struct {
	addr   string // 상위 host:port(자격 증명 제외. 자격 증명은 핸드셰이크에만 쓰고 로그에 남기지 않음)
	user   string
	pass   string
	dialer net.Dialer
}

// newUpstreamChain은 상위 주소를 해석한다. rawURL 형태:
//
//	socks5://127.0.0.1:7890          sing-box mixed-port / 인증 없는 외부 socks5
//	socks5://user:pass@host:port     인증 있는 외부 socks5
//
// socks5/socks5h 두 scheme만 받는다. 빈 주소는 바로 오류(fail-closed: 투명 모드를 켰는데
// 상위가 없으면 조용히 직접 연결해서는 안 된다).
func newUpstreamChain(rawURL string, timeout time.Duration) (*upstreamChain, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, errors.New("투명 프록시 상류가 비어 있음: egress.transparent.upstream을 설정하세요(socks5://127.0.0.1:<sing-box mixed-port> 또는 외부 socks5)")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("상류 주소 해석 실패: %w", err)
	}
	if u.Scheme != "socks5" && u.Scheme != "socks5h" {
		return nil, fmt.Errorf("상류는 socks5:// 와 socks5h:// 두 가지만 지원(현재 scheme=%q)", u.Scheme)
	}
	if u.Hostname() == "" || u.Port() == "" {
		return nil, fmt.Errorf("상류에 host 또는 port가 없음")
	}
	c := &upstreamChain{addr: net.JoinHostPort(u.Hostname(), u.Port())}
	if u.User != nil {
		c.user = u.User.Username()
		c.pass, _ = u.User.Password()
	}
	c.dialer.Timeout = timeout
	return c, nil
}

// upstreamHostPort는 상위 host:port를 반환한다(iptables 자기 고리 방지 규칙과 고리 검사용).
func (c *upstreamChain) upstreamHostPort() string { return c.addr }

// dial은 상위 SOCKS5를 거쳐 target(host:port)으로 TCP 연결을 연다. target이 도메인이면
// ATYP=0x03으로 보내 해석은 상위에서 일어난다(socks5h 의미).
func (c *upstreamChain) dial(ctx context.Context, target string) (net.Conn, error) {
	conn, err := c.dialer.DialContext(ctx, "tcp", c.addr)
	if err != nil {
		return nil, fmt.Errorf("상류 연결 실패: %w", err)
	}
	fail := func(format string, args ...any) (net.Conn, error) {
		_ = conn.Close()
		return nil, fmt.Errorf(format, args...)
	}
	// 1. greeting: 자격 증명이 있으면 no-auth와 user/pass를 함께 제시해 상위가 고르게 한다.
	methods := []byte{socks5AuthNone}
	if c.user != "" {
		methods = []byte{socks5AuthNone, socks5AuthUserPass}
	}
	if _, err := conn.Write(append([]byte{socks5Version, byte(len(methods))}, methods...)); err != nil {
		return fail("상류 SOCKS5 greeting 쓰기 실패: %w", err)
	}
	var hdr [2]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return fail("상류 SOCKS5 방법 선택 읽기 실패: %w", err)
	}
	if hdr[0] != socks5Version {
		return fail("상류 SOCKS5 버전 이상: 0x%02x", hdr[0])
	}
	switch hdr[1] {
	case socks5AuthNone:
	case socks5AuthUserPass:
		if err := writeUserPassAuth(conn, c.user, c.pass); err != nil {
			return fail("상류 SOCKS5 인증 실패: %w", err)
		}
	default:
		return fail("상류 SOCKS5에 사용 가능한 인증 방법이 없음: 0x%02x", hdr[1])
	}
	// 2. CONNECT: 도메인은 그대로 상위에 넘긴다.
	req, err := buildConnectRequest(target)
	if err != nil {
		return fail("대상 주소가 잘못됨: %w", err)
	}
	if _, err := conn.Write(req); err != nil {
		return fail("상류 SOCKS5 CONNECT 쓰기 실패: %w", err)
	}
	rep, err := readConnectReply(conn)
	if err != nil {
		return fail("상류 SOCKS5 응답 읽기 실패: %w", err)
	}
	if rep != socks5RepSuccess {
		return fail("상류 SOCKS5가 연결 %s을(를) 거부함: %s", target, socks5ReplyText(rep))
	}
	return conn, nil
}

// writeUserPassAuth는 RFC 1929 username/password 하위 협상을 하고 결과를 검사한다.
func writeUserPassAuth(conn net.Conn, user, pass string) error {
	msg := []byte{socks5UserPassVer, byte(len(user))}
	msg = append(msg, user...)
	msg = append(msg, byte(len(pass)))
	msg = append(msg, pass...)
	if _, err := conn.Write(msg); err != nil {
		return err
	}
	var resp [2]byte
	if _, err := io.ReadFull(conn, resp[:]); err != nil {
		return err
	}
	if resp[0] != socks5UserPassVer || resp[1] != 0x00 {
		return fmt.Errorf("상류가 자격 증명을 거부함(status=0x%02x)", resp[1])
	}
	return nil
}

// buildConnectRequest는 RFC 1928 CONNECT 요청을 인코딩한다. host가 IP 리터럴이면
// ATYP=0x01/0x04, 아니면 모두 ATYP=0x03(도메인 원격 해석).
func buildConnectRequest(target string) ([]byte, error) {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("대상이 host:port가 아님: %w", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return nil, fmt.Errorf("대상 포트가 잘못됨: %q", portStr)
	}
	var out []byte
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			out = []byte{socks5Version, socks5CmdConnect, 0x00, socks5AtypIPv4}
			out = append(out, ip4...)
		} else {
			out = []byte{socks5Version, socks5CmdConnect, 0x00, socks5AtypIPv6}
			out = append(out, ip.To16()...)
		}
	} else {
		if len(host) == 0 || len(host) > 255 {
			return nil, fmt.Errorf("도메인 길이가 잘못됨")
		}
		out = []byte{socks5Version, socks5CmdConnect, 0x00, socks5AtypDomain, byte(len(host))}
		out = append(out, host...)
	}
	var p [2]byte
	binary.BigEndian.PutUint16(p[:], uint16(port))
	return append(out, p[:]...), nil
}

// readConnectReply는 상위의 CONNECT 응답(BND.ADDR 포함)을 읽어 소비하고 REP를 반환한다.
func readConnectReply(conn net.Conn) (byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return 0, err
	}
	if hdr[0] != socks5Version {
		return 0, fmt.Errorf("응답 버전 이상: 0x%02x", hdr[0])
	}
	switch hdr[3] {
	case socks5AtypIPv4:
		var b [4 + 2]byte
		if _, err := io.ReadFull(conn, b[:]); err != nil {
			return 0, err
		}
	case socks5AtypIPv6:
		var b [16 + 2]byte
		if _, err := io.ReadFull(conn, b[:]); err != nil {
			return 0, err
		}
	case socks5AtypDomain:
		var l [1]byte
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			return 0, err
		}
		if _, err := io.ReadFull(conn, make([]byte, int(l[0]))); err != nil {
			return 0, err
		}
		var p [2]byte
		if _, err := io.ReadFull(conn, p[:]); err != nil {
			return 0, err
		}
	default:
		return 0, fmt.Errorf("상류 응답 ATYP를 알 수 없음: 0x%02x", hdr[3])
	}
	return hdr[1], nil
}

// socks5ReplyText는 RFC 1928 REP를 읽을 수 있는 오류로 바꾼다(로그용, 자격 증명 없음).
func socks5ReplyText(rep byte) string {
	switch rep {
	case socks5RepSuccess:
		return "성공"
	case socks5RepGeneralFailure:
		return "일반 실패"
	case socks5RepNotAllowed:
		return "규칙이 허용하지 않음"
	case socks5RepNetworkUnreachable:
		return "네트워크 도달 불가"
	case socks5RepHostUnreachable:
		return "호스트 도달 불가"
	case socks5RepConnectionRefused:
		return "연결 거부됨"
	case socks5RepTTLExpired:
		return "TTL 만료"
	case socks5RepCmdNotSupported:
		return "명령 미지원"
	case socks5RepAtypNotSupported:
		return "주소 유형 미지원"
	default:
		return fmt.Sprintf("알 수 없는 응답 0x%02x", rep)
	}
}
