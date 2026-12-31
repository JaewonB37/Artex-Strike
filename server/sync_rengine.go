package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/JaewonB37/Artex-Strike/db"
)

// 자산 동기화(reNgine-ng 데이터 소스).
//
// reNgine-ng는 글로벌 오픈소스 ASM(공격 표면 관리) 플랫폼이며 Django REST API로
// 【프로젝트】/【스캔 이력】 두 차원에서 서브도메인, HTTP 엔드포인트(서비스), IP/포트를 가져와
// ARTEX의 회사 + 자산 모델에 매핑한다.
// 데이터 소스 설정은 이름이 "reNgine"인 http 타입 mcp_servers 행을 재사용한다
// (url = https://<host>, env = {"Authorization": "<Token ... 또는 sessionid=...>"}, insecure 옵션).

const (
	rengineMCPName  = "reNgine"
	syncMaxPerType  = 5000 // 대상 하나·유형 하나의 저장 보호 상한
	syncDefaultPage = 100
)

// findMCPByName returns the MCP server row with the given name, or nil.
func (s *Server) findMCPByName(name string) (*db.MCPServer, error) {
	all, err := s.m.pg.ListMCP()
	if err != nil {
		return nil, err
	}
	for _, m := range all {
		if m.Name == name {
			return m, nil
		}
	}
	return nil, nil
}

