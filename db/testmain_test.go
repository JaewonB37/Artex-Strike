package db

import (
	"database/sql"
	"os"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestMain acquires a PostgreSQL advisory lock (7337741002) for the entire
// db test suite. Packages agent and server hold the same lock, so parallel
// `go test ./...` runs serialize across packages on the shared dev DB and
// avoid cross-package cleanup races (e.g. DELETE FROM assets WHERE id > X
// from one package deleting assets created by another).
func TestMain(m *testing.M) {
	// 엔지니어링 검토 PJ-001: 테스트 프로세스에서 ARTEX_TEST_PG_DSN을 ARTEX_PG_DSN으로 올려
	// NewManager 등 런타임 DSN() 사슬을 타는 테스트 경로도 테스트 DB를 가리키게.
	if test := os.Getenv("ARTEX_TEST_PG_DSN"); test != "" {
		_ = os.Setenv("ARTEX_PG_DSN", test)
	} else if os.Getenv("ARTEX_PG_DSN") == "" {
		// 두 env 모두 없음: 차단 보초를 세워 테스트가 config.json으로 업무 DB에 조용히 연결하는 것을 금지,
		// DB 의존 테스트가 각자 정한 의미대로 명시적으로 오류를 내게(오류 문구는 ARTEX_TEST_PG_DSN을 안내).
		_ = os.Setenv("ARTEX_TEST_NO_CONFIG_DSN", "1")
	}
	dsn, _, err := TestDSN()
	if err != nil {
		// No DB configured — tests that need PG will skip themselves.
		os.Exit(m.Run())
	}
	conn, err := sql.Open("pgx", dsn)
	if err != nil || conn.Ping() != nil {
		os.Exit(m.Run())
	}
	if _, err := conn.Exec(`SELECT pg_advisory_lock(7337741002)`); err != nil {
		_ = conn.Close()
		os.Exit(m.Run())
	}
	code := m.Run()
	// defer + os.Exit(m.Run())을 함께 쓰면 defer가 영영 실행 안 됨(엔지니어링 검토 PJ-004):
	// 명시적으로 잠금을 풀고 연결을 닫으며 프로세스 종료로 PostgreSQL이 세션 잠금을 회수하길 의존하지 않음.
	_, _ = conn.Exec(`SELECT pg_advisory_unlock(7337741002)`)
	_ = conn.Close()
	os.Exit(code)
}
