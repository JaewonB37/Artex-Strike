// Package validators는 취약점 유형별 프로그램 방식 검증을 구현한다(v0.4.92 검증 계층 스프린트, 방향 조사의
// 공통 인식 ①: 침투 agent의 신뢰도는 harness에 달려 있다. XBOW validators / AIxCC PoV 패러다임).
//
// evidence_check(사람이 읽을 수 있는 13개 정적 검사)와 상호 보완적이다. 여기서는 실제 프로브를 실행하고 응답에
// 기계적 단언을 하여 기계가 판정할 수 있는 verdict와 증거 표시(validate:<token>:pass)를 출력한다.
// agent가 이 표시를 report_finding의 evidence에 인용하면 「기계 검증 폐루프」가 완성된다.
//
// v1은 세 유형을 커버한다: RCE/명령 인젝션(반향 token + 지연), XSS(반사+컨텍스트+CSP 확인),
// SSRF(OOB 역연결 + 응답 특징). 모두 비차단이다. validator는 가점 증거이며
// evidence_check의 필수 통과 항목을 대체하지 않고 어떤 보고 경로도 막지 않는다.
package validators

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Verdict는 검증 한 번의 기계 판정이다. pass=프로브 단언 적중, warn=일부 신호는 있으나 실행 수준
// 증거가 부족함(예: XSS에서 반사만 확인되고 실행은 미확인), fail=프로브 미적중(취약점이 없다는 뜻이 아니라
// 이번 프로브 묶음으로 뚫지 못했다는 뜻일 뿐).
type Verdict string

const (
	VerdictPass Verdict = "pass"
	VerdictWarn Verdict = "warn"
	VerdictFail Verdict = "fail"
)

// ProbeResult는 프로브 하나의 단언 결과다.
type ProbeResult struct {
	Name     string `json:"name"`     // 프로브 이름(echo_token / sleep_timing / reflection_raw ...)
	Injected string `json:"injected"` // 실제로 주입한 파라미터 값
	Detail   string `json:"detail"`   // 단언 결론(사람이 읽는 용도)
	Hit      bool   `json:"hit"`      // 기계적 단언 적중 여부
}

// Result는 validate 한 번의 전체 결과다. Marker는 Verdict==VerdictPass일 때만 비어 있지 않으며
// `validate:<token>:pass` 형태다. agent가 이를 report_finding의 evidence에 인용하면
// evidence_check의 기계 검증 항목이 이를 근거로 판정한다.
type Result struct {
	Class   string        `json:"class"`
	Verdict Verdict       `json:"verdict"`
	Token   string        `json:"token"`
	Probes  []ProbeResult `json:"probes"`
	Marker  string        `json:"marker,omitempty"`
	Note    string        `json:"note,omitempty"`
	// Credentials는 클라우드 메타데이터 심층 조회로 추출한 자격 증명이다(대상 측 유출물, 평문 그대로 보존).
	Credentials []CloudCredentials `json:"credentials,omitempty"`
}

// NewToken은 8바이트 hex 프로브 표시를 생성한다(64bit 엔트로피면 동시 검증을 구분하기에 충분).
func NewToken() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

// MarkerOf는 evidence에 들어갈 기계 검증 표시를 조립한다(pass일 때만 evidence에 기록).
func MarkerOf(token string) string { return "validate:" + token + ":pass" }

// inject는 probeValue를 targetURL의 param 파라미터에 주입한다(이미 있으면 교체, 없으면 추가).
// 나머지 파라미터는 그대로 보존하고 주입 후의 전체 URL을 반환한다.
func inject(targetURL, param, probeValue string) (string, error) {
	u, err := url.Parse(targetURL)
	if err != nil {
		return "", fmt.Errorf("대상 URL 해석 실패: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("http/https 대상만 지원합니다: %s", targetURL)
	}
	q := u.Query()
	q.Set(param, probeValue)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// probeGet은 프로브 GET을 한 번 보내고 (body, 응답 헤더, elapsed, err)를 반환한다. 실패해도 panic하지 않고
// 재시도하지 않는다. 프로브 실패 자체가 fail 신호의 하나다.
func probeGet(ctx context.Context, client *http.Client, probeURL string) (string, http.Header, time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		return "", nil, 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, time.Since(start), err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, limitBody))
	return string(body), resp.Header, time.Since(start), nil
}

// joinProbes는 프로브 결과를 verdict로 집계한다. 하나라도 hit → pass, 모두 미적중이지만 일부 신호 있음 → fail.
func joinProbes(class string, token string, probes []ProbeResult, note string) *Result {
	r := &Result{Class: class, Token: token, Probes: probes, Note: note}
	for _, p := range probes {
		if p.Hit {
			r.Verdict = VerdictPass
			r.Marker = MarkerOf(token)
			return r
		}
	}
	r.Verdict = VerdictFail
	return r
}

// baselineElapsed는 원래 파라미터 값으로 먼저 한 번 보내 기준선 지연을 잰다(지연형 프로브의 대조군).
func baselineElapsed(ctx context.Context, client *http.Client, targetURL string) time.Duration {
	_, _, el, err := probeGet(ctx, client, targetURL)
	if err != nil {
		return 0
	}
	return el
}

// probeValuesFor는 주입 값을 프로브 URL로 만든다. 실패하면 빈 슬라이스를 반환한다(호출 측이 fail 보고).
func probeURLs(targetURL, param string, values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if u, err := inject(targetURL, param, v); err == nil {
			out = append(out, u)
		}
	}
	return out
}

// limitBody 상수: 프로브 응답은 최대 1MB까지 읽는다(probeGet 참고).
const limitBody = 1 << 20
