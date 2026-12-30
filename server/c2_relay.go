// C2 출구 설정(선택 기능): 「리버스 연결 주소를 어떻게 넣는가」 문제를 해결. 두 네트워크 형태:
//
//	direct —— POJUN 호스트와 대상 망이 닿음(본 장비에 공인 IP가 있거나 같은 내부망): LHOST는
//	          본 장비 NIC 주소(net_context에 있음), LPORT = 수신 포트.
//	ssh    —— POJUN 호스트에 공인 IP가 없고 사용자에게 공인 중계 서버가 있음: POJUN이 SSH 리버스
//	          터널(ssh -R 중계 포트→본 장비 수신 포트)을 자동 구축, LHOST/LPORT는 중계 서버의
//	          공인 주소. 터널은 플랫폼이 관리(끊기면 재접속)하고 리스너 중지 때 해체.
//	manual —— 사용자가 이미 공인 서버에 포트 포워딩을 손으로 설정: 플랫폼은 리버스 연결 정보에
//	          중계 주소를 보여주기만 하고 터널은 관리 안 함.
//
// 모두 선택 항목: 미설정이면 direct와 같음(net_context의 본 장비 주소로 대체).
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// netInterfaceAddrs는 지정 NIC의 주소(CIDR 형태)를 나열.
func netInterfaceAddrs(name string) ([]string, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.String())
	}
	return out, nil
}

// netDialUDP는 패킷을 안 보내는 UDP 「연결」을 만들어 기본 경로의 출발지 주소를 얻는다.
func netDialUDP(target string) (*net.UDPConn, error) {
	raddr, err := net.ResolveUDPAddr("udp", target)
	if err != nil {
		return nil, err
	}
	return net.DialUDP("udp", nil, raddr)
}

// C2 출구 설정 키.
const (
	settingC2RelayMode  = "c2_relay_mode"  // direct | ssh | manual（默认 direct）
	settingC2RelayHost  = "c2_relay_host"  // 중계 서버 공인 주소(리버스 LHOST)
	settingC2RelaySSH   = "c2_relay_ssh"   // SSH 리버스 터널 대상 "user@host:port"
	settingC2RelayPass  = "c2_relay_pass"  // SSH 비밀번호(빈 값=key 사용). 마스킹해 응답
	settingC2RelayKey   = "c2_relay_key"   // SSH 개인 키 경로(선택, 비밀번호보다 우선)
	settingC2RelayIface = "c2_relay_iface" // direct 모드의 지정 NIC(빈 값=기본 경로 NIC 자동 선택)
)

// ConnectBack은 agent에게 주는 리버스 연결 인자(payload의 LHOST/LPORT에 넣을 값).
type ConnectBack struct {
	Mode  string `json:"mode"`  // direct | ssh | manual
	LHOST string `json:"lhost"` // 대상이 접속해야 할 주소
	LPORT int    `json:"lport"` // 대상이 접속해야 할 포트
	Via   string `json:"via,omitempty"`
}

// c2RelayCfg는 해석한 현재 설정.
type c2RelayCfg struct {
	Mode  string
	Host  string
	SSH   string
	Pass  string
	Key   string
	Iface string
}

func (s *Server) c2RelayConfig() c2RelayCfg {
	cfg := c2RelayCfg{Mode: "direct"}
	if s.m == nil || s.m.pg == nil {
		return cfg
	}
	if v, _, _ := s.m.pg.GetSetting(settingC2RelayMode); strings.TrimSpace(v) != "" {
		cfg.Mode = strings.TrimSpace(v)
	}
	cfg.Host, _, _ = s.m.pg.GetSetting(settingC2RelayHost)
	cfg.SSH, _, _ = s.m.pg.GetSetting(settingC2RelaySSH)
	cfg.Pass, _, _ = s.m.pg.GetSetting(settingC2RelayPass)
	cfg.Key, _, _ = s.m.pg.GetSetting(settingC2RelayKey)
	cfg.Iface, _, _ = s.m.pg.GetSetting(settingC2RelayIface)
	return cfg
}

