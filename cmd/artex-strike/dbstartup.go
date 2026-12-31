package main

import (
	"errors"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/JaewonB37/Artex-Strike/server"
)

// 시작 단계의 데이터베이스 대기(issue #97).
//
// 부팅할 때 PostgreSQL이 artex-strike보다 늦게 준비될 수 있다(Ubuntu의 postgresql.service는 자리표시
// 유닛일 뿐이고 실제로 시작되는 것은 postgresql@16-main.service다). 옛 로직은 artex-strike이 즉시 종료하고
// start.sh가 연속 5번 뒤에 포기해, systemd가 약 96s에 유닛을 failed로 두고 다시 복구하지 않았다.
// 여기서는 데이터베이스를 실제로 열기 전에 「연결 계열 일시 오류」를 백오프로 재시도한다(기본 6분). 프로세스가
// 살아 있는 동안 start.sh/systemd는 이를 충돌 재시작으로 여기지 않고, 데이터베이스가 복구되면 바로 시작을 이어 간다.
//
// 인증 실패, 설정 오류 같은 영구 오류는 즉시 반환해 잘못된 설정으로 6분을 헛되이 기다리지 않는다.
const defaultDBStartupWait = 6 * time.Minute

func dbStartupWait() time.Duration {
	raw := strings.TrimSpace(os.Getenv("ARTEX_DB_WAIT_SECONDS"))
	if raw == "" {
		return defaultDBStartupWait
	}
	secs, err := strconv.Atoi(raw)
	if err != nil || secs <= 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}

// isTransientDBStartupError는 시작 단계의 NewManager 오류를 기다려 재시도할 가치가 있는지 판단한다.
// 네트워크/연결 단계의 장애만 인정한다(PostgreSQL 시작 중, 연결 풀 핸드셰이크 EOF 포함). SQL 문법,
// 권한, 인증, schema 마이그레이션 같은 결정적 오류는 바로 실패한다.
func isTransientDBStartupError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ETIMEDOUT) || errors.Is(err, syscall.ENETUNREACH) ||
		errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.EPIPE) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	low := strings.ToLower(err.Error())
	for _, permanent := range []string{
		"password authentication failed",
		"role \"",
		"database \"",
		"permission denied",
		"authentication failed",
		"no pg_hba.conf entry",
		"invalid dsn",
		"parse dsn",
	} {
		if strings.Contains(low, permanent) {
			return false
		}
	}
	for _, s := range []string{
		"connection refused",
		"connection reset",
		"broken pipe",
		"i/o timeout",
		"connect:",
		"dial tcp",
		"no such host",
		"server closed the connection",
		"unexpected eof",
		"eof",
		"the database system is starting up",
		"the database system is shutting down",
		"starting up",
		"not yet accepting connections",
		"timeout expired",
		"deadline exceeded",
		"connection timed out",
		"network is unreachable",
		"no route to host",
	} {
		if strings.Contains(low, s) {
			return true
		}
	}
	return false
}

// retryOpenManager는 timeout 안에서 일시적 데이터베이스 오류에 대해 Manager 열기를 재시도한다.
// open/sleep/now는 단위 테스트용으로 주입할 수 있고, 운영에서는 server.NewManager와 실제 시계를 넘긴다.
func retryOpenManager(
	timeout time.Duration,
	open func() (*server.Manager, error),
	sleep func(time.Duration),
	now func() time.Time,
) (*server.Manager, error) {
	if timeout <= 0 {
		return open()
	}
	start := now()
	deadline := start.Add(timeout)
	delay := 2 * time.Second
	attempt := 0
	lastLog := start.Add(-time.Hour)
	for {
		mgr, err := open()
		if err == nil {
			if attempt > 0 {
				log.Printf("[db-startup] PostgreSQL 복구 완료, 데이터베이스 초기화 성공(대기 %s, %d번째 재시도)", now().Sub(start).Round(time.Second), attempt)
			}
			return mgr, nil
		}
		if !isTransientDBStartupError(err) {
			return nil, err
		}
		attempt++
		if !now().Before(deadline) {
			return nil, err
		}
		if now().Sub(lastLog) >= 30*time.Second || attempt == 1 {
			log.Printf("[db-startup] PostgreSQL 일시 사용 불가(%d번째 시도, 최대 %s까지 대기; ARTEX_DB_WAIT_SECONDS로 조정 가능): %v", attempt, timeout.Round(time.Second), err)
			lastLog = now()
		}
		remaining := deadline.Sub(now())
		wait := delay
		if wait > remaining {
			wait = remaining
		}
		if wait > 0 {
			sleep(wait)
		}
		if delay < 5*time.Second {
			delay += time.Second
		}
	}
}

func openManagerWithStartupWait(dataDir, proxyAddr string) (*server.Manager, error) {
	timeout := dbStartupWait()
	if timeout <= 0 {
		return server.NewManager(dataDir, proxyAddr)
	}
	return retryOpenManager(timeout,
		func() (*server.Manager, error) { return server.NewManager(dataDir, proxyAddr) },
		time.Sleep, time.Now)
}
