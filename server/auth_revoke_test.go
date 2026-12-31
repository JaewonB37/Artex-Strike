package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/JaewonB37/Artex-Strike/db"
	"github.com/golang-jwt/jwt/v5"
)

// 감사 B1: 세션 폐기 메커니즘. 비밀번호 변경(key 교체) 외에도 관리자가 비밀번호를 안 바꾸고
// 발급한 7일 token을 내쫓을 수 있어야 함. 「현재 세션 폐기」는 jti로 정확히 무효화해 다른 기기는 무영향.
func newRevokeTestServer(t *testing.T) (*Server, *db.DB) {
	t.Helper()
	dsn, _, err := db.TestDSN()
	if err != nil || dsn == "" {
		t.Skip("no test database configured")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	key := []byte("0123456789abcdef0123456789abcdef")
	s := &Server{m: &Manager{pg: d}, dataDir: t.TempDir()}
	s.jwtKey.Store(key)
	// 남았을 수 있는 폐기 상태를 지워 사례 독립 보장
	_ = d.SetSetting(authRevokeAllBeforeKey, "")
	_ = d.SetSetting(authRevokedJtisKey, "")
	t.Cleanup(func() {
		_ = d.SetSetting(authRevokeAllBeforeKey, "")
		_ = d.SetSetting(authRevokedJtisKey, "")
	})
	return s, d
}

func authedRequest(tok, path string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	return req
}

func authedRequestWithBody(tok, path string, body []byte) *http.Request {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	return req
}

func requireAuthCode(s *Server, tok string) int {
	ok := false
	h := s.requireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { ok = true }))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, authedRequest(tok, "/api/stats"))
	_ = w
	if ok {
		return http.StatusOK
	}
	return w.Code
}

// TestSessionRevokeAll — confirm 없으면 거부. 폐기 후 옛 token(jti 없는 과거 token 포함)
// 모두 401. 폐기 후 새로 발급한 token은 정상(1.1s 기다려 초를 넘겨야 iat가 보초보다 엄격히 큼).
func TestSessionRevokeAll(t *testing.T) {
	s, _ := newRevokeTestServer(t)
	oldTok, err := signJWT(s.currentJWTKey())
	if err != nil {
		t.Fatal(err)
	}
	legacyClaims := jwt.RegisteredClaims{
		Subject:   "ARTEX",
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		IssuedAt:  jwt.NewNumericDate(time.Now()),
	}
	legacyTok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, legacyClaims).SignedString(s.currentJWTKey())
	if err != nil {
		t.Fatal(err)
	}

	// 1) confirm 누락: 400
	body, _ := json.Marshal(map[string]any{})
	w := httptest.NewRecorder()
	s.sessionRevokeAll(w, authedRequestWithBody(oldTok, "/api/sessions/revoke-all", body))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("缺 confirm 应 400，得 %d：%s", w.Code, w.Body.String())
	}

	// 2) confirm 있음: 200. 옛 token 전부 무효(jti 없는 과거 token 포함)
	body, _ = json.Marshal(map[string]any{"confirm": true})
	w = httptest.NewRecorder()
	s.sessionRevokeAll(w, authedRequestWithBody(oldTok, "/api/sessions/revoke-all", body))
	if w.Code != http.StatusOK {
		t.Fatalf("revoke-all 应 200，得 %d：%s", w.Code, w.Body.String())
	}
	if code := requireAuthCode(s, oldTok); code != http.StatusUnauthorized {
		t.Fatalf("吊销后旧 token 应 401，得 %d", code)
	}
	if code := requireAuthCode(s, legacyTok); code != http.StatusUnauthorized {
		t.Fatalf("吊销后无 jti 历史 token 应 401（哨兵覆盖），得 %d", code)
	}

	// 3) 보초는 초 단위: 1초 넘긴 뒤 새로 발급한 token은 살아야 함
	time.Sleep(1100 * time.Millisecond)
	newTok, err := signJWT(s.currentJWTKey())
	if err != nil {
		t.Fatal(err)
	}
	if code := requireAuthCode(s, newTok); code != http.StatusOK {
		t.Fatalf("吊销后新签发 token 应 200，得 %d", code)
	}
}

// TestSessionRevokeCurrent — 폐기는 jti로 정확 적용: A는 폐기돼 401, B는 여전히 200.
// jti 없는 과거 token은 개별 폐기 불가(400으로 revoke-all 안내).
func TestSessionRevokeCurrent(t *testing.T) {
	s, _ := newRevokeTestServer(t)
	tokA, err := signJWT(s.currentJWTKey())
	if err != nil {
		t.Fatal(err)
	}
	legacyClaims := jwt.RegisteredClaims{
		Subject:   "ARTEX",
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		IssuedAt:  jwt.NewNumericDate(time.Now()),
	}
	legacyTok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, legacyClaims).SignedString(s.currentJWTKey())
	if err != nil {
		t.Fatal(err)
	}

	// 1) 과거 token에 jti 없음: 400
	w := httptest.NewRecorder()
	s.sessionRevokeCurrent(w, authedRequest(legacyTok, "/api/sessions/revoke-current"))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("无 jti 应 400，得 %d：%s", w.Code, w.Body.String())
	}

	// 2) 현재 세션 폐기: 200, A 무효, 새로 발급한 B 생존
	time.Sleep(1100 * time.Millisecond) // 이후 새 token과 초 단위 iat를 띄움
	tokB, err := signJWT(s.currentJWTKey())
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	s.sessionRevokeCurrent(w, authedRequest(tokA, "/api/sessions/revoke-current"))
	if w.Code != http.StatusOK {
		t.Fatalf("revoke-current 应 200，得 %d：%s", w.Code, w.Body.String())
	}
	if code := requireAuthCode(s, tokA); code != http.StatusUnauthorized {
		t.Fatalf("被吊销会话应 401，得 %d", code)
	}
	if code := requireAuthCode(s, tokB); code != http.StatusOK {
		t.Fatalf("其他会话应不受牵连（200），得 %d", code)
	}
}

// TestSignJWTJtiUnique — 발급마다 jti 유일(「현재 세션 폐기」의 전제).
func TestSignJWTJtiUnique(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	a, err := signJWT(key)
	if err != nil {
		t.Fatal(err)
	}
	b, err := signJWT(key)
	if err != nil {
		t.Fatal(err)
	}
	_, jtiA, ok := parseTokenClaims(a, key)
	if !ok || jtiA == "" {
		t.Fatalf("token 应带非空 jti，ok=%v jti=%q", ok, jtiA)
	}
	_, jtiB, _ := parseTokenClaims(b, key)
	if jtiA == jtiB {
		t.Fatalf("两次签发的 jti 不应相同：%s", jtiA)
	}
}
