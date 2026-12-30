package selfupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Repo는 릴리스 출처.
//
// 일부러 **런타임 설정 항목**이 아니라 빌드 시점 변수로 둔다: 업데이트 출처가 설정 가능하면 설정을
// 바꿀 수 있는 누구에게나 원격 코드 실행 통로를 주는 것이며, 침투 테스트 플랫폼에서는 열면 안 되는 구멍이다.
// 파생판/미러는 빌드 때 `-ldflags "-X github.com/chu0119/pojun/selfupdate.Repo=owner/name"`로
// 덮어써야 한다. 바뀌는 것은 산출물 자체이지 실행 중 조작 가능한 스위치가 아니다.
var Repo = "JaewonB37/Artex-Strike"

// githubToken is the optional GitHub API token for update checks. Set via
// SetGitHubToken; it only affects the JSON API (api.github.com), not the binary
// download path (release asset URLs are public).
var githubToken string

// SetGitHubToken sets the GitHub API token used for update checks. An empty
// string clears it (falls back to anonymous 60 req/hour).
func SetGitHubToken(token string) {
	githubToken = strings.TrimSpace(token)
}

func latestURL() string { return "https://api.github.com/repos/" + Repo + "/releases/latest" }

func tagURL(tag string) string {
	return "https://api.github.com/repos/" + Repo + "/releases/tags/" + tag
}

// allowedHosts는 업그레이드 경로가 접근할 수 있는 도메인을 제한. 아래 checkRedirect와 함께,
// 어느 홉이든 목록 밖 호스트로 리다이렉트되면 바로 실패 — DNS 오염/중간자가 바이너리를 바꿔치는 것을
// 막는 첫 관문이며 둘째는 SHA256SUMS 비교.
var allowedHosts = map[string]bool{
	"api.github.com":                       true,
	"github.com":                           true,
	"objects.githubusercontent.com":        true, // release 자산이 실제로 놓이는 객체 스토리지
	"release-assets.githubusercontent.com": true,
	"raw.githubusercontent.com":            true,
}

// Release는 GitHub Release에서 우리가 관심 있는 필드.
type Release struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	HTMLURL     string    `json:"html_url"`
	Assets      []Asset   `json:"assets"`
}

// Asset은 Release에 첨부된 파일 하나.
type Asset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

// NewClient는 GitHub 도메인만 인정하는 HTTP 클라이언트를 만든다. proxy가 비면 직접 연결.
//
// 일부러 기본 Transport를 재사용하지 않는다: 업그레이드 경로는 TLS와 인증서 검증을 강제해야 하며
// 다른 곳에서 설정한 InsecureSkipVerify 따위의 영향을 받으면 안 된다.
func NewClient(proxy string) *http.Client {
	tr := &http.Transport{
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 15 * time.Second,
	}
	if p := strings.TrimSpace(proxy); p != "" {
		if pu, err := url.Parse(p); err == nil {
			tr.Proxy = http.ProxyURL(pu)
		}
	}
	return &http.Client{
		Transport: tr,
		Timeout:   30 * time.Minute, // 패키지 전체를 받으므로 요청 수준 타임아웃으로 끊으면 안 됨
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("리다이렉트 횟수가 너무 많습니다")
			}
			// 검증기는 요청에 실어 보낸다: 공식 경로는 기본 화이트리스트, 미러 경로는 미러 호스트를 허용하되
			// 내장된 원본 GitHub 주소가 화이트리스트를 통과해야 함(mirror.go 참조).
			return checkURLCtx(req.Context(), req.URL)
		},
	}
}

// checkURL은 https + 도메인 화이트리스트를 강제.
func checkURL(u *url.URL) error {
	if u.Scheme != "https" {
		return fmt.Errorf("비HTTPS 주소 거부: %s", u.Scheme+"://"+u.Host)
	}
	if !allowedHosts[strings.ToLower(u.Hostname())] {
		return fmt.Errorf("비GitHub 도메인 거부: %s", u.Hostname())
	}
	return nil
}

// FetchLatest는 최신 정식 버전을 조회.
func FetchLatest(ctx context.Context, c *http.Client) (*Release, error) {
	return fetchRelease(ctx, c, latestURL(), "최신 정식 버전")
}

