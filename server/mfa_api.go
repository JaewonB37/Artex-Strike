package server

// TOTP의 HTTP 면: 로그인 2단계와 관리 엔드포인트(issue #34).
//
// /api/auth/mfa/verify는 requireAuth의 /api/auth/* 면제 안에 있고 챌린지 Cookie만 인정.
// /api/mfa/*는 면제 안이 아니라 자동으로 requireAuth 보호를 받으며, must-change(pcr) 중에는
// passwordChangeAllowed가 거부 — 첫 로그인은 비밀번호를 먼저 바꾼 뒤 바인딩해야 함.

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const mfaCookieName = "pojun_mfa"

// requestIsHTTPS는 이번 요청이 HTTPS인지 판정: 직접 TLS 또는 신뢰 리버스 프록시가 전달한
// X-Forwarded-Proto(의미는 securityHeaders의 HSTS 판정과 동일).
func requestIsHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) mfaCookiePath() string {
	p := s.currentAdminPolicy()
	if p.PrefixEnabled && p.Prefix != "" {
		return p.Prefix + "/api/auth/mfa"
	}
	return "/api/auth/mfa"
}

func (s *Server) setMFACookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     mfaCookieName,
		Value:    token,
		Path:     s.mfaCookiePath(),
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(mfaChallengeTTL / time.Second),
	})
}

func (s *Server) clearMFACookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     mfaCookieName,
		Value:    "",
		Path:     s.mfaCookiePath(),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}

func (s *Server) mfaStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.totp.snapshot()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "2차 인증 상태를 사용할 수 없습니다")
		return
	}
	out := map[string]any{
		"enabled":                  st.Enabled,
		"recovery_codes_remaining": st.RecoveryRemaining,
	}
	if st.BoundAt != "" {
		out["bound_at"] = st.BoundAt
	}
	writeJSON(w, http.StatusOK, out)
}

// verifyMFACredential은 현재 요소(TOTP 코드 또는 복구 코드)를 검사. 실패하면 직접 응답.
// 성공 때 recordSuccess 안 함: 호출 측이 작업 전체 완료 후 카운트 지움.
func (s *Server) verifyMFACredential(w http.ResponseWriter, r *http.Request, code, recoveryCode string) bool {
	code = strings.TrimSpace(code)
	recoveryCode = strings.TrimSpace(recoveryCode)
	if code == "" && recoveryCode == "" {
		writeErr(w, http.StatusBadRequest, "인증 코드 또는 복구 코드를 입력하세요")
		return false
	}
	var ok bool
	var err error
	if recoveryCode != "" {
		_, ok, err = s.totp.verifyRecovery(recoveryCode)
	} else {
		_, ok, err = s.totp.verifyCode(code, time.Now())
	}
	if err != nil {
		log.Printf("[mfa] 검증 상태 사용 불가: %v", err)
		writeErr(w, http.StatusServiceUnavailable, "2차 인증을 일시적으로 사용할 수 없습니다")
		return false
	}
	if !ok {
		ip := clientIP(r)
		loginLimit.recordFail(ip)
		globalLocked, _ := loginLimit.globallyLocked()
		logMFAAudit("verify_failed", ip, "")
		time.Sleep(loginFailureMinDelay)
		if globalLocked {
			writeErr(w, http.StatusTooManyRequests, "시도가 너무 잦습니다. 잠시 후 다시 시도하세요")
			return false
		}
		writeErr(w, http.StatusUnauthorized, "인증 코드 또는 복구 코드가 틀립니다")
		return false
	}
	return true
}

