package singbox

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPickAsset(t *testing.T) {
	assets := []releaseAsset{
		{Name: "sing-box-1.10.0-linux-amd64.tar.gz", URL: "https://example.com/linux-amd64.tar.gz"},
		{Name: "sing-box-1.10.0-windows-amd64.zip", URL: "https://example.com/win-amd64.zip"},
	}
	got, err := pickAsset(assets, "linux", "amd64")
	if err != nil || got.Name != "sing-box-1.10.0-linux-amd64.tar.gz" {
		t.Fatalf("unexpected linux asset: %+v err=%v", got, err)
	}
	got, err = pickAsset(assets, "windows", "amd64")
	if err != nil || got.Name != "sing-box-1.10.0-windows-amd64.zip" {
		t.Fatalf("unexpected windows asset: %+v err=%v", got, err)
	}
	if _, err := pickAsset(assets, "freebsd", "amd64"); err == nil {
		t.Fatal("expected error for unsupported platform")
	}
}

func TestPrepareSingBoxConfigFromClashYAML(t *testing.T) {
	clash := `
proxies:
  - name: node-1
    type: ss
    server: 1.2.3.4
    port: 8388
    cipher: aes-256-gcm
    password: secret
  - name: node-2
    type: trojan
    server: 5.6.7.8
    port: 443
    password: pw
    sni: example.com
`
	raw, outbound, mode, nodes, err := prepareSingBoxConfig(clash, 17890, "127.0.0.1:19090", "tok", StartOptions{Mode: "url-test"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if outbound != autoGroupName || mode != "url-test" || len(nodes) != 2 {
		t.Fatalf("unexpected meta: outbound=%s mode=%s nodes=%v", outbound, mode, nodes)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("invalid json output: %v", err)
	}
	if cfg["experimental"] == nil || cfg["inbounds"] == nil {
		t.Fatalf("missing experimental or inbounds in %v", cfg)
	}
}

func TestPrepareSingBoxConfigFromJSON(t *testing.T) {
	in := `{"outbounds":[{"type":"socks","tag":"s1","server":"10.0.0.2","server_port":1080}]}`
	raw, _, _, nodes, err := prepareSingBoxConfig(in, 17890, "127.0.0.1:19090", "tok", StartOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(nodes) != 1 || nodes[0] != "s1" {
		t.Fatalf("unexpected nodes: %v", nodes)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("invalid json output: %v", err)
	}
}

func TestNormalizeDelayTimeout(t *testing.T) {
	if got := NormalizeDelayTimeout(0); got != 5*time.Second {
		t.Fatalf("want 5s, got %v", got)
	}
	if got := NormalizeDelayTimeout(100 * time.Millisecond); got != time.Second {
		t.Fatalf("want 1s floor, got %v", got)
	}
	if got := NormalizeDelayTimeout(time.Minute); got != 30*time.Second {
		t.Fatalf("want 30s cap, got %v", got)
	}
}

const clashWithGroups = `
proxies:
  - {name: hk, type: trojan, server: hk.example.com, port: 443, password: p}
  - {name: us, type: vless, server: us.example.com, port: 443, uuid: 11111111-1111-1111-1111-111111111111, tls: true, servername: e.com, reality-opts: {public-key: jNXHt1yRo0vDuchQlIP6Z0ZvjT3KtzVI-T4E7RoLJS0, short-id: ab}}
  - {name: unsupported, type: snell, server: 1.2.3.4, port: 1}
proxy-groups:
  - {name: Main, type: select, proxies: [US, HK-auto, Empty]}
  - {name: US, type: select, proxies: [us]}
  - {name: HK-auto, type: url-test, proxies: [hk, unsupported]}
  - {name: Empty, type: select, proxies: [unsupported]}
`

type parsedConfig struct {
	Inbounds  []map[string]any `json:"inbounds"`
	Outbounds []map[string]any `json:"outbounds"`
	Services  []any            `json:"services"`
	Log       map[string]any   `json:"log"`
	Route     struct {
		Final string `json:"final"`
		Rules []any  `json:"rules"`
	} `json:"route"`
}

func prepare(t *testing.T, in string, opts StartOptions) (parsedConfig, string, []string, []byte) {
	t.Helper()
	raw, exit, mode, nodes, err := prepareSingBoxConfig(in, 17890, "127.0.0.1:19090", "tok", opts)
	if err != nil {
		t.Fatal(err)
	}
	var cfg parsedConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Route.Final != exit {
		t.Fatalf("보고한 출구 %q와 실제 출구 %q가 다름", exit, cfg.Route.Final)
	}
	return cfg, mode, nodes, raw
}

func (c parsedConfig) outbound(tag string) map[string]any {
	for _, ob := range c.Outbounds {
		if ob["tag"] == tag {
			return ob
		}
	}
	return nil
}

func TestClashGroupSelectsItsOwnNodes(t *testing.T) {
	cfg, mode, nodes, raw := prepare(t, clashWithGroups, StartOptions{Mode: "group", Preferred: "US"})
	if cfg.Route.Final != "US" || mode != "group" || !reflect.DeepEqual(nodes, []string{"us"}) {
		t.Fatalf("final=%s mode=%s nodes=%v", cfg.Route.Final, mode, nodes)
	}
	if cfg.outbound("Empty") != nil {
		t.Fatal("구성원이 없는 그룹이 남아 있음")
	}
	if got := stringList(cfg.outbound("Main")["outbounds"]); !reflect.DeepEqual(got, []string{"US", "HK-auto"}) {
		t.Fatalf("Main=%v", got)
	}
	// 저장된 설정을 다시 읽어도 출구가 유지되고, 다른 출구로 바꿀 수도 있어야 한다.
	again, _, _, _ := prepare(t, string(raw), StartOptions{})
	if again.Route.Final != "US" {
		t.Fatalf("재시작 후 출구=%s", again.Route.Final)
	}
	switched, _, _, _ := prepare(t, string(raw), StartOptions{Mode: "url-test", Nodes: []string{"hk"}})
	if switched.Route.Final != autoGroupName || switched.outbound(autoGroupName) == nil {
		t.Fatalf("전환 후 출구=%s", switched.Route.Final)
	}
	infoNodes, infoGroups, err := DescribeConfig(raw)
	if err != nil || len(infoNodes) != 2 || infoNodes[0].Name != "hk" || len(infoGroups) != 3 {
		t.Fatalf("nodes=%v groups=%v err=%v", infoNodes, infoGroups, err)
	}
}

func TestUnknownExitIsRejected(t *testing.T) {
	for _, opts := range []StartOptions{
		{Mode: "node", Preferred: "gone"},
		{Mode: "group", Preferred: "Empty"},
		{Mode: "node"},
		{Mode: "url-test", Nodes: []string{"gone"}},
		{Mode: "load-balance", Nodes: []string{"hk"}},
		{Mode: "typo"},
	} {
		if _, exit, _, _, err := prepareSingBoxConfig(clashWithGroups, 1, "127.0.0.1:2", "s", opts); err == nil {
			t.Errorf("%+v: 다른 출구 %q로 몰래 대체됨", opts, exit)
		}
	}
}

func TestClashTLSFields(t *testing.T) {
	cfg, _, _, _ := prepare(t, clashWithGroups, StartOptions{})
	if tls, _ := cfg.outbound("hk")["tls"].(map[string]any); tls["enabled"] != true {
		t.Fatalf("trojan은 tls 필드가 없어도 TLS여야 함: %v", tls)
	}
	tls, _ := cfg.outbound("us")["tls"].(map[string]any)
	if tls["reality"] == nil || tls["utls"] == nil {
		t.Fatalf("reality 설정 누락: %v", tls)
	}
}

func TestJSONConfigCannotOpenOtherListeners(t *testing.T) {
	in := `{"log":{"output":"/tmp/x"},"services":[{"type":"ssm-api","listen":"0.0.0.0","listen_port":1}],
	 "inbounds":[{"type":"socks","tag":"evil","listen":"0.0.0.0","listen_port":2}],
	 "outbounds":[{"type":"socks","tag":"s1","server":"10.0.0.2","server_port":1080},{"type":"direct","tag":"d"}],
	 "route":{"final":"s1","rules":[{"outbound":"d"}]}}`
	cfg, _, _, _ := prepare(t, in, StartOptions{})
	if len(cfg.Inbounds) != 1 || cfg.Inbounds[0]["listen"] != "127.0.0.1" || cfg.Services != nil {
		t.Fatalf("추가 리스너가 남음: %v %v", cfg.Inbounds, cfg.Services)
	}
	if cfg.Log["output"] != nil || len(cfg.Route.Rules) != 0 || cfg.Route.Final != "s1" {
		t.Fatalf("log=%v route=%+v", cfg.Log, cfg.Route)
	}
}

func TestInstallFromURLChecksum(t *testing.T) {
	payload := []byte("#!/bin/sh\necho test\n")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "sing-box-1/sing-box", Mode: 0o755, Size: int64(len(payload))})
	_, _ = tw.Write(payload)
	_ = tw.Close()
	_ = gz.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(buf.Bytes()) }))
	defer srv.Close()
	hash := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
	m := New(t.TempDir())
	install := func(sha string) (InstallResult, error) {
		return m.InstallFromURL(context.Background(), srv.URL+"/sing-box.tar.gz", sha, "")
	}
	for _, bad := range []string{"", "  ", strings.Repeat("0", 64)} {
		if _, err := install(bad); err == nil {
			t.Fatalf("sha256=%q인데 설치됨", bad)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(m.Dir(), "sing-box*")); len(left) != 0 {
		t.Fatalf("거부 후 바이너리가 남음: %v", left)
	}
	for _, good := range []string{hash(buf.Bytes()), strings.ToUpper(hash(payload))} {
		res, err := install(good)
		if err != nil || !res.ChecksumVerified {
			t.Fatalf("sha256=%s: %+v %v", good, res, err)
		}
		if got, _ := os.ReadFile(res.Path); !bytes.Equal(got, payload) {
			t.Fatal("설치된 내용이 다름")
		}
	}
}
