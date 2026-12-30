package llmquota

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	maxBodyBytes = 1 << 20
	queryTimeout = 12 * time.Second
)

// Error는 사용자에게 바로 보여줄 수 있는 조회 오류다. Kind는 프런트엔드/테스트 분류용, Message는 민감정보 제거됨.
type Error struct {
	Kind    string `json:"kind"` // auth|no_plan|shape|network|timeout|http|config
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

func errOf(kind, msg string) error { return &Error{Kind: kind, Message: msg} }

// testEndpointOverride는 단위 테스트 전용: 모든 템플릿의 요청을 로컬 httptest로 돌린다.
// 운영 경로는 항상 각 어댑터의 실제 엔드포인트 상수를 쓴다.
var testEndpointOverride string

// getJSON은 GET 한 번을 보내 JSON 객체를 해석한다. 2xx가 아닌 응답은 body를 돌려주지 않고
// 상태 코드만 호출 측 분류에 넘긴다(body에 계정/키 조각이 있을 수 있음).
func getJSON(ctx context.Context, rawURL string, headers map[string]string, proxy string) (int, map[string]any, error) {
	if testEndpointOverride != "" {
		rawURL = testEndpointOverride
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, queryTimeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, errOf("config", "할당량 조회 주소가 잘못됨")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}
	client, err := buildClient(proxy)
	if err != nil {
		return 0, nil, errOf("config", err.Error())
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timeout") {
			return 0, nil, errOf("timeout", "할당량 조회 타임아웃")
		}
		return 0, nil, errOf("network", "네트워크 도달 불가, 할당량을 조회하지 못함")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return resp.StatusCode, nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return 0, nil, errOf("network", "할당량 응답 읽기 실패")
	}
	if len(body) > maxBodyBytes {
		return 0, nil, errOf("shape", "할당량 응답이 너무 큼")
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return 0, nil, errOf("shape", "할당량 응답이 예상한 JSON 객체가 아님")
	}
	return 0, out, nil
}

// buildClient는 프록시를 이번 할당량 요청에만 적용하고 환경 변수는 읽지 않는다(LLM 아웃바운드 정책과 동일:
// 사용자가 프록시를 설정하지 않으면 직접 연결해 서버의 *_PROXY가 뜻밖에 경로를 바꾸지 않게).
func buildClient(proxy string) (*http.Client, error) {
	tr := &http.Transport{}
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = base.Clone()
	}
	tr.Proxy = nil
	if strings.TrimSpace(proxy) != "" {
		u, err := url.Parse(strings.TrimSpace(proxy))
		if err != nil || u.Host == "" {
			return nil, errors.New("할당량 조회 프록시 주소가 잘못됨")
		}
		tr.Proxy = http.ProxyURL(u)
	}
	return &http.Client{
		Transport: tr,
		Timeout:   queryTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// 리다이렉트를 따라가지 않는다: Bearer 헤더가 다른 host로 가면 안 된다.
			return http.ErrUseLastResponse
		},
	}, nil
}

func statusError(status int) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return errOf("auth", "자격 증명이 무효이거나 이 요금제 권한이 없음")
	case http.StatusNotFound:
		return errOf("no_plan", "이 계정에 조회 가능한 요금제 할당량이 없음")
	case http.StatusTooManyRequests:
		return errOf("http", "할당량 조회가 속도 제한됨, 잠시 후 다시 시도하세요")
	default:
		if status >= 500 {
			return errOf("http", "공급자를 일시적으로 사용할 수 없음(HTTP "+strconv.Itoa(status)+"）")
		}
		return errOf("http", "할당량 조회 실패(HTTP "+strconv.Itoa(status)+"）")
	}
}

// 아래 값 추출 보조 함수는 일부러 느슨하다: 엔드포인트가 대부분 문서화되지 않아 필드 타입이 float/string 사이를 오간다.

func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func arr(v any) []any {
	a, _ := v.([]any)
	return a
}

func num(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case float64:
		return x, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	}
	return 0, false
}

func numField(m map[string]any, key string) (float64, bool) { return num(m[key]) }

func strField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func ptr(f float64) *float64 { return &f }

// parseTime accepts RFC3339, unix seconds, or millisecond timestamps.
func parseTime(v any) *time.Time {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return nil
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
			if t, err := time.Parse(layout, s); err == nil {
				u := t.UTC()
				return &u
			}
		}
		return nil
	case json.Number:
		i, err := x.Int64()
		if err != nil {
			f, ferr := x.Float64()
			if ferr != nil {
				return nil
			}
			i = int64(f)
		}
		return fromUnix(i)
	case float64:
		return fromUnix(int64(x))
	}
	return nil
}

func fromUnix(v int64) *time.Time {
	if v <= 0 {
		return nil
	}
	if v > 1e12 { // 밀리초
		v /= 1000
	}
	t := time.Unix(v, 0).UTC()
	return &t
}

func timeField(m map[string]any, key string) *time.Time { return parseTime(m[key]) }