// ResolveConnectBack은 수신 포트를 대상이 접속할 주소로 해석.
// ssh 모드: LPORT=본 장비 수신 포트(터널은 중계 서버의 같은 번호 포트로 1:1 전달 — 규칙이 단순해
// agent와 수동 조사 모두 대조표가 필요 없음). LHOST=중계 서버 공인 주소.
func (s *Server) ResolveConnectBack(listenerPort int) ConnectBack {
	cfg := s.c2RelayConfig()
	switch strings.TrimSpace(cfg.Mode) {
	case "ssh", "manual":
		if strings.TrimSpace(cfg.Host) != "" {
			return ConnectBack{Mode: cfg.Mode, LHOST: strings.TrimSpace(cfg.Host), LPORT: listenerPort,
				Via: "중계 " + strings.TrimSpace(cfg.Host)}
		}
	}
	return ConnectBack{Mode: "direct", LHOST: s.localIPFor(cfg.Iface), LPORT: listenerPort}
}

// localIPFor는 본 장비 출구 주소를 얻는다(net_context 도구와 같은 방식의 간소판):
// 지정 NIC면 그 주소, 아니면 UDP 8.8.8.8:80에 연결해 기본 경로 출발지 주소(패킷 안 보냄),
// 모두 실패하면 127.0.0.1.
func (s *Server) localIPFor(iface string) string {
	if strings.TrimSpace(iface) != "" {
		if addrs, err := netInterfaceAddrs(iface); err == nil {
			for _, a := range addrs {
				if ip := strings.Split(a, "/")[0]; ip != "" && ip != "127.0.0.1" {
					return ip
				}
			}
		}
	}
	c, err := netDialUDP("8.8.8.8:80")
	if err == nil {
		defer func() { _ = c.Close() }()
		if addr := c.LocalAddr().String(); strings.Contains(addr, ":") {
			if ip := strings.Split(addr, ":")[0]; ip != "" {
				return ip
			}
		}
	}
	return "127.0.0.1"
}

// ── SSH 리버스 터널 관리 ────────────────────────────────────────────────

// relayTunnels는 리스너당 하나의 SSH 리버스 터널 프로세스를 관리.
type relayTunnels struct {
	mu      sync.Mutex
	byName  map[string]*exec.Cmd
	cancels map[string]context.CancelFunc
}

var relayTunnelMgr = &relayTunnels{byName: map[string]*exec.Cmd{}, cancels: map[string]context.CancelFunc{}}

// startRelayTunnel은 리스너의 SSH 리버스 터널을 만듦: 중계 :port → 본 장비 127.0.0.1:port.
// ExitOnForwardFailure + ServerAlive로 유지. 프로세스가 끝나면 goroutine이 지수 백오프로 재접속하며
// 리스너가 멈출 때까지(ctx 취소) 계속.
func (s *Server) startRelayTunnel(name string, port int) error {
	cfg := s.c2RelayConfig()
	if strings.TrimSpace(cfg.SSH) == "" {
		return fmt.Errorf("ssh 중계가 설정되지 않았습니다(c2_relay_ssh = user@host:port)")
	}
	userHost, sshPort := cfg.SSH, "22"
	if i := strings.LastIndex(cfg.SSH, ":"); i > 0 {
		userHost, sshPort = cfg.SSH[:i], cfg.SSH[i+1:]
	}
	key, pass := strings.TrimSpace(cfg.Key), strings.TrimSpace(cfg.Pass)
	// 재접속마다 Cmd를 새로 만듦: exec.Cmd는 쓴 뒤 재사용 불가(값 복사도 안 됨).
	build := func() *exec.Cmd {
		args := []string{
			"-N", "-T",
			"-o", "ExitOnForwardFailure=yes",
			"-o", "ServerAliveInterval=15",
			"-o", "ServerAliveCountMax=4",
			"-o", "StrictHostKeyChecking=accept-new",
			"-p", sshPort,
			"-R", fmt.Sprintf("0.0.0.0:%d:127.0.0.1:%d", port, port),
		}
		var cmd *exec.Cmd
		switch {
		case key != "":
			args = append(args, "-i", key, "-o", "BatchMode=yes", userHost)
			cmd = exec.Command("ssh", args...)
		case pass != "":
			// 비밀번호 인증은 sshpass(Kali/Ubuntu는 apt install sshpass).
			args = append(args, userHost)
			cmd = exec.Command("sshpass", append([]string{"-e"}, args...)...)
			cmd.Env = append(cmd.Environ(), "SSHPASS="+pass)
		default:
			args = append(args, userHost)
			cmd = exec.Command("ssh", args...)
		}
		cmd.WaitDelay = time.Second
		return cmd
	}

	first := build()
	if err := first.Start(); err != nil {
		return fmt.Errorf("SSH 중계 시작 실패: %w", err)
	}
	// 터널 수명은 리스너를 따르며 HTTP 요청 context에 묶지 않음(요청이 끝나 cancel하면 터널이 죽음).
	tunnelCtx, cancel := context.WithCancel(context.Background())

	relayTunnelMgr.mu.Lock()
	relayTunnelMgr.byName[name] = first
	relayTunnelMgr.cancels[name] = cancel
	relayTunnelMgr.mu.Unlock()

	go func() {
		cmd := first
		backoff := 3 * time.Second
		for {
			waitErr := cmd.Wait()
			if tunnelCtx.Err() != nil {
				return // 리스너 중지: 정상 종료
			}
			log.Printf("[c2] SSH 중계 터널 끊김(%s :%d): %v, %s 후 재연결", name, port, waitErr, backoff)
			for {
				select {
				case <-tunnelCtx.Done():
					return
				case <-time.After(backoff):
				}
				if backoff < time.Minute {
					backoff *= 2
				}
				next := build()
				if err := next.Start(); err != nil {
					log.Printf("[c2] SSH 중계 재연결 실패(%s :%d): %v", name, port, err)
					continue
				}
				cmd = next
				relayTunnelMgr.mu.Lock()
				relayTunnelMgr.byName[name] = cmd
				relayTunnelMgr.mu.Unlock()
				break
			}
		}
	}()
	log.Printf("[c2] SSH 중계 터널 구축됨(%s): 중계 :%d → 로컬 127.0.0.1:%d", name, port, port)
	return nil
}

