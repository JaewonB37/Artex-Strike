package db

import (
	"strings"
	"testing"
	"time"
)

// OAST 테이블 구조는 두 곳에 정의: schema.sql(시작 때 embed schema로 적용)과
// db/oast.go의 oastSchema 상수(port_oast.Open 때 EnsureOASTTables 실행).
// 이 테스트가 둘의 동기화를 잠금 — 한 곳만 바꾸면 어긋나 옛 DB 업그레이드 때 테이블 형태가 불일치.
func TestOASTSchemaMatchesEmbeddedSchema(t *testing.T) {
	want := []string{
		"CREATE TABLE IF NOT EXISTS oast_tokens",
		"CREATE TABLE IF NOT EXISTS oast_interactions",
		"idx_oast_tokens_task",
		"idx_oast_interactions_token",
		"idx_oast_interactions_task",
	}
	for _, stmt := range want {
		if !strings.Contains(oastSchema, stmt) {
			t.Fatalf("oastSchema 缺少 %q", stmt)
		}
		if !strings.Contains(schemaSQL, stmt) {
			t.Fatalf("schema.sql 缺少 %q——与 db/oast.go 的 oastSchema 漂移", stmt)
		}
	}
}

// oast 구간은 멱등 DDL이어야 함: CREATE [TABLE|INDEX] IF NOT EXISTS만 허용.
func TestOASTSchemaIsIdempotentDDL(t *testing.T) {
	for _, line := range strings.Split(oastSchema, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "--") {
			continue
		}
		if !strings.HasPrefix(line, "CREATE TABLE IF NOT EXISTS") &&
			!strings.HasPrefix(line, "CREATE INDEX IF NOT EXISTS") &&
			!strings.HasPrefix(line, "(") && !strings.HasPrefix(line, ")") &&
			!strings.HasSuffix(line, ";") {
			// 열 정의 줄과 세미콜론 끝 줄 허용. 나머지는 멱등 CREATE여야 함.
			if !strings.Contains(line, "PRIMARY KEY") &&
				!strings.Contains(line, "BIGSERIAL") &&
				!strings.Contains(line, "TEXT") && !strings.Contains(line, "BIGINT") &&
				!strings.Contains(line, "TIMESTAMPTZ") && !strings.Contains(line, "DEFAULT") {
				t.Fatalf("非幂等 DDL 行: %q", line)
			}
		}
	}
	// ALTER/DROP/INSERT 불허(oast 테이블은 최초에만 만들고 영원히 마이그레이션 안 함).
	for _, banned := range []string{"ALTER TABLE", "DROP", "INSERT", "UPDATE", "DELETE"} {
		if strings.Contains(oastSchema, banned) {
			t.Fatalf("oastSchema 不应包含 %q", banned)
		}
	}
}

// oastDB는 테스트 DB를 열고 OAST 테이블 존재를 보장(PG 설정 없으면 skip, 다른 db 테스트와 같은 전략).
// OpenReadOnly + EnsureOASTTables 사용: OAST 테이블은 스스로 생성(멱등)해 전량 schema/seed를 안 일으킴.
func oastDB(t *testing.T) *DB {
	t.Helper()
	d, err := OpenReadOnly(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { d.Close() })
	if err := d.EnsureOASTTables(); err != nil {
		t.Fatalf("ensure OAST tables: %v", err)
	}
	return d
}

func cleanupOASTToken(t *testing.T, d *DB, token string) {
	t.Helper()
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM oast_interactions WHERE token=$1`, token)
		_, _ = d.Exec(`DELETE FROM oast_tokens WHERE token=$1`, token)
	})
}

// TestOASTTokenLifecycle: token 발급 유일성, 조회, 만료 필드 저장.
func TestOASTTokenLifecycle(t *testing.T) {
	d := oastDB(t)
	token := "abc2def3ghi4" // 12자 base32 형태(저장 계층은 형식 검증 안 함, port_oast가 검증)
	cleanupOASTToken(t, d, token)
	expires := time.Now().Add(time.Hour).Truncate(time.Microsecond)
	if err := d.InsertOASTToken(token, 123, "label", expires); err != nil {
		t.Fatal(err)
	}
	// 기본 키 충돌: 같은 token 중복 발급은 덮지 말고 실패해야 함.
	if err := d.InsertOASTToken(token, 456, "duplicate", expires); err == nil {
		t.Fatal("duplicate token insert should fail")
	}
	got, ok, err := d.LookupOASTToken(token)
	if err != nil || !ok {
		t.Fatalf("lookup: ok=%v err=%v", ok, err)
	}
	if got.Token != token || got.TaskID != 123 || got.Label != "label" || !got.ExpiresAt.Equal(expires) {
		t.Fatalf("unexpected row: %+v", got)
	}
	if _, ok, err := d.LookupOASTToken("missingtoken"); err != nil || ok {
		t.Fatalf("missing token: ok=%v err=%v", ok, err)
	}
}

// TestOASTInteractionAppendAndPage: 콜백 추가, afterID 페이지, finding 연동.
func TestOASTInteractionAppendAndPage(t *testing.T) {
	d := oastDB(t)
	token := "zyx2wvu3tsr4"
	cleanupOASTToken(t, d, token)
	if err := d.InsertOASTToken(token, 9, "", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for i, method := range []string{"GET", "POST", "GET"} {
		id, err := d.InsertOASTInteraction(OASTInteraction{
			Token: token, TaskID: 9, Proto: "http", Method: method,
			Host: "oast.test", Path: "/t/" + token, Peer: "203.0.113.10",
			UserAgent: "probe", Body: "b",
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		_ = i
	}
	first, err := d.ListOASTInteractions(token, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 2 || first[0].ID != ids[0] || first[1].ID != ids[1] {
		t.Fatalf("first page: %+v", first)
	}
	rest, err := d.ListOASTInteractions(token, ids[1], 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 1 || rest[0].ID != ids[2] {
		t.Fatalf("second page: %+v", rest)
	}
	if rest[0].Received.IsZero() || rest[0].Method != "GET" || rest[0].Peer != "203.0.113.10" {
		t.Fatalf("unexpected interaction: %+v", rest[0])
	}

	// finding 연동: 초안 id 연결 → OASTFirstFindingID에 보임.
	if got, err := d.OASTFirstFindingID(token); err != nil || got != 0 {
		t.Fatalf("no finding yet: got=%d err=%v", got, err)
	}
	if err := d.MarkOASTInteractionFinding(ids[0], 777); err != nil {
		t.Fatal(err)
	}
	got, err := d.OASTFirstFindingID(token)
	if err != nil || got != 777 {
		t.Fatalf("first finding id=%d err=%v", got, err)
	}
	linked, err := d.ListOASTInteractions(token, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(linked) != 3 || linked[0].FindingID != 777 || linked[1].FindingID != 0 {
		t.Fatalf("finding link not persisted: %+v", linked)
	}
}
