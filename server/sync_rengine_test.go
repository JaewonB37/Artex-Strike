package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNormalizeRengineBase(t *testing.T) {
	cases := map[string]string{
		"https://rengine.example.com/": "https://rengine.example.com",
		"rengine.example.com:8443":     "https://rengine.example.com:8443",
		"http://10.0.0.5:8000/":        "http://10.0.0.5:8000",
	}
	for in, want := range cases {
		got, err := normalizeRengineBase(in)
		if err != nil {
			t.Fatalf("normalizeRengineBase(%q) unexpected error: %v", in, err)
		}
		if got != want {
			t.Fatalf("normalizeRengineBase(%q) = %q, want %q", in, got, want)
		}
	}
	if _, err := normalizeRengineBase(""); err == nil {
		t.Fatalf("expected error for empty url")
	}
	if _, err := normalizeRengineBase("ftp://rengine.example.com"); err == nil {
		t.Fatalf("expected error for non-http scheme")
	}
}

func TestRengineAuthHeader(t *testing.T) {
	cases := []struct {
		in         string
		wantHeader string
		wantVal    string
	}{
		{"abc123", "Authorization", "Token abc123"},
		{"Token xyz", "Authorization", "Token xyz"},
		{"Bearer jwt", "Authorization", "Bearer jwt"},
		{"sessionid=deadbeef", "Cookie", "sessionid=deadbeef"},
		{"Cookie: sessionid=abc", "Cookie", "sessionid=abc"},
		{"", "", ""},
	}
	for _, tc := range cases {
		h, v := rengineAuthHeader(tc.in)
		if h != tc.wantHeader || v != tc.wantVal {
			t.Fatalf("rengineAuthHeader(%q) = (%q, %q), want (%q, %q)", tc.in, h, v, tc.wantHeader, tc.wantVal)
		}
	}
}

func TestExtractRengineList(t *testing.T) {
	rawResults := []byte(`{"count":2,"results":[{"name":"a.example.com"},{"name":"b.example.com"}]}`)
	items, err := extractRengineList(rawResults)
	if err != nil || len(items) != 2 {
		t.Fatalf("expected 2 results, got %d (err=%v)", len(items), err)
	}
	rawArr := []byte(`[{"slug":"proj-a"}]`)
	items, err = extractRengineList(rawArr)
	if err != nil || len(items) != 1 {
		t.Fatalf("expected 1 array item, got %d (err=%v)", len(items), err)
	}
}

func TestRengineClientFallbackAndAuth(t *testing.T) {
	var gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path == "/api/listProjects/" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Path == "/api/projects/" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 1, "slug": "demo", "name": "Demo"}})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	hn, hv := rengineAuthHeader("my-token")
	cl := &rengineClient{base: ts.URL, header: hn, value: hv, http: ts.Client()}
	raw, err := cl.getJSONWithFallback(context.Background(), "/api/listProjects/", "/api/projects/", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotAuth != "Token my-token" {
		t.Fatalf("expected Authorization 'Token my-token', got %q", gotAuth)
	}
	items, err := extractRengineList(raw)
	if err != nil || len(items) != 1 {
		t.Fatalf("expected 1 project, got %d (err=%v)", len(items), err)
	}
}
