package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

const (
	jwtKeyFilename = "jwt.key"
	authPassKey    = "auth.password_hash"
	jwtTTL         = 7 * 24 * time.Hour
	keyChars       = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

	// 하한은 setup 페이지의 프런트엔드 검사와 같다 — 검사를 프런트엔드에만 두면 없는 것과 같아 API를
	// 직접 호출해 우회할 수 있다. 상한은 bcrypt의 강한 제한: 72바이트를 넘으면 GenerateFromPassword가
	// ErrPasswordTooLong을 반환하므로, 미리 막는 것이 사용자가 의미 모를 「비밀번호 암호화 실패」를
	// 받는 것보다 낫다.
	minPasswordRunes = 8
	maxPasswordBytes = 72
)

// errDataSourceUnavailable은 비밀번호 관련 읽기 실패의 통일 응답. 이 handler들은 「못 읽음」을
// 「설정 안 됨」으로 다루면 절대 안 된다: authInit이 예전에 DB 오류 때 통과시켜, 미인증 요청이 기존
// 관리자 비밀번호를 덮어쓴 일이 있었다.
const errDataSourceUnavailable = "데이터 소스를 일시적으로 사용할 수 없습니다. 잠시 후 다시 시도하세요"

// validatePassword는 통과면 빈 문자열, 아니면 사용자에게 바로 보일 중국어 원인을 반환.
func validatePassword(pw string) string {
	if utf8.RuneCountInString(pw) < minPasswordRunes {
		return fmt.Sprintf("비밀번호는 최소 %d자여야 합니다", minPasswordRunes)
	}
	if len(pw) > maxPasswordBytes {
		return fmt.Sprintf("비밀번호는 %d바이트를 초과할 수 없습니다", maxPasswordBytes)
	}
	return ""
}

// loadOrCreateJWTKey reads the 32-byte signing key from keyDir/jwt.key. keyDir is
// the project base dir (next to the executable), NOT the browsable workspace root
// (dataDir) — the signing key must never be listable/downloadable via the file
// manager. Legacy installs kept it at dataDir/jwt.key; if present there and not yet
// at the new location, it is migrated (key preserved, so sessions stay valid) and
// the old file removed so it disappears from the workspace. On first run a random
// key is generated and persisted.
func loadOrCreateJWTKey(keyDir, dataDir string) ([]byte, error) {
	path := filepath.Join(keyDir, jwtKeyFilename)
	// one-time migration out of the old in-workspace location.
	if legacy := filepath.Join(dataDir, jwtKeyFilename); legacy != path {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			if data, rerr := os.ReadFile(legacy); rerr == nil {
				if werr := os.WriteFile(path, data, 0o600); werr == nil {
					_ = os.Remove(legacy)
					log.Printf("[auth] JWT key를 %s에서 %s로 이전했습니다(탐색 가능한 작업 공간 밖으로 이동)", legacy, path)
				}
			}
		}
	}
	if data, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(data))) >= 32 {
		return []byte(strings.TrimSpace(string(data))), nil
	}
	buf := make([]byte, 32)
	for i := range buf {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(keyChars))))
		if err != nil {
			return nil, fmt.Errorf("generate jwt key: %w", err)
		}
		buf[i] = keyChars[n.Int64()]
	}
	if err := os.WriteFile(path, buf, 0600); err != nil {
		return nil, fmt.Errorf("write jwt key: %w", err)
	}
	log.Printf("[auth] 새 JWT key를 %s에 썼습니다", path)
	return buf, nil
}

// currentJWTKey는 현재 서명 key를 원자적으로 읽는다(비밀번호 변경 후 즉시 바뀜).
func (s *Server) currentJWTKey() []byte {
	if v, ok := s.jwtKey.Load().([]byte); ok {
		return v
	}
	return nil
}

