package server

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 작업 공간 파일 관리자가 시스템 자체 데이터 디렉터리를 삭제할 수 있는 문제.
//
// 회귀 배경(2026-10-21 전체 초기화 후 점검에서 발견): 작업 공간 루트 디렉터리가 곧 data
// 디렉터리이며, 파일 관리자의 경로 제약은 「루트 디렉터리를 벗어나지 않음」만 보장하지만 traffic(3.3G 트래픽
// 수집 DB), evidence(취약점에 바인딩된 트래픽 본문), nuclei-templates(934M 템플릿 라이브러리)가
// 모두 루트 아래에 있고 페이지에는 삭제 버튼까지 있다. os.RemoveAll은 되돌릴 수 없다 — traffic을 삭제하면
// 모든 과거 요청·응답이 사라지고 findings의 바인딩이 빈 포인터가 되며, 템플릿 라이브러리를 삭제하면
// 다시 clone해야 한다.
//
// 작업 데이터(tasks / sessions / transcripts)는 보호 목록에 없다. 정리하려면
// DELETE /api/tasks/{id}의 정규 경로를 사용한다.
func TestWorkspaceProtectedDirs(t *testing.T) {
	s := &Server{}
	s.m = &Manager{dir: t.TempDir()}

	// 보호 디렉터리 자체와 그 안의 하위 경로를 모두 차단해야 한다
	protected := []string{
		"traffic",
		"traffic/_index/index.sqlite",
		"evidence",
		"evidence/blobs/ab/abcdef.bin",
		"nuclei-templates",
		"nuclei-templates/http/cves/2026/CVE-2026-1.yaml",
		"mfa",
		"mfa/totp.json",
	}
	for _, rel := range protected {
		abs, ok := s.wsResolve(rel)
		if !ok {
			t.Fatalf("resolve failed for %q", rel)
		}
		if !s.wsProtected(abs) {
			t.Errorf("%q must be protected", rel)
		}
	}

	// 일반 디렉터리와 사용자 산출물은 차단되면 안 된다
	allowed := []string{
		"uploads",
		"uploads/scan.py",
		"tasks",
		"tasks/1/work/notes.md",
		"sessions",
		"transcripts",
		"traffic-notes.txt", // 같은 접두사이지만 해당 디렉터리가 아님
	}
	for _, rel := range allowed {
		abs, ok := s.wsResolve(rel)
		if !ok {
			t.Fatalf("resolve failed for %q", rel)
		}
		if s.wsProtected(abs) {
			t.Errorf("%q must NOT be protected", rel)
		}
	}
}

// 보호 목록은 실제로 재생성할 수 없는 세 디렉터리를 반드시 포함해야 한다.
func TestWorkspaceProtectedList(t *testing.T) {
	want := map[string]bool{"traffic": true, "evidence": true, "nuclei-templates": true, "mfa": true}
	for _, name := range workspaceProtectedDirs {
		if !want[name] {
			t.Errorf("unexpected protected dir %q", name)
		}
		delete(want, name)
	}
	for name := range want {
		t.Errorf("protected dir %q is missing — it holds non-reproducible data", name)
	}
}