// FetchByTag는 지정 tag의 Release를 조회(동반 바이너리 자기 교체 때 주 프로그램 버전에 맞춰 사용).
//
// 버전 표기는 두 가지다: Release tag는 v 접두(v0.3.23), 바이너리에 주입한 버전은 접두 없음
// (build.sh가 `${POJUN_BUILD_VERSION#v}`로 벗김). 둘 다 시도해 표기 차이로 「버전 없음」이 나는 것을
// 피한다 — 실측에서 hostd가 0.3.23으로 조회하다 이것에 걸렸다.
func FetchByTag(ctx context.Context, c *http.Client, tag string) (*Release, error) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return nil, fmt.Errorf("버전 번호가 없습니다")
	}
	rel, err := fetchRelease(ctx, c, tagURL(tag), tag)
	if err == nil {
		return rel, nil
	}
	if rel2, err2 := fetchRelease(ctx, c, tagURL(alternateTag(tag)), tag); err2 == nil {
		return rel2, nil
	}
	return nil, err
}

// alternateTag는 같은 버전의 다른 표기를 반환(v0.3.23 ↔ 0.3.23).
func alternateTag(tag string) string {
	if strings.HasPrefix(tag, "v") {
		return strings.TrimPrefix(tag, "v")
	}
	return "v" + tag
}

// setAPIHeaders sets the common headers for GitHub API requests. If a token is
// configured (SetGitHubToken), it adds an Authorization header to raise the
// rate limit from 60/hour to 5000/hour.
func setAPIHeaders(req *http.Request) {
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "pojun-selfupdate")
	if githubToken != "" {
		req.Header.Set("Authorization", "Bearer "+githubToken)
	}
}

func fetchRelease(ctx context.Context, c *http.Client, apiURL, what string) (*Release, error) {
	var lastErr error
	for attempt := 1; attempt <= smallAttempts; attempt++ {
		if attempt > 1 {
			select {
			case <-time.After(backoffDelay(attempt - 1)):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		rel, retry, err := fetchReleaseOnce(ctx, c, apiURL, what)
		if err == nil {
			return rel, nil
		}
		lastErr = err
		if !retry {
			return nil, err
		}
	}
	return nil, lastErr
}

// fetchReleaseOnce는 Release 조회를 한 번 보낸다. retry=true는 다시 시도할 만함(네트워크 오류, 5xx,
// 속도 제한). 나머지 4xx는 확정 실패.
func fetchReleaseOnce(ctx context.Context, c *http.Client, apiURL, what string) (*Release, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, false, err
	}
	if err := checkURLCtx(ctx, req.URL); err != nil {
		return nil, false, err
	}
	setAPIHeaders(req)
	resp, err := c.Do(req)
	if err != nil {
		return nil, true, fmt.Errorf("GitHub 접속 실패: %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusForbidden, resp.StatusCode == http.StatusTooManyRequests:
		// 미인증 GitHub API는 IP당 시간당 60회라, 출구 IP를 공유하면 쉽게 걸린다.
		return nil, false, fmt.Errorf("GitHub 인터페이스 속도 제한(시간당 60회), 잠시 후 다시 시도하세요")
	case resp.StatusCode == http.StatusNotFound:
		return nil, false, fmt.Errorf("저장소 %s에 %s이(가) 없습니다", Repo, what)
	case resp.StatusCode >= 500:
		return nil, true, fmt.Errorf("GitHub가 %d 반환", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, false, fmt.Errorf("GitHub가 %d 반환", resp.StatusCode)
	}

	var rel Release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, false, fmt.Errorf("Release 파싱 실패: %w", err)
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return nil, false, fmt.Errorf("Release에 tag가 없습니다")
	}
	return &rel, false, nil
}

// AssetName은 현재 플랫폼의 릴리스 패키지 이름을 반환하며 build.sh의 package_binary와 일치:
// pojun-<버전>-<os>-<arch>.zip(버전에 v 접두 없음).
func AssetName(tag, goos, goarch string) string {
	return fmt.Sprintf("pojun-%s-%s-%s.zip", strings.TrimPrefix(tag, "v"), goos, goarch)
}

// FindAsset은 Release에서 이름으로 자산을 찾는다.
func (r *Release) FindAsset(name string) (Asset, bool) {
	for _, a := range r.Assets {
		if strings.EqualFold(a.Name, name) {
			return a, true
		}
	}
	return Asset{}, false
}
