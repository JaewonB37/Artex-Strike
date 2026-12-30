package server

// 프록시 구독 가져오기: 구독 주소에서 노드 목록을 가져옴.
//
// 현실의 구독 응답은 두 종류:
//  1. URI 목록: http:// / https:// / socks5:// / vmess:// / ss:// ...
//  2. Clash / sing-box YAML: proxies + proxy-groups + rules + mixed-port.
//
// 옛 구현은 1류만 인식해 2류를 만나면 노드 0개로 해석(사용자에겐 「가져오기가 안 됨」).
// 여기서는 두 종류를 모두 지원:
//   - YAML에서 type=http/https/socks5 노드는 본 프로젝트의 상위로 바로 사용;
//   - vmess/ss/trojan/vless 등 노드는 sing-box 코어에 맡김(/api/proxypool/singbox/start로 시작한 뒤
//     mixed-port로 프록시 풀에 편입);
//   - YAML에 있는 mixed-port/port/socks-port는 「로컬 Clash 포트」 후보로 반환.
//
// 보안: 구독 주소는 관리자가 명시 입력하지만 SSRF 방어는 함 — 루프백/사설망/링크로컬 주소를 거부해
// 플랫폼이 내부망 탐지 발판이 되지 않게.

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/traffic"
	"gopkg.in/yaml.v3"
)

type subscriptionFetchResult struct {
	Format string `json:"format"` // clash / uri
	// Supported는 항상 nil이 아닌 배열: nil은 null로 인코딩되어 프런트엔드 .length가 바로 터진다
	//（2026-11-13 실측: 전부 vmess인 Clash 구독 → supported:null → 페이지 렌더 이상).
	Supported   []string `json:"supported"`
	Text        string   `json:"text"`
	Unsupported int      `json:"unsupported"`
	Invalid     int      `json:"invalid"`
	// Ignored는 구독에 섞인 「노드가 아닌 정보」 개수: 남은 트래픽/만료 시간/홈페이지 주소 등.
	// 프록시가 아니므로 따로 세고 invalid에 안 넣음(옛 버전은 이를 무효 노드로 보고했다).
	Ignored int    `json:"ignored"`
	Note    string `json:"note,omitempty"`

	// Clash YAML 전용 필드. ClashYAML은 인증된 관리 쪽에만 돌려줌. 완전한 설정이며
	// 노드 자격 증명을 담으므로 로그에 안 쓰고 진단 패키지에도 안 넣음.
	ClashYAML string `json:"clash_yaml,omitempty"`
	Proxies   int    `json:"proxies,omitempty"`
	// DirectNodes의 0은 의미 있는 값(모든 노드가 코어 필요)이라 omitempty 불가. 아니면 프런트엔드가
	// supported.length로 폴백하다 null을 밟는다.
	DirectNodes int   `json:"direct_nodes"`
	LocalPorts  []int `json:"local_ports,omitempty"`
	ProxyGroups int   `json:"proxy_groups,omitempty"`
	// GroupNames는 Clash proxy-groups 이름이며 프런트엔드가 「MATCH를 어느 출구 그룹으로」를 고르게.
	GroupNames     []string `json:"group_names,omitempty"`
	ProxyProviders int      `json:"proxy_providers,omitempty"`
	// Nodes/Groups는 「Clash 노드 관리」 2차 페이지용: 이름과 유형만 돌려주고
	// server/비밀번호 등 노드 자격 증명은 안 돌려줌.
	Nodes  []subNodeInfo  `json:"nodes,omitempty"`
	Groups []subGroupInfo `json:"groups,omitempty"`
}

type subNodeInfo struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type subGroupInfo struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Members []string `json:"members,omitempty"`
}