// rotateJWTKey는 새 key를 만들어 원자 교체하고 저장: **이미 발급한 모든 token이 즉시 무효**.
// 비밀번호 변경은 반드시 교체해야 한다 — 아니면 공인망에서 새 옛 token이 7일 자연 만료까지 계속
// 쓰여 「비밀번호를 바꿔 공격자를 쫓아냄」이 빈말이 된다.
func (s *Server) rotateJWTKey() error {
	buf := make([]byte, 32)
	for i := range buf {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(keyChars))))
		if err != nil {
			return fmt.Errorf("generate jwt key: %w", err)
		}
		buf[i] = keyChars[n.Int64()]
	}
	if err := os.WriteFile(filepath.Join(s.keyDir, jwtKeyFilename), buf, 0o600); err != nil {
		return fmt.Errorf("write jwt key: %w", err)
	}
	s.jwtKey.Store(buf)
	log.Printf("[auth] JWT key가 회전되었습니다(비밀번호 변경), 모든 이전 세션 무효")
	return nil
}

// clientIP는 클라이언트 IP를 추출: 리버스 프록시 배치에서는 X-Forwarded-For 첫 구간(배치 설명서가
// 프록시의 이 헤더 덮어쓰기를 요구), 직접 연결이면 RemoteAddr. XFF는 위조 가능해 속도 제한기에는
// 전역 제한이 대비책으로 따로 있다 — IP를 무한히 위조해도 전역 문턱은 못 뚫는다.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.Index(xff, ","); i > 0 {
			return strings.TrimSpace(xff[:i])
		}
		return strings.TrimSpace(xff)
	}
	if xr := r.Header.Get("X-Real-IP"); xr != "" {
		return strings.TrimSpace(xr)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// loginLimiter는 로그인/초기화 API의 프로세스 수준 무차별 대입 차단 게이트:
//   - IP당: 10분 창 안에 실패 5회 → 15분 잠금
//   - 전역: 1분 창 안에 실패 30회 → 5분 전역 잠금(XFF 위조와 분산 저속 대비)
//
// 메모리 상태로 충분: 재시작 초기화는 공격자의 대기 시간에만 영향을 주고 정확성에는 영향 없음.
// (허용 여부, 남은 잠금 시간)을 반환.
type loginLimiter struct {
	mu          sync.Mutex
	fails       map[string][]time.Time // ip → 실패 시각 목록(슬라이딩 윈도)
	lockedUntil map[string]time.Time   // ip → 잠금 만료
	globalFails []time.Time
	globalUntil time.Time
}

var loginLimit = &loginLimiter{fails: map[string][]time.Time{}, lockedUntil: map[string]time.Time{}}

const (
	loginMaxFailsPerIP   = 5
	loginFailWindow      = 10 * time.Minute
	loginLockoutPerIP    = 15 * time.Minute
	loginGlobalMaxFails  = 30
	loginGlobalWindow    = time.Minute
	loginGlobalLockout   = 5 * time.Minute
	loginFailureMinDelay = 300 * time.Millisecond // 실패 응답의 인위적 하한, 타이밍 차이를 평탄화
)

// perIPLocked는 IP별 잠금만 검사(전역 제외) — authLogin의 「전역 잠금 중에도 올바른 비밀번호는 한 번
// 시도」 경로가 두 잠금을 구분해야 한다.
func (l *loginLimiter) perIPLocked(ip string) (bool, time.Duration) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if until, ok := l.lockedUntil[ip]; ok && now.Before(until) {
		return true, until.Sub(now)
	}
	return false, 0
}

func (l *loginLimiter) allow(ip string) (bool, time.Duration) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if until, ok := l.lockedUntil[ip]; ok && now.Before(until) {
		return false, until.Sub(now)
	}
	if now.Before(l.globalUntil) {
		return false, l.globalUntil.Sub(now)
	}
	// 만료 창을 지연 청소해 map이 스캔 트래픽으로 무한히 커지는 것을 막음.
	for k, until := range l.lockedUntil {
		if now.After(until) && len(l.fails[k]) == 0 {
			delete(l.lockedUntil, k)
		}
	}
	return true, 0
}

func (l *loginLimiter) recordFail(ip string) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	// IP별 슬라이딩 윈도.
	f := append(l.fails[ip], now)
	cut := now.Add(-loginFailWindow)
	i := 0
	for i < len(f) && f[i].Before(cut) {
		i++
	}
	f = f[i:]
	l.fails[ip] = f
	if len(f) >= loginMaxFailsPerIP {
		l.lockedUntil[ip] = now.Add(loginLockoutPerIP)
		l.fails[ip] = nil
	}
	// 전역 슬라이딩 윈도.
	l.globalFails = append(l.globalFails, now)
	gcut := now.Add(-loginGlobalWindow)
	j := 0
	for j < len(l.globalFails) && l.globalFails[j].Before(gcut) {
		j++
	}
	l.globalFails = l.globalFails[j:]
	if len(l.globalFails) >= loginGlobalMaxFails {
		l.globalUntil = now.Add(loginGlobalLockout)
		l.globalFails = nil
	}
}

