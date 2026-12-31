package server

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

// internetDBProbeURL is the keyless free Shodan InternetDB endpoint used to
// verify connectivity when no SHODAN_API_KEY is supplied. Kept as a package
// var so unit tests can substitute an httptest server.
var internetDBProbeURL = "https://internetdb.shodan.io/1.1.1.1"

// normalizeShodanBase normalizes an optional custom Shodan API base URL.
// Empty defaults to https://api.shodan.io. Only http/https are accepted.
func normalizeShodanBase(raw string) (string, error) {
	b := strings.TrimSpace(raw)
	if b == "" {
		return "https://api.shodan.io", nil
	}
	if !strings.Contains(b, "://") {
		b = "https://" + b
	}
	u, err := url.Parse(b)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("Shodan 주소가 잘못되었습니다: %s", b)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("Shodan 주소는 http/https만 지원합니다")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func splitShodanKeys(raw string) []string {
	out := make([]string, 0, 4)
	seen := map[string]bool{}
	for _, key := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	}) {
		key = strings.TrimSpace(key)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

type shodanTestReq struct {
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"`
	APIKeys string `json:"api_keys"`
}

type shodanProbeAccount struct {
	Label string
	Key   string
}

// normalizeShodanTestKeys builds the probe account order: primary key first,
// then deduplicated extra keys from api_keys. Returns an empty slice (no error)
// when no keys are provided so the caller can probe free InternetDB mode.
func normalizeShodanTestKeys(req *shodanTestReq) (string, []shodanProbeAccount, error) {
	base, err := normalizeShodanBase(req.BaseURL)
	if err != nil {
		return "", nil, err
	}
	primary := strings.TrimSpace(req.APIKey)
	extras := splitShodanKeys(req.APIKeys)
	seen := map[string]bool{}
	var accounts []shodanProbeAccount
	if primary != "" {
		accounts = append(accounts, shodanProbeAccount{Label: "primary", Key: primary})
		seen[primary] = true
	}
	n := 0
	for _, key := range extras {
		if seen[key] {
			continue
		}
		seen[key] = true
		n++
		accounts = append(accounts, shodanProbeAccount{Label: fmt.Sprintf("key%d", n), Key: key})
	}
	return base, accounts, nil
}

func (s *Server) shodanProbeHTTPClient() *http.Client {
	const timeout = 20 * time.Second
	if s != nil && s.m != nil {
		if pu := s.maintenanceProxy(); pu != "" {
			if pu2, perr := url.Parse(pu); perr == nil && (pu2.Scheme == "http" || pu2.Scheme == "https") {
				return &http.Client{
					Timeout:   timeout,
					Transport: &http.Transport{Proxy: http.ProxyURL(pu2)},
				}
			}
		}
	}
	return &http.Client{Timeout: timeout, Transport: &http.Transport{Proxy: nil}}
}

func probeShodanInternetDB(ctx context.Context, client *http.Client) (string, int) {
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	probe, err := http.NewRequestWithContext(pctx, http.MethodGet, internetDBProbeURL, nil)
	if err != nil {
		return err.Error(), 0
	}
	probe.Header.Set("Accept", "application/json")
	probe.Header.Set("User-Agent", "artex-strike-shodan-probe/1.0")
	resp, err := client.Do(probe)
	if err != nil {
		return "연결 실패: " + err.Error(), 0
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		text := strings.TrimSpace(string(body))
		if len(text) > 300 {
			text = text[:300]
		}
		return fmt.Sprintf("HTTP %d: %s", resp.StatusCode, text), resp.StatusCode
	}
	var data map[string]any
	if err := json.Unmarshal(body, &data); err != nil || data == nil {
		return "InternetDB 응답이 JSON이 아닙니다", resp.StatusCode
	}
	return "", resp.StatusCode
}

func probeShodanAPIOnce(ctx context.Context, client *http.Client, base string, acc shodanProbeAccount) (map[string]any, string, int) {
	params := url.Values{}
	params.Set("key", acc.Key)
	endpoint := base + "/api-info?" + params.Encode()
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	probe, err := http.NewRequestWithContext(pctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err.Error(), 0
	}
	probe.Header.Set("Accept", "application/json")
	probe.Header.Set("User-Agent", "artex-strike-shodan-probe/1.0")
	resp, err := client.Do(probe)
	if err != nil {
		return nil, "연결 실패: " + err.Error(), 0
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var data map[string]any
	_ = json.Unmarshal(body, &data)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if msg, ok := data["error"].(string); ok && strings.TrimSpace(msg) != "" {
			return nil, msg, resp.StatusCode
		}
		text := strings.TrimSpace(string(body))
		if len(text) > 300 {
			text = text[:300]
		}
		return nil, fmt.Sprintf("HTTP %d: %s", resp.StatusCode, text), resp.StatusCode
	}
	if data == nil {
		return nil, "반환이 JSON이 아닙니다. 엔드포인트가 Shodan 호환 인터페이스인지 확인하세요", resp.StatusCode
	}
	return data, "", resp.StatusCode
}

// testShodanConfig probes an unsaved Shodan MCP configuration from the MCP
// drawer. When no API key is configured, it verifies free keyless InternetDB
// connectivity; otherwise it checks /api-info (0 query credits) across keys.
func (s *Server) testShodanConfig(w http.ResponseWriter, r *http.Request) {
	var req shodanTestReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	base, accounts, err := normalizeShodanTestKeys(&req)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	client := s.shodanProbeHTTPClient()
	if len(accounts) == 0 {
		if msg, status := probeShodanInternetDB(r.Context(), client); msg != "" {
			writeJSON(w, 200, map[string]any{
				"ok":          false,
				"mode":        "internetdb",
				"error":       msg,
				"http_status": status,
			})
			return
		}
		writeJSON(w, 200, map[string]any{
			"ok":       true,
			"mode":     "internetdb",
			"endpoint": "https://internetdb.shodan.io",
			"note":     "API 키 없음 — 무료 InternetDB(IP 조회) 모드로 연결됨",
		})
		return
	}

	var failures []string
	lastStatus := 0
	for _, acc := range accounts {
		info, msg, status := probeShodanAPIOnce(r.Context(), client, base, acc)
		if msg == "" {
			writeJSON(w, 200, map[string]any{
				"ok":             true,
				"mode":           "api",
				"endpoint":       base,
				"plan":           info["plan"],
				"query_credits":  info["query_credits"],
				"scan_credits":   info["scan_credits"],
				"account":        acc.Label,
				"accounts_tried": len(failures) + 1,
			})
			return
		}
		if status != 0 {
			lastStatus = status
		}
		failures = append(failures, acc.Label+": "+msg)
	}
	writeJSON(w, 200, map[string]any{
		"ok":             false,
		"mode":           "api",
		"error":          strings.Join(failures, "; "),
		"accounts_tried": len(accounts),
		"http_status":    lastStatus,
	})
}
