package db

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestNormalizeTaskAuth는 검증과 기본값을 고정: 활성 설정만 검증. URL은
// http/https여야 함. 메서드/요청 body 형식/필드 이름에 안전 기본. 사용자 비밀번호 필수.
func TestNormalizeTaskAuth(t *testing.T) {
	ok := &TaskAuthConfig{Enabled: true, LoginURL: "https://t.example.com/login", Username: "u", Password: "p"}
	if err := ok.Normalize(); err != nil {
		t.Fatal(err)
	}
	if ok.Method != "POST" || ok.ContentType != "json" || ok.UsernameField != "username" || ok.PasswordField != "password" {
		t.Fatalf("defaults missing: %+v", ok)
	}
	if !ok.HasPassword {
		t.Fatal("HasPassword must be derived")
	}

	bad := []*TaskAuthConfig{
		{Enabled: true, LoginURL: "ftp://t/login", Username: "u", Password: "p"},
		{Enabled: true, LoginURL: "https://t/login", Method: "PUT", Username: "u", Password: "p"},
		{Enabled: true, LoginURL: "https://t/login", ContentType: "xml", Username: "u", Password: "p"},
		{Enabled: true, LoginURL: "https://t/login", Username: "u"},
		{Enabled: true, LoginURL: "https://t/login", Password: "p"},
	}
	for _, b := range bad {
		if err := b.Normalize(); err == nil {
			t.Fatalf("expected error for %+v", b)
		}
	}
	// 끈 설정은 검증 안 함(초안 저장 가능).
	if err := (&TaskAuthConfig{Enabled: false, LoginURL: "not-a-url"}).Normalize(); err != nil {
		t.Fatal("disabled config must not be validated")
	}
}

// TestTaskAuthSecretsNotSerialized는 보안 경계: 어떤 JSON 직렬화(API 응답)에도
// password / totp_secret이 나오면 안 됨. DB 입출력은 DBValue를 거쳐야 비밀 포함.
func TestTaskAuthSecretsNotSerialized(t *testing.T) {
	a := &TaskAuthConfig{
		Enabled: true, LoginURL: "https://t/login", Username: "alice", Password: "s3cret",
		TOTPSecret: "GEZDGNBV", HasPassword: true, HasTOTP: true,
	}
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "s3cret") || strings.Contains(string(raw), "GEZDGNBV") {
		t.Fatalf("API JSON leaked secrets: %s", raw)
	}

	dbRaw, err := a.DBValue()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dbRaw), "s3cret") || !strings.Contains(string(dbRaw), "GEZDGNBV") {
		t.Fatalf("DBValue must persist secrets: %s", dbRaw)
	}
	back := ParseTaskAuth(dbRaw)
	if back == nil || back.Password != "s3cret" || back.TOTPSecret != "GEZDGNBV" || !back.HasPassword || !back.HasTOTP {
		t.Fatalf("roundtrip failed: %+v", back)
	}
	if ParseTaskAuth([]byte("null")) != nil || ParseTaskAuth(nil) != nil {
		t.Fatal("empty config must parse to nil")
	}
}

// TestTaskAuthPromptBlock worker는 로그인에 평문 비밀번호가 필요하지만 블록에 명확한 규율:
// 보고서에 비밀번호/TOTP를 쓰면 안 됨.
func TestTaskAuthPromptBlock(t *testing.T) {
	a := &TaskAuthConfig{Enabled: true, LoginURL: "https://t/login", Method: "POST", ContentType: "json",
		UsernameField: "user", PasswordField: "pass", Username: "alice", Password: "s3cret",
		SuccessStatus: 200, SuccessContains: "token"}
	a.HasPassword = true
	block := a.PromptBlock()
	for _, want := range []string{"https://t/login", "alice", "s3cret", "token", "보고서에 비밀번호나 TOTP 키를 쓰지 마세요"} {
		if !strings.Contains(block, want) {
			t.Fatalf("prompt block missing %q:\n%s", want, block)
		}
	}
	if (&TaskAuthConfig{}).PromptBlock() != "" {
		t.Fatal("disabled config must render empty block")
	}
}