func (l *loginLimiter) recordSuccess(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, ip)
	delete(l.lockedUntil, ip)
	// v0.4.96(내부판 v0.9.56): 로그인 성공 시 전역 카운트도 지움 — 올바른 비밀번호가 신원을 증명하므로
	// credential stuffing이 만든 전역 잠금이 증명된 관리자를 계속 막아서는 안 된다.
	l.globalFails = nil
	l.globalUntil = time.Time{}
}

// globallyLocked는 전역 잠금이 살아 있는지와 남은 시간을 알려준다(authLogin의 「전역 잠금 중에도 올바른
// 비밀번호는 한 번 시도」 경로용).
func (l *loginLimiter) globallyLocked() (bool, time.Duration) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Before(l.globalUntil) {
		return true, l.globalUntil.Sub(now)
	}
	return false, 0
}

// loginGuard는 login/init의 무차별 대입 방지 의미를 통일해 감싼다: 초과면 바로 429, 실패는 한 건
// 기록하고 응답을 인위적으로 늦춘다. false 반환은 응답을 이미 썼다는 뜻이며 호출 측은 바로 return.
func loginGuard(w http.ResponseWriter, r *http.Request, action string) bool {
	ip := clientIP(r)
	if ok, wait := loginLimit.allow(ip); !ok {
		log.Printf("[auth] %s 속도 제한 발동 ip=%s 남음=%s", action, ip, wait.Truncate(time.Second))
		writeErr(w, http.StatusTooManyRequests, "시도가 너무 잦습니다. 잠시 후 다시 시도하세요")
		return false
	}
	if action == "login-fail" {
		loginLimit.recordFail(ip)
		log.Printf("[auth] 로그인 실패 ip=%s", ip)
		time.Sleep(loginFailureMinDelay)
	}
	return true
}

// signJWT issues a 7-day HS256 token for user POJUN. jti(감사 B1)는 세션 식별자:
// 「현재 세션 폐기」가 이것으로 정확히 무효화해 다른 기기의 로그인에 영향이 없다.
func signJWT(key []byte) (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate jti: %w", err)
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Subject:   "POJUN",
		ID:        hex.EncodeToString(buf),
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(jwtTTL)),
		IssuedAt:  jwt.NewNumericDate(time.Now()),
	}).SignedString(key)
}

// parseJWT validates signature/expiry and returns the parsed token (iat/jti
// claim accessors live in auth_revoke.go).
func parseJWT(tokenStr string, key []byte) (*jwt.Token, error) {
	return jwt.Parse(tokenStr, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method")
		}
		return key, nil
	})
}

// verifyJWT returns true when tokenStr is a valid, non-expired HS256 token.
func verifyJWT(tokenStr string, key []byte) bool {
	_, err := parseJWT(tokenStr, key)
	return err == nil
}

// sseQueryTokenPaths는 ?token= query 인자를 받는 유일한 엔드포인트 화이트리스트: 브라우저 EventSource는
// Authorization 헤더를 못 실어, 이 URL로 직접 연결하는 SSE 스트림 엔드포인트는 예전부터 query token
// 인증. 그 외 경로는 더 이상 query에서 token을 받지 않는다(N1 수렴) — token이 접근 로그/X-Forwarded
// 헤더/Referer에 남으며, cookie(프런트엔드 설정됨)로 가능한 경로는 이 위험을 남기면 안 된다.
// EventSource는 동일 출처에서 기본으로 cookie를 실으며 query는 cookie 불가 때의 대비.
// side-questions의 events 엔드포인트는 요청 id가 붙어 queryTokenAllowed의 접두+접미 판정이 덮는다.
var sseQueryTokenPaths = map[string]bool{
	"/api/exploration/activity/stream": true,
	"/api/logs/stream":                 true,
	"/api/update/stream":               true,
}

