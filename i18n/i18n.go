// Package i18n은 사용자에게 보이는 메시지의 다국어 카탈로그(v0.4.138)를 제공한다.
//
// 단일 원천은 이 디렉터리의 locales/*.json이며, 프런트엔드 사전은 scripts/sync-i18n.mjs가
// 여기서 web/src/lib/i18n/dictionaries/로 동기화한다. 키는 「영역.페이지.요소」 평면 이름이고
// 값은 {name} 보간 자리표시자를 지원한다.
//
// 대체 순서: 요청 locale → en → zh-CN → 키 이름. 키가 없어도 오류가 나지 않는다 — 이것이
// 「업데이트해도 초기화 안 되고 번역 동기화가 끊기지 않는」 장치다.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed locales/*.json
var dictFS embed.FS

var (
	dicts   map[string]map[string]string
	loaded  bool
	loadMu  chan struct{} = make(chan struct{}, 1)
)

// NormalizeLocale은 임의의 언어 식별자를 지원 locale(zh-CN/en/ru/ja/ko)로 정규화한다.
// 모르는 언어는 빈 문자열.
func NormalizeLocale(v string) string {
	v = strings.TrimSpace(strings.ToLower(strings.ReplaceAll(v, "_", "-")))
	switch {
	case v == "", v == "zh", strings.HasPrefix(v, "zh"):
		return "zh-CN"
	case strings.HasPrefix(v, "en"):
		return "en"
	case strings.HasPrefix(v, "ru"):
		return "ru"
	case strings.HasPrefix(v, "ja"):
		return "ja"
	case strings.HasPrefix(v, "ko"):
		return "ko"
	}
	return ""
}

// Supported는 지원 locale을 나열한다(안정 순서, zh-CN이 처음).
func Supported() []string {
	return []string{"zh-CN", "en", "ru", "ja", "ko"}
}

func load() error {
	loadMu <- struct{}{}
	defer func() { <-loadMu }()
	if loaded {
		return nil
	}
	dicts = map[string]map[string]string{}
	for _, loc := range Supported() {
		raw, err := dictFS.ReadFile("locales/" + loc + ".json")
		if err != nil {
			continue
		}
		m := map[string]string{}
		if err := json.Unmarshal(raw, &m); err != nil {
			return fmt.Errorf("i18n: %s 파싱 실패: %w", loc, err)
		}
		dicts[loc] = m
	}
	loaded = true
	return nil
}

// T는 locale의 문구를 가져온다({name} 보간). 대체 순서: locale → en → zh-CN → key.
func T(locale, key string, args ...any) string {
	if err := load(); err != nil {
		return fallback(key, args)
	}
	loc := NormalizeLocale(locale)
	if loc == "" {
		loc = "zh-CN"
	}
	msg := lookup(loc, key)
	if msg == "" {
		msg = lookup("en", key)
	}
	if msg == "" {
		msg = lookup("zh-CN", key)
	}
	if msg == "" {
		return fallback(key, args)
	}
	return interpolate(msg, args)
}

func lookup(locale, key string) string {
	if m, ok := dicts[locale]; ok {
		return m[key]
	}
	return ""
}

func fallback(key string, args []any) string {
	if len(args) == 0 {
		return key
	}
	return interpolate(key, args)
}

// interpolate는 {name}과 순서형 {} 두 자리표시를 지원한다. args는 짝수 개의 "name,value" 쌍
// 또는 순서대로의 값(fmt 스타일과의 호환 사용은 호출 측이 보장).
func interpolate(msg string, args []any) string {
	if len(args) == 0 {
		return msg
	}
	// 짝수 개 인자는 키-값 쌍으로 처리: {name} 자리표시.
	if len(args)%2 == 0 {
		pairs := true
		for i := 0; i < len(args); i += 2 {
			if _, ok := args[i].(string); !ok {
				pairs = false
				break
			}
		}
		if pairs {
			for i := 0; i < len(args); i += 2 {
				msg = strings.ReplaceAll(msg, "{"+args[i].(string)+"}", fmt.Sprint(args[i+1]))
			}
			return msg
		}
	}
	// 순서형 {}: 나타나는 순서대로 치환.
	for _, a := range args {
		msg = strings.Replace(msg, "{}", fmt.Sprint(a), 1)
	}
	return msg
}
