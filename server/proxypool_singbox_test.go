package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/JaewonB37/Artex-Strike/singbox"
)

func TestProxyPoolSingboxConfigMissingAndPresent(t *testing.T) {
	dir := t.TempDir()
	mgr := singbox.New(dir)
	srv := &Server{m: &Manager{singbox: mgr}}

	// Missing config -> 404
	rec := httptest.NewRecorder()
	srv.proxyPoolSingboxConfig(rec, httptest.NewRequest(http.MethodGet, "/api/proxypool/singbox/config", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when config missing, got %d", rec.Code)
	}

	// Write dummy config -> 200
	if err := os.MkdirAll(mgr.Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mgr.Dir(), "config.json"), []byte(`{"inbounds":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	srv.proxyPoolSingboxConfig(rec, httptest.NewRequest(http.MethodGet, "/api/proxypool/singbox/config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when config exists, got %d", rec.Code)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if out["format"] != "singbox" {
		t.Fatalf("expected format=singbox, got %v", out["format"])
	}
	if out["clash_yaml"] != `{"inbounds":[]}` {
		t.Fatalf("expected clash_yaml to match config.json, got %v", out["clash_yaml"])
	}
}

// 구독 주소를 쓸 수 없을 때 화면은 이 응답을 구독 조회 결과와 똑같이 읽는다.
func TestProxyPoolSingboxConfigMatchesSubscriptionShape(t *testing.T) {
	mgr := singbox.New(t.TempDir())
	srv := &Server{m: &Manager{singbox: mgr}}
	get := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.proxyPoolSingboxConfig(rec, httptest.NewRequest("GET", "/api/proxypool/singbox/config", nil))
		return rec
	}
	if rec := get(); rec.Code != 404 {
		t.Fatalf("설정이 없을 때 status=%d, 기대 404", rec.Code)
	}
	cfgPath := mgr.Status().ConfigPath
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := `{"outbounds":[{"type":"http","tag":"n1","server":"1.2.3.4","server_port":8080},{"type":"selector","tag":"G","outbounds":["n1"]}]}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := get()
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var res subscriptionFetchResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Format != "singbox" || res.ClashYAML != cfg {
		t.Fatalf("응답 형식 이상: %+v", res)
	}
	if len(res.Nodes) != 1 || res.Nodes[0].Name != "n1" || len(res.GroupNames) != 1 || res.GroupNames[0] != "G" {
		t.Fatalf("nodes=%+v groups=%v", res.Nodes, res.GroupNames)
	}
}