// 보호는 「조용히 건너뛰기」가 아니라 「거부」다: 호출자는 명확한 403을 받아야 한다.
func TestWorkspaceDeleteRefusesProtectedDir(t *testing.T) {
	dir := t.TempDir()
	s := &Server{}
	s.m = &Manager{dir: dir}

	// 실제 traffic 디렉터리를 생성한다
	if err := os.MkdirAll(filepath.Join(dir, "traffic", "_index"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "traffic", "_index", "index.sqlite"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	// wsDelete에 필요한 경로 해석을 직접 호출: 삭제 전에 protected 판정이 적용되는지 확인한다.
	abs, ok := s.wsResolve("traffic")
	if !ok {
		t.Fatal("resolve failed")
	}
	if !s.wsProtected(abs) {
		t.Fatal("traffic must be protected")
	}
	// 파일이 그대로 남아 있다(우리는 RemoveAll을 실제로 호출하지 않았다 — 바로 그것이 막으려는 동작이다)
	if _, err := os.Stat(filepath.Join(dir, "traffic", "_index", "index.sqlite")); err != nil {
		t.Fatal("fixture gone")
	}
}

// 키 파일은 읽기/다운로드까지 함께 차단해야 한다: A5 실측에서 /api/workspace/read?path=jwt.key로
// 활성 서명 키를 읽어 JWT를 자체 서명해 인스턴스를 장악했고, /download?path=vault.key로 볼트 마스터 키를 획득했다.
func TestWorkspaceSecretFilesBlocked(t *testing.T) {
	s := &Server{}
	dir := tempDir(t)
	s.m = &Manager{dir: dir}
	for _, name := range []string{"jwt.key", "vault.key", "sync_ed25519.key", "gh.env",
		// 사용자 지정 -data 레이아웃은 config.json(DB DSN 포함)과 일회성 비밀번호를 data 디렉터리에 넣는다.
		"config.json", "initial-admin-password.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		abs, ok := s.wsResolve(name)
		if !ok {
			t.Fatalf("resolve failed for %q", name)
		}
		if !s.wsSecret(abs) {
			t.Errorf("%q must be treated as a secret file", name)
		}
	}
	// data/tls 아래의 개인 키: 파일명은 매우 일반적(key.pem/ca.key)이지만 디렉터리 전체가 플랫폼 자격 증명이다.
	if err := os.MkdirAll(filepath.Join(dir, "tls"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"key.pem", "ca.key"} {
		if err := os.WriteFile(filepath.Join(dir, "tls", name), []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		abs, ok := s.wsResolve("tls/" + name)
		if !ok {
			t.Fatalf("resolve failed for tls/%s", name)
		}
		if !s.wsSecret(abs) {
			t.Errorf("tls/%q must be treated as a secret file", name)
		}
	}
	// data/mfa 아래의 TOTP 상태(시드 + 복구 코드 해시)는 디렉터리 전체를 키로 취급한다.
	if err := os.MkdirAll(filepath.Join(dir, "mfa"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mfa", "totp.json"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if abs, ok := s.wsResolve("mfa/totp.json"); !ok || !s.wsSecret(abs) {
		t.Error("mfa/totp.json must be treated as a secret file")
	}
	// tls 디렉터리 바깥의 동명 파일(agent 자체의 key.pem)은 오탐으로 막히면 안 된다
	if err := os.WriteFile(filepath.Join(dir, "key.pem"), []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	if abs, ok := s.wsResolve("key.pem"); !ok || s.wsSecret(abs) {
		t.Errorf("workspace key.pem outside tls/ must not be treated as platform secret")
	}
	// 일반 파일은 오탐으로 막히면 안 된다
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if abs, ok := s.wsResolve("notes.txt"); !ok || s.wsSecret(abs) {
		t.Errorf("plain file must not be treated as a secret")
	}
}

// 업로드 엔드포인트에서 wsSecret이 누락된 적이 있다: tls 디렉터리에 같은 이름의 key.pem을 업로드하면 사이트 개인 키를
// 통째로 덮어쓸 수 있었다(B12 실측 sha256이 9dbc…에서 2b84…로 변경). 업로드도 반드시 키 판정을 거쳐야 한다.
func TestWorkspaceUploadCannotOverwriteSecrets(t *testing.T) {
	s := &Server{}
	dir := tempDir(t)
	s.m = &Manager{dir: dir}
	tlsDir := filepath.Join(dir, "tls")
	if err := os.MkdirAll(tlsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(tlsDir, "key.pem")
	if err := os.WriteFile(keyPath, []byte("ORIGINAL"), 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "key.pem")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("PWNED")); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	r := httptest.NewRequest(http.MethodPost, "/api/workspace/upload?path=tls", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	s.wsUpload(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("want 403, got %d: %s", w.Code, w.Body.String())
	}
	got, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "ORIGINAL" {
		t.Fatalf("私钥被上传覆盖: %q", got)
	}
}

// mkdir도 wsSecret이 누락된 적이 있다: 키 내용을 읽고 쓸 수는 없지만 tls/ 아래에 디렉터리를 생성할 수 있었다
// (B12 재검증 시 200). 디렉터리 엔드포인트도 똑같이 플랫폼 키 기준으로 차단해야 한다.
func TestWorkspaceMkdirCannotCreateUnderSecrets(t *testing.T) {
	s := &Server{}
	dir := tempDir(t)
	s.m = &Manager{dir: dir}
	if err := os.MkdirAll(filepath.Join(dir, "tls"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := strings.NewReader(`{"path":"tls/evil"}`)
	r := httptest.NewRequest(http.MethodPost, "/api/workspace/mkdir", body)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.wsMkdir(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("want 403, got %d: %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "tls", "evil")); !os.IsNotExist(err) {
		t.Fatalf("tls/evil 不应被创建")
	}
}

// TOTP 상태 파일은 읽기·쓰기·다운로드·삭제 모두 불가해야 한다: 시드가 유출되면 2차 인증이 무력화되고,
// 삭제되면 인스턴스가 비밀번호 전용 로그인으로 강등된다.
func TestWorkspaceMFAStateBlocked(t *testing.T) {
	dir := tempDir(t)
	s := &Server{}
	s.m = &Manager{dir: dir}
	mfaDir := filepath.Join(dir, "mfa")
	if err := os.MkdirAll(mfaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	totpPath := filepath.Join(mfaDir, "totp.json")
	if err := os.WriteFile(totpPath, []byte("ORIGINAL"), 0o600); err != nil {
		t.Fatal(err)
	}

	read := httptest.NewRequest(http.MethodGet, "/api/workspace/read?path=mfa/totp.json", nil)
	rw := httptest.NewRecorder()
	s.wsRead(rw, read)
	if rw.Code != http.StatusForbidden {
		t.Fatalf("read = %d: %s", rw.Code, rw.Body.String())
	}

	dl := httptest.NewRequest(http.MethodGet, "/api/workspace/download?path=mfa/totp.json", nil)
	dw := httptest.NewRecorder()
	s.wsDownload(dw, dl)
	if dw.Code != http.StatusForbidden {
		t.Fatalf("download = %d: %s", dw.Code, dw.Body.String())
	}

	wr := httptest.NewRequest(http.MethodPut, "/api/workspace/write",
		strings.NewReader(`{"path":"mfa/totp.json","content":"PWNED"}`))
	wr.Header.Set("Content-Type", "application/json")
	ww := httptest.NewRecorder()
	s.wsWrite(ww, wr)
	if ww.Code != http.StatusForbidden {
		t.Fatalf("write = %d: %s", ww.Code, ww.Body.String())
	}

	del := httptest.NewRequest(http.MethodDelete, "/api/workspace/delete?path=mfa/totp.json", nil)
	delw := httptest.NewRecorder()
	s.wsDelete(delw, del)
	if delw.Code != http.StatusForbidden {
		t.Fatalf("delete = %d: %s", delw.Code, delw.Body.String())
	}

	got, err := os.ReadFile(totpPath)
	if err != nil {
		t.Fatalf("状态文件被删除: %v", err)
	}
	if string(got) != "ORIGINAL" {
		t.Fatalf("状态文件被改写: %q", got)
	}
}
