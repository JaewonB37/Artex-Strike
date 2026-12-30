package server

// 내장 HTTPS와 인증서 관리.
//
// 모드: off / selfsigned / import / acme. 인증서 파일은 <data>/tls 아래, 개인 키는 API로 절대 안 나감.
// HTTP→HTTPS 리다이렉트는 tlsmgr.SniffListener가 같은 포트(기본 8787)에서 수행하며 80을 점유 안 함.
// ACME는 lego(HTTP-01 / TLS-ALPN-01), IP 인증서는 shortlived profile 자동 사용.
// 신청/갱신 중에는 필요 시 방화벽 80/443을 임시 허용하고 끝나면 철회(hostd/firewall.go 참조).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/chu0119/pojun/tlsmgr"
)

const (
	settingTLSMode         = "tls_mode"
	settingTLSAddr         = "tls_https_addr"
	settingTLSHSTS         = "tls_hsts"
	settingTLSSANs         = "tls_self_signed_sans"
	settingTLSFirewallAuto = "tls_firewall_auto"
	settingTLSACME         = "tls_acme"

	defaultTLSAddr = ":8787"
)

// tlsHSTS는 설정 페이지가 제어. securityHeaders가 TLS 연결에서 이를 보고 HSTS 내림 여부를 결정.
// 자체 서명 인증서는 기본 끔: HSTS를 한 번 내리면 브라우저가 사용자의 인증서 경고 통과를 거부.
var tlsHSTS atomic.Bool

func init() { tlsHSTS.Store(true) }

// hostdFirewall은 권한 도우미로 포트를 임시 허용. 도우미가 불가하면 「관리할 방화벽 없음」으로
// 처리(ACME를 막지 않음, 포트가 원래 열려 있을 수 있음)하고 신청 결과가 실제 문제를 드러냄.
type hostdFirewall struct{}

func (hostdFirewall) Open(ctx context.Context, port int, ttl time.Duration) (string, bool, error) {
	body := map[string]any{"port": port, "ttl_seconds": int(ttl.Seconds())}
	var out struct {
		LeaseID string `json:"lease_id"`
		Changed bool   `json:"changed"`
		Error   string `json:"error"`
	}
	code, err := hostdPost(ctx, "/firewall/lease", body, &out)
	if err != nil {
		if isHostdUnavailable(err) {
			log.Printf("[tls] 호스트 도우미를 사용할 수 없어 방화벽 임시 허용을 건너뜀(%d/tcp): %v", port, err)
			return "", false, nil
		}
		return "", false, err
	}
	if code == http.StatusNotFound {
		// 옛 버전 hostd는 방화벽 API가 없음: 허용을 건너뛰고 신청을 그대로 시도(포트가 원래 열려 있을 수 있음).
		log.Printf("[tls] 호스트 도우미 버전이 너무 오래됨(/firewall 인터페이스 없음), 임시 허용을 건너뜀; install.sh를 다시 실행해 도우미를 업그레이드하세요")
		return "", false, nil
	}
	if code != http.StatusOK {
		if out.Error == "" {
			out.Error = fmt.Sprintf("호스트 도우미가 HTTP %d 반환", code)
		}
		return "", false, fmt.Errorf("%s", out.Error)
	}
	return out.LeaseID, out.Changed, nil
}

func (hostdFirewall) Close(ctx context.Context, leaseID string) error {
	_, err := hostdPost(ctx, "/firewall/release", map[string]any{"lease_id": leaseID}, nil)
	return err
}

// initTLS는 인증서 관리자를 만들고 영속 설정을 로드. 실패는 시작을 안 막음(페이지가 원인 표시).
func (s *Server) initTLS() {
	tm, err := tlsmgr.New(s.dataDir)
	if err != nil {
		log.Printf("[tls] 인증서 관리자 초기화 실패: %v", err)
		return
	}
	tm.SetFirewall(hostdFirewall{})
	s.tlsMgr = tm
	s.loadTLSSettings()
}