// queryTokenAllowed reports whether ?token= may be trusted for this request:
// only the four URL-direct SSE stream endpoints (see sseQueryTokenPaths).
func queryTokenAllowed(r *http.Request) bool {
	if sseQueryTokenPaths[r.URL.Path] {
		return true
	}
	// side-questions events 按请求 id 动态:/api/side-questions/<id>/events
	return strings.HasPrefix(r.URL.Path, "/api/side-questions/") && strings.HasSuffix(r.URL.Path, "/events")
}

// extractToken reads the JWT from Authorization: Bearer header, or the
// pojun_token cookie. ?token= query is only honored on the SSE stream endpoints
// (queryTokenAllowed) — elsewhere the token would leak into access logs and
// Referer headers without giving up anything the cookie doesn't already do.
func extractToken(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	if c, err := r.Cookie("pojun_token"); err == nil && c.Value != "" {
		return c.Value
	}
	if queryTokenAllowed(r) {
		return r.URL.Query().Get("token")
	}
	return ""
}

// requireAuth wraps h with JWT validation.
// /api/auth/* and /api/health are exempt.
func (s *Server) requireAuth(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/api/auth/") || p == "/api/health" {
			h.ServeHTTP(w, r)
			return
		}
		tok := extractToken(r)
		if tok == "" {
			writeErr(w, 401, "인증되지 않았습니다")
			return
		}
		key := s.currentJWTKey()
		if !verifyJWT(tok, key) {
			writeErr(w, 401, "token이 무효이거나 만료되었습니다")
			return
		}
		// 감사 B1: 서명/만료 외에 세션 폐기도 검사(센티널 iat / jti 집합, 메모리 캐시).
		iat, jti, _ := parseTokenClaims(tok, key)
		if s.revocations().revoked(jti, iat) {
			writeErr(w, 401, "세션이 취소되었습니다. 다시 로그인하세요")
			return
		}
		h.ServeHTTP(w, r)
	})
}

// setupTokenFilename은 최초 초기화 토큰 파일 이름(dataDir 아래, 0600).
// 감사 B2: 공인망 배치 후 관리자가 /setup을 끝내기 전에 선점 창이 있다 — 미인증자가 먼저
// POST /api/auth/init으로 자기 비밀번호를 설정해 인스턴스를 장악할 수 있다. 초기화는 이 token 필수.
const setupTokenFilename = "setup-token"

