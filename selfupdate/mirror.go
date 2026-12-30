package selfupdate

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// 이 파일은 release 자산의 미러 가속 계층을 구현한다(issue #104: 중국 내 약한 망에서 github.com 직접
// 연결이 자주 방해받으며, 커뮤니티 리버스 프록시 미러 gh-proxy / ghproxy 류 접두가 대용량 다운로드
// 성공률을 크게 높임).
//
// 보안 경계(무결성 기준점은 약화하지 않음):
//   - SHA256SUMS는 항상 공식 출처이며 미러를 안 거친다 — 미러는 내용은 줄 수 있어도 공식 SUMS
//     검증을 통과하는 가짜 zip은 줄 수 없다.
//   - 미러 URL 허용 조건은 「미러 접두를 벗긴 원본 URL이 공식 도메인 화이트리스트를 통과」.
//     즉 미러는 원래 접근해야 할 GitHub 경로만 대리할 수 있고 임의 호스트를 가리킬 수 없다(SSRF 방지).
//   - 미러 후보는 HEAD 탐지 후 사용하며 모두 실패하면 공식 직접 연결로 되돌아가고, 어느 공익
//     사이트 하나에 하드코드로 의존하지 않는다(이런 사이트는 수명이 짧다).

// mirrorProbeTimeout은 미러 후보 하나의 HEAD 탐지 예산.
const mirrorProbeTimeout = 5 * time.Second

// builtinMirrorCandidates는 내장 탐지 표(2026-05 실측에서 비교적 안정적인 커뮤니티 리버스 프록시).
// 실행 시에는 사용자가 설정한 update_mirrors가 우선이며 여기는 설정이 없을 때의 대비 후보다.
var builtinMirrorCandidates = []string{
	// 중국 커뮤니티 프록시 (원본). 미국/한국에서는 GitHub에 직접 접속한다.
	// "https://gh-proxy.com",
	// "https://ghproxy.net",
	// "https://ghproxy.homeboyc.cn",
}

// BuiltinMirrors는 내장 미러 후보 표를 반환(설정 화면 표시와 업데이트 경로 대비용).
func BuiltinMirrors() []string {
	out := make([]string, len(builtinMirrorCandidates))
	copy(out, builtinMirrorCandidates)
	return out
}

type checkerKey struct{}

// checkURLCtx는 요청에 실린 검증기로 URL을 검사: 미러 다운로드 경로는 mirror 검증기를 걸고
// 나머지는 기본 공식 화이트리스트.
func checkURLCtx(ctx context.Context, u *url.URL) error {
	if fn, ok := ctx.Value(checkerKey{}).(func(*url.URL) error); ok && fn != nil {
		return fn(u)
	}
	return checkURL(u)
}

// mirrorChecker는 요청 ctx에 걸 검증기를 반환: 미러 호스트를 허용하되 경로에 공식 화이트리스트를
// 통과하는 원본 GitHub URL이 내장돼 있어야 함.
func mirrorChecker(mirror *url.URL) func(*url.URL) error {
	return func(u *url.URL) error {
		if err := checkURL(u); err == nil {
			return nil
		}
		if u.Scheme != "https" || !strings.EqualFold(u.Hostname(), mirror.Hostname()) {
			return fmt.Errorf("화이트리스트가 아니고 미러도 아닌 도메인 거부: %s", u.Hostname())
		}
		if _, err := embeddedGitHubURL(u); err != nil {
			return err
		}
		return nil
	}
}

// withChecker는 검증기를 ctx에 건다.
func withChecker(ctx context.Context, fn func(*url.URL) error) context.Context {
	return context.WithValue(ctx, checkerKey{}, fn)
}

// embeddedGitHubURL은 미러 URL 경로에서 내장된 원본 GitHub 주소를 벗겨 화이트리스트 검사를 한다.
// 미러 접두 조립은 https://<mirror>/https://github.com/... 이며 원본 주소가 경로에 그대로 나타난다.
func embeddedGitHubURL(u *url.URL) (*url.URL, error) {
	raw := u.String()
	i := strings.Index(raw[len(u.Scheme)+3:], "https://") // 미러 자체의 scheme+host 건너뜀
	if i < 0 {
		return nil, fmt.Errorf("미러 URL에 GitHub 원본 주소가 내장되어 있지 않음: %s", raw)
	}
	emb, err := url.Parse(raw[len(u.Scheme)+3+i:])
	if err != nil {
		return nil, fmt.Errorf("미러 URL의 내장 주소를 해석할 수 없음: %w", err)
	}
	if err := checkURL(emb); err != nil {
		return nil, err
	}
	return emb, nil
}