// loadTLSSettings는 PG에서 설정을 읽음. HTTPS는 명시적 opt-in: tls_mode가 없으면
// off(순수 HTTP)를 유지하고 설정 페이지/API가 명시 저장한 적이 있어야 켬. 새 설치와 기존 업그레이드 모두
// 301/인증서 신뢰 때문에 기존 배치(Windows Docker Desktop, 다른 머신 리버스 프록시 등)가 깨지지 않게.
func (s *Server) loadTLSSettings() {
	tm := s.tlsMgr
	if tm == nil {
		return
	}
	set := tlsmgr.Settings{Mode: tlsmgr.ModeOff, HTTPSAddr: defaultTLSAddr, FirewallAuto: true}
	if s.m != nil && s.m.pg != nil {
		pg := s.m.pg
		mode, ok, _ := pg.GetSetting(settingTLSMode)
		if !ok || strings.TrimSpace(mode) == "" {
			mode = string(tlsmgr.ModeOff)
		}
		set.Mode = tlsmgr.Mode(strings.TrimSpace(mode))
		if v, ok, _ := pg.GetSetting(settingTLSAddr); ok && strings.TrimSpace(v) != "" {
			set.HTTPSAddr = strings.TrimSpace(v)
			s.tlsAddrSaved.Store(true)
		}
		if v, ok, _ := pg.GetSetting(settingTLSHSTS); ok {
			set.HSTS = v == "1"
		} else {
			// 기본 끔: off 모드는 TLS 없음. 자체 서명에 HSTS를 내리면 브라우저가 하드
			// 인증서 경고를 못 넘긴다. 가져오기/ACME(공인 인증서)는 기존 기본 켬 유지.
			set.HSTS = set.Mode == tlsmgr.ModeImport || set.Mode == tlsmgr.ModeACME
		}
		if v, ok, _ := pg.GetSetting(settingTLSFirewallAuto); ok {
			set.FirewallAuto = v == "1"
		}
		if v, ok, _ := pg.GetSetting(settingTLSSANs); ok && strings.TrimSpace(v) != "" {
			_ = json.Unmarshal([]byte(v), &set.SelfSignedSANs)
		}
		if v, ok, _ := pg.GetSetting(settingTLSACME); ok && strings.TrimSpace(v) != "" {
			_ = json.Unmarshal([]byte(v), &set.ACME)
		}
	}
	if err := tm.ApplySettings(set); err != nil {
		// 설정이 무효여도 HTTPS를 바로 끄지 않음: 디스크에 아직 쓸 인증서가 있을 수 있음.
		// 인증서가 있으면 가져오기 모드로 TLS를 계속 제공하고 페이지가 last_error를 보여 관리자가 고치게.
		if tm.CertInfo() != nil {
			log.Printf("[tls] 설정이 무효, 기존 인증서를 유지하고 가져오기 모드로 시작: %v", err)
			set.Mode = tlsmgr.ModeImport
		} else {
			log.Printf("[tls] 설정이 무효, off로 되돌림: %v", err)
			set.Mode = tlsmgr.ModeOff
		}
		_ = tm.ApplySettings(set)
	}
	tlsHSTS.Store(set.HSTS)
}

// saveTLSSettings는 TLS 설정을 영속화. writeAddr=false면 리슨 주소를 안 씀 —
// 아니면 `-addr`를 지정해 시작한 인스턴스가 HSTS만 바꿔도 기본값에 덮임.
func (s *Server) saveTLSSettings(set tlsmgr.Settings, writeAddr bool) error {
	if s.m == nil || s.m.pg == nil {
		return fmt.Errorf("데이터베이스가 준비되지 않았습니다")
	}
	pg := s.m.pg
	sans, _ := json.Marshal(set.SelfSignedSANs)
	acme, _ := json.Marshal(set.ACME)
	pairs := [][2]string{
		{settingTLSMode, string(set.Mode)},
		{settingTLSHSTS, boolStr(set.HSTS)},
		{settingTLSSANs, string(sans)},
		{settingTLSFirewallAuto, boolStr(set.FirewallAuto)},
		{settingTLSACME, string(acme)},
	}
	if writeAddr {
		pairs = append(pairs, [2]string{settingTLSAddr, set.HTTPSAddr})
	}
	for _, p := range pairs {
		if err := pg.SetSetting(p[0], p[1]); err != nil {
			return err
		}
	}
	return nil
}