// stopRelayTunnel은 리스너의 터널을 해체: 먼저 재접속 취소, 그다음 현재 프로세스 종료.
// cancel만 하고 kill하지 않으면 ssh 프로세스가 리버스 터널을 계속 점유(포트가 안 풀리고 재접속한 옛 프로세스도 충돌).
func stopRelayTunnel(name string) {
	relayTunnelMgr.mu.Lock()
	cancel := relayTunnelMgr.cancels[name]
	cmd := relayTunnelMgr.byName[name]
	delete(relayTunnelMgr.byName, name)
	delete(relayTunnelMgr.cancels, name)
	relayTunnelMgr.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// ── REST ────────────────────────────────────────────────────────────

// GET /api/c2/config — 현재 C2 출구 설정 응답(비밀번호 마스킹).
func (s *Server) c2ConfigGet(w http.ResponseWriter, r *http.Request) {
	cfg := s.c2RelayConfig()
	writeJSON(w, 200, map[string]any{
		"mode":     cfg.Mode,
		"host":     cfg.Host,
		"ssh":      cfg.SSH,
		"key":      cfg.Key,
		"iface":    cfg.Iface,
		"has_pass": cfg.Pass != "",
	})
}

// PUT /api/c2/config — C2 출구 설정 저장. 필드가 nil이면 변경 없음. mode는 direct/ssh/manual만.
// password를 지우려면 빈 문자열.
func (s *Server) c2ConfigPut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode  *string `json:"mode"`
		Host  *string `json:"host"`
		SSH   *string `json:"ssh"`
		Pass  *string `json:"password"`
		Key   *string `json:"key"`
		Iface *string `json:"iface"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "bad json: "+err.Error())
		return
	}
	if req.Mode != nil {
		m := strings.TrimSpace(*req.Mode)
		if m != "direct" && m != "ssh" && m != "manual" {
			writeErr(w, 400, "mode는 direct/ssh/manual만 허용됩니다")
			return
		}
		if err := s.m.pg.SetSetting(settingC2RelayMode, m); err != nil {
			writeErr(w, 500, "mode 저장 실패: "+err.Error())
			return
		}
	}
	// DB 저장 실패는 반드시 오류 반환 — 설정 저장이 사라졌는데 사용자가 200을 보면 다음 재접속의 리버스 주소가 틀린다.
	put := func(key string, v *string) error {
		if v == nil {
			return nil
		}
		return s.m.pg.SetSetting(key, *v)
	}
	for _, kv := range []struct {
		key string
		val *string
	}{
		{settingC2RelayHost, req.Host},
		{settingC2RelaySSH, req.SSH},
		{settingC2RelayPass, req.Pass},
		{settingC2RelayKey, req.Key},
		{settingC2RelayIface, req.Iface},
	} {
		if err := put(kv.key, kv.val); err != nil {
			writeErr(w, 500, "저장 "+kv.key+" 실패: "+err.Error())
			return
		}
	}
	s.c2ConfigGet(w, r)
}
