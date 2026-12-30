package server

// 관리 면 강화 API: GET / PUT /api/admin/hardening.
//
// PUT /api/settings를 재사용하지 않는다: 경계 변경은 현재 비밀번호를 요구(탈취된 세션이 Host/접두를
// 끄는 것 방지)하며, 700줄 넘는 putSettings 구조체를 건드리지 않기 위해서다. 저장 성공 후 스냅샷을 즉시 재구축.

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func (s *Server) adminHardeningGet(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, http.StatusServiceUnavailable, "관리자 백엔드 데이터 소스(PostgreSQL)가 연결되지 않았습니다")
		return
	}
	p, err := s.loadAdminPolicy()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, errDataSourceUnavailable)
		return
	}
	host, _ := s.effectiveRequestHost(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"path_prefix_enabled": p.PrefixEnabled,
		"path_prefix":         p.RawPrefix,
		"host_allow_enabled":  p.HostsEnabled,
		"host_allowlist":      p.RawHosts,
		"current_host":        host,
		"prefix_effective":    p.PrefixEnabled && p.Prefix != "",
	})
}

type adminHardeningRequest struct {
	CurrentPassword string `json:"current_password"`
	// 「미제출」과 「명시적 비움」을 구분하려고 포인터를 쓴다.
	PathPrefixEnabled     *bool   `json:"path_prefix_enabled"`
	PathPrefix            *string `json:"path_prefix"`
	HostAllowEnabled      *bool   `json:"host_allow_enabled"`
	HostAllowlist         *string `json:"host_allowlist"`
	ConfirmExcludeCurrent bool    `json:"confirm_exclude_current"`
}

func (s *Server) adminHardeningPut(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.pg == nil {
		writeErr(w, http.StatusServiceUnavailable, "관리자 백엔드 데이터 소스(PostgreSQL)가 연결되지 않았습니다")
		return
	}
	var req adminHardeningRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "요청 형식 오류")
		return
	}
	if !s.reauthAdminPassword(w, r, req.CurrentPassword) {
		return
	}
	pg := s.m.pg
	cur, err := s.loadAdminPolicy()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, errDataSourceUnavailable)
		return
	}
	next := cur
	if req.PathPrefix != nil {
		next.RawPrefix = strings.TrimSpace(*req.PathPrefix)
	}
	if req.PathPrefixEnabled != nil {
		next.PrefixEnabled = *req.PathPrefixEnabled
	}
	if next.RawPrefix == "" {
		next.Prefix = ""
	} else {
		validated, validateErr := validateAdminPrefix(next.RawPrefix)
		if validateErr != nil {
			writeErr(w, http.StatusBadRequest, "경로 접두사가 잘못되었습니다: "+validateErr.Error())
			return
		}
		next.Prefix = validated
	}
	if next.PrefixEnabled && next.Prefix == "" {
		writeErr(w, http.StatusBadRequest, "경로 접두사를 활성화하려면 올바른 접두사를 제공해야 합니다")
		return
	}
	if req.HostAllowlist != nil {
		next.RawHosts = strings.TrimSpace(*req.HostAllowlist)
		rules, parseErr := parseHostAllowlist(next.RawHosts)
		if parseErr != nil {
			writeErr(w, http.StatusBadRequest, "Host 화이트리스트가 잘못되었습니다: "+parseErr.Error())
			return
		}
		next.Hosts = rules
	}
	if req.HostAllowEnabled != nil {
		next.HostsEnabled = *req.HostAllowEnabled
	}
	if next.HostsEnabled {
		if len(next.Hosts) == 0 {
			writeErr(w, http.StatusBadRequest, "Host 화이트리스트를 활성화하려면 최소 한 개의 규칙이 필요합니다")
			return
		}
		host, ok := s.effectiveRequestHost(r)
		if !ok || !next.allowsHost(host) {
			if !req.ConfirmExcludeCurrent {
				shown := host
				if shown == "" {
					shown = "해석할 수 없습니다"
				}
				writeErr(w, http.StatusBadRequest,
					fmt.Sprintf("현재 접근 중인 Host(%s)가 새 목록에 없습니다. 저장하면 접근할 수 없게 됩니다. 먼저 추가하거나 confirm_exclude_current=true를 넘기세요", shown))
				return
			}
		}
	}
	// 네 키는 같은 출처여야 한다: 하나라도 쓰기에 실패하면 저장 전 스냅샷으로 롤백하고 다시 로드해,
	// 「API는 오류인데 DB에는 반쪽 새 설정이 있고 재시작 후 적용」되는 분리 상태를 피한다.
	rollback := func() {
		_ = pg.SetSetting(adminPrefixEnabledKey, boolStr(cur.PrefixEnabled))
		_ = pg.SetSetting(adminPrefixKey, cur.RawPrefix)
		_ = pg.SetSetting(adminHostsEnabledKey, boolStr(cur.HostsEnabled))
		_ = pg.SetSetting(adminHostsKey, cur.RawHosts)
		s.reloadAdminGuard()
	}
	if err := pg.SetSetting(adminPrefixEnabledKey, boolStr(next.PrefixEnabled)); err != nil {
		rollback()
		writeInternalError(w, "admin.hardening.prefix_enabled", err)
		return
	}
	if err := pg.SetSetting(adminPrefixKey, next.RawPrefix); err != nil {
		rollback()
		writeInternalError(w, "admin.hardening.prefix", err)
		return
	}
	if err := pg.SetSetting(adminHostsEnabledKey, boolStr(next.HostsEnabled)); err != nil {
		rollback()
		writeInternalError(w, "admin.hardening.hosts_enabled", err)
		return
	}
	if err := pg.SetSetting(adminHostsKey, next.RawHosts); err != nil {
		rollback()
		writeInternalError(w, "admin.hardening.hosts_list", err)
		return
	}
	s.reloadAdminGuard()
	loginLimit.recordSuccess(clientIP(r))
	host, _ := s.effectiveRequestHost(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"settings": map[string]any{
			"path_prefix_enabled": next.PrefixEnabled,
			"path_prefix":         next.RawPrefix,
			"host_allow_enabled":  next.HostsEnabled,
			"host_allowlist":      next.RawHosts,
		},
		"current_host":     host,
		"prefix_effective": next.PrefixEnabled && next.Prefix != "",
		"needs_restart":    false,
	})
}

