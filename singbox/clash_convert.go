package singbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// prepareSingBoxConfig는 sing-box JSON 또는 Clash YAML을 받아 로컬 mixed inbound 및
// experimental.clash_api(노드 지연 측정용)가 주입된 sing-box JSON 설정을 반환한다.
func prepareSingBoxConfig(rawText string, mixedPort int, ctrlAddr, ctrlSecret string, opts StartOptions) ([]byte, string, string, []string, error) {
	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" {
		return nil, "", "", nil, errors.New("설정이 비어 있습니다")
	}
	if strings.HasPrefix(trimmed, "{") {
		return prepareSingBoxJSON(trimmed, mixedPort, ctrlAddr, ctrlSecret, opts)
	}
	return convertClashYAMLToSingBox(trimmed, mixedPort, ctrlAddr, ctrlSecret, opts)
}

func prepareSingBoxJSON(rawJSON string, mixedPort int, ctrlAddr, ctrlSecret string, opts StartOptions) ([]byte, string, string, []string, error) {
	var src map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &src); err != nil {
		return nil, "", "", nil, fmt.Errorf("sing-box JSON 파싱 실패: %w", err)
	}
	var outbounds []map[string]any
	for _, key := range []string{"outbounds", "endpoints"} {
		items, _ := src[key].([]any)
		for _, item := range items {
			m, ok := item.(map[string]any)
			if ok {
				outbounds = append(outbounds, m)
			}
		}
	}
	if len(outbounds) == 0 {
		return nil, "", "", nil, errors.New("sing-box 설정에 outbounds가 없습니다")
	}
	current := ""
	if route, ok := src["route"].(map[string]any); ok {
		current = strField(route, "final")
	}
	exit, mode, nodes, auto, err := chooseExit(outbounds, current, opts)
	if err != nil {
		return nil, "", "", nil, err
	}

	// 구독 설정은 신뢰할 수 없는 입력이다. 필요한 부분만 옮기고 나머지 키(inbounds, services,
	// log.output, experimental 등)는 버린다. 그대로 두면 0.0.0.0 리스너나 임의 파일 쓰기가 섞여 들어온다.
	cfg := baseConfig(mixedPort, ctrlAddr, ctrlSecret, exit)
	outs, _ := src["outbounds"].([]any)
	kept := make([]any, 0, len(outs)+1)
	for _, item := range outs {
		if m, ok := item.(map[string]any); ok && auto != nil && strField(m, "tag") == autoGroupName {
			continue
		}
		kept = append(kept, item)
	}
	if auto != nil {
		kept = append(kept, auto)
	}
	cfg["outbounds"] = kept
	if eps, ok := src["endpoints"].([]any); ok && len(eps) > 0 {
		cfg["endpoints"] = eps
	}
	// 노드가 domain_resolver로 참조할 수 있으므로 DNS 서버 목록은 유지한다. 규칙은 버린 rule_set을 참조할 수 있어 제외.
	if dns, ok := src["dns"].(map[string]any); ok {
		if servers, ok := dns["servers"].([]any); ok && len(servers) > 0 {
			keptDNS := map[string]any{"servers": servers}
			if final := strField(dns, "final"); final != "" {
				keptDNS["final"] = final
			}
			cfg["dns"] = keptDNS
			if route, ok := src["route"].(map[string]any); ok && route["default_domain_resolver"] != nil {
				cfg["route"].(map[string]any)["default_domain_resolver"] = route["default_domain_resolver"]
			}
		}
	}
	outBytes, err := compactJSON(cfg)
	return outBytes, exit, mode, nodes, err
}

// autoGroupName은 url-test/fallback 모드에서 선택한 노드로 만드는 그룹의 이름이다.
const autoGroupName = "ARTEX-AUTO"

