package server

import (
	"os"
	"path/filepath"
	"testing"
)

// 플랫폼 키 파일은 작업 공간 파일 관리자로 삭제할 수 없다(내부 477af504의 이식 가능 부분 이식):
// jwt.key는 로그인 token을 자체 서명할 수 있고, vault.key는 자격 증명 볼트 마스터 키이며, data/tls 아래의
// key.pem/ca.key는 사이트 인증서를 사칭할 수 있다. DELETE는 반드시 키 기준으로 차단해야 한다.
func TestWorkspaceSecretDeleteBlocked(t *testing.T) {
	s := &Server{}
	s.m = &Manager{dir: t.TempDir()}

	// 키 파일과 tls 디렉터리를 미리 배치한다(wsSecret은 존재하지 않는 경로에 대해 404 기준으로 상위 계층에 넘기므로,
	// 여기서는 실제 파일을 생성해 delete와 같은 판정을 태운다).
	for _, rel := range []string{"jwt.key", "vault.key", "tls/key.pem", "tls/ca.key"} {
		abs := filepath.Join(s.m.dir, rel)
		if err := mkdirAndWrite(abs); err != nil {
			t.Fatal(err)
		}
	}
	secrets := []string{"jwt.key", "vault.key", "tls", "tls/key.pem", "tls/ca.key"}
	for _, rel := range secrets {
		abs, ok := s.wsResolve(rel)
		if !ok {
			t.Fatalf("resolve failed for %q", rel)
		}
		if !s.wsSecret(abs) {
			t.Errorf("%q must be treated as a platform secret", rel)
		}
	}
	// 일반 파일은 영향을 받지 않는다.
	normal := filepath.Join(s.m.dir, "uploads", "notes.md")
	if err := mkdirAndWrite(normal); err != nil {
		t.Fatal(err)
	}
	abs, _ := s.wsResolve("uploads/notes.md")
	if s.wsSecret(abs) {
		t.Error("uploads/notes.md must NOT be treated as a secret")
	}
	// 같은 이름이지만 다른 디렉터리는 오탐하지 않는다(사용자 본인의 notes가 vault.key일 때 이름으로 차단하는 것은 의도된 기준이며,
	// 여기서는 하위 디렉터리 안의 일반 파일명이 tls 디렉터리 영향을 받지 않음을 검증한다).
	sub := filepath.Join(s.m.dir, "uploads", "key.pem")
	if err := mkdirAndWrite(sub); err != nil {
		t.Fatal(err)
	}
	abs2, _ := s.wsResolve("uploads/key.pem")
	if s.wsSecret(abs2) {
		t.Error("uploads/key.pem is user data, not a platform secret")
	}
}

func mkdirAndWrite(path string) error {
	// 테스트 보조 함수 단순화: 디렉터리 생성 + 플레이스홀더 내용 기록.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte("test"), 0o600)
}
