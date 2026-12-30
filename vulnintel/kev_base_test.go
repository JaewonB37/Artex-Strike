package vulnintel

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// FetchKEV는 NVD의 Base가 아니라 cisa.gov를 호출해야 한다.
//
// 운영 환경에서는 매 동기화 라운드마다 "kev feed status 404"와 XHTML 오류 페이지가 쏟아졌다. URL이
// https://services.nvd.nist.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json
// 으로 조립됐기 때문이다(실측 curl로 같은 경로를 치면 실제로 404 XHTML이 반환됨). 그래서 KEV가 한 번도 동기화되지 못했다.
//
// 여기서는 운영 클라이언트의 기본 Base를 그대로 넘기고 Transport만 교체해 실제 요청 주소를 관찰한다.
func TestFetchKEVUsesCisaHostNotNvdBase(t *testing.T) {
	var requested []string
	prod := &NvdClient{
		Base: "https://services.nvd.nist.gov", // NewNvdClient가 설정하는 값이 바로 이것이다.
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			requested = append(requested, r.URL.Scheme+"://"+r.URL.Host+r.URL.Path)
			return nil, context.Canceled // 주소만 확인하면 되므로 끝까지 실행할 필요는 없다.
		})},
	}
	_, _ = prod.FetchKEV(context.Background())

	if len(requested) != 2 {
		t.Fatalf("expected [cisa.gov, github mirror], got %v", requested)
	}
	if !strings.HasPrefix(requested[0], "https://www.cisa.gov/") {
		t.Fatalf("KEV must hit cisa.gov, got %s", requested[0])
	}
	if !strings.HasSuffix(requested[0], "/sites/default/files/feeds/known_exploited_vulnerabilities.json") {
		t.Fatalf("unexpected KEV path: %s", requested[0])
	}
	// PR #171부터 cisa.gov 실패(Akamai 지역별 403 등) 시 공식 GitHub 미러로 폴백한다.
	// 어떤 요청도 NVD base로 가면 안 된다(이 테스트의 원래 의도).
	if requested[1] != "https://raw.githubusercontent.com/cisagov/kev-data/develop/known_exploited_vulnerabilities.json" {
		t.Fatalf("fallback should hit the official GitHub mirror, got %s", requested[1])
	}
	for _, u := range requested {
		if strings.Contains(u, "services.nvd.nist.gov") {
			t.Fatalf("KEV must never hit the NVD base, got %s", u)
		}
	}
}