func baseConfig(mixedPort int, ctrlAddr, ctrlSecret, exit string) map[string]any {
	return map[string]any{
		"log": map[string]any{"level": "warn"},
		"inbounds": []any{map[string]any{
			"type":        "mixed",
			"tag":         "mixed-in",
			"listen":      "127.0.0.1",
			"listen_port": mixedPort,
		}},
		"route": map[string]any{"final": exit},
		"experimental": map[string]any{
			"clash_api": map[string]any{
				"external_controller": ctrlAddr,
				"secret":              ctrlSecret,
			},
		},
	}
}

func isGroupType(t string) bool { return t == "selector" || t == "urltest" }

func isNodeType(t string) bool {
	return t != "" && t != "direct" && t != "block" && t != "dns" && !isGroupType(t)
}

func stringList(v any) []string {
	var out []string
	switch items := v.(type) {
	case []string:
		return append(out, items...)
	case []any:
		for _, x := range items {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// chooseExit는 StartOptions를 실제 출구 태그로 바꾼다. 지정한 노드나 그룹이 없으면 다른 출구로 몰래
// 대체하지 않고 오류를 낸다. nodes는 그 출구가 쓰는 노드 이름이고, auto는 새로 추가할 그룹이다.
func chooseExit(outbounds []map[string]any, current string, opts StartOptions) (exit, mode string, nodes []string, auto map[string]any, err error) {
	byTag := map[string]map[string]any{}
	var nodeTags, groupTags []string
	for _, ob := range outbounds {
		tag, typ := strField(ob, "tag"), strField(ob, "type")
		if tag == "" {
			continue
		}
		byTag[tag] = ob
		if isGroupType(typ) {
			groupTags = append(groupTags, tag)
		} else if isNodeType(typ) {
			nodeTags = append(nodeTags, tag)
		}
	}
	preferred := strings.TrimSpace(opts.Preferred)
	mode = strings.ToLower(strings.TrimSpace(opts.Mode))
	switch mode {
	case "", "group", "node":
		if preferred != "" {
			if byTag[preferred] == nil {
				return "", "", nil, nil, fmt.Errorf("설정에 노드/그룹 %q이(가) 없거나 sing-box로 변환할 수 없습니다", preferred)
			}
			exit = preferred
		} else if mode == "node" {
			return "", "", nil, nil, errors.New("지정 노드 모드에 노드 이름이 없습니다")
		} else if byTag[current] != nil {
			exit = current
		} else if len(groupTags) > 0 {
			exit = groupTags[0]
		} else if len(nodeTags) > 0 {
			exit = nodeTags[0]
		} else {
			return "", "", nil, nil, errors.New("설정에 사용 가능한 프록시 노드가 없습니다")
		}
	case "url-test", "fallback":
		// sing-box에는 순서를 지키는 fallback 그룹이 없어, 두 모드 모두 사용 가능한 가장 빠른 노드를 쓴다.
		nodes = nodeTags
		if len(opts.Nodes) > 0 {
			nodes = filterNodes(nodeTags, opts.Nodes)
		}
		if len(nodes) == 0 {
			return "", "", nil, nil, errors.New("선택한 노드 중 사용할 수 있는 노드가 없습니다")
		}
		auto = map[string]any{
			"type":      "urltest",
			"tag":       autoGroupName,
			"outbounds": nodes,
			"url":       defaultDelayTarget,
			"interval":  "5m",
		}
		return autoGroupName, mode, nodes, auto, nil
	case "load-balance":
		return "", "", nil, nil, errors.New("sing-box는 요청별 라운드로빈을 지원하지 않습니다. 자동 속도 테스트(url-test) 모드를 사용하세요")
	default:
		return "", "", nil, nil, fmt.Errorf("알 수 없는 출구 모드 %q(선택: group/node/url-test/fallback)", opts.Mode)
	}
	ob := byTag[exit]
	if !isGroupType(strField(ob, "type")) {
		return exit, "node", []string{exit}, nil, nil
	}
	mode = "group"
	if exit == autoGroupName {
		mode = "url-test"
	}
	for _, name := range stringList(ob["outbounds"]) {
		if member := byTag[name]; member != nil && isNodeType(strField(member, "type")) {
			nodes = append(nodes, name)
		}
	}
	return exit, mode, nodes, nil, nil
}

func convertClashYAMLToSingBox(yamlText string, mixedPort int, ctrlAddr, ctrlSecret string, opts StartOptions) ([]byte, string, string, []string, error) {
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(yamlText), &doc); err != nil {
		return nil, "", "", nil, fmt.Errorf("Clash YAML 파싱 실패: %w", err)
	}
	rawProxies, _ := doc["proxies"].([]any)
	if len(rawProxies) == 0 {
		return nil, "", "", nil, errors.New("설정에 사용 가능한 프록시 노드(proxies)가 없습니다")
	}

	outbounds := []map[string]any{{"type": "direct", "tag": directTag}}
	tags := map[string]bool{directTag: true, autoGroupName: true}
	var nodeTags []string
	for _, rp := range rawProxies {
		pm, ok := rp.(map[string]any)
		if !ok {
			continue
		}
		ob, tag := clashProxyToOutbound(pm)
		if ob == nil || tags[tag] {
			continue
		}
		tags[tag] = true
		outbounds = append(outbounds, ob)
		nodeTags = append(nodeTags, tag)
	}
	if len(nodeTags) == 0 {
		return nil, "", "", nil, errors.New("변환 가능한 프록시 노드가 없습니다(지원: ss/vmess/vless/trojan/http/socks5/hysteria2/tuic)")
	}
	outbounds = append(outbounds, clashGroupsToOutbounds(doc["proxy-groups"], tags, nodeTags)...)

	exit, mode, nodes, auto, err := chooseExit(outbounds, "", opts)
	if err != nil {
		return nil, "", "", nil, err
	}
	if auto != nil {
		outbounds = append(outbounds, auto)
	}
	cfg := baseConfig(mixedPort, ctrlAddr, ctrlSecret, exit)
	cfg["outbounds"] = outbounds
	outBytes, err := compactJSON(cfg)
	return outBytes, exit, mode, nodes, err
}

const directTag = "DIRECT"

// clashGroupsToOutbounds는 Clash proxy-groups를 selector/urltest로 바꾼다. 변환하지 못한 구성원은 빼고,
// 남은 구성원이 없는 그룹은 버린다. 그룹이 그룹을 참조할 수 있어 변화가 없을 때까지 반복한다.
func clashGroupsToOutbounds(raw any, tags map[string]bool, nodeTags []string) []map[string]any {
	items, _ := raw.([]any)
	type group struct {
		name, typ string
		members   []string
	}
	var groups []group
	known := map[string]bool{}
	for t := range tags {
		known[t] = t != autoGroupName
	}
	for _, item := range items {
		gm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		g := group{name: strField(gm, "name"), members: stringList(gm["proxies"])}
		if g.name == "" || tags[g.name] {
			continue
		}
		switch strings.ToLower(strField(gm, "type")) {
		case "select":
			g.typ = "selector"
		case "url-test", "fallback", "load-balance":
			g.typ = "urltest"
		default:
			continue
		}
		if boolField(gm, "include-all", "include-all-proxies") && strField(gm, "filter", "exclude-filter", "exclude-type") == "" {
			g.members = append(g.members, nodeTags...)
		}
		tags[g.name], known[g.name] = true, true
		groups = append(groups, g)
	}
	for changed := true; changed; {
		changed = false
		kept := groups[:0]
		for _, g := range groups {
			var members []string
			seen := map[string]bool{g.name: true}
			for _, m := range g.members {
				if known[m] && !seen[m] {
					seen[m] = true
					members = append(members, m)
				}
			}
			if len(members) == 0 {
				delete(known, g.name)
				changed = true
				continue
			}
			g.members = members
			kept = append(kept, g)
		}
		groups = kept
	}
	var out []map[string]any
	for _, g := range groups {
		ob := map[string]any{"type": g.typ, "tag": g.name, "outbounds": g.members}
		if g.typ == "urltest" {
			ob["url"] = defaultDelayTarget
			ob["interval"] = "5m"
		}
		out = append(out, ob)
	}
	return out
}

// NodeInfo와 GroupInfo는 저장된 설정의 구성을 화면에 보여 주기 위한 값이다(자격 증명 없음).
type NodeInfo struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type GroupInfo struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Members []string `json:"members"`
}

// DescribeConfig는 sing-box JSON 설정에서 노드와 그룹 목록을 뽑는다.
func DescribeConfig(raw []byte) (nodes []NodeInfo, groups []GroupInfo, err error) {
	var cfg struct {
		Outbounds []map[string]any `json:"outbounds"`
		Endpoints []map[string]any `json:"endpoints"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, nil, fmt.Errorf("sing-box JSON 파싱 실패: %w", err)
	}
	nodes, groups = []NodeInfo{}, []GroupInfo{}
	for _, ob := range append(cfg.Outbounds, cfg.Endpoints...) {
		tag, typ := strField(ob, "tag"), strField(ob, "type")
		switch {
		case tag == "" || tag == autoGroupName:
		case isGroupType(typ):
			groups = append(groups, GroupInfo{Name: tag, Type: typ, Members: stringList(ob["outbounds"])})
		case isNodeType(typ):
			nodes = append(nodes, NodeInfo{Name: tag, Type: typ})
		}
	}
	return nodes, groups, nil
}

func filterNodes(all, want []string) []string {
	if len(want) == 0 {
		return nil
	}
	set := make(map[string]bool, len(all))
	for _, n := range all {
		set[n] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, n := range want {
		if set[n] && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			s := strings.TrimSpace(fmt.Sprint(v))
			if s != "" {
				return s
			}
		}
	}
	return ""
}

func intField(m map[string]any, keys ...string) int {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch t := v.(type) {
		case int:
			return t
		case int64:
			return int(t)
		case float64:
			return int(t)
		}
	}
	return 0
}

func boolField(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := m[k].(bool); ok {
			return v
		}
	}
	return false
}

func clashProxyToOutbound(pm map[string]any) (map[string]any, string) {
	tag := strField(pm, "name")
	typ := strings.ToLower(strField(pm, "type"))
	server := strField(pm, "server")
	port := intField(pm, "port")
	if tag == "" || server == "" || port <= 0 {
		return nil, ""
	}

	ob := map[string]any{
		"tag":         tag,
		"server":      server,
		"server_port": port,
	}

	switch typ {
	case "ss", "shadowsocks":
		ob["type"] = "shadowsocks"
		ob["method"] = strField(pm, "cipher", "method")
		ob["password"] = strField(pm, "password")
		if plugin := strField(pm, "plugin"); plugin != "" {
			po, _ := pm["plugin-opts"].(map[string]any)
			if plugin != "obfs" {
				return nil, ""
			}
			ob["plugin"] = "obfs-local"
			ob["plugin_opts"] = "obfs=" + strField(po, "mode") + ";obfs-host=" + strField(po, "host")
		}
	case "vmess":
		ob["type"] = "vmess"
		ob["uuid"] = strField(pm, "uuid")
		ob["security"] = strField(pm, "cipher")
		if ob["security"] == "" {
			ob["security"] = "auto"
		}
		ob["alter_id"] = intField(pm, "alterId", "alter_id")
		if !applyTLSAndTransport(ob, pm, boolField(pm, "tls")) {
			return nil, ""
		}
	case "vless":
		ob["type"] = "vless"
		ob["uuid"] = strField(pm, "uuid")
		if flow := strField(pm, "flow"); flow != "" {
			ob["flow"] = flow
		}
		if !applyTLSAndTransport(ob, pm, boolField(pm, "tls")) {
			return nil, ""
		}
	case "trojan":
		ob["type"] = "trojan"
		ob["password"] = strField(pm, "password")
		if !applyTLSAndTransport(ob, pm, true) {
			return nil, ""
		}
	case "http":
		ob["type"] = "http"
		if u := strField(pm, "username"); u != "" {
			ob["username"] = u
			ob["password"] = strField(pm, "password")
		}
		if boolField(pm, "tls") {
			ob["tls"] = tlsOptions(pm)
		}
	case "socks5":
		ob["type"] = "socks"
		ob["version"] = "5"
		if u := strField(pm, "username"); u != "" {
			ob["username"] = u
			ob["password"] = strField(pm, "password")
		}
	case "hysteria2", "hy2":
		ob["type"] = "hysteria2"
		ob["password"] = strField(pm, "password")
		ob["tls"] = tlsOptions(pm)
		if v := strField(pm, "obfs"); v != "" {
			ob["obfs"] = map[string]any{"type": v, "password": strField(pm, "obfs-password")}
		}
	case "tuic":
		ob["type"] = "tuic"
		ob["uuid"] = strField(pm, "uuid")
		ob["password"] = strField(pm, "password")
		ob["tls"] = tlsOptions(pm, "h3")
		if v := strField(pm, "congestion-controller"); v != "" {
			ob["congestion_control"] = v
		}
		if v := strField(pm, "udp-relay-mode"); v != "" {
			ob["udp_relay_mode"] = v
		}
	default:
		return nil, ""
	}
	return ob, tag
}

// tlsOptions는 Clash의 TLS 관련 필드를 옮긴다. alpn이 없으면 defaultALPN을 쓴다.
func tlsOptions(pm map[string]any, defaultALPN ...string) map[string]any {
	out := map[string]any{"enabled": true, "insecure": boolField(pm, "skip-cert-verify")}
	if sni := strField(pm, "servername", "sni"); sni != "" {
		out["server_name"] = sni
	}
	alpn := stringList(pm["alpn"])
	if len(alpn) == 0 {
		alpn = defaultALPN
	}
	if len(alpn) > 0 {
		out["alpn"] = alpn
	}
	fingerprint := strField(pm, "client-fingerprint")
	if ro, ok := pm["reality-opts"].(map[string]any); ok {
		out["reality"] = map[string]any{
			"enabled":    true,
			"public_key": strField(ro, "public-key"),
			"short_id":   strField(ro, "short-id"),
		}
		if fingerprint == "" {
			fingerprint = "chrome" // sing-box의 reality는 uTLS가 필수
		}
	}
	if fingerprint != "" && fingerprint != "none" {
		out["utls"] = map[string]any{"enabled": true, "fingerprint": fingerprint}
	}
	return out
}

// applyTLSAndTransport는 지원하지 않는 전송 방식이면 false를 돌려준다. 그대로 두면 절대 연결되지 않는 노드가 된다.
func applyTLSAndTransport(ob, pm map[string]any, useTLS bool) bool {
	if useTLS {
		ob["tls"] = tlsOptions(pm)
	}
	netType := strings.ToLower(strField(pm, "network"))
	switch netType {
	case "", "tcp":
	case "ws":
		wsOpts, _ := pm["ws-opts"].(map[string]any)
		tr := map[string]any{"type": "ws"}
		if wsOpts != nil {
			if path := strField(wsOpts, "path"); path != "" {
				tr["path"] = path
			}
			if hdrs, ok := wsOpts["headers"].(map[string]any); ok {
				tr["headers"] = hdrs
			}
		}
		ob["transport"] = tr
	case "grpc":
		grpcOpts, _ := pm["grpc-opts"].(map[string]any)
		tr := map[string]any{"type": "grpc"}
		if grpcOpts != nil {
			if sn := strField(grpcOpts, "grpc-service-name"); sn != "" {
				tr["service_name"] = sn
			}
		}
		ob["transport"] = tr
	default:
		return false
	}
	return true
}