// assetURLCandidates는 zip 자산의 다운로드 후보 목록을 반환: 건강한 미러가 앞, 공식 출처가 대비.
// SHA256SUMS 등 작은 파일은 여기를 안 거친다(fetchSums는 항상 asset.URL 원본 공식 주소 사용).
func assetURLCandidates(ctx context.Context, c *http.Client, mirrors []string, a Asset) []string {
	urls := []string{a.URL}
	for _, m := range mirrors {
		m = strings.TrimRight(strings.TrimSpace(m), "/")
		if m == "" || !strings.HasPrefix(m, "https://") {
			continue
		}
		wrapped, err := mirrorWrap(m, a.URL)
		if err != nil {
			continue
		}
		urls = append(urls, wrapped)
	}
	return orderMirrorsFirst(ctx, c, urls)
}

// orderMirrorsFirst는 가벼운 탐지 한 번으로 건강한 후보를 앞에 둔다(공식 출처는 목록에 항상 있고
// 건강한 미러 뒤일 수 있음). 탐지가 모두 실패하면 원래 순서 유지(공식 우선).
func orderMirrorsFirst(ctx context.Context, c *http.Client, urls []string) []string {
	if len(urls) <= 1 {
		return urls
	}
	type probe struct {
		idx int
		ok  bool
	}
	ch := make(chan probe, len(urls)-1)
	for i, u := range urls[1:] {
		go func(idx int, u string) {
			ch <- probe{idx: idx, ok: probeMirror(ctx, c, u)}
		}(i, u)
	}
	healthy := make([]int, 0, len(urls)-1)
	for range urls[1:] {
		p := <-ch
		if p.ok {
			healthy = append(healthy, p.idx)
		}
	}
	if len(healthy) == 0 {
		return urls
	}
	out := make([]string, 0, len(urls))
	for _, idx := range healthy {
		out = append(out, urls[1+idx])
	}
	out = append(out, urls[0]) // 공식 출처 대비
	for i, u := range urls[1:] {
		isHealthy := false
		for _, idx := range healthy {
			if idx == i {
				isHealthy = true
				break
			}
		}
		if !isHealthy {
			out = append(out, u) // 탐지 실패한 미러는 맨 뒤, 순환 후보로는 여전히 사용
		}
	}
	return out
}

// probeMirror는 미러 후보에 HEAD를 보낸다: 2xx/3xx면 생존. 실패는 조용히(호출 측이 원래 순서로
// 되돌림), 미러 탐지는 mirrorProbeTimeout을 넘겨 주 흐름을 막지 않는다.
func probeMirror(ctx context.Context, c *http.Client, rawURL string) bool {
	mu, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	// 내장 원본 주소의 화이트리스트 통과는 탐지의 일부: 불법 우회는 바로 사망 판정.
	if _, err := embeddedGitHubURL(mu); err != nil {
		return false
	}
	pctx, cancel := context.WithTimeout(ctx, mirrorProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "pojun-selfupdate")
	req = req.WithContext(withChecker(pctx, mirrorChecker(mu)))
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.ReadFull(resp.Body, make([]byte, 1)) // 조금 소비해 탐지가 실제 왕복했는지 보장
	return resp.StatusCode >= 200 && resp.StatusCode < 400
}

// mirrorWrap은 공식 다운로드 주소를 미러 접두 형태로 감싸고 내장 주소의 합법성을 미리 검증.
func mirrorWrap(mirror, raw string) (string, error) {
	emb, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if err := checkURL(emb); err != nil {
		return "", err
	}
	mu, err := url.Parse(mirror)
	if err != nil || mu.Scheme != "https" || mu.Hostname() == "" {
		return "", fmt.Errorf("미러 접두사는 https://host 형식이어야 합니다")
	}
	return strings.TrimRight(mirror, "/") + "/" + raw, nil
}

// checkerForURL은 다운로드 요청의 검증기를 고른다(issue #161): 공식 화이트리스트 주소는 기본 검증,
// 미러 우회 주소(미러 host + 내장 GitHub 원본 주소)는 탐지와 같은 mirrorChecker —
// 탐지 정렬 때 미러 요청에 걸린 것이 이것이며, 다운로드가 GitHub 전용 검증을 쓰면 건강한 미러가 요청
// 전에 잘못 거부되어(「GitHub 아닌 도메인 거부」) 탐지와 다운로드가 모순된다. 우회 의미는 불변:
// 미러는 원래 접근해야 할 GitHub 경로만 대리하며 임의 호스트를 가리킬 수 없고, 내용 진위는 여전히
// SHA256 비교가 고정한다.
func checkerForURL(ctx context.Context, rawURL string) (context.Context, error) {
	// 호출 측이 검증기를 명시 설정했으면(테스트 전부 허용 / 상위가 이미 결정) 존중하고 URL로 추론하지 않음.
	if fn, ok := ctx.Value(checkerKey{}).(func(*url.URL) error); ok && fn != nil {
		return ctx, nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return ctx, err
	}
	if err := checkURL(u); err == nil {
		return ctx, nil
	}
	if _, gerr := embeddedGitHubURL(u); gerr != nil {
		return ctx, gerr
	}
	return withChecker(ctx, mirrorChecker(u)), nil
}
