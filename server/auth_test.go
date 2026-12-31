package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// GetSetting은 「키 없음」과 「읽기 오류」의 반환이 error 하나 차이: 둘 다 value는
// 빈 문자열. 비밀번호 handler가 error를 「아직 미설정」으로 여기면 DB 흔들림 동안
// 초기화 입구가 열림 — authInit이 미인증 요청을 통과시켜 기존 관리자 비밀번호를 덮고
// authStatus는 프론트를 /setup으로 보내 그렇게 하게 함.
//
// 이 두 테스트는 handler의 연결 풀을 닫아 읽기 실패를 만들고 두 곳 모두 fail closed를 단언.
func TestAuthStatusFailsClosedWhenDataSourceUnavailable(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer m.Close()
	// 풀을 닫아 이후 GetSetting이 sql.ErrNoRows가 아닌 error를 반환하게 함.
	if err := m.pg.Close(); err != nil {
		t.Fatal(err)
	}

	s := &Server{m: m}
	w := httptest.NewRecorder()
	s.authStatus(w, httptest.NewRequest("GET", "/api/auth/status", nil))

	if w.Code != 503 {
		t.Fatalf("status=%d want 503 (读失败被当成未初始化会把用户送去 /setup 覆盖密码); body=%s", w.Code, w.Body.String())
	}
	var payload struct {
		Initialized *bool `json:"initialized"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err == nil && payload.Initialized != nil {
		t.Fatalf("读失败时不应回答 initialized，得到 %v", *payload.Initialized)
	}
}

func TestAuthInitFailsClosedWhenDataSourceUnavailable(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer m.Close()
	if err := m.pg.Close(); err != nil {
		t.Fatal(err)
	}

	s := &Server{m: m}
	w := httptest.NewRecorder()
	body := strings.NewReader(`{"password":"correct horse battery"}`)
	s.authInit(w, httptest.NewRequest("POST", "/api/auth/init", body))

	if w.Code != 503 {
		t.Fatalf("status=%d want 503 (读失败时放行会让未认证请求覆盖已有密码); body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "token") {
		t.Fatalf("读失败时不应签发 token: %s", w.Body.String())
	}
}

func TestValidatePassword(t *testing.T) {
	for _, tc := range []struct {
		name, pw string
		wantErr  bool
	}{
		{"空", "", true},
		{"七位", "1234567", true},
		{"八位", "12345678", false},
		{"八个汉字按字符数而非字节数计", "密码密码密码密码", false},
		{"三个汉字够 9 字节但只有 3 个字符", "密码强", true},
		{"72 字节", strings.Repeat("a", 72), false},
		{"73 字节超出 bcrypt 上限", strings.Repeat("a", 73), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := validatePassword(tc.pw); (got != "") != tc.wantErr {
				t.Fatalf("validatePassword(%q)=%q, wantErr=%v", tc.pw, got, tc.wantErr)
			}
		})
	}
}

// testKey는 서명 key를 넣은 Server를 만듦(atomic.Value 필드는 리터럴에서
// 직접 초기화 불가라 테스트가 일괄 여기를 씀).
func testKey(k []byte) *Server {
	s := &Server{}
	s.jwtKey.Store(k)
	return s
}

// 로그인 무차별 방지: IP별 10분 창에 실패 5번 → 15분 잠금. 성공하면 0으로.
// 다른 IP는 영향 없음. 전역 문턱이 XFF 위조를 대비.
func TestLoginLimiterPerIPLockout(t *testing.T) {
	l := &loginLimiter{fails: map[string][]time.Time{}, lockedUntil: map[string]time.Time{}}
	for i := 0; i < loginMaxFailsPerIP; i++ {
		l.recordFail("1.2.3.4")
	}
	ok, wait := l.allow("1.2.3.4")
	if ok {
		t.Fatal("连续失败后应锁定")
	}
	if wait <= 0 || wait > loginLockoutPerIP {
		t.Fatalf("锁定剩余时长=%v，应在 (0,%v] 内", wait, loginLockoutPerIP)
	}
	if ok, _ := l.allow("5.6.7.8"); !ok {
		t.Fatal("其他 IP 不应被牵连锁定")
	}
	l.recordSuccess("1.2.3.4")
	if ok, _ := l.allow("1.2.3.4"); !ok {
		t.Fatal("成功登录后应清零解锁")
	}
}

// 성공 후 실패 카운트는 0부터: 안 지우면 정상 사용자가 가끔 틀려도 천천히 쌓여 잠김.
func TestLoginLimiterSuccessResetsWindow(t *testing.T) {
	l := &loginLimiter{fails: map[string][]time.Time{}, lockedUntil: map[string]time.Time{}}
	for i := 0; i < loginMaxFailsPerIP-1; i++ {
		l.recordFail("9.9.9.9")
	}
	l.recordSuccess("9.9.9.9")
	for i := 0; i < loginMaxFailsPerIP-1; i++ {
		l.recordFail("9.9.9.9")
	}
	if ok, _ := l.allow("9.9.9.9"); !ok {
		t.Fatal("成功清零后未达阈值不应锁定")
	}
	l.recordFail("9.9.9.9")
	if ok, _ := l.allow("9.9.9.9"); ok {
		t.Fatal("清零后再次连续失败达阈值应锁定")
	}
}

// 전역 대비: IP마다 1번씩 실패해 전역 문턱을 채움 → 전역 잠금(새 IP 포함).
func TestLoginLimiterGlobalBackstop(t *testing.T) {
	l := &loginLimiter{fails: map[string][]time.Time{}, lockedUntil: map[string]time.Time{}}
	for i := 0; i < loginGlobalMaxFails; i++ {
		l.recordFail(fmt.Sprintf("10.0.0.%d", i))
	}
	if ok, _ := l.allow("10.9.9.9"); ok {
		t.Fatal("达到全局失败阈值后，全新 IP 也应被全局锁定兜住")
	}
}

// /api/health는 유일한 미인증 생존 엔드포인트: 응답 body에 service 이름과
// 버전이 나오면 절대 안 됨 — 공인망 측량 엔진이 가장 쉽게 쓰는 body 지문. 버전 조회는 인증 /api/version.
func TestHealthResponseHasNoIdentity(t *testing.T) {
	s := &Server{}
	w := httptest.NewRecorder()
	s.health(w, httptest.NewRequest("GET", "/api/health", nil))
	body := w.Body.String()
	for _, banned := range []string{"artex-strike", "ARTEX", "version", "0.3"} {
		if strings.Contains(strings.ToLower(body), strings.ToLower(banned)) {
			t.Fatalf("health 响应包含指纹信息 %q: %s", banned, body)
		}
	}
	if !strings.Contains(body, "\"ok\":true") {
		t.Fatalf("health 应保留 ok 探活字段: %s", body)
	}
}

// 보안 헤더 미들웨어: nosniff / DENY / no-referrer 필수. /api/*는 no-store 필수.
func TestSecurityHeadersApplied(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	h := securityHeaders(next)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/tasks", nil))
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("缺少 X-Content-Type-Options: nosniff")
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatal("缺少 X-Frame-Options: DENY")
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("/api/* 缺少 Cache-Control: no-store")
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("不应再放行任意跨域读取（ACAO 已移除）")
	}
}
