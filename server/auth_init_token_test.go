package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JaewonB37/Artex-Strike/db"
)

// 감사 B2: 공인망 배포 후 관리자가 /setup을 끝내기 전에 미인증자가 /api/auth/init을
// 선점해 인스턴스를 장악 가능. 수정 후 init은 서버가 만든 setup token을 가져야 함.
func TestAuthInitRequiresSetupToken(t *testing.T) {
	dsn, _, err := db.TestDSN()
	if err != nil || dsn == "" {
		t.Skip("no test database configured")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	dataDir := t.TempDir()
	// 공유 테스트 DB 멱등: 지난 라운드의 initialized 표시를 지움. 아니면 두 번째 전량
	// 회귀에서 1단계가 403 token 안내 대신 「비밀번호 설정됨」을 받음(공유 DB 오염).
	_, err = d.Exec("DELETE FROM settings WHERE key = $1", authPassKey)
	if err != nil {
		t.Fatalf("reset auth state: %v", err)
	}
	s := &Server{m: &Manager{pg: d}, dataDir: dataDir}
	tokenPath := filepath.Join(dataDir, setupTokenFilename)
	tokenFile := func() string {
		b, err := os.ReadFile(tokenPath)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	initReq := func(password, tokHdr string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"password": password})
		req := httptest.NewRequest(http.MethodPost, "/api/auth/init", bytes.NewReader(body))
		if tokHdr != "" {
			req.Header.Set("X-Setup-Token", tokHdr)
		}
		w := httptest.NewRecorder()
		s.authInit(w, req)
		return w
	}

	const strongPassword = "Str0ng-Passw0rd!"

	// 1) token 없음: token 파일을 만들고 거부(403으로 token 위치 안내)
	w := initReq(strongPassword, "")
	if w.Code != http.StatusForbidden {
		t.Fatalf("无 token init: status=%d body=%s，期望 403", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "setup token") {
		t.Fatalf("提示缺少 token 说明：%s", w.Body.String())
	}
	if _, err := os.Stat(tokenPath); err != nil {
		t.Fatalf("token 文件未生成: %v", err)
	}

	// 2) 틀린 token: 거부
	w = initReq(strongPassword, "wrong-token")
	if w.Code != http.StatusForbidden {
		t.Fatalf("错误 token: status=%d，期望 403", w.Code)
	}

	// 3) 맞는 token: 성공, token 파일 삭제
	tok := tokenFile()
	w = initReq(strongPassword, tok)
	if w.Code != http.StatusOK {
		t.Fatalf("正确 token init: status=%d body=%s，期望 200", w.Code, w.Body.String())
	}
	if _, err := os.Stat(tokenPath); !os.IsNotExist(err) {
		t.Fatal("init 成功后 setup token 文件应删除")
	}

	// 4) 비밀번호 설정됨: 어떤 init도 403 설정됨
	w = initReq(strongPassword, tok)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "비밀번호가 설정되었습니다") {
		t.Fatalf("已设置后 init: status=%d body=%s", w.Code, w.Body.String())
	}
}