func (s *Server) mfaSetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		Code            string `json:"code"`
		RecoveryCode    string `json:"recovery_code"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "요청 형식 오류")
		return
	}
	if !s.reauthAdminPassword(w, r, req.CurrentPassword) {
		return
	}
	st, err := s.totp.snapshot()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "2차 인증 상태를 사용할 수 없습니다")
		return
	}
	if st.Enabled {
		// 재바인딩은 먼저 현재 요소를 통과해야 함. 탈취 세션의 조용한 교체 방지.
		if !s.verifyMFACredential(w, r, req.Code, req.RecoveryCode) {
			return
		}
	}
	secret, err := generateTOTPSecret()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "키 생성 실패")
		return
	}
	if err := s.totp.setPending(secret, time.Now()); err != nil {
		log.Printf("[mfa] 확인 대기 키 저장 실패: %v", err)
		writeErr(w, http.StatusInternalServerError, "바인딩 상태 저장 실패")
		return
	}
	uri := otpauthURI(secret)
	qr, err := qrPNGDataURL(uri)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "QR 코드 생성 실패")
		return
	}
	loginLimit.recordSuccess(clientIP(r))
	logMFAAudit("setup", clientIP(r), "")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"secret":          secret,
		"otpauth_uri":     uri,
		"qr_png_data_url": qr,
	})
}

func (s *Server) mfaEnable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		Code            string `json:"code"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "요청 형식 오류")
		return
	}
	if !s.reauthAdminPassword(w, r, req.CurrentPassword) {
		return
	}
	codes, err := s.totp.enable(strings.TrimSpace(req.Code), time.Now())
	if err != nil {
		switch {
		case errors.Is(err, errTOTPNoPending), errors.Is(err, errTOTPPendingExpired):
			writeErr(w, http.StatusConflict, err.Error())
		case errors.Is(err, errTOTPCode):
			ip := clientIP(r)
			loginLimit.recordFail(ip)
			logMFAAudit("enable_failed", ip, "")
			time.Sleep(loginFailureMinDelay)
			writeErr(w, http.StatusUnauthorized, "인증 코드가 틀립니다")
		default:
			log.Printf("[mfa] 활성화 실패: %v", err)
			writeErr(w, http.StatusServiceUnavailable, "2차 인증 상태 저장 실패")
		}
		return
	}
	if err := s.rotateJWTKey(); err != nil {
		log.Printf("[mfa] 활성화 후 JWT key 회전 실패: %v(이전 세션은 여전히 유효하니 서비스를 재시작하세요)", err)
	}
	tok, err := signJWT(s.currentJWTKey())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "token 생성 실패")
		return
	}
	loginLimit.recordSuccess(clientIP(r))
	logMFAAudit("enabled", clientIP(r), "")
	s.clearMFACookie(w)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"recovery_codes": codes,
		"token":          tok,
	})
}

func (s *Server) mfaDisable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		Code            string `json:"code"`
		RecoveryCode    string `json:"recovery_code"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "요청 형식 오류")
		return
	}
	if !s.reauthAdminPassword(w, r, req.CurrentPassword) {
		return
	}
	st, err := s.totp.snapshot()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "2차 인증 상태를 사용할 수 없습니다")
		return
	}
	if !st.Enabled {
		writeErr(w, http.StatusConflict, "TOTP가 활성화되지 않았습니다")
		return
	}
	if !s.verifyMFACredential(w, r, req.Code, req.RecoveryCode) {
		return
	}
	if err := s.totp.disable(); err != nil {
		log.Printf("[mfa] 상태 삭제 실패: %v", err)
		writeErr(w, http.StatusInternalServerError, "2차 인증 끄기 실패")
		return
	}
	if err := s.rotateJWTKey(); err != nil {
		log.Printf("[mfa] 끈 뒤 JWT key 회전 실패: %v(이전 세션은 여전히 유효하니 서비스를 재시작하세요)", err)
	}
	tok, err := signJWT(s.currentJWTKey())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "token 생성 실패")
		return
	}
	loginLimit.recordSuccess(clientIP(r))
	logMFAAudit("disabled", clientIP(r), "")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "token": tok})
}

func (s *Server) mfaRegenerateRecovery(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		Code            string `json:"code"`
		RecoveryCode    string `json:"recovery_code"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "요청 형식 오류")
		return
	}
	if !s.reauthAdminPassword(w, r, req.CurrentPassword) {
		return
	}
	st, err := s.totp.snapshot()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "2차 인증 상태를 사용할 수 없습니다")
		return
	}
	if !st.Enabled {
		writeErr(w, http.StatusConflict, "TOTP가 활성화되지 않았습니다")
		return
	}
	if !s.verifyMFACredential(w, r, req.Code, req.RecoveryCode) {
		return
	}
	codes, err := s.totp.regenerateRecovery(time.Now())
	if err != nil {
		log.Printf("[mfa] 복구 코드 재생성 실패: %v", err)
		writeErr(w, http.StatusInternalServerError, "복구 코드 재생성 실패")
		return
	}
	loginLimit.recordSuccess(clientIP(r))
	logMFAAudit("recovery_regenerated", clientIP(r), "")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "recovery_codes": codes})
}

