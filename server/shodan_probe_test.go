package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNormalizeShodanBase(t *testing.T) {
	cases := map[string]string{
		"":                         "https://api.shodan.io",
		"https://api.shodan.io":    "https://api.shodan.io",
		"https://api.shodan.io/":   "https://api.shodan.io",
		"relay.example.com/shodan": "https://relay.example.com/shodan",
	}
	for in, want := range cases {
		got, err := normalizeShodanBase(in)
		if err != nil {
			t.Fatalf("normalizeShodanBase(%q) unexpected error: %v", in, err)
		}
		if got != want {
			t.Fatalf("normalizeShodanBase(%q) = %q, want %q", in, got, want)
		}
	}
	if _, err := normalizeShodanBase("ftp://api.shodan.io"); err == nil {
		t.Fatalf("expected error for non-http scheme")
	}
}

func TestShodanConfigProbeInternetDBMode(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ip":"1.1.1.1","ports":[53,80,443],"hostnames":[],"cpes":[],"vulns":[],"tags":[]}`))
	}))
	defer ts.Close()

	old := internetDBProbeURL
	internetDBProbeURL = ts.URL
	defer func() { internetDBProbeURL = old }()

	s := &Server{}
	req := httptest.NewRequest(http.MethodPost, "/api/mcp/shodan/test", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	s.testShodanConfig(rec, req)

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if ok, _ := resp["ok"].(bool); !ok {
		t.Fatalf("expected ok=true, got %v", resp)
	}
	if resp["mode"] != "internetdb" {
		t.Fatalf("expected mode=internetdb, got %v", resp["mode"])
	}
}

func TestShodanConfigProbeAPIKeyRotation(t *testing.T) {
	var seen []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Query().Get("key")
		seen = append(seen, key)
		w.Header().Set("Content-Type", "application/json")
		if key == "bad-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"Invalid API key"}`))
			return
		}
		_, _ = w.Write([]byte(`{"plan":"dev","query_credits":100,"scan_credits":50}`))
	}))
	defer ts.Close()

	s := &Server{}
	body := `{"base_url":"` + ts.URL + `","api_key":"bad-key","api_keys":"bad-key\ngood-key"}`
	req := httptest.NewRequest(http.MethodPost, "/api/mcp/shodan/test", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.testShodanConfig(rec, req)

	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if ok, _ := resp["ok"].(bool); !ok {
		t.Fatalf("expected ok=true, got %v", resp)
	}
	if resp["mode"] != "api" || resp["account"] != "key1" || resp["plan"] != "dev" {
		t.Fatalf("unexpected response: %v", resp)
	}
	if len(seen) != 2 || seen[0] != "bad-key" || seen[1] != "good-key" {
		t.Fatalf("unexpected key order: %v", seen)
	}
}