// ensureSetupToken은 「비밀번호 미초기화」 인스턴스가 일회용 setup token을 갖게 한다:
// 파일이 없으면 생성(32바이트 hex, 0600), 있으면 재사용. 비밀번호가 설정된 인스턴스는 만들지 않음.
// (token, 파일 경로, err) 반환.
func ensureSetupToken(dataDir string) (string, string, error) {
	if strings.TrimSpace(dataDir) == "" {
		return "", "", errors.New("dataDir이 비어 있어 setup token을 생성할 수 없습니다")
	}
	path := filepath.Join(dataDir, setupTokenFilename)
	if b, err := os.ReadFile(path); err == nil {
		if tok := strings.TrimSpace(string(b)); tok != "" {
			return tok, path, nil
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return "", "", err
	}
	tok := hex.EncodeToString(key)
	if err := os.WriteFile(path, []byte(tok), 0o600); err != nil {
		return "", "", err
	}
	return tok, path, nil
}

// GET /api/auth/status — reports whether the admin password has been initialised.
// 읽기 실패는 initialized:false가 아니라 503이어야 한다: 프런트엔드는 initialized:false면 사용자를
// /setup으로 보내 비밀번호를 설정하게 하므로(login/page.tsx), DB 장애를 200으로 감싸면 사용자를
// 기존 비밀번호 덮어쓰기 길로 미는 것과 같다.
func (s *Server) authStatus(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	hash, _, err := pg.GetSetting(authPassKey)
	if err != nil {
		writeErr(w, 503, errDataSourceUnavailable)
		return
	}
	writeJSON(w, 200, map[string]any{"initialized": hash != ""})
}

// POST /api/auth/init — sets the password for the first time; rejected if already set.
func (s *Server) authInit(w http.ResponseWriter, r *http.Request) {
	if !loginGuard(w, r, "init") {
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	existing, _, err := pg.GetSetting(authPassKey)
	if err != nil {
		writeErr(w, 503, errDataSourceUnavailable)
		return
	}
	if existing != "" {
		writeErr(w, 403, "비밀번호가 설정되었습니다")
		return
	}
	// 감사 B2: 미초기화 인스턴스는 setup token(data/setup-token, 0600) 필수.
	// 아니면 공인망에서 먼저 온 요청 누구나 비밀번호를 설정해 인스턴스를 장악한다. 성공 후 파일 삭제.
	token, tokenPath, terr := ensureSetupToken(s.dataDir)
	if terr != nil {
		writeErr(w, 503, "setup token 생성 실패: "+terr.Error())
		return
	}
	if r.Header.Get("X-Setup-Token") != token {
		w.Header().Set("X-Setup-Token-Path", tokenPath)
		writeErr(w, 403, "최초 초기화에는 setup token이 필요합니다: 서버의 "+tokenPath+
			"을(를) 읽어 요청 헤더 X-Setup-Token에 넣고 다시 시도하세요(로컬 배포는 시작 로그 참고)")
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decode(r, &req); err != nil || req.Password == "" {
		writeErr(w, 400, "비밀번호는 비어 있을 수 없습니다")
		return
	}
	if msg := validatePassword(req.Password); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		writeErr(w, 500, "비밀번호 암호화 실패")
		return
	}
	// upsert가 아닌 INSERT ... ON CONFLICT DO NOTHING을 쓴다: 위의 GetSetting은 빠른 실패 경로일 뿐이며
	// 진짜 「최초 한 번만 설정」 보장은 주 키 제약에 있다. bcrypt는 수십 ms가 걸려 그 사이 다른 요청이
	// 먼저 비밀번호를 설정할 수 있고, 읽기 검사 자체도 장애로 무효가 될 수 있다.
	inserted, err := pg.InsertSettingIfAbsent(authPassKey, string(hash))
	if err != nil {
		writeErr(w, 500, "저장 실패: "+err.Error())
		return
	}
	if !inserted {
		writeErr(w, 403, "비밀번호가 설정되었습니다")
		return
	}
	_ = os.Remove(filepath.Join(s.dataDir, setupTokenFilename))
	tok, err := signJWT(s.currentJWTKey())
	if err != nil {
		writeErr(w, 500, "token 생성 실패")
		return
	}
	writeJSON(w, 200, map[string]any{"token": tok})
}

// POST /api/auth/change-password — changes the admin password. Requires a valid
// token (this route is under /api/auth/* which requireAuth exempts, so the token
// is validated here) AND the current password.
func (s *Server) authChangePassword(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	tok := extractToken(r)
	if !verifyJWT(tok, s.currentJWTKey()) {
		writeErr(w, 401, "인증되지 않았습니다")
		return
	}
	// 폐기 캐시 검사(내부판 v0.12.69 장점 채용, 6차 A4): 폐기된 token은 비밀번호를 못 바꾼다.
	iat, jti, _ := parseTokenClaims(tok, s.currentJWTKey())
	if s.revocations().revoked(jti, iat) {
		writeErr(w, 401, "세션이 취소되었습니다. 다시 로그인하세요")
		return
	}
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, "요청 형식 오류")
		return
	}
	if req.NewPassword == "" {
		writeErr(w, 400, "새 비밀번호는 비어 있을 수 없습니다")
		return
	}
	if msg := validatePassword(req.NewPassword); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	hash, ok, err := pg.GetSetting(authPassKey)
	if err != nil {
		writeErr(w, 503, errDataSourceUnavailable)
		return
	}
	if !ok || hash == "" {
		writeErr(w, 403, "비밀번호가 초기화되지 않았습니다. 먼저 비밀번호를 설정하세요")
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.OldPassword)); err != nil {
		writeErr(w, 401, "현재 비밀번호가 틀립니다")
		return
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writeErr(w, 500, "비밀번호 암호화 실패")
		return
	}
	if err := pg.SetSetting(authPassKey, string(newHash)); err != nil {
		writeErr(w, 500, "저장 실패: "+err.Error())
		return
	}
	// 서명 key 교체: 옛 비밀번호가 이미 샜을 수 있다(비밀번호 변경 자체가 유출 의심 동작인 경우가 많음).
	// 교체하지 않으면 옛 token 세션이 모두 자연 만료까지 살아남는다.
	if err := s.rotateJWTKey(); err != nil {
		// 비밀번호 변경은 성공, 교체는 실패: 롤백하지 않되(바꾼 쪽이 더 안전) 명시적으로 경고.
		log.Printf("[auth] 비밀번호 변경 후 JWT key 회전 실패: %v(이전 token은 여전히 유효하니 서비스를 재시작해 강제 회전하세요)", err)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// POST /api/auth/login — validates username/password and returns a JWT.
func (s *Server) authLogin(w http.ResponseWriter, r *http.Request) {
	// v0.4.96(내부판 v0.9.56): IP별 잠금은 앞에서 강하게 막고, 전역 잠금이 살아 있어도 비밀번호 검증을 한 번
	// 실행 — 올바른 비밀번호가 신원을 증명하면 전역 잠금을 지우고 통과, 틀리면 429. 아니면
	// credential stuffing 트래픽이 전역 잠금 창 동안 관리자를 영원히 문밖에 둘 수 있다(관리자 DoS).
	globalLocked, globalWait := loginLimit.globallyLocked()
	if ipLocked, ipWait := loginLimit.perIPLocked(clientIP(r)); ipLocked {
		writeErr(w, 429, fmt.Sprintf("시도가 너무 잦습니다(IP 잠금 %s). 잠시 후 다시 시도하세요", ipWait.Truncate(time.Second)))
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, "요청 형식 오류")
		return
	}
	if req.Username != "POJUN" && req.Username != "ARTEX" { // v0.4.19 이름 변경: 옛 사용자 이름 호환
		writeErr(w, 401, "사용자 이름 또는 비밀번호가 틀립니다")
		return
	}
	hash, ok, err := pg.GetSetting(authPassKey)
	if err != nil {
		writeErr(w, 503, errDataSourceUnavailable)
		return
	}
	if !ok || hash == "" {
		writeErr(w, 403, "비밀번호가 초기화되지 않았습니다. 먼저 비밀번호를 설정하세요")
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.Password)); err != nil {
		if globalLocked {
			// 전역 잠금 중: 틀린 비밀번호는 IP별 실패만 기록하고 429(전역 잠금은 연장하지 않아 공격자가 쓰레기
			// 요청으로 영구 갱신하는 것을 방지). 올바른 비밀번호는 위 경로에서 이미 통과.
			loginLimit.recordFail(clientIP(r))
			time.Sleep(loginFailureMinDelay)
			writeErr(w, 429, fmt.Sprintf("시도가 너무 잦습니다(전역 잠금 %s) — 올바른 비밀번호는 다음 시도에서 허용됩니다", globalWait.Truncate(time.Second)))
			return
		}
		loginGuard(w, r, "login-fail")
		writeErr(w, 401, "사용자 이름 또는 비밀번호가 틀립니다")
		return
	}
	// 둘째 요소: 비밀번호가 맞아도 로그인 성공은 아니다. TOTP가 켜져 있으면 JWT를 발급하지 않고
	// 로그인 실패 카운트도 안 지우며, 5분짜리 불투명 챌린지 티켓만 보낸다(pojun_mfa Cookie).
	ip := clientIP(r)
	state, stateErr := s.totp.snapshot()
	if stateErr != nil {
		log.Printf("[auth] TOTP 상태 읽기 실패: %v", stateErr)
		writeErr(w, http.StatusServiceUnavailable, "2차 인증 상태를 사용할 수 없습니다. 잠시 후 다시 시도하세요")
		return
	}
	if state.Enabled {
		token, ok := s.mfaChallenges.create(ip, r.UserAgent(), state.Epoch, time.Now())
		if !ok {
			writeErr(w, http.StatusServiceUnavailable, "로그인 챌린지 생성 실패. 잠시 후 다시 시도하세요")
			return
		}
		s.setMFACookie(w, r, token)
		logMFAAudit("challenge_created", ip, "")
		writeJSON(w, 200, map[string]any{
			"mfa_required": true,
			"methods":      []string{"totp", "recovery"},
			"expires_in":   int(mfaChallengeTTL / time.Second),
		})
		return
	}
	loginLimit.recordSuccess(ip)
	tok, err := signJWT(s.currentJWTKey())
	if err != nil {
		writeErr(w, 500, "token 생성 실패")
		return
	}
	writeJSON(w, 200, map[string]any{"token": tok})
}