func boolStr(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

// TLSManager는 main이 리슨을 시작할 때 쓰도록 노출.
func (s *Server) TLSManager() *tlsmgr.Manager { return s.tlsMgr }

// TLSSettings는 현재 TLS 설정 사본을 반환(main이 리슨 방식과 갱신 루프를 결정).
func (s *Server) TLSSettings() tlsmgr.Settings {
	if s.tlsMgr == nil {
		return tlsmgr.Settings{Mode: tlsmgr.ModeOff, HTTPSAddr: defaultTLSAddr}
	}
	return s.tlsMgr.Settings()
}

// OverrideTLSMode는 main의 -tls 명령줄 탈출구: 이번 프로세스의 메모리 설정만 덮고
// DB에 안 씀. 리버스 프록시/컨테이너에서 업그레이드 후 301로 막혀 설정 페이지에 못 들어가면 이것으로 임시
// 평문 복원(-tls=off)하고 고친 뒤 페이지에서 전환.
func (s *Server) OverrideTLSMode(mode string) error {
	if s.tlsMgr == nil {
		return fmt.Errorf("인증서 관리자가 초기화되지 않았습니다")
	}
	set := s.tlsMgr.Settings()
	set.Mode = tlsmgr.Mode(strings.ToLower(strings.TrimSpace(mode)))
	if err := s.tlsMgr.ApplySettings(set); err != nil {
		return err
	}
	if set.Mode == tlsmgr.ModeOff {
		s.tlsActive.Store(false)
	}
	log.Printf("[tls] 명령행이 인증서 모드를 덮어씀: %s(설정 테이블에 쓰지 않음)", set.Mode)
	return nil
}

// EnsureTLS는 리슨 전에 인증서를 준비(자체 서명 생성 / 가져오기 검증 / ACME 첫 신청).
func (s *Server) EnsureTLS(ctx context.Context) {
	if s.tlsMgr == nil {
		return
	}
	if err := s.tlsMgr.Ensure(ctx); err != nil {
		log.Printf("[tls] 인증서 준비 실패: %v", err)
		// 시작 단계 실패는 반드시 흔적을 남김: main이 평문으로 폴백하고 active=false면 상태 페이지는
		// 「재시작 후 적용」만 보여 사용자가 「가져온 인증서 만료/개인 키 불일치」 같은 실제 원인을 못 본다.
		s.tlsMgr.SetLastError("시작 시 인증서 준비 실패: " + err.Error())
	}
}

// SetTLSActive는 TLS 리슨 성공 후 main이 호출. 상태 페이지가 「설정됨」과 「적용 중」을 구분.
func (s *Server) SetTLSActive(v bool) { s.tlsActive.Store(v) }

// SetTLSRuntime은 현재 프로세스가 실제 리슨 중인 주소를 기록해 상태 페이지가 「설정을 바꿨지만 아직 재시작 안 함」을 판단.
func (s *Server) SetTLSRuntime(addr string) {
	s.tlsRuntimeAddr.Store(addr)
	s.tlsActive.Store(true)
}

// SetPlainRuntime은 평문 HTTP의 실제 리슨 주소를 기록(mode=off 또는 인증서 불가 폴백).
// SetTLSRuntime과 분리: active는 여전히 false라 상태 페이지가 https://를 보이면 안 됨.
func (s *Server) SetPlainRuntime(addr string) {
	s.tlsRuntimeAddr.Store(addr)
	s.tlsActive.Store(false)
}

func (s *Server) tlsRuntime() (string, bool) {
	v := s.tlsRuntimeAddr.Load()
	if v == nil {
		return "", false
	}
	addr, _ := v.(string)
	return addr, s.tlsActive.Load()
}

// TLSEffectiveAddr는 실제 리슨해야 하는 주소를 반환.
//
// 우선순위: 설정 페이지에서 tls_https_addr를 저장했으면 설정 값. 아니면 시작 인자 -addr.
// 그래서 systemd 유닛의 -addr는 기본값일 뿐이며 관리자가 포트를 바꾸면 재시작 후 적용.
// Docker/수동 실행에서 설정이 없으면 -addr 기준.
func (s *Server) TLSEffectiveAddr(fallback string) string {
	if s.tlsMgr == nil {
		return fallback
	}
	set := s.tlsMgr.Settings()
	// 리슨 주소는 TLS 모드와 무관: HTTPS를 꺼도 설정 페이지에 저장한 주소/포트를 써야 함.
	// 저장한 적 없으면 -addr로 폴백(설치기/systemd의 기본 계약).
	if !s.tlsAddrSaved.Load() || strings.TrimSpace(set.HTTPSAddr) == "" {
		return fallback
	}
	return set.HTTPSAddr
}

func (s *Server) tlsStatus(w http.ResponseWriter, r *http.Request) {
	if s.tlsMgr == nil {
		writeErr(w, http.StatusServiceUnavailable, "인증서 관리자가 초기화되지 않았습니다")
		return
	}
	st := s.tlsMgr.Status()
	set := s.tlsMgr.Settings()
	activeAddr, active := s.tlsRuntime()
	addrSaved := s.tlsAddrSaved.Load()
	listenAddr := set.HTTPSAddr
	if activeAddr != "" {
		// 실제 리슨 주소 우선: mode=off면 TLSEffectiveAddr는 -addr를 써 설정 페이지에
		// 저장한 tls_https_addr와 다를 수 있음. 상태 페이지는 실제 리슨을 보여야 함.
		listenAddr = activeAddr
	}
	writeJSON(w, 200, map[string]any{
		"status":        st,
		"settings":      set,
		"active":        active,
		"active_addr":   activeAddr,
		"addr_saved":    addrSaved,
		"listen_addr":   listenAddr,
		"urls":          tlsURLsWithScheme(listenAddr, schemeForTLS(set.Mode, active)),
		"firewall":      s.firewallStatus(r.Context()),
		"containerized": isContainerized(),
	})
}

// isContainerized는 설정 페이지의 「컨테이너 안에서 포트를 바꾸면 compose ports도 맞춰야 함」 안내용.
func isContainerized() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

func (s *Server) tlsSaveSettings(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 3<<20)
	if s.tlsMgr == nil {
		writeErr(w, http.StatusServiceUnavailable, "인증서 관리자가 초기화되지 않았습니다")
		return
	}
	var body struct {
		tlsmgr.Settings
		// ResetHTTPSAddr는 설정 테이블의 저장 리슨 주소를 비워 시작 인자 -addr로 돌아감.
		// 빈 주소는 「빈 문자열 쓰기」 경로를 못 탐: ApplySettings가 빈 주소를
		// :8787로 정규화해 진짜로 되돌아가지 않음.
		ResetHTTPSAddr bool `json:"reset_https_addr"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "요청 본문이 올바른 JSON이 아님")
		return
	}
	in := body.Settings
	prev := s.tlsMgr.Settings()
	resetAddr := body.ResetHTTPSAddr
	// 부분 갱신 의미: 안 보낸 필드는 옛 값을 유지해 API 호출자가 모드만 바꿀 때
	// 리슨 주소/ACME/SAN이 지워지지 않게. 프런트는 지금 전체를 보내지만 API가 호출자에 의존하면 안 됨.
	if strings.TrimSpace(string(in.Mode)) == "" {
		in.Mode = prev.Mode
	}
	if resetAddr && in.Mode != tlsmgr.ModeOff {
		writeErr(w, http.StatusBadRequest, "HTTPS를 끌 때(off)만 저장된 리스닝 주소를 비울 수 있습니다")
		return
	}
	if resetAddr {
		in.HTTPSAddr = "" // ApplySettings가 기본값으로 정규화한 뒤 설정 키를 삭제
	} else if strings.TrimSpace(in.HTTPSAddr) == "" {
		in.HTTPSAddr = prev.HTTPSAddr
	}
	if in.SelfSignedSANs == nil {
		in.SelfSignedSANs = prev.SelfSignedSANs
	}
	if len(in.ACME.Identifiers) == 0 && in.ACME.Email == "" {
		in.ACME = prev.ACME
	}
	if err := s.tlsMgr.ApplySettings(in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	next := s.tlsMgr.Settings()
	writeAddr := !resetAddr && prev.HTTPSAddr != next.HTTPSAddr
	if writeAddr {
		// 저장 전에 한 번 시험 바인딩해 포트 충돌/권한 없는 주소가 설정에 들어가 재시작 때 안 뜨는 것을 방지.
		// 현재 프로세스가 리슨 중인 주소는 반드시 EADDRINUSE: 실행 주소와 같으면 시험 바인딩을 건너뜀.
		// 아니면 사용자가 HSTS만 바꿔도 이 주소를 전체 제출해 반드시 실패. 평문 모드는 active=false지만
		// SetPlainRuntime이 실행 주소를 기록하므로 여기서 active를 보면 안 됨.
		curAddr, _ := s.tlsRuntime()
		if curAddr == "" || curAddr != next.HTTPSAddr {
			ln, err := net.Listen("tcp", next.HTTPSAddr)
			if err != nil {
				_ = s.tlsMgr.ApplySettings(prev)
				writeErr(w, http.StatusBadRequest, "리스닝할 수 없음 "+next.HTTPSAddr+": "+err.Error())
				return
			}
			_ = ln.Close()
		}
	}
	if err := s.saveTLSSettings(next, writeAddr); err != nil {
		// 메모리 설정을 롤백해 「페이지는 저장됨인데 재시작하면 원복」을 피함.
		_ = s.tlsMgr.ApplySettings(prev)
		writeErr(w, http.StatusInternalServerError, "설정 저장 실패: "+err.Error())
		return
	}
	if resetAddr {
		if s.m == nil || s.m.pg == nil {
			writeErr(w, http.StatusServiceUnavailable, "관리자 백엔드 데이터 소스(PostgreSQL)가 연결되지 않았습니다")
			return
		}
		if err := s.m.pg.DeleteSetting(settingTLSAddr); err != nil {
			writeErr(w, http.StatusInternalServerError, "리스닝 주소 비우기 실패: "+err.Error())
			return
		}
		s.tlsAddrSaved.Store(false)
	}
	tlsHSTS.Store(next.HSTS)
	if writeAddr {
		s.tlsAddrSaved.Store(true)
	}
	needsRestart := prev.Mode != next.Mode || resetAddr
	if writeAddr {
		if activeAddr, _ := s.tlsRuntime(); activeAddr != "" && activeAddr != next.HTTPSAddr {
			needsRestart = true
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "needs_restart": needsRestart, "settings": next})
}

func (s *Server) tlsImport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 3<<20)
	if s.tlsMgr == nil {
		writeErr(w, http.StatusServiceUnavailable, "인증서 관리자가 초기화되지 않았습니다")
		return
	}
	var in struct {
		CertPEM string `json:"cert_pem"`
		KeyPEM  string `json:"key_pem"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "요청 본문이 올바른 JSON이 아님")
		return
	}
	info, err := s.tlsMgr.Import([]byte(in.CertPEM), []byte(in.KeyPEM))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	set := s.tlsMgr.Settings()
	set.Mode = tlsmgr.ModeImport
	_ = s.tlsMgr.ApplySettings(set)
	if err := s.saveTLSSettings(set, false); err != nil {
		writeErr(w, http.StatusInternalServerError, "인증서는 가져왔으나 모드 저장 실패: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cert": info, "needs_restart": !s.tlsActive.Load()})
}