// reauthAdminPassword는 현재 관리자 비밀번호를 확인하며 실패하면 직접 응답을 쓰고 false를 반환.
// 성공 때 recordSuccess를 하지 않는다: 호출 측이 작업 전체 성공 뒤 카운트를 지워, 「비밀번호는 맞고
// 둘째 요소가 틀림」이 성공 로그인으로 취급되는 것을 피한다.
func (s *Server) reauthAdminPassword(w http.ResponseWriter, r *http.Request, password string) bool {
	if strings.TrimSpace(password) == "" {
		writeErr(w, http.StatusBadRequest, "현재 관리자 비밀번호를 입력해야 합니다")
		return false
	}
	if s.m == nil || s.m.pg == nil {
		writeErr(w, http.StatusServiceUnavailable, "관리자 백엔드 데이터 소스(PostgreSQL)가 연결되지 않았습니다")
		return false
	}
	ip := clientIP(r)
	if ok, wait := loginLimit.allow(ip); !ok {
		log.Printf("[admin] 비밀번호 재인증 속도 제한 ip=%s 남음=%s", ip, wait.Truncate(time.Second))
		writeErr(w, http.StatusTooManyRequests, "시도가 너무 잦습니다. 잠시 후 다시 시도하세요")
		return false
	}
	hash, ok, err := s.m.pg.GetSetting(authPassKey)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, errDataSourceUnavailable)
		return false
	}
	if !ok || hash == "" {
		writeErr(w, http.StatusForbidden, "비밀번호가 초기화되지 않았습니다. 먼저 비밀번호를 설정하세요")
		return false
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil {
		loginLimit.recordFail(ip)
		log.Printf("[admin] 비밀번호 재인증 실패 ip=%s", ip)
		time.Sleep(loginFailureMinDelay)
		writeErr(w, http.StatusUnauthorized, "현재 비밀번호가 틀립니다")
		return false
	}
	return true
}
