// Command pojun runs the POJUN backend: the dual SQLite graph stores,
// the event-driven exploration engine, and the JSON HTTP API consumed by the
// shadcn/ui frontend.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/config"
	"github.com/chu0119/pojun/resource"
	"github.com/chu0119/pojun/selfupdate"
	"github.com/chu0119/pojun/server"
	"github.com/chu0119/pojun/tlsmgr"
	"github.com/chu0119/pojun/traffic"
	"golang.org/x/net/http2"
)

// version is the build version, injected at release time via
// -ldflags "-X main.version=<tag>". Defaults to "dev" for local builds.
var version = "dev"

const banner = `
    _    ____ _____ _______  __   ____ _____ ____  ___ _  _______
   / \  |  _ \_   _| ____\ \/ /  / ___|_   _|  _ \|_ _| |/ / ____|
  / _ \ | |_) || | |  _|  \  /   \___ \ | | | |_) || || ' /|  _|
 / ___ \|  _ < | | | |___ /  \    ___) || | |  _ < | || . \| |___
/_/   \_\_| \_\|_| |_____/_/\_\  |____/ |_| |_| \_\___|_|\_\_____|
`

// defaultListenAddr is the control-plane bind address for a bare binary.
// Loopback by default: the console executes commands on the host, so exposing it
// must be an explicit choice (0.0.0.0:8787 / reverse proxy).
const defaultListenAddr = "127.0.0.1:8787"

// isLoopbackListenAddr reports whether addr binds to a loopback-only host.
// An unparsable address returns false (nothing to promise about it).
func isLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// warnIfExposed logs a loud warning when the console is bound to anything other
// than loopback. A malformed address is left to ListenAndServe to report.
func warnIfExposed(addr string) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return
	}
	if isLoopbackListenAddr(addr) {
		return
	}
	desc := host
	if desc == "" {
		desc = "모든 인터페이스"
	}
	log.Printf("WARN: HTTP 콘솔 리스닝 %s이(가) 루프백이 아님(%s), 다른 호스트에서 도달 가능; 꼭 필요하지 않으면 127.0.0.1:8787을 쓰거나 리버스 프록시 뒤에 두세요", addr, desc)
}

// printBanner writes the startup banner + version/runtime info to stdout.
func printBanner(addr string) {
	fmt.Print(banner)
	fmt.Println("  AI 자율 침투 테스트 시스템")
	fmt.Printf("  버전 %s  ·  %s/%s  ·  %s  ·  리스닝 %s\n\n",
		version, runtime.GOOS, runtime.GOARCH, runtime.Version(), addr)
}

// main only maps run's result onto the process exit code. The exit code is part
// of the update protocol — the supervising start script reads it to decide
// whether to relaunch us (see selfupdate.ExitRestart) — so the body has to live
// in a function that can *return* rather than os.Exit past its own defers.
func main() {
	os.Exit(run())
}