type clashProxy struct {
	Name     string `yaml:"name"`
	Type     string `yaml:"type"`
	Server   string `yaml:"server"`
	Port     int    `yaml:"port"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	TLS      bool   `yaml:"tls"`
}

type clashConfig struct {
	MixedPort          int              `yaml:"mixed-port"`
	Port               int              `yaml:"port"`
	SocksPort          int              `yaml:"socks-port"`
	RedirPort          int              `yaml:"redir-port"`
	TProxyPort         int              `yaml:"tproxy-port"`
	ExternalController string           `yaml:"external-controller"`
	Secret             string           `yaml:"secret"`
	AllowLan           bool             `yaml:"allow-lan"`
	Proxies            []clashProxy     `yaml:"proxies"`
	ProxyGroups        []map[string]any `yaml:"proxy-groups"`
	ProxyProviders     map[string]any   `yaml:"proxy-providers"`
	Rules              []string         `yaml:"rules"`
}

// isBlockedIP는 SSRF 통일 판정: 루프백 / 사설망 / 링크로컬 / 미지정 / 멀티캐스트 모두 거부.
func isBlockedIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified()
}

func privateHost(host string) bool {
	if host == "" {
		return true
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return false // 해석 실패는 요청 단계의 오류에 맡김
	}
	for _, ip := range ips {
		if isBlockedIP(ip) {
			return true
		}
	}
	return false
}

// envProxyAddr는 환경에 설정된 HTTP(S)/ALL 프록시 주소(host:port)를 반환, 없으면 빈 값.
// 구독 가져오기가 시스템 프록시를 타면 DialContext의 대상이 구독 사이트가 아닌 프록시라 통과시켜야 함.
func envProxyAddr() string {
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		v := strings.TrimSpace(os.Getenv(k))
		if v == "" {
			continue
		}
		u, err := url.Parse(v)
		if err != nil || u.Host == "" {
			continue
		}
		host := u.Host
		if u.Port() == "" {
			port := "80"
			if u.Scheme == "https" {
				port = "443"
			}
			host = net.JoinHostPort(u.Hostname(), port)
		}
		return host
	}
	return ""
}

// ssrfSafeDialContext는 실제 연결할 때 다시 해석해 공인 IP만 다이얼한다.
//
// 「요청 전 LookupIP + 요청 때 도메인」만 하면 DNS rebinding 창이 남음: 검증 때는 공인으로,
// 연결 때는 127.0.0.1로 해석. 여기서는 해석 결과를 dial 단계에 못 박고 차단 주소는 건너뜀.
func ssrfSafeDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	// 출구 프록시를 명시 설정했으면 연결 대상은 프록시 자체(흔히 127.0.0.1:7897)라
	// SSRF 규칙이 막으면 안 됨 — 프록시는 운영자가 직접 설정한 신뢰 출구.
	if p := envProxyAddr(); p != "" && strings.EqualFold(p, addr) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{}
	var lastErr error
	tried := false
	for _, ip := range ips {
		if isBlockedIP(ip.IP) {
			continue
		}
		tried = true
		conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		if derr == nil {
			return conn, nil
		}
		lastErr = derr
	}
	if !tried {
		return nil, fmt.Errorf("구독 주소가 루프백/사설망/예약 주소로만 해석되어 거부됨(SSRF 방지)")
	}
	return nil, lastErr
}

// decodeSubscriptionBase64는 「본문에 scheme도 YAML 구조도 없을」 때만 시도해
// 일반 텍스트를 base64로 오판하지 않게.
func decodeSubscriptionBase64(raw string) string {
	if strings.Contains(raw, "://") || strings.Contains(raw, "proxies:") ||
		strings.Contains(raw, "proxy-groups:") || strings.Contains(raw, "mixed-port:") {
		return raw
	}
	// 구독의 base64는 표준/패딩 없음/URL-safe 등 여러 표기(URL-safe는 token이 기본인 구독에 흔함)라
	// Standard만 시도하면 못 풀어 결국 원문으로 해석해 노드 0개가 된다.
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding,
	} {
		dec, err := enc.DecodeString(raw)
		if err != nil {
			continue
		}
		s := strings.TrimSpace(string(dec))
		if strings.Contains(s, "://") || strings.Contains(s, "proxies:") || strings.Contains(s, "mixed-port:") {
			return s
		}
	}
	return raw
}

// 구독에는 「남은 트래픽/만료 시간/홈페이지」 같은 정보 줄이나 가짜 노드가 섞이기 쉬움: 프록시가 아니다.
// 판단은 보수적이어야 함 — 실제 노드 이름에도 「트래픽」이 들어갈 수 있어 Clash 노드 이름은
// 앞부분에 나온 명확한 정보 단어만 인정. URI 목록에서 "://"가 없는 줄은 더 넓은 키워드 허용.
var infoLineRE = regexp.MustCompile(`(?i)(剩余流量|剩余|距下次|下次重置|到期|过期|有效期|套餐|官网|订阅|重置|流量|已用|总量|traffic|expire|expiry|reset|website|official|\d+(\.\d+)?\s*(GB|TB|MB)|20\d{2}[-/年]\d{1,2})`)

var infoNodeNameRE = regexp.MustCompile(`(?i)^\s*(剩余|到期|过期|有效期|套餐|官网|订阅|重置|流量\s*[:：]|traffic|expire|expiry|reset|website|official)`)

// isSubscriptionInfoLine은 URI 목록의 한 줄이 노드가 아닌 「정보 줄」인지 판정.
func isSubscriptionInfoLine(line string) bool {
	return infoLineRE.MatchString(strings.TrimSpace(line))
}

// isInfoNodeName은 Clash proxies의 이름이 구독에 딸린 가짜 노드인지 판정.
func isInfoNodeName(name string) bool {
	name = strings.TrimSpace(name)
	if infoNodeNameRE.MatchString(name) {
		return true
	}
	// 이름 앞에 emoji/장식 기호가 붙을 수 있어(「🌐︎ 官网: ...」) 선두 앵커가 안 맞는다.
	// 이 단어들은 실제 노드 이름에 거의 안 나오므로 포함 판정으로 대비.
	for _, kw := range []string{"공식 사이트", "잔여 트래픽", "만료 시간", "다음 초기화", "구독 주소", "官网", "剩余流量", "到期时间", "下次重置", "订阅地址"} {
		if strings.Contains(name, kw) {
			return true
		}
	}
	return false
}

// parseClashSubscription은 Clash / sing-box YAML을 인식해 해석.
// ok=false면 이 텍스트는 Clash 설정이 아님(URI 목록 해석기에 맡김).
func parseClashSubscription(body string) (subscriptionFetchResult, bool) {
	raw := strings.TrimSpace(body)
	var cfg clashConfig
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		return subscriptionFetchResult{}, false
	}
	// Clash의 구조 키가 있어야 YAML 구독으로 침. 일반 YAML(k8s 설정 등)을
	// 프록시로 오인하면 안 됨.
	if len(cfg.Proxies) == 0 && len(cfg.ProxyGroups) == 0 && len(cfg.ProxyProviders) == 0 &&
		cfg.MixedPort == 0 && cfg.Port == 0 && cfg.SocksPort == 0 {
		return subscriptionFetchResult{}, false
	}

	res := subscriptionFetchResult{
		Format:         "clash",
		Supported:      []string{},
		ClashYAML:      raw,
		Proxies:        len(cfg.Proxies),
		ProxyGroups:    len(cfg.ProxyGroups),
		ProxyProviders: len(cfg.ProxyProviders),
	}
	for _, g := range cfg.ProxyGroups {
		name, _ := g["name"].(string)
		if strings.TrimSpace(name) == "" {
			continue
		}
		res.GroupNames = append(res.GroupNames, name)
		gi := subGroupInfo{Name: name, Type: strings.TrimSpace(fmt.Sprint(g["type"]))}
		if members, ok := g["proxies"].([]any); ok {
			for _, m := range members {
				if s, ok := m.(string); ok && strings.TrimSpace(s) != "" {
					gi.Members = append(gi.Members, s)
				}
			}
		}
		res.Groups = append(res.Groups, gi)
	}
	seenPort := map[int]bool{}
	addPort := func(p int) {
		if p > 0 && !seenPort[p] {
			seenPort[p] = true
			res.LocalPorts = append(res.LocalPorts, p)
		}
	}
	addPort(cfg.MixedPort)
	addPort(cfg.Port)
	addPort(cfg.SocksPort)
	addPort(cfg.RedirPort)
	addPort(cfg.TProxyPort)

	for _, p := range cfg.Proxies {
		if isInfoNodeName(p.Name) {
			res.Ignored++
			continue
		}
		res.Nodes = append(res.Nodes, subNodeInfo{Name: p.Name, Type: strings.ToLower(strings.TrimSpace(p.Type))})
		typ := strings.ToLower(strings.TrimSpace(p.Type))
		scheme := ""
		switch typ {
		case "http":
			scheme = "http"
			if p.TLS {
				scheme = "https"
			}
		case "https":
			scheme = "https"
		case "socks5", "socks":
			scheme = "socks5"
		default:
			res.Unsupported++
			continue
		}
		if strings.TrimSpace(p.Server) == "" || p.Port <= 0 || p.Port > 65535 {
			res.Invalid++
			continue
		}
		u := &url.URL{Scheme: scheme, Host: net.JoinHostPort(p.Server, strconv.Itoa(p.Port))}
		if p.Username != "" || p.Password != "" {
			u.User = url.UserPassword(p.Username, p.Password)
		}
		norm, err := traffic.ValidateProxyURL(u.String())
		if err != nil {
			res.Invalid++
			continue
		}
		res.Supported = append(res.Supported, norm.String())
	}
	res.DirectNodes = len(res.Supported)
	res.Text = strings.Join(res.Supported, "\n")

	// 그룹 구성원에는 「그룹 참조」「가짜 노드」가 있을 수 있음: 노드 관리 페이지에는 실제 노드만 남김.
	real := make(map[string]bool, len(res.Nodes))
	for _, n := range res.Nodes {
		real[n.Name] = true
	}
	for i := range res.Groups {
		kept := res.Groups[i].Members[:0]
		for _, m := range res.Groups[i].Members {
			if real[m] {
				kept = append(kept, m)
			}
		}
		res.Groups[i].Members = kept
	}

	var notes []string
	if cfg.MixedPort > 0 {
		notes = append(notes, fmt.Sprintf("설정에 mixed-port=%d가 포함되어 이 머신의 Clash 포트로 바로 쓸 수 있습니다", cfg.MixedPort))
	}
	if res.Ignored > 0 {
		notes = append(notes, fmt.Sprintf("노드가 아닌 정보 %d건을 무시함(잔여 트래픽/만료 시간/공식 사이트 등)", res.Ignored))
	}
	if res.Unsupported > 0 {
		notes = append(notes, fmt.Sprintf("vmess/ss/trojan/vless 등 노드가 %d개 있으며, sing-box 커널을 시작해야 쓸 수 있습니다", res.Unsupported))
	}
	if res.ProxyProviders > 0 {
		notes = append(notes, fmt.Sprintf("설정에 proxy-providers가 %d개 포함되어 있으며, 노드는 sing-box가 런타임에 가져옵니다", res.ProxyProviders))
	}
	if res.Proxies == 0 && res.ProxyProviders == 0 {
		notes = append(notes, "Clash 설정에 proxies / proxy-providers가 없습니다: 구독이 만료되었거나 특정 UA가 필요하거나 반환된 것이 템플릿일 수 있습니다; 구독 상태를 확인하세요")
	}
	if res.DirectNodes == 0 && res.Unsupported > 0 {
		notes = append(notes, "이 구독에는 HTTP/SOCKS5 상류로 바로 쓸 수 있는 노드가 없습니다; 「sing-box 시작」을 쓰거나 「이 머신의 Clash 감지」를 쓰세요")
	}
	res.Note = strings.Join(notes, "；")
	return res, true
}

func parseSubscriptionText(body string) subscriptionFetchResult {
	raw := strings.TrimSpace(decodeSubscriptionBase64(strings.TrimSpace(body)))
	if res, ok := parseClashSubscription(raw); ok {
		return res
	}

	res := subscriptionFetchResult{Format: "uri", Supported: []string{}}
	for _, ln := range strings.Split(raw, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		low := strings.ToLower(ln)
		switch {
		case strings.HasPrefix(low, "vmess://"), strings.HasPrefix(low, "vless://"),
			strings.HasPrefix(low, "ss://"), strings.HasPrefix(low, "trojan://"),
			strings.HasPrefix(low, "hysteria"), strings.HasPrefix(low, "tuic://"),
			strings.HasPrefix(low, "wireguard://"):
			res.Unsupported++
		case strings.HasPrefix(low, "http://"), strings.HasPrefix(low, "https://"), strings.HasPrefix(low, "socks5://"), strings.HasPrefix(low, "socks5h://"):
			res.Supported = append(res.Supported, ln)
		case strings.HasPrefix(low, "socks://"):
			res.Supported = append(res.Supported, "socks5://"+ln[len("socks://"):])
		case isSubscriptionInfoLine(ln):
			// 「剩余流量：100GB」「到期时间：2026-12-01」「官网：…」 등이며 노드가 아님.
			res.Ignored++
		default:
			// host:port 或 host:port:user:pass
			if strings.Count(ln, ":") >= 1 && !strings.ContainsAny(ln, " \t") {
				res.Supported = append(res.Supported, ln)
			} else {
				res.Invalid++
			}
		}
	}
	res.DirectNodes = len(res.Supported)
	res.Text = strings.Join(res.Supported, "\n")
	if res.Ignored > 0 {
		res.Note = fmt.Sprintf("노드가 아닌 정보 %d건을 무시함(잔여 트래픽/만료 시간/공식 사이트 등).", res.Ignored)
	}
	if res.Unsupported > 0 {
		note := fmt.Sprintf("노드 %d개가 vmess/ss/trojan/vless 등 프로토콜이며, 로컬 sing-box 커널이 있어야 쓸 수 있습니다; http/https/socks5 노드는 바로 가져올 수 있고, 또는 sing-box로 구독 전체를 시작하세요.", res.Unsupported)
		if res.Note != "" {
			res.Note += " " + note
		} else {
			res.Note = note
		}
	}
	// 가장 흔한 「가져오기가 안 됨」: 구독 만료/특정 UA 필요 시 로그인 페이지나 오류 페이지(HTML)를 반환해
	// 해석 결과가 노드 0개이고 아무 안내도 없어 사용자는 「사용 가능한 노드 없음」만 본다.
	lower := strings.ToLower(raw)
	switch {
	case strings.TrimSpace(raw) == "":
		res.Note = "구독이 빈 내용을 반환함: 구독이 만료되었는지, 특정 UA가 필요한지, 주소가 에어포트 위험 관리에 걸렸는지 확인하세요"
	case res.DirectNodes == 0 && res.Unsupported == 0 && (strings.Contains(lower, "<html") || strings.Contains(lower, "<!doctype html")):
		res.Note = "구독이 노드 설정이 아니라 웹 페이지를 반환함(구독 만료, 로그인 페이지, UA 위험 관리에서 흔함); 구독 상태를 확인하거나 UA를 바꾸세요"
	}
	return res
}

// subscriptionUserAgents는 구독의 UA 교대 표.
//
// 현장 실측(2026-11-12, 실제 구독): 같은 구독 URL
//   - 브라우저 UA → HTTP 403(구독 사이트가 UA로 위험 통제)
//   - clash.meta → 200 + 완전한 Clash YAML(29 proxies)
//   - sing-box/1.19.34 → 200 + 간소 설정
//
// 옛 구현은 브라우저 UA를 고정해 「사용자가 사용 가능을 확인한 구독」이 플랫폼에서는 안 들어갔다.
// 「반환 노드가 가장 많은」 순서로 시도하고 첫 200을 채택.
var subscriptionUserAgents = []string{
	"clash.meta",
	"ClashMetaForAndroid/2.10.1",
	"sing-box/1.19.34",
	"ClashforWindows/0.20.39",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
}

// fetchSubscriptionBody는 구독 원문을 가져옴. 모든 호출자가 같은 SSRF 규칙 공유:
// 첫 홉과 각 리다이렉트 모두 루프백/사설망/링크로컬 주소 거부.
//
// subscriptionUserAgents로 UA를 교대: 구독 사이트는 흔히 UA에 따라 403이나 다른 형식을 주므로
// 브라우저 UA로 Clash 노드를 받을 거라 가정할 수 없음. 200만 성공이며 403/401은 UA를 바꿔 계속,
// 다른 비200도 한 번 바꿈(UA마다 상태 코드가 다른 사이트가 있음).
func fetchSubscriptionBody(ctx context.Context, rawURL string) ([]byte, string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, "", fmt.Errorf("구독 주소는 http(s) 절대 주소여야 합니다")
	}
	if privateHost(u.Hostname()) {
		return nil, "", fmt.Errorf("구독 주소가 루프백/사설망 주소로 해석되어 거부됨(SSRF 방지)")
	}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           ssrfSafeDialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("리다이렉트 횟수가 너무 많습니다")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("http(s)가 아닌 주소로 리다이렉트")
			}
			if privateHost(req.URL.Hostname()) {
				return fmt.Errorf("루프백/사설망 주소로 리다이렉트되어 거부됨")
			}
			return nil
		},
	}

	var lastErr error
	for _, ua := range subscriptionUserAgents {
		hr, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, "", err
		}
		hr.Header.Set("User-Agent", ua)
		hr.Header.Set("Accept", "*/*")
		resp, err := client.Do(hr)
		if err != nil {
			lastErr = fmt.Errorf("구독 가져오기 실패(UA=%s): %w", uaLabel(ua), err)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 2048))
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("구독이 %d 반환(UA=%s; 구독 만료, 특정 UA 요구, 에어포트 위험 관리 여부 확인)",
				resp.StatusCode, uaLabel(ua))
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		contentType := resp.Header.Get("Content-Type")
		_ = resp.Body.Close()
		if err != nil {
			lastErr = fmt.Errorf("구독 읽기 실패(UA=%s): %w", uaLabel(ua), err)
			continue
		}
		return body, contentType, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("구독 가져오기 실패: 사용 가능한 UA 없음")
	}
	return nil, "", lastErr
}

// uaLabel은 UA의 제품 이름만 오류에 넣음(전체 UA/구독 URL이 로그에 남지 않게).
func uaLabel(ua string) string {
	if i := strings.IndexByte(ua, '/'); i > 0 {
		return ua[:i]
	}
	if i := strings.IndexByte(ua, ' '); i > 0 {
		return ua[:i]
	}
	return ua
}

func (s *Server) proxyPoolSubscriptionFetch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL         string `json:"url"`
		IncludeYAML *bool  `json:"include_yaml"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, "요청 형식 오류")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	body, contentType, err := fetchSubscriptionBody(ctx, req.URL)
	if err != nil {
		writeErr(w, 502, err.Error())
		return
	}
	res := parseSubscriptionText(string(body))
	if res.Note == "" && strings.Contains(strings.ToLower(contentType), "yaml") && res.Format != "clash" {
		res.Note = "구독이 YAML을 반환했으나 Clash 구조를 인식하지 못함; URI 목록으로 파싱함"
	}
	if req.IncludeYAML != nil && !*req.IncludeYAML {
		res.ClashYAML = ""
	}
	writeJSON(w, 200, res)
}