// envHasValue reports whether the env/header map has any non-empty value.
func envHasValue(raw json.RawMessage) bool {
	for _, v := range jsonStrMap(raw) {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func normalizeRengineBase(raw string) (string, error) {
	b := strings.TrimSpace(raw)
	if b == "" {
		return "", fmt.Errorf("reNgine-ng URL이 비어 있습니다")
	}
	if !strings.Contains(b, "://") {
		b = "https://" + b
	}
	u, err := url.Parse(b)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("reNgine-ng URL이 잘못되었습니다: %s", b)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("reNgine-ng URL은 http/https만 지원합니다")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

// rengineAuthHeader converts a stored credential string into an HTTP header.
// - "sessionid=..." or "Cookie: ..." -> Cookie header
// - "Token ..." or "Bearer ..." -> Authorization header as-is
// - bare token -> "Authorization: Token <token>"
func rengineAuthHeader(raw string) (string, string) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", ""
	}
	low := strings.ToLower(v)
	if strings.HasPrefix(low, "cookie:") {
		return "Cookie", strings.TrimSpace(v[len("cookie:"):])
	}
	if strings.Contains(low, "sessionid=") {
		return "Cookie", v
	}
	if strings.HasPrefix(low, "token ") || strings.HasPrefix(low, "bearer ") || strings.HasPrefix(low, "basic ") {
		return "Authorization", v
	}
	return "Authorization", "Token " + v
}

func rengineCredFromEnv(raw json.RawMessage) string {
	m := jsonStrMap(raw)
	for _, k := range []string{"Authorization", "Cookie", "X-API-Key", "API_KEY", "TOKEN"} {
		if v := strings.TrimSpace(m[k]); v != "" {
			return v
		}
	}
	for _, v := range m {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (s *Server) rengineHTTPClient(insecure bool, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	tr := &http.Transport{Proxy: nil}
	if s != nil && s.m != nil {
		if pu := s.maintenanceProxy(); pu != "" {
			if pu2, perr := url.Parse(pu); perr == nil && (pu2.Scheme == "http" || pu2.Scheme == "https") {
				tr.Proxy = http.ProxyURL(pu2)
			}
		}
	}
	if insecure {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return &http.Client{Timeout: timeout, Transport: tr}
}

type rengineClient struct {
	base   string
	header string
	value  string
	http   *http.Client
}

func (s *Server) newRengineClient() (*rengineClient, error) {
	m, err := s.findMCPByName(rengineMCPName)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, fmt.Errorf("데이터 소스 %s이(가) 없습니다. 먼저 생성하세요", rengineMCPName)
	}
	base, err := normalizeRengineBase(m.URL)
	if err != nil {
		return nil, err
	}
	hn, hv := rengineAuthHeader(rengineCredFromEnv(m.Env))
	return &rengineClient{
		base:   base,
		header: hn,
		value:  hv,
		http:   s.rengineHTTPClient(m.Insecure, 45*time.Second),
	}, nil
}

func (c *rengineClient) getJSON(ctx context.Context, path string, query url.Values) ([]byte, int, error) {
	endpoint := c.base + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "artex-strike-rengine-sync/1.0")
	if c.header != "" && c.value != "" {
		req.Header.Set(c.header, c.value)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		text := strings.TrimSpace(string(body))
		if len(text) > 300 {
			text = text[:300]
		}
		return body, resp.StatusCode, fmt.Errorf("HTTP %d: %s", resp.StatusCode, text)
	}
	return body, resp.StatusCode, nil
}

func (c *rengineClient) getJSONWithFallback(ctx context.Context, primary, fallback string, query url.Values) ([]byte, error) {
	body, status, err := c.getJSON(ctx, primary, query)
	if err != nil && (status == http.StatusNotFound || status == http.StatusMethodNotAllowed) && fallback != "" {
		body, _, err = c.getJSON(ctx, fallback, query)
	}
	return body, err
}

// extractRengineList handles DRF paginated envelopes ({results:[...]}),
// DataTables envelopes ({data:[...]}), or bare JSON arrays ([...]).
func extractRengineList(raw []byte) ([]json.RawMessage, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return []json.RawMessage{}, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var arr []json.RawMessage
		if err := json.Unmarshal(raw, &arr); err != nil {
			return nil, err
		}
		return arr, nil
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	for _, key := range []string{"results", "data", "list", "items", "projects", "subdomains", "endpoints", "ip_addresses"} {
		if v, ok := env[key]; ok && len(strings.TrimSpace(string(v))) > 0 {
			var arr []json.RawMessage
			if err := json.Unmarshal(v, &arr); err == nil {
				return arr, nil
			}
		}
	}
	return []json.RawMessage{}, nil
}

func queryInt(r *http.Request, key string, def int) int {
	if v := r.URL.Query().Get(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

func paginateSlice[T any](items []T, page, size int) []T {
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 50
	}
	start := (page - 1) * size
	if start >= len(items) {
		return []T{}
	}
	end := start + size
	if end > len(items) {
		end = len(items)
	}
	return items[start:end]
}

// ---------- GET /api/sync/rengine/status ----------

func (s *Server) syncRengineStatus(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	m, err := s.findMCPByName(rengineMCPName)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	resp := map[string]any{
		"exists":     m != nil,
		"configured": false,
		"enabled":    false,
		"reachable":  false,
		"insecure":   false,
	}
	if m == nil {
		writeJSON(w, 200, resp)
		return
	}
	configured := strings.TrimSpace(m.URL) != "" && envHasValue(m.Env)
	resp["configured"] = configured
	resp["enabled"] = m.Enabled
	resp["url"] = m.URL
	resp["insecure"] = m.Insecure
	if configured && m.Enabled {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		if cl, cerr := s.newRengineClient(); cerr == nil {
			if _, perr := cl.getJSONWithFallback(ctx, "/api/listProjects/", "/api/projects/", nil); perr == nil {
				resp["reachable"] = true
			}
		}
	}
	writeJSON(w, 200, resp)
}

// ---------- POST /api/sync/rengine/datasource ----------

func (s *Server) syncRengineDatasource(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var body struct {
		URL      string `json:"url"`
		APIKey   string `json:"api_key"`
		Insecure *bool  `json:"insecure"`
	}
	_ = decode(r, &body)
	body.URL = strings.TrimSpace(body.URL)
	body.APIKey = strings.TrimSpace(body.APIKey)

	m, err := s.findMCPByName(rengineMCPName)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if m == nil {
		m = &db.MCPServer{Name: rengineMCPName, Transport: "http", Env: json.RawMessage(`{"Authorization":""}`)}
	}
	if body.URL != "" {
		base, nerr := normalizeRengineBase(body.URL)
		if nerr != nil {
			writeErr(w, 400, nerr.Error())
			return
		}
		m.URL = base
	}
	if body.APIKey != "" {
		env, _ := json.Marshal(map[string]string{"Authorization": body.APIKey})
		m.Env = env
	}
	if body.Insecure != nil {
		m.Insecure = *body.Insecure
	}
	m.Enabled = strings.TrimSpace(m.URL) != "" && envHasValue(m.Env)

	id, err := pg.SaveMCP(m)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"id": id, "enabled": m.Enabled})
}

// ---------- GET /api/sync/rengine/projects ----------

type rengineProjectOut struct {
	ID          string `json:"id"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InsertDate  string `json:"insert_date,omitempty"`
}

func (s *Server) syncRengineProjects(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	cl, err := s.newRengineClient()
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	raw, err := cl.getJSONWithFallback(ctx, "/api/listProjects/", "/api/projects/", nil)
	if err != nil {
		writeErr(w, 502, "reNgine 프로젝트 목록 조회 실패: "+err.Error())
		return
	}
	items, err := extractRengineList(raw)
	if err != nil {
		writeErr(w, 502, "프로젝트 목록 파싱 실패: "+err.Error())
		return
	}
	search := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("search")))
	out := make([]rengineProjectOut, 0, len(items))
	for _, item := range items {
		var p struct {
			ID          any    `json:"id"`
			Slug        string `json:"slug"`
			Name        string `json:"name"`
			Description string `json:"description"`
			InsertDate  string `json:"insert_date"`
		}
		if json.Unmarshal(item, &p) != nil {
			continue
		}
		slug := strings.TrimSpace(p.Slug)
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = slug
		}
		if slug == "" {
			slug = name
		}
		if search != "" && !strings.Contains(strings.ToLower(name), search) && !strings.Contains(strings.ToLower(slug), search) {
			continue
		}
		out = append(out, rengineProjectOut{
			ID:          fmt.Sprint(p.ID),
			Slug:        slug,
			Name:        name,
			Description: p.Description,
			InsertDate:  p.InsertDate,
		})
	}
	page := queryInt(r, "page", 1)
	size := queryInt(r, "size", 50)
	writeJSON(w, 200, map[string]any{"projects": paginateSlice(out, page, size)})
}

// ---------- GET /api/sync/rengine/scans ----------

type rengineScanOut struct {
	ID            string `json:"id"`
	DomainName    string `json:"domain_name"`
	ScanType      string `json:"scan_type,omitempty"`
	ScanStatus    any    `json:"scan_status,omitempty"`
	StartScanDate string `json:"start_scan_date,omitempty"`
	StopScanDate  string `json:"stop_scan_date,omitempty"`
}

func (s *Server) syncRengineScans(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	cl, err := s.newRengineClient()
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	raw, err := cl.getJSONWithFallback(ctx, "/api/listScanHistory/", "/api/scanHistory/", nil)
	if err != nil {
		writeErr(w, 502, "reNgine 스캔 이력 조회 실패: "+err.Error())
		return
	}
	items, err := extractRengineList(raw)
	if err != nil {
		writeErr(w, 502, "스캔 이력 파싱 실패: "+err.Error())
		return
	}
	search := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("search")))
	out := make([]rengineScanOut, 0, len(items))
	for _, item := range items {
		var sc struct {
			ID            any    `json:"id"`
			Domain        any    `json:"domain"`
			DomainName    string `json:"domain_name"`
			ScanType      any    `json:"scan_type"`
			ScanStatus    any    `json:"scan_status"`
			StartScanDate string `json:"start_scan_date"`
			StopScanDate  string `json:"stop_scan_date"`
		}
		if json.Unmarshal(item, &sc) != nil {
			continue
		}
		domainName := strings.TrimSpace(sc.DomainName)
		if domainName == "" {
			switch d := sc.Domain.(type) {
			case string:
				domainName = strings.TrimSpace(d)
			case map[string]any:
				if n, ok := d["name"].(string); ok {
					domainName = strings.TrimSpace(n)
				}
			}
		}
		scanType := ""
		switch t := sc.ScanType.(type) {
		case string:
			scanType = t
		case map[string]any:
			if n, ok := t["engine_name"].(string); ok {
				scanType = n
			}
		}
		if search != "" && !strings.Contains(strings.ToLower(domainName), search) && !strings.Contains(strings.ToLower(scanType), search) {
			continue
		}
		out = append(out, rengineScanOut{
			ID:            fmt.Sprint(sc.ID),
			DomainName:    domainName,
			ScanType:      scanType,
			ScanStatus:    sc.ScanStatus,
			StartScanDate: sc.StartScanDate,
			StopScanDate:  sc.StopScanDate,
		})
	}
	page := queryInt(r, "page", 1)
	size := queryInt(r, "size", 50)
	writeJSON(w, 200, map[string]any{"scans": paginateSlice(out, page, size)})
}

// ---------- POST /api/sync/rengine/sync ----------

type rengineSyncReq struct {
	Dimension     string   `json:"dimension"`   // "project" | "scan"
	Targets       []string `json:"targets"`     // project slugs or scan IDs
	AssetTypes    []string `json:"asset_types"` // subdomain | service | ip
	CreateCompany bool     `json:"create_company"`
	PageSize      int      `json:"page_size"`
}

func (s *Server) syncRengineRun(w http.ResponseWriter, r *http.Request) {
	if s.pg(w) == nil {
		return
	}
	as := s.assetStore()
	cs := s.companyStore()
	if as == nil || cs == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	var req rengineSyncReq
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, "invalid JSON: "+err.Error())
		return
	}
	if req.Dimension != "project" && req.Dimension != "scan" {
		writeErr(w, 400, "dimension은 project 또는 scan이어야 합니다")
		return
	}
	if len(req.Targets) == 0 {
		writeErr(w, 400, "targets는 비어 있을 수 없습니다")
		return
	}
	if len(req.AssetTypes) == 0 {
		req.AssetTypes = []string{"subdomain", "service", "ip"}
	}
	pageSize := req.PageSize
	if pageSize <= 0 || pageSize > 500 {
		pageSize = syncDefaultPage
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	cl, err := s.newRengineClient()
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}

	synced := map[string]int{"subdomain": 0, "service": 0, "ip": 0}
	var companies []string
	var warnings, errs []string
	madeCompany := false

	for _, target := range req.Targets {
		q := url.Values{}
		if req.Dimension == "project" {
			q.Set("project", target)
			if req.CreateCompany {
				roots, terr := cl.fetchProjectRoots(ctx, target)
				if terr != nil {
					warnings = append(warnings, fmt.Sprintf("프로젝트 %s 대상 도메인 조회 실패: %v", target, terr))
				}
				cid, cerr := cs.UpsertByName(target)
				if cerr != nil {
					warnings = append(warnings, fmt.Sprintf("회사 %s 생성 실패: %v", target, cerr))
				} else {
					companies = append(companies, target)
					madeCompany = true
					if len(roots) > 0 {
						cs.AddScope(cid, roots, "rengine:"+target)
					}
				}
			}
		} else {
			q.Set("scan_id", target)
		}

		for _, at := range req.AssetTypes {
			primary, fallback := "", ""
			switch at {
			case "subdomain":
				primary, fallback = "/api/listSubdomains/", "/api/subdomains/"
			case "service":
				primary, fallback = "/api/listEndpoints/", "/api/endpoints/"
			case "ip":
				primary, fallback = "/api/listIps/", "/api/ips/"
			default:
				warnings = append(warnings, "알 수 없는 자산 유형, 건너뜀: "+at)
				continue
			}

			items, truncated, ferr := cl.fetchAll(ctx, primary, fallback, q, pageSize)
			if ferr != nil {
				errs = append(errs, fmt.Sprintf("%s(%s) 가져오기 실패: %v", at, target, ferr))
				continue
			}
			if truncated {
				warnings = append(warnings, fmt.Sprintf("%s(%s)이(가) %d건 상한에 도달해 잘림", at, target, syncMaxPerType))
			}
			for _, raw := range items {
				if e := s.rengineIngest(as, at, raw, synced); e != "" {
					errs = append(errs, e)
				}
			}
		}
	}

	if madeCompany {
		_ = cs.RecomputeAttribution()
	}

	writeJSON(w, 200, map[string]any{
		"synced":    synced,
		"companies": companies,
		"warnings":  warnings,
		"errors":    errs,
	})
}

func (c *rengineClient) fetchProjectRoots(ctx context.Context, project string) ([]string, error) {
	q := url.Values{}
	q.Set("project", project)
	raw, err := c.getJSONWithFallback(ctx, "/api/listTargets/", "/api/targets/", q)
	if err != nil {
		return nil, err
	}
	items, err := extractRengineList(raw)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var roots []string
	for _, it := range items {
		var t struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(it, &t) == nil {
			name := strings.TrimSpace(t.Name)
			if name != "" && !seen[name] {
				seen[name] = true
				roots = append(roots, name)
			}
		}
	}
	return roots, nil
}

func (c *rengineClient) fetchAll(ctx context.Context, primary, fallback string, baseQ url.Values, pageSize int) ([]json.RawMessage, bool, error) {
	var all []json.RawMessage
	for page := 1; ; page++ {
		q := url.Values{}
		for k, vals := range baseQ {
			q[k] = append([]string(nil), vals...)
		}
		q.Set("page", strconv.Itoa(page))
		q.Set("page_size", strconv.Itoa(pageSize))
		raw, err := c.getJSONWithFallback(ctx, primary, fallback, q)
		if err != nil {
			return all, false, err
		}
		items, err := extractRengineList(raw)
		if err != nil {
			return all, false, err
		}
		if len(items) == 0 {
			break
		}
		all = append(all, items...)
		if len(all) >= syncMaxPerType {
			return all[:syncMaxPerType], true, nil
		}
		if len(items) < pageSize {
			break
		}
	}
	return all, false, nil
}

func (s *Server) rengineIngest(as *db.AssetStore, assetType string, raw json.RawMessage, synced map[string]int) string {
	switch assetType {
	case "subdomain":
		var it struct {
			Name         string   `json:"name"`
			HTTPURL      string   `json:"http_url"`
			HTTPStatus   *int     `json:"http_status"`
			PageTitle    string   `json:"page_title"`
			IPAddresses  []any    `json:"ip_addresses"`
			Technologies []any    `json:"technologies"`
			CNAME        string   `json:"cname"`
		}
		if err := json.Unmarshal(raw, &it); err != nil {
			return "subdomain 파싱 실패: " + err.Error()
		}
		name := strings.TrimSpace(it.Name)
		if name == "" {
			return ""
		}
		var recVal []string
		if strings.TrimSpace(it.CNAME) != "" {
			recVal = []string{strings.TrimSpace(it.CNAME)}
		}
		if _, err := as.UpsertSubdomain(db.UpsertSubdomainReq{Domain: name, RecordValue: recVal}); err != nil {
			return "subdomain " + name + ": " + err.Error()
		}
		synced["subdomain"]++
		for _, ipAny := range it.IPAddresses {
			ip := ""
			switch v := ipAny.(type) {
			case string:
				ip = strings.TrimSpace(v)
			case map[string]any:
				if addr, ok := v["address"].(string); ok {
					ip = strings.TrimSpace(addr)
				}
			}
			if ip != "" {
				if _, err := as.UpsertIP(db.UpsertIPReq{IP: ip, BoundDomains: []string{name}}); err == nil {
					synced["ip"]++
				}
			}
		}
		if strings.TrimSpace(it.HTTPURL) != "" {
			techs := extractTechNames(it.Technologies)
			if _, err := as.UpsertHTTPService(db.UpsertHTTPServiceReq{
				URL: strings.TrimSpace(it.HTTPURL), Technologies: techs, StatusCode: it.HTTPStatus, PageTitle: it.PageTitle,
			}); err == nil {
				synced["service"]++
			}
		}
	case "service":
		var it struct {
			HTTPURL      string `json:"http_url"`
			URL          string `json:"url"`
			HTTPStatus   *int   `json:"http_status"`
			PageTitle    string `json:"page_title"`
			Technologies []any  `json:"technologies"`
		}
		if err := json.Unmarshal(raw, &it); err != nil {
			return "service 파싱 실패: " + err.Error()
		}
		u := strings.TrimSpace(it.HTTPURL)
		if u == "" {
			u = strings.TrimSpace(it.URL)
		}
		if u == "" {
			return ""
		}
		if _, err := as.UpsertHTTPService(db.UpsertHTTPServiceReq{
			URL: u, Technologies: extractTechNames(it.Technologies), StatusCode: it.HTTPStatus, PageTitle: it.PageTitle,
		}); err != nil {
			return "service " + u + ": " + err.Error()
		}
		synced["service"]++
	case "ip":
		var it struct {
			Address string `json:"address"`
			IP      string `json:"ip"`
			Ports   []any  `json:"ports"`
		}
		if err := json.Unmarshal(raw, &it); err != nil {
			return "ip 파싱 실패: " + err.Error()
		}
		ip := strings.TrimSpace(it.Address)
		if ip == "" {
			ip = strings.TrimSpace(it.IP)
		}
		if ip == "" {
			return ""
		}
		if _, err := as.UpsertIP(db.UpsertIPReq{IP: ip}); err != nil {
			return "ip " + ip + ": " + err.Error()
		}
		synced["ip"]++
		for _, pAny := range it.Ports {
			port := 0
			svc := ""
			switch v := pAny.(type) {
			case float64:
				port = int(v)
			case map[string]any:
				if num, ok := v["number"].(float64); ok {
					port = int(num)
				}
				if name, ok := v["service_name"].(string); ok {
					svc = name
				}
			}
			if port > 0 {
				if _, err := as.UpsertOtherService(db.UpsertOtherServiceReq{IP: ip, Port: port, ServiceName: svc}); err == nil {
					synced["service"]++
				}
			}
		}
	}
	return ""
}

func extractTechNames(raw []any) []string {
	var out []string
	for _, t := range raw {
		switch v := t.(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				out = append(out, s)
			}
		case map[string]any:
			if name, ok := v["name"].(string); ok && strings.TrimSpace(name) != "" {
				out = append(out, strings.TrimSpace(name))
			}
		}
	}
	return out
}