func run() int {
	var (
		addr    = flag.String("addr", defaultListenAddr, "HTTP listen address (default loopback; use 0.0.0.0:8787 to expose)")
		dataDir = flag.String("data", filepath.Join(config.BaseDir(), "data"), "data directory for SQLite stores (default: data/ next to the executable)")
		proxy   = flag.String("proxy", "127.0.0.1:8788", "traffic recording proxy address (empty to disable)")
		// -tls는 복구용 비상구다: 이번 프로세스의 인증서 모드를 override하되 DB에는 쓰지 않는다.
		// 리버스 프록시/컨테이너 업그레이드 후 301에 끊겨 설정 화면에 못 들어갈 때 -tls=off로 임시 평문 복구를 한다.
		tlsMode = flag.String("tls", "auto", "certificate mode override for this run: auto|off|selfsigned|import|acme (auto = persisted settings)")
	)
	flag.Parse()

	// 루프백이 아닌 바인딩에는 알림을 남긴다: 기본은 루프백이고 0.0.0.0/:PORT로 바꾸는 것은 명시적 선택이지만,
	// 부팅 후 로그에 노출면의 흔적은 반드시 남겨야 한다.
	warnIfExposed(*addr)

	// hand the build version to the server package so GET /api/health can report it
	// to the frontend top bar.
	server.BuildVersion = version

	// capture backend logs into the in-memory sink (still to stderr) so the /logs
	// page can show a live log stream. Do this first, to catch startup logs too.
	server.StartLogCapture()

	// 리소스 자동 적응: 시작 초기에는 읽기 전용 용량 탐지만 하고(CPU/메모리/부하/cgroup/디스크), 적용하는 것은
	// 중립 계획이다(worker/작업/스캔/Go 런타임을 바꾸지 않는다). 설정 화면에서 켜면 server가 DB의
	// 설정으로 다시 도출해 적용한다. 탐지에 실패하면 해당 차원만 낮추고 시작은 막지 않는다.
	resource.Init(*dataDir)
	c, _, _ := resource.Snapshot()
	log.Printf("[resource] 용량: CPU=%.2f 코어 메모리=%dMB 가용=%dMB 디스크 여유=%dMB 부하=%.2f cgroup_v2=%v 컨테이너=%v",
		c.CPUCores, c.MemTotal>>20, c.MemAvailable>>20, c.DiskFree>>20, c.Load1, c.CgroupV2, c.InContainer)
	if len(c.Warnings) > 0 {
		log.Printf("[resource] 탐지 강등(시작에 영향 없음): %s", strings.Join(c.Warnings, "；"))
	}

	// Self-update bootstrap: swap in a staged binary, or count a post-swap boot
	// attempt and roll back if the new build keeps dying. Must run before we open
	// the stores or bind a port — this may end with "exit and let the start script
	// relaunch me", and there is no point paying for either first.
	action, upState := selfupdate.Bootstrap()
	server.SetBootUpdateState(upState)
	if action == selfupdate.Restart {
		return selfupdate.ExitRestart
	}

	// surface which config file the binary reads (absolute, so `go run`'s relative
	// "config.json" — resolved against the CWD — is unambiguous).
	cfgPath := config.Path()
	if abs, e := filepath.Abs(cfgPath); e == nil {
		cfgPath = abs
	}
	if _, e := os.Stat(cfgPath); e == nil {
		log.Printf("[config] 설정 파일: %s", cfgPath)
	} else {
		log.Printf("[config] 설정 파일: %s (없음 — 환경 변수 POJUN_PG_DSN만 시도함)", cfgPath)
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, shutdown := shutdownContext(sigCtx)
	defer shutdown(agent.AbortShutdown)

	// MITM 프록시 로그를 주 로그와 분리한다(CONNECT ERROR가 더는 journal을 도배하지 않음).
	traffic.SetupProxyLog(*dataDir)
	// 시작 단계에서 PostgreSQL이 늦게 준비될 수 있다(issue #97, 엔지니어링 검토 P1-4, 내부판 v0.12.9x에서 가져옴):
	// 프로세스 안에서 일시적 연결 실패를 기다려(기본 6분, POJUN_DB_WAIT_SECONDS로 조정)
	// start.sh가 연속 충돌해 systemd가 failed로 두는 것을 피한다. 잘못된 설정/인증 오류는 여전히 즉시 실패한다.
	mgr, err := openManagerWithStartupWait(*dataDir, *proxy)
	if err != nil {
		log.Fatalf("open stores: %v", err)
	}
	defer mgr.Close()

	// Surviving this long means a freshly swapped-in build actually works, so drop
	// the upgrade marker and stop counting attempts. Until it fires, every boot
	// increments the count and a build that keeps dying gets rolled back.
	settle := time.AfterFunc(selfupdate.SettleDelay, selfupdate.Settle)
	defer settle.Stop()

	skillDir := config.SkillDir()
	if abs, err := filepath.Abs(skillDir); err == nil {
		skillDir = abs
	}
	log.Printf("[config] skill 디렉터리: %s", skillDir)
	keyDir := config.BaseDir()
	if envKeyDir := strings.TrimSpace(os.Getenv("POJUN_KEY_DIR")); envKeyDir != "" {
		if err := os.MkdirAll(envKeyDir, 0o700); err != nil {
			log.Printf("[config] POJUN_KEY_DIR 생성 실패(%s): %v", envKeyDir, err)
		} else {
			keyDir = envKeyDir
		}
	}
	srv := server.New(ctx, mgr, skillDir, *dataDir, keyDir)
	defer srv.Close()

	// 명령줄 복구 스위치: 이번 프로세스의 메모리 설정만 덮어쓰고 DB에는 쓰지 않는다.
	if m := strings.ToLower(strings.TrimSpace(*tlsMode)); m != "" && m != "auto" {
		if err := srv.OverrideTLSMode(m); err != nil {
			log.Fatalf("tls override %q: %v", m, err)
		}
	}

	// 수신 주소: 설정 화면에서 tls_https_addr을 저장했으면 그것을 쓰고, 아니면 -addr을 쓴다(기본 루프백).
	// TLS가 켜지면 같은 포트에서 TLS와 평문 HTTP를 모두 받고(원격은 301, 로컬 루프백은 직통) 80은 점유하지 않는다.
	listenAddr := srv.TLSEffectiveAddr(*addr)
	printBanner(listenAddr)
	srv.EnsureTLS(ctx)

	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	tm := srv.TLSManager()
	tlsModeValue := tlsmgr.ModeOff
	if tm != nil {
		tlsModeValue = tm.Settings().Mode
	}
	serveErr := func(err error) {
		if err != nil && err != http.ErrServerClosed {
			log.Fatalf("serve: %v", err)
		}
	}

	startedTLS := false
	if tm != nil && tlsModeValue != tlsmgr.ModeOff {
		if _, err := tm.GetCertificate(nil); err != nil {
			// 인증서를 쓸 수 없으면(예: 가져온 파일이 삭제됨) 패널이 안 열리게 하느니 평문으로 시작한다.
			// 상태 화면에 last_error가 표시되며, 고친 뒤 "재시작"을 누르면 HTTPS로 돌아간다.
			log.Printf("[tls] 인증서를 사용할 수 없어 평문 HTTP로 되돌림: %v", err)
		} else {
			httpSrv.Handler = tlsmgr.RedirectHandler(srv.Handler(), listenAddr, tlsRedirectHosts(tm)...)
			httpSrv.TLSConfig = &tls.Config{
				GetCertificate: tm.GetCertificate,
				MinVersion:     tls.VersionTLS12,
				NextProtos:     []string{"h2", "http/1.1"},
			}
			ln, actualAddr, err := listenTCP(listenAddr, *addr)
			if err != nil {
				log.Fatalf("listen %s: %v", listenAddr, err)
			}
			if actualAddr != listenAddr {
				log.Printf("[tls] 리스닝 %s 실패(점유됨/권한 없음), 시작 파라미터 %s(으)로 폴백", listenAddr, actualAddr)
				listenAddr = actualAddr
				httpSrv.Handler = tlsmgr.RedirectHandler(srv.Handler(), listenAddr, tlsRedirectHosts(tm)...)
			}
			sniff := &tlsmgr.SniffListener{Listener: ln, TLSConfig: httpSrv.TLSConfig}
			if err := http2.ConfigureServer(httpSrv, &http2.Server{}); err != nil {
				log.Printf("[tls] HTTP/2 설정 실패(HTTP/1.1로 계속): %v", err)
			}
			srv.SetTLSRuntime(listenAddr)
			tm.StartRenewLoop(ctx, func() (tlsmgr.Settings, bool) {
				return srv.TLSSettings(), true // 자체 서명 SAN 갱신과 ACME 갱신 모두 이 루프를 탄다
			})
			log.Printf("POJUN %s backend listening on %s (HTTPS+HTTP 동일 포트, data=%s, workers=%d)", version, listenAddr, *dataDir, mgr.Workers())
			go func() { serveErr(httpSrv.Serve(sniff)) }()
			startedTLS = true
		}
	}

	if !startedTLS {
		// TLS를 설정했지만 인증서를 쓸 수 없음: 저장된 포트에서 조용히 평문을 열지 말고
		// 시작 인자의 포트(기본 8787)로 되돌린다. 상태 화면에는 tls_active=false가 표시된다.
		if tm != nil && tlsModeValue != tlsmgr.ModeOff && *addr != "" && *addr != listenAddr {
			log.Printf("[tls] 인증서를 사용할 수 없어 평문으로 시작 파라미터 %s(으)로 폴백(%s에서 평문 서비스를 피함)", *addr, listenAddr)
			listenAddr = *addr
		}
		ln, actualAddr, err := listenTCP(listenAddr, *addr)
		if err != nil {
			log.Fatalf("listen %s: %v", listenAddr, err)
		}
		if actualAddr != listenAddr {
			log.Printf("[tls] 리스닝 %s 실패(점유됨/권한 없음), 시작 파라미터 %s(으)로 폴백", listenAddr, actualAddr)
			listenAddr = actualAddr
		}
		srv.SetPlainRuntime(listenAddr)
		log.Printf("POJUN %s backend listening on %s (HTTP, data=%s, workers=%d)", version, listenAddr, *dataDir, mgr.Workers())
		go func() { serveErr(httpSrv.Serve(ln)) }()
	}

	// Two ways out: a signal (normal stop → exit 0, the start script stops looping)
	// or a staged update / rollback (→ exit 75, the script relaunches us and the
	// bootstrap above installs the new build).
	code := 0
	select {
	case <-ctx.Done():
	case <-server.RestartRequested():
		code = selfupdate.ExitRestart
		shutdown(agent.AbortShutdown)
	}

	log.Println("shutting down...")
	srv.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	return code
}

// tlsRedirectHosts는 301 이동을 허용할 호스트 이름을 모은다: ACME 식별자, 자체 서명의 추가 SAN, 현재
// 인증서의 SAN. 화이트리스트 밖의 외부 Host는 거부해 오픈 리다이렉트를 막는다.
func tlsRedirectHosts(tm *tlsmgr.Manager) []string {
	if tm == nil {
		return nil
	}
	s := tm.Settings()
	out := append([]string(nil), s.ACME.Identifiers...)
	out = append(out, s.SelfSignedSANs...)
	if info := tm.CertInfo(); info != nil {
		out = append(out, info.SANs...)
	}
	return out
}

// listenTCP는 주 주소를 먼저 시도하고, 실패했는데 fallback이 다르면 -addr로 되돌린다.
// 이렇게 하면 설정 화면에서 점유된 포트를 저장해도 패널 전체가 시스템 시작에 막히지 않는다.
func listenTCP(primary, fallback string) (net.Listener, string, error) {
	ln, err := net.Listen("tcp", primary)
	if err == nil {
		return ln, primary, nil
	}
	if fallback != "" && fallback != primary {
		if ln2, err2 := net.Listen("tcp", fallback); err2 == nil {
			return ln2, fallback, nil
		}
	}
	return nil, primary, err
}

// shutdownContext deliberately does not derive from signalCtx. If it did, the
// parent's plain context.Canceled could win the race before AbortShutdown was
// attached to the child, losing the diagnostic cause in every running Agent.
func shutdownContext(signalCtx context.Context) (context.Context, context.CancelCauseFunc) {
	ctx, shutdown := context.WithCancelCause(context.Background())
	go func() {
		select {
		case <-signalCtx.Done():
			shutdown(agent.AbortShutdown)
		case <-ctx.Done():
		}
	}()
	return ctx, shutdown
}
