package server

// 경로 접두(issue #34): 검증, 매칭, 벗기기, 빌드 산출물의 센티널 치환.
//
// Next의 basePath는 빌드 시점에 인라인되어 실행 중 바꿀 수 없고, 정적 export에는 Node 런타임도 없다.
// 그래서 빌드 때 basePath를 센티널 /__PJ_BASE__로 고정하고, Go가 서비스 시점에 텍스트 자원의
// 센티널을 현재 접두로 바꾸며(끄면 빈 문자열), 요청 시점에 adminGuard가 접두를 검사하고 벗겨
// 같은 out/을 루트 경로로 서비스한다.

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path"
	"strings"
)

// webBaseSentinel은 web/next.config.mjs의 PJ_BASE_SENTINEL, web/src/lib/base-path.ts의 문자열과
// 일치해야 한다. CI가 세 곳의 일치를 단언.
const webBaseSentinel = "__PJ_BASE__"

const webBaseSentinelPath = "/" + webBaseSentinel

var adminPrefixReserved = map[string]bool{
	"api": true, "_next": true, "login": true, "setup": true,
}

// validateAdminPrefix는 /[A-Za-z0-9_-]{3,64}만 받고 기존 라우트와 충돌하는 첫 구간은 거부.
// 접두는 「발견 불가능성」이지 인증 경계가 아니지만 명백한 자해 설정은 막아야 한다.
func validateAdminPrefix(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("접두사는 비어 있을 수 없습니다")
	}
	if !strings.HasPrefix(p, "/") {
		return "", errors.New("접두사는 /로 시작해야 합니다")
	}
	if strings.HasSuffix(p, "/") {
		return "", errors.New("접두사는 /로 끝날 수 없습니다")
	}
	if len(p) < 4 || len(p) > 65 {
		return "", errors.New("접두사 길이는 3–64자여야 합니다(선행 / 제외)")
	}
	for _, r := range p[1:] {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return "", errors.New("접두사는 문자, 숫자, _, -만 허용됩니다")
	}
	first := strings.ToLower(strings.SplitN(strings.TrimPrefix(p, "/"), "/", 2)[0])
	if adminPrefixReserved[first] {
		return "", fmt.Errorf("접두사 첫 구간 %q이(가) 기존 라우트와 충돌합니다. 다른 것으로 바꾸세요", first)
	}
	return p, nil
}

func generateAdminPrefix() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "/p-" + hex.EncodeToString(buf), nil
}

// cleanAdminRequestPath는 이미 표준 형식인 경로만 받는다: /a 또는 /a/.
// 다른 형식(//, /./, /../)은 모두 거부해 정규화 차이로 접두 매칭을 우회하지 못하게 한다.
func cleanAdminRequestPath(p string) (string, bool) {
	if p == "" || !strings.HasPrefix(p, "/") || strings.ContainsRune(p, '\\') {
		return "", false
	}
	cp := path.Clean(p)
	if p != cp && p != cp+"/" {
		return "", false
	}
	return cp, true
}

func hasEncodedPathSeparator(r *http.Request) bool {
	escaped := strings.ToLower(r.URL.EscapedPath())
	return strings.Contains(escaped, "%2f") || strings.Contains(escaped, "%5c")
}

// matchAdminPrefix는 접두를 벗긴 경로(/로 시작)를 반환.
func matchAdminPrefix(p, prefix string) (string, bool) {
	if prefix == "" {
		return "", false
	}
	if p == prefix+"/" {
		return "/", true
	}
	if strings.HasPrefix(p, prefix+"/") {
		return p[len(prefix):], true
	}
	return "", false
}

// applyBasePrefix 2회 치환: 먼저 선행 슬래시 포함 전체 센티널, 그다음 맨 token.
// 접두를 끌 때는 이스케이프 형태(\\/, \/, \u002f + 센티널)도 먼저 지워야 한다: 이 접두 슬래시 자체가
// basePath에 속하며 Next는 basePath를 안 쓰면 보존하지 않아, 남기면 고립된 백슬래시나
// 프로토콜 상대 경로(//)가 생긴다. 비어 있지 않은 접두는 일반 2회 치환으로 올바른 형태가 나온다.
func applyBasePrefix(data []byte, prefix string) []byte {
	if !bytes.Contains(data, []byte(webBaseSentinel)) {
		return data
	}
	if prefix == "" {
		for _, esc := range []string{`\\/`, `\/`, `\u002f`, `\u002F`} {
			data = bytes.ReplaceAll(data, []byte(esc+webBaseSentinel), nil)
		}
	}
	out := bytes.ReplaceAll(data, []byte(webBaseSentinelPath), []byte(prefix))
	bare := strings.TrimPrefix(prefix, "/")
	out = bytes.ReplaceAll(out, []byte(webBaseSentinel), []byte(bare))
	return out
}

// prefixLocationWriter는 접두가 켜졌을 때 루트 상대 Location에 접두를 붙인다.
// Flush/Unwrap/Hijack을 반드시 그대로 전달: SSE, http.ResponseController, 연결 하이재킹이 모두 의존.
type prefixLocationWriter struct {
	http.ResponseWriter
	prefix string
}

func (w *prefixLocationWriter) rewriteLocation() {
	loc := w.Header().Get("Location")
	if loc == "" || !strings.HasPrefix(loc, "/") || strings.HasPrefix(loc, "//") {
		return
	}
	if loc == w.prefix || strings.HasPrefix(loc, w.prefix+"/") {
		return
	}
	w.Header().Set("Location", w.prefix+loc)
}

func (w *prefixLocationWriter) WriteHeader(code int) {
	w.rewriteLocation()
	w.ResponseWriter.WriteHeader(code)
}

func (w *prefixLocationWriter) Write(b []byte) (int, error) {
	w.rewriteLocation()
	return w.ResponseWriter.Write(b)
}

func (w *prefixLocationWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *prefixLocationWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *prefixLocationWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("현재 ResponseWriter는 Hijack을 지원하지 않습니다")
	}
	return h.Hijack()
}

// prepareAdminPrefix는 검증/벗기기를 수행. stop=true면 응답을 이미 썼음.
func (s *Server) prepareAdminPrefix(p adminPolicy, w http.ResponseWriter, r *http.Request) (r2 *http.Request, w2 http.ResponseWriter, stop bool) {
	prefix := p.Prefix
	if prefix == "" {
		adminNotFound(w)
		return nil, nil, true
	}
	if hasEncodedPathSeparator(r) {
		adminNotFound(w)
		return nil, nil, true
	}
	cp, ok := cleanAdminRequestPath(r.URL.Path)
	if !ok {
		adminNotFound(w)
		return nil, nil, true
	}
	if r.URL.Path == prefix {
		target := prefix + "/"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
		return nil, nil, true
	}
	var rest string
	if cp == prefix {
		rest = "/" // 원래 경로는 prefix + "/"
	} else {
		var matched bool
		rest, matched = matchAdminPrefix(cp, prefix)
		if !matched {
			adminNotFound(w)
			return nil, nil, true
		}
	}
	r2 = r.Clone(r.Context())
	r2.URL.Path = rest
	if raw := r.URL.RawPath; raw != "" {
		if strings.HasPrefix(raw, prefix+"/") {
			r2.URL.RawPath = raw[len(prefix):]
		} else {
			r2.URL.RawPath = ""
		}
	}
	return r2, &prefixLocationWriter{ResponseWriter: w, prefix: prefix}, false
}

func adminNotFound(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "404 page not found", http.StatusNotFound)
}
