package server

import (
	"database/sql"
	"os"
	"testing"

	"github.com/JaewonB37/Artex-Strike/db"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestMain acquires a PostgreSQL advisory lock (7337741002) for the entire
// server test suite so cross-package DELETE cleanup races with db/agent
// packages are avoided when running `go test ./...`.
func TestMain(m *testing.M) {
	// 엔지니어링 리뷰 PJ-001: 테스트 프로세스 내에서 ARTEX_TEST_PG_DSN을 ARTEX_PG_DSN으로 승격하여
	// NewManager 등 런타임 DSN() 체인을 타는 테스트 경로도 테스트 DB를 가리키게 한다.
	if test := os.Getenv("ARTEX_TEST_PG_DSN"); test != "" {
		_ = os.Setenv("ARTEX_PG_DSN", test)
	} else if os.Getenv("ARTEX_PG_DSN") == "" {
		// 두 env 모두 설정되지 않은 경우: 차단 센티널을 설정해 테스트가 config.json을 통해 업무 DB에 조용히 연결되는 것을 금지하고,
		// DB 의존 테스트가 각자 정해진 시맨틱으로 명시적 오류를 내게 한다(오류 문구는 ARTEX_TEST_PG_DSN을 안내).
		_ = os.Setenv("ARTEX_TEST_NO_CONFIG_DSN", "1")
	}
	// 테스트 프로세스는 취약점 인텔리전스 동기화 / nuclei 템플릿 트리를 시작하지 않는다. 그렇지 않으면 모든 NewManager가
	// 임시 디렉터리에 1.4만 개 파일의 템플릿 트리를 복제하여 정리하지 못한 채 GB 단위 쓰레기가 쌓인다.
	vulnSyncDisabled = true
	// 테스트 프로세스는 비전 능력을 자동 프로빙하지 않는다. 설정 저장 시 원래 백그라운드에서 실제 이미지 요청을 보내지만 테스트에서는 느리고
	// 외부 네트워크에 의존한다. 프로빙 시맨틱이 필요한 테스트는 순수 함수(visionProbeNeeded 등)를 직접 호출한다.
	_ = os.Setenv("ARTEX_VISION_AUTOPROBE", "0")
	dsn, _, err := db.TestDSN()
	if err != nil {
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
	// defer + os.Exit(m.Run())을 함께 쓰면 defer는 영원히 실행되지 않는다(엔지니어링 리뷰 PJ-004):
	// 프로세스 종료 시 PostgreSQL이 세션 락을 회수하는 데 의존하지 않고 명시적으로 잠금을 해제하고 연결을 닫는다.
	_, _ = conn.Exec(`SELECT pg_advisory_unlock(7337741002)`)
	_ = conn.Close()
	os.Exit(code)
}