// authMFAVerify는 로그인 2단계. pojun_mfa 챌린지 Cookie만 인정하고 Authorization/pojun_token은
// 받지 않으며 성공해야 정식 JWT 발급.
func (s *Server) authMFAVerify(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if ok, wait := loginLimit.allow(ip); !ok {
		log.Printf("[auth] MFA 검증 속도 제한 ip=%s 남음=%s", ip, wait.Truncate(time.Second))
		writeErr(w, http.StatusTooManyRequests, "시도가 너무 잦습니다. 잠시 후 다시 시도하세요")
		return
	}
	var req struct {
		Code         string `json:"code"`
		RecoveryCode string `json:"recovery_code"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "요청 형식 오류")
		return
	}
	code := strings.TrimSpace(req.Code)
	recoveryCode := strings.TrimSpace(req.RecoveryCode)
	if code == "" && recoveryCode == "" {
		writeErr(w, http.StatusBadRequest, "인증 코드 또는 복구 코드를 입력하세요")
		return
	}
	cookie, err := r.Cookie(mfaCookieName)
	if err != nil || cookie.Value == "" {
		writeErr(w, http.StatusUnauthorized, "다시 로그인하세요")
		return
	}
	ch, ok := s.mfaChallenges.get(cookie.Value, time.Now())
	if !ok {
		s.clearMFACookie(w)
		writeErr(w, http.StatusUnauthorized, "로그인 검증이 만료되었습니다. 다시 로그인하세요")
		return
	}
	if ch.ip != ip || ch.uaHash != hashMFAUA(r.UserAgent()) {
		s.mfaChallenges.delete(cookie.Value)
		s.clearMFACookie(w)
		writeErr(w, http.StatusUnauthorized, "다시 로그인하세요")
		return
	}
	st, err := s.totp.snapshot()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "2차 인증 상태를 사용할 수 없습니다")
		return
	}
	if !st.Enabled || st.Epoch != ch.epoch {
		s.mfaChallenges.delete(cookie.Value)
		s.clearMFACookie(w)
		writeErr(w, http.StatusUnauthorized, "로그인 검증이 무효가 되었습니다. 다시 로그인하세요")
		return
	}
	var remaining int
	if recoveryCode != "" {
		remaining, ok, err = s.totp.verifyRecovery(recoveryCode)
	} else {
		remaining, ok, err = s.totp.verifyCode(code, time.Now())
	}
	if err != nil {
		log.Printf("[mfa] 로그인 검증 상태 사용 불가: %v", err)
		writeErr(w, http.StatusServiceUnavailable, "2차 인증을 일시적으로 사용할 수 없습니다")
		return
	}
	if !ok {
		attempts, deleted := s.mfaChallenges.fail(cookie.Value)
		loginLimit.recordFail(ip)
		globalLocked, _ := loginLimit.globallyLocked()
		logMFAAudit("verify_failed", ip, "")
		time.Sleep(loginFailureMinDelay)
		if deleted {
			s.clearMFACookie(w)
		}
		if globalLocked {
			writeErr(w, http.StatusTooManyRequests, "시도가 너무 잦습니다. 잠시 후 다시 시도하세요")
			return
		}
		msg := "인증 코드 또는 복구 코드가 틀립니다"
		if deleted {
			msg = "검증 실패 횟수가 너무 많습니다. 다시 로그인하세요"
		} else {
			msg = msg + "(남은 " + strconv.Itoa(mfaChallengeMaxTries-attempts) + " 회)"
		}
		writeErr(w, http.StatusUnauthorized, msg)
		return
	}
	s.mfaChallenges.delete(cookie.Value)
	s.clearMFACookie(w)
	loginLimit.recordSuccess(ip)
	tok, err := signJWT(s.currentJWTKey())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "token 생성 실패")
		return
	}
	out := map[string]any{
		"token": tok,
	}
	if recoveryCode != "" {
		out["recovery_codes_remaining"] = remaining
	}
	writeJSON(w, http.StatusOK, out)
}