func (s *Server) tlsSelfSigned(w http.ResponseWriter, r *http.Request) {
	if s.tlsMgr == nil {
		writeErr(w, http.StatusServiceUnavailable, "인증서 관리자가 초기화되지 않았습니다")
		return
	}
	var in struct {
		SANs []string `json:"sans"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	info, err := s.tlsMgr.GenerateSelfSigned(in.SANs)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	set := s.tlsMgr.Settings()
	set.Mode = tlsmgr.ModeSelfSigned
	set.SelfSignedSANs = in.SANs
	_ = s.tlsMgr.ApplySettings(set)
	if err := s.saveTLSSettings(set, false); err != nil {
		writeErr(w, http.StatusInternalServerError, "인증서는 생성했으나 설정 저장 실패: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cert": info, "needs_restart": !s.tlsActive.Load()})
}

func (s *Server) tlsACMECreate(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 3<<20)
	if s.tlsMgr == nil {
		writeErr(w, http.StatusServiceUnavailable, "인증서 관리자가 초기화되지 않았습니다")
		return
	}
	var cfg tlsmgr.ACMEConfig
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeErr(w, http.StatusBadRequest, "요청 본문이 올바른 JSON이 아님")
		return
	}
	cfg = tlsmgr.NormalizeACME(cfg)
	// 챌린지 포트가 패널 리슨 포트와 같으면 선점 실패하므로 미리 명확히 안내.
	challengePort := "80"
	if cfg.Challenge == "tls-alpn-01" {
		challengePort = "443"
	}
	checkAddr := s.tlsMgr.Settings().HTTPSAddr
	if activeAddr, _ := s.tlsRuntime(); activeAddr != "" {
		checkAddr = activeAddr
	}
	if _, port, err := net.SplitHostPort(checkAddr); err == nil && port == challengePort {
		writeErr(w, http.StatusBadRequest, "패널이 이미 리스닝 중 "+challengePort+", ACME 챌린지가 같은 포트를 바인딩할 수 없음; 챌린지 방식을 바꾸거나 패널을 다른 포트로 옮기세요")
		return
	}
	// 먼저 단일 비행 잠금을 잡고 설정을 바꿈: 동시 두 번째 요청이 사용 중 설정을 덮지 않게.
	s.tlsMu.Lock()
	if s.tlsCancel != nil || s.tlsMgr.Status().ACME.Running {
		s.tlsMu.Unlock()
		writeErr(w, http.StatusConflict, "이미 진행 중인 ACME 신청이 있습니다")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	s.tlsCancel = cancel
	s.tlsMu.Unlock()
	abort := func(code int, msg string) {
		cancel()
		s.tlsMu.Lock()
		s.tlsCancel = nil
		s.tlsMu.Unlock()
		writeErr(w, code, msg)
	}

	set := s.tlsMgr.Settings()
	set.Mode = tlsmgr.ModeACME
	set.ACME = cfg
	if err := s.tlsMgr.ApplySettings(set); err != nil {
		abort(http.StatusBadRequest, err.Error())
		return
	}
	if err := s.saveTLSSettings(set, false); err != nil {
		abort(http.StatusInternalServerError, "ACME 설정 저장 실패: "+err.Error())
		return
	}
	go func() {
		defer func() {
			cancel()
			s.tlsMu.Lock()
			s.tlsCancel = nil
			s.tlsMu.Unlock()
		}()
		if _, err := s.tlsMgr.IssueACME(ctx, cfg); err != nil {
			log.Printf("[tls] ACME 신청 실패: %v", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{
		"ok": true, "running": true, "needs_restart": !s.tlsActive.Load(),
	})
}

func (s *Server) tlsACMECancel(w http.ResponseWriter, r *http.Request) {
	// 시작 때 Ensure와 6시간 갱신 루프는 tlsCancel을 안 거침. manager의 취소 핸들로 통일.
	// 아니면 UI가 running=true를 보고 취소를 누르면 반드시 409.
	if s.tlsMgr != nil && s.tlsMgr.CancelACME() {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	s.tlsMu.Lock()
	cancel := s.tlsCancel
	s.tlsMu.Unlock()
	if cancel == nil {
		writeErr(w, http.StatusConflict, "진행 중인 ACME 신청이 없습니다")
		return
	}
	cancel()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) tlsCA(w http.ResponseWriter, r *http.Request) {
	if s.tlsMgr == nil {
		writeErr(w, http.StatusServiceUnavailable, "인증서 관리자가 초기화되지 않았습니다")
		return
	}
	if s.tlsMgr.Settings().Mode != tlsmgr.ModeSelfSigned {
		writeErr(w, http.StatusNotFound, "현재 자체 서명 모드가 아니어서 다운로드할 로컬 CA가 없습니다")
		return
	}
	ca := s.tlsMgr.CA()
	if len(ca) == 0 {
		writeErr(w, http.StatusNotFound, "현재 로컬 CA가 없습니다(자체 서명 모드에서만 생성됨)")
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Header().Set("Content-Disposition", `attachment; filename="pojun-ca.pem"`)
	_, _ = w.Write(ca)
}

// tlsRestart는 프로세스를 75로 종료해 start.sh/systemd가 다시 띄워 리슨 주소/모드를 적용.
func (s *Server) tlsRestart(w http.ResponseWriter, r *http.Request) {
	// 신청 중 재시작은 ACME goroutine을 바로 cancel해 사용자는 「신청 실패」를 본다.
	if s.tlsMgr != nil && s.tlsMgr.Status().ACME.Running {
		writeErr(w, http.StatusConflict, "ACME 신청 진행 중, 완료하거나 취소한 뒤 다시 시작하세요")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "restarting": true})
	go func() {
		time.Sleep(300 * time.Millisecond)
		requestRestart()
	}()
}

// firewallStatus는 호스트 도우미 상태를 읽음. 도우미가 불가하면 available=false와 원인을 반환.
func (s *Server) firewallStatus(ctx context.Context) map[string]any {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c, http.MethodGet, "http://hostd/firewall/status", nil)
	if err != nil {
		return map[string]any{"available": false, "error": err.Error()}
	}
	resp, err := hostdClient().Do(req)
	if err != nil {
		return map[string]any{"available": false, "error": "호스트 도우미를 사용할 수 없음(pojun-hostd 미설치 또는 Docker 배포)"}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return map[string]any{"available": false, "error": "호스트 도우미 버전이 너무 오래됨(/firewall 인터페이스 없음), install.sh를 다시 실행해 업그레이드하세요"}
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return map[string]any{"available": false, "error": "호스트 도우미 응답 이상"}
	}
	return out
}

func schemeForTLS(mode tlsmgr.Mode, active bool) string {
	if mode == tlsmgr.ModeOff || !active {
		return "http"
	}
	return "https"
}

func tlsURLs(addr string) []string {
	return tlsURLsWithScheme(addr, "https")
}

func tlsURLsWithScheme(addr, scheme string) []string {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(host string) {
		if host == "" || seen[host] {
			return
		}
		seen[host] = true
		h := host
		if strings.Contains(h, ":") && !strings.HasPrefix(h, "[") {
			h = "[" + h + "]"
		}
		out = append(out, scheme+"://"+h+":"+port)
	}
	if host, err := os.Hostname(); err == nil {
		add(host)
	}
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP != nil && !ipnet.IP.IsLoopback() && !ipnet.IP.IsLinkLocalUnicast() {
				add(ipnet.IP.String())
			}
		}
	}
	return out
}

func isHostdUnavailable(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "connect: no such file or directory") ||
		strings.Contains(msg, "connect: connection refused") ||
		strings.Contains(msg, "dial unix")
}

// hostdPost는 호스트 도우미에 JSON POST를 보냄(Unix socket).
func hostdPost(ctx context.Context, path string, in any, out any) (int, error) {
	b, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://hostd"+path, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hostdClient().Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if out != nil {
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
	}
	return resp.StatusCode, nil
}
