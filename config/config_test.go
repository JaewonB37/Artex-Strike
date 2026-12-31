package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPostgresDSNNoConfigFallback(엔지니어링 검토 PJ-001 회귀 핀): TestPostgresDSN은
// ARTEX_TEST_PG_DSN / ARTEX_PG_DSN만 인정하고 config.json으로 절대 폴백 안 함 — 아니면 테스트가
// 런타임 업무 DB에 조용히 연결.
func TestPostgresDSNNoConfigFallback(t *testing.T) {
	t.Setenv("ARTEX_TEST_PG_DSN", "postgres://t/x")
	if got, src, err := TestPostgresDSN(); err != nil || got != "postgres://t/x" || src != "환경 변수 ARTEX_TEST_PG_DSN" {
		t.Fatalf("ARTEX_TEST_PG_DSN 应最高优先：got=%q src=%q err=%v", got, src, err)
	}
	// 두 env를 모두 비우면 반드시 오류 — CWD에 해석 가능한 config.json이 있어도.
	t.Setenv("ARTEX_TEST_PG_DSN", "")
	t.Setenv("ARTEX_PG_DSN", "")
	if _, src, err := TestPostgresDSN(); err == nil {
		t.Fatalf("无 env 时必须报错，却返回了来源 %q（测试回退到了非环境变量来源）", src)
	}
	// 런타임 사슬의 보초(TestMain이 두 env 모두 없을 때 세움): PostgresDSN은 config.json을
	// 거부해야 하며 NewManager 계열 테스트도 조용히 업무 DB에 연결하지 않고 명시 오류.
	t.Setenv("ARTEX_TEST_NO_CONFIG_DSN", "1")
	if _, _, err := PostgresDSN(); err == nil || !strings.Contains(err.Error(), "PJ-001") {
		t.Fatalf("哨兵应拒绝 config.json 回退：err=%v", err)
	}
}

func TestPostgresDSNPrecedence(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	os.WriteFile(cfgPath, []byte(`{"database":{"host":"10.1.2.3","port":6000,"user":"u","password":"p","dbname":"d","sslmode":"require"}}`), 0o644)
	t.Setenv("ARTEX_CONFIG", cfgPath)

	// no env DSN → built from config file fields
	t.Setenv("ARTEX_PG_DSN", "")
	got, _, err := PostgresDSN()
	want := "postgres://u:p@10.1.2.3:6000/d?sslmode=require"
	if err != nil || got != want {
		t.Fatalf("from file: got %q err %v want %q", got, err, want)
	}

	// env wins over config file
	t.Setenv("ARTEX_PG_DSN", "postgres://envwins/x")
	if got, _, err := PostgresDSN(); err != nil || got != "postgres://envwins/x" {
		t.Fatalf("env should win, got %q err %v", got, err)
	}

	// no env, no file → error (no built-in default)
	t.Setenv("ARTEX_PG_DSN", "")
	t.Setenv("ARTEX_CONFIG", filepath.Join(dir, "nope.json"))
	if got, _, err := PostgresDSN(); err == nil {
		t.Fatalf("missing config should error, got %q", got)
	}

	// full dsn in config file is used verbatim
	os.WriteFile(cfgPath, []byte(`{"database":{"dsn":"postgres://full/dsn"}}`), 0o644)
	t.Setenv("ARTEX_CONFIG", cfgPath)
	if got, _, err := PostgresDSN(); err != nil || got != "postgres://full/dsn" {
		t.Fatalf("file dsn verbatim, got %q err %v", got, err)
	}
}
