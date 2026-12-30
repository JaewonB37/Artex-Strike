package server

// 관리 면 강화 설정(issue #34).
//
// 설정은 settings 테이블에 두며 네 항목이 독립 스위치. 미설정 = v0.12.5와 완전히 동일.
// 실행 중에는 adminGuard가 요청마다 atomic 스냅샷을 읽고 저장 후 reload하면 바로 적용, 라우트를 다시 만들지 않는다.
// 설정 키는 일부러 settingsPayload()에 넣지 않는다: 진단 패키지가 그대로 복사하며 Host 목록은 배치 토폴로지다.

import (
	"fmt"
	"log"
	"strings"
)

const (
	adminPrefixEnabledKey = "admin.path_prefix_enabled"
	adminPrefixKey        = "admin.path_prefix"
	adminHostsEnabledKey  = "admin.host_allow_enabled"
	adminHostsKey         = "admin.host_allowlist"
)

// adminPolicy는 한 번 로드한 불변 스냅샷. 영값 = 전부 끔.
type adminPolicy struct {
	HostsEnabled  bool
	Hosts         []hostRule
	RawHosts      string
	PrefixEnabled bool
	Prefix        string
	RawPrefix     string
}

// loadAdminPolicy는 DB에서 설정을 읽어 해석한다. DB 오류만 error를 반환하며,
// 항목이 불법이면 「켜져 있으나 규칙 없음」으로 처리(닫는 쪽으로 실패)하고 원인을 기록.
func (s *Server) loadAdminPolicy() (adminPolicy, error) {
	var p adminPolicy
	if s.m == nil || s.m.pg == nil {
		return p, nil
	}
	pg := s.m.pg
	enabledRaw, _, err := pg.GetSetting(adminHostsEnabledKey)
	if err != nil {
		return p, fmt.Errorf("%s 읽기: %w", adminHostsEnabledKey, err)
	}
	listRaw, _, err := pg.GetSetting(adminHostsKey)
	if err != nil {
		return p, fmt.Errorf("%s 읽기: %w", adminHostsKey, err)
	}
	p.HostsEnabled = enabledRaw == "1" || strings.EqualFold(enabledRaw, "true")
	p.RawHosts = strings.TrimSpace(listRaw)

	prefixEnabledRaw, _, err := pg.GetSetting(adminPrefixEnabledKey)
	if err != nil {
		return p, fmt.Errorf("%s 읽기: %w", adminPrefixEnabledKey, err)
	}
	prefixRaw, _, err := pg.GetSetting(adminPrefixKey)
	if err != nil {
		return p, fmt.Errorf("%s 읽기: %w", adminPrefixKey, err)
	}
	p.PrefixEnabled = prefixEnabledRaw == "1" || strings.EqualFold(prefixEnabledRaw, "true")
	p.RawPrefix = strings.TrimSpace(prefixRaw)
	if p.RawPrefix != "" {
		if validated, validateErr := validateAdminPrefix(p.RawPrefix); validateErr != nil {
			// 켜져 있으나 불법: 닫는 쪽으로 실패(루프백 헬스 체크 외 모두 404), 로그에 명시.
			log.Printf("[admin] 경로 접두사 설정이 잘못됨(모든 경로를 거부함): %v", validateErr)
			p.Prefix = ""
		} else {
			p.Prefix = validated
		}
	}
	rules, parseErr := parseHostAllowlist(p.RawHosts)
	if parseErr != nil {
		log.Printf("[admin] Host 화이트리스트 설정이 잘못됨(모든 Host를 거부함): %v", parseErr)
		p.Hosts = nil
		return p, nil
	}
	p.Hosts = rules
	return p, nil
}

// reloadAdminGuard는 스냅샷을 재구축. 읽기 실패면 옛 스냅샷 유지(서비스가 이미 돌고 있어,
// DB가 한 번 흔들렸다고 켜진 Host 검증을 조용히 끄면 안 된다).
func (s *Server) reloadAdminGuard() {
	p, err := s.loadAdminPolicy()
	if err != nil {
		log.Printf("[admin] 강화 설정 재로드 실패, 이전 스냅샷 유지: %v", err)
		return
	}
	s.adminCfg.Store(p)
}

// currentAdminPolicy는 현재 스냅샷 반환. 테스트의 &Server{}나 로드한 적 없으면 전부 끔.
func (s *Server) currentAdminPolicy() adminPolicy {
	if v, ok := s.adminCfg.Load().(adminPolicy); ok {
		return v
	}
	return adminPolicy{}
}

// webuiPrefixFor는 webuiHandler에 요청별 접두 읽기 함수를 준다(issue #34).
func (s *Server) webuiPrefixFor() string {
	p := s.currentAdminPolicy()
	if p.PrefixEnabled {
		return p.Prefix
	}
	return ""
}
