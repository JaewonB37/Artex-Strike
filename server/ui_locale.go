package server

// 인터페이스 언어의 인스턴스 수준 영속화와 캐시(v0.4.138):
//   - settings 테이블의 ui_locale 행이 진실 원본(업그레이드/업데이트가 절대 안 건드림);
//   - Server.uiLocaleLoc 원자 캐시, putSettings 저장 후 즉시 새로고침;
//   - install.sh가 config.json ui.locale을 쓰고 server 시작 때 테이블에 값이 없으면 한 번 심음.
//
// 미설정 때 기본 ko(한국어판 포크: 기본 UI 언어는 한국어).

import (
	"os"
	"strings"
	"sync/atomic"

	"github.com/chu0119/pojun/i18n"
)

var uiLocaleLoc atomic.Value // string

func (s *Server) uiLocale() string {
	if v, ok := uiLocaleLoc.Load().(string); ok && v != "" {
		return v
	}
	return "ko" // 한국어판 포크 기본값
}

func (s *Server) setUILocale(v string) {
	if v = i18n.NormalizeLocale(v); v != "" {
		uiLocaleLoc.Store(v)
	}
}

// seedUILocaleFromConfig는 시작 때 settings 테이블에 ui_locale이 없고 config.json에
// ui.locale이 있으면 한 번 심음(첫 설치 언어 선택의 반영 경로). 이후는 settings 테이블 기준.
// 환경 변수 POJUN_UI_LOCALE이 config 파일보다 우선(컨테이너 배치에서 파일 수정 없이 언어 선택).
func (s *Server) seedUILocaleFromConfig(cfgLocale string) {
	if v := strings.TrimSpace(os.Getenv("POJUN_UI_LOCALE")); v != "" {
		cfgLocale = v
	}
	if strings.TrimSpace(cfgLocale) == "" {
		return
	}
	if _, ok, _ := s.m.pg.GetSetting("ui_locale"); !ok {
		if loc := i18n.NormalizeLocale(cfgLocale); loc != "" {
			_ = s.m.pg.SetSetting("ui_locale", loc)
			s.setUILocale(loc)
		}
	}
}
