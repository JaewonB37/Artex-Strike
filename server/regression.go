package server

// 결정적 회귀 점검(v0.4.119 / P2-7).
//
// finding에 이미 바인딩한 proof 트래픽만 재생: 요청 헤더/본문은 traffic store에서 즉시 가져오고
// regression 테이블에 저장 안 함(Cookie/자격 증명의 2차 저장 방지). 단언은 validator token 우선,
// 다음이 대조 diff, 마지막이 약한 상태 코드. POST/PUT/PATCH/DELETE는 기본 재생 거부이며
// allow_write=true를 명시해야 함. 자동 스케줄, 자동 재시도 안 함.

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/agent"
	"github.com/chu0119/pojun/db"
)

const regressionMaxBody = 2 << 20

func (s *Server) findingRegression(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "finding id가 잘못되었습니다")
		return
	}
	pg := s.pg(w)
	if pg == nil {
		return
	}
	finding, err := pg.GetFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if finding == nil {
		writeErr(w, 404, "finding not found")
		return
	}
	reg, err := pg.GetFindingRegression(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"finding_id": finding.ID, "regression": reg})
}

func (s *Server) checkFindingRegression(w http.ResponseWriter, r *http.Request) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "finding id가 잘못되었습니다")
		return
	}
	var body struct {
		AllowWrite bool `json:"allow_write"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body)
	pg := s.pg(w)
	if pg == nil {
		return
	}
	finding, err := pg.GetFinding(id)
	if err != nil || finding == nil {
		writeErr(w, 404, "finding not found")
		return
	}
	reg, err := pg.GetFindingRegression(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if reg == nil {
		writeErr(w, 404, "이 finding에는 재생할 수 있는 회귀 spec이 없습니다")
		return
	}
	if !safeReplayMethod(reg.Method) && !body.AllowWrite {
		writeErr(w, 400, "이 spec은 상태 변경 요청입니다("+reg.Method+"); 대상 재생 가능을 확인한 뒤 allow_write=true를 넘기세요")
		return
	}
	if s.m.traffic == nil {
		writeErr(w, 503, "트래픽 라이브러리가 비활성화되어 재생할 수 없습니다")
		return
	}
	// 작업 수준 Program Profile의 allow/deny/시간 창은 수동 재생도 똑같이 제약.
	if finding.TaskID != nil && *finding.TaskID > 0 {
		if profile, found, _ := pg.GetTaskProgramProfile(strconv.FormatInt(*finding.TaskID, 10)); found && profile != nil {
			if u, err := url.Parse(reg.URL); err == nil {
				if err := agent.CheckProgramEgressProfile(u.Hostname(), profile, time.Now()); err != nil {
					writeErr(w, 403, err.Error())
					return
				}
			}
		}
	}
	res := s.replayRegression(r.Context(), reg)
	if err := pg.RecordFindingRegressionResult(id, res.Verdict, res.Note); err != nil {
		// 결과 저장 실패는 이번 판정에 영향 없음. 로그면 충분.
	}
	writeJSON(w, 200, map[string]any{
		"finding_id": id, "verdict": res.Verdict, "note": res.Note,
		"status": res.Status, "matched": res.Matched, "assertion": reg.Assertion,
		"regression": reg,
	})
}

type regressionResult struct {
	Verdict string
	Note    string
	Status  int
	Matched bool
}

func safeReplayMethod(m string) bool {
	switch strings.ToUpper(strings.TrimSpace(m)) {
	case "", "GET", "HEAD", "OPTIONS":
		return true
	}
	return false
}

func (s *Server) replayRegression(ctx context.Context, reg *db.FindingRegression) regressionResult {
	reqText, _, err := s.m.traffic.Get(reg.ProofTrafficID)
	if err != nil || strings.TrimSpace(reqText) == "" {
		return regressionResult{Verdict: "not_replayable", Note: "proof 트래픽이 정리되었거나 읽을 수 없음; 결론을 억측하지 않음"}
	}
	status, body, err := s.replayRawRequest(ctx, reg.URL, reqText)
	if err != nil {
		return regressionResult{Verdict: "inconclusive", Note: "재생 실패: " + err.Error()}
	}
	switch reg.Assertion {
	case "token":
		if reg.Token == "" {
			return regressionResult{Verdict: "inconclusive", Status: status, Note: "spec에 token이 없습니다"}
		}
		if strings.Contains(body, reg.Token) {
			return regressionResult{Verdict: "pass", Status: status, Matched: true, Note: "응답에 여전히 validator token이 포함됨"}
		}
		return regressionResult{Verdict: "fail", Status: status, Note: "응답에 더 이상 validator token이 포함되지 않음"}
	case "diff":
		if strings.TrimSpace(reg.BaselineTrafficID) == "" {
			return regressionResult{Verdict: "inconclusive", Status: status, Note: "diff spec에 baseline 트래픽이 없습니다"}
		}
		baseReq, _, err := s.m.traffic.Get(reg.BaselineTrafficID)
		if err != nil || strings.TrimSpace(baseReq) == "" {
			return regressionResult{Verdict: "not_replayable", Status: status, Note: "baseline 트래픽이 정리되었습니다"}
		}
		baseStatus, baseBody, err := s.replayRawRequest(ctx, reg.URL, baseReq)
		if err != nil {
			return regressionResult{Verdict: "inconclusive", Status: status, Note: "baseline 재생 실패: " + err.Error()}
		}
		if status != baseStatus || body != baseBody {
			return regressionResult{Verdict: "pass", Status: status, Matched: true, Note: "proof와 baseline에 여전히 차이가 있음"}
		}
		return regressionResult{Verdict: "fail", Status: status, Note: "proof와 baseline 응답이 일치, 차이가 재현되지 않음"}
	default: // status
		if status == reg.ExpectedStatus {
			return regressionResult{Verdict: "pass", Status: status, Matched: true, Note: "상태 코드가 기록과 일치(약한 단언; validator/token 보충 권장)"}
		}
		return regressionResult{Verdict: "fail", Status: status, Note: fmt.Sprintf("상태 코드 %d != 기록 %d", status, reg.ExpectedStatus)}
	}
}

// replayRawRequest parses the raw captured request (request line + headers +
// body) and replays it through the same egress as native HTTP tools.
func (s *Server) replayRawRequest(ctx context.Context, fallbackURL, raw string) (int, string, error) {
	method, target, headers, body := parseRawHTTPRequest(raw)
	if method == "" {
		return 0, "", fmt.Errorf("요청 라인을 해석할 수 없습니다")
	}
	targetURL := strings.TrimSpace(target)
	if strings.HasPrefix(targetURL, "/") {
		// baseline/proof의 path가 다를 수 있음: 각자의 요청 줄 path + Host로 재구성하며
		// 일괄 proof의 fallback URL로 떨어지면 안 됨.
		if base, err := url.Parse(fallbackURL); err == nil && base.Host != "" {
			host := headers.Get("Host")
			if host == "" {
				host = base.Host
			}
			targetURL = base.Scheme + "://" + host + targetURL
		}
	}
	if !strings.HasPrefix(strings.ToLower(targetURL), "http://") && !strings.HasPrefix(strings.ToLower(targetURL), "https://") {
		targetURL = fallbackURL
	}
	u, err := url.Parse(targetURL)
	if err != nil || u.Host == "" {
		return 0, "", fmt.Errorf("URL이 잘못되었습니다")
	}
	client, err := s.regressionHTTPClient()
	if err != nil {
		return 0, "", err
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), strings.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	for k, vs := range headers {
		ck := strings.ToLower(k)
		switch ck {
		case "host", "content-length", "connection", "proxy-connection", "transfer-encoding":
			continue
		}
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if host := headers.Get("Host"); host != "" {
		req.Host = host
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, regressionMaxBody))
	if err != nil {
		return resp.StatusCode, "", err
	}
	return resp.StatusCode, string(b), nil
}

func parseRawHTTPRequest(raw string) (string, string, http.Header, string) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	head, body, _ := strings.Cut(raw, "\n\n")
	lines := strings.Split(head, "\n")
	if len(lines) == 0 {
		return "", "", nil, ""
	}
	parts := strings.Fields(strings.TrimSpace(lines[0]))
	if len(parts) < 2 {
		return "", "", nil, ""
	}
	h := http.Header{}
	for _, line := range lines[1:] {
		k, v, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(k) == "" {
			continue
		}
		h.Add(strings.TrimSpace(k), strings.TrimSpace(v))
	}
	return strings.ToUpper(parts[0]), parts[1], h, body
}

func (s *Server) regressionHTTPClient() (*http.Client, error) {
	tr := &http.Transport{
		MaxIdleConns: 4, IdleConnTimeout: 30 * time.Second,
		TLSHandshakeTimeout: 15 * time.Second, ForceAttemptHTTP2: true,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true},
	}
	if addr := s.m.ProxyAddr(); addr != "" {
		pu := addr
		if !strings.Contains(pu, "://") {
			pu = "http://" + pu
		}
		u, err := url.Parse(pu)
		if err != nil {
			return nil, fmt.Errorf("외부 프록시 해석 실패: %w", err)
		}
		tr.Proxy = http.ProxyURL(u)
	}
	if ca := s.m.ProxyCACert(); ca != "" {
		if pem, err := os.ReadFile(ca); err == nil {
			pool, _ := x509.SystemCertPool()
			if pool == nil {
				pool = x509.NewCertPool()
			}
			if pool.AppendCertsFromPEM(pem) {
				tr.TLSClientConfig.RootCAs = pool
			}
		}
	}
	return &http.Client{
		Transport: tr, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}
