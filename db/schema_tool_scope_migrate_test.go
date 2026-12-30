package db

import "testing"

// tool_scope는 create 뒤에 추가한 새 열이라 배포된 DB는 schema.sql 끝의 멱등
// ALTER로만 보충 가능. 여기서는 테이블을 열 없는 형태로 되돌리고 진짜 schema를 돌려 열 보충과 반복 실행을 검증.
// 전 과정을 트랜잭션 안에서(PG는 트랜잭션 DDL 지원) 하고 테스트 끝에 롤백해 흔적이 안 남음.
func TestSchemaMigrateAddsInterceptToolScope(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	tx, err := d.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback() //nolint:errcheck // 테스트는 절대 커밋 안 함

	// 열 추가 전 형태로 되돌림.
	if _, err := tx.Exec(`ALTER TABLE intercept_rules DROP COLUMN IF EXISTS tool_scope`); err != nil {
		t.Fatalf("simulate pre-upgrade table: %v", err)
	}

	// 진짜 schema 실행(운영은 시작마다 전체를 실행).
	if _, err := tx.Exec(schemaSQL); err != nil {
		t.Fatalf("schema: %v", err)
	}

	var (
		n          int
		isNullable string
		def        string
	)
	if err := tx.QueryRow(`
SELECT count(*), COALESCE(MAX(is_nullable),''), COALESCE(MAX(column_default),'')
  FROM information_schema.columns
 WHERE table_name='intercept_rules' AND column_name='tool_scope'`).Scan(&n, &isNullable, &def); err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if n != 1 {
		t.Fatal("tool_scope 列未补上")
	}
	if isNullable != "NO" {
		t.Fatalf("tool_scope 应为 NOT NULL，实际 is_nullable=%s", isNullable)
	}
	if def != "'[]'::jsonb" {
		t.Fatalf("tool_scope 默认值应为 '[]'::jsonb，实际 %q", def)
	}

	// 한 번 더: 멱등(운영은 시작마다 schema 전체를 반복 실행).
	if _, err := tx.Exec(schemaSQL); err != nil {
		t.Fatalf("schema 第二次执行应幂等: %v", err)
	}
}
