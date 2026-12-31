package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/JaewonB37/Artex-Strike/hostd"
	"github.com/JaewonB37/Artex-Strike/hosttools"
)

// startFakeHostd는 임시 unix socket에 최소 hostd 대역을 띄움:
//   - POST /jobs: tool_id=="sqlmap"이면 400(「설치됨」류 거부 모사),
//     나머지는 200 + {"id":"job-N"};
//   - 다른 경로는 404.
func startFakeHostd(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	sock := filepath.Join(dir, "hostd.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var seq atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("POST /jobs", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ToolID string `json:"tool_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.ToolID == "sqlmap" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("sqlmap 已安装"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, `{"id":"job-%d"}`, seq.Add(1))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = ln.Close()
		_ = os.Remove(sock)
	})
	return sock
}

// 일괄 설치: 합법 항목은 하나씩 도우미에 전달해 job id를 받고, 모르는 항목과 도우미가 거부한 항목은
// 사유와 함께 skipped. 중복 항목은 제거.
func TestHostenvInstallBatch(t *testing.T) {
	sock := startFakeHostd(t)
	t.Setenv("ARTEX_HOSTD_SOCKET", sock)
	s := &Server{}

	body, _ := json.Marshal(map[string]any{
		"ids": []string{"nmap", "sqlmap", "no-such-tool", "nmap", "ffuf"},
	})
	w := httptest.NewRecorder()
	s.hostenvInstallBatch(w, httptest.NewRequest("POST", "/api/hostenv/install-batch", strings.NewReader(string(body))))

	if w.Code != http.StatusOK {
		t.Fatalf("状态码=%d body=%s", w.Code, w.Body.String())
	}
	var res struct {
		Started []struct {
			JobID  string `json:"job_id"`
			ToolID string `json:"tool_id"`
		} `json:"started"`
		Skipped []struct {
			ToolID string `json:"tool_id"`
			Reason string `json:"reason"`
		} `json:"skipped"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Started) != 2 {
		t.Fatalf("started=%v，应为 nmap 与 ffuf 两项", res.Started)
	}
	gotTools := map[string]bool{}
	for _, j := range res.Started {
		gotTools[j.ToolID] = true
		if j.JobID == "" {
			t.Fatalf("started 项缺少 job_id: %+v", j)
		}
	}
	if !gotTools["nmap"] || !gotTools["ffuf"] {
		t.Fatalf("started 应含 nmap/ffuf: %+v", res.Started)
	}
	if len(res.Skipped) != 2 {
		t.Fatalf("skipped=%v，应为 sqlmap 与 no-such-tool 两项", res.Skipped)
	}
	reasons := map[string]string{}
	for _, sk := range res.Skipped {
		reasons[sk.ToolID] = sk.Reason
	}
	if reasons["no-such-tool"] != "알 수 없는 도구" {
		t.Fatalf("no-such-tool 的跳过原因=%q", reasons["no-such-tool"])
	}
	if reasons["sqlmap"] == "" {
		t.Fatal("sqlmap 被助手拒绝时应带回原因")
	}
}

func TestHostenvMirror(t *testing.T) {
	t.Setenv("ARTEX_HOSTD_SOCKET", startFakeHostd(t))
	s := &Server{}
	tool := hosttools.Tool{ID: "nmap", Kind: hosttools.KindApt}
	_, code, err := s.forwardHostInstall(context.Background(), tool, "", hostd.InstallSources{APT: "tencent"})
	if err != nil || code != http.StatusConflict {
		t.Fatalf("selected mirror should require a compatible helper: %d %v", code, err)
	}
	_, code, err = s.forwardHostInstall(context.Background(), tool, "", hostd.InstallSources{})
	if err != nil || code != http.StatusOK {
		t.Fatalf("default install should still work with the older helper: %d %v", code, err)
	}
}

// 빈 목록과 초장 목록은 바로 400, 도우미를 안 건드림.
func TestHostenvInstallBatchValidation(t *testing.T) {
	s := &Server{}
	w := httptest.NewRecorder()
	s.hostenvInstallBatch(w, httptest.NewRequest("POST", "/api/hostenv/install-batch", strings.NewReader(`{"ids":[]}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("空列表应 400，got %d", w.Code)
	}
	w2 := httptest.NewRecorder()
	ids := make([]string, 101)
	for i := range ids {
		ids[i] = "x"
	}
	b, _ := json.Marshal(map[string]any{"ids": ids})
	s.hostenvInstallBatch(w2, httptest.NewRequest("POST", "/api/hostenv/install-batch", strings.NewReader(string(b))))
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("超长列表应 400，got %d", w2.Code)
	}
}
