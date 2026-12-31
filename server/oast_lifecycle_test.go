package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pgdb "github.com/JaewonB37/Artex-Strike/db"
)

// TestOASTLifecycleEndToEnd는 이식 요구 사항의 전체 연동 체인을 검증한다:
// config(oast.enabled) → NewManager가 loopback 리스너 시작 → token 발급 →
// 대상 콜백 → 콜백 DB 적재 → 발견 초안 자동 생성(findings, status=pending).
// PG 설정이 없으면 skip(다른 db 의존 테스트와 동일 정책).
func TestOASTLifecycleEndToEnd(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("ARTEX_PG_DSN is not set; skipping OAST end-to-end test")
	}

	// 독립적인 config 파일: oast를 활성화하고 loopback 랜덤 포트(127.0.0.1:0)에 바인딩한다.
	dir := t.TempDir()
	cfg := map[string]any{
		"database": map[string]any{"dsn": dsn},
		"oast": map[string]any{
			"enabled":       true,
			"listen_addr":   "127.0.0.1:0",
			"external_base": "",
		},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARTEX_CONFIG", cfgPath)
	vulnSyncDisabled = true // 이 테스트에는 인텔리전스 동기화가 필요 없다(백그라운드 템플릿 트리 클론 방지).

	m, err := NewManager(dir, "")
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if m.OAST() == nil {
		t.Fatal("oast enabled in config but Manager.OAST() is nil")
	}
	if got := m.OAST().Addr(); got == "" {
		t.Fatal("oast listener has no address")
	}

	// 작업 하나를 생성한다(token이 여기에 속하고 초안의 task_id가 이를 참조한다).
	task, err := m.pg.CreateTask("oast e2e", "verify oast", nil, 0, 300)
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	tok, err := m.OAST().Mint(task.ID, "blind ssrf", time.Hour)
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM oast_interactions WHERE token=$1`, tok.Token)
		_, _ = m.pg.Exec(`DELETE FROM oast_tokens WHERE token=$1`, tok.Token)
	})

	// 대상 콜백(동일 머신 시뮬레이션).
	req, err := http.NewRequest(http.MethodGet, tok.CallbackURL+"?probe=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("User-Agent", "oast-e2e")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("callback status=%d", resp.StatusCode)
	}

	// 콜백 DB 적재 + 발견 초안 생성을 유한 폴링으로 대기한다(짧은 sleep 단언 금지).
	var findingID int64
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		items, err := m.pg.ListOASTInteractions(tok.Token, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) > 0 && items[0].FindingID > 0 {
			findingID = items[0].FindingID
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if findingID == 0 {
		t.Fatal("callback recorded but no finding draft was linked")
	}

	f, err := m.pg.GetFinding(findingID)
	if err != nil {
		t.Fatalf("get finding: %v", err)
	}
	if f.TaskID == nil || *f.TaskID != task.ID {
		t.Fatalf("finding task_id=%v want %d", f.TaskID, task.ID)
	}
	if f.Status != pgdb.FindingPending {
		t.Fatalf("finding status=%q want pending (草稿)", f.Status)
	}
	if f.Worker != "oast" || f.Severity != "low" {
		t.Fatalf("finding worker=%q severity=%q", f.Worker, f.Severity)
	}
	for _, want := range []string{tok.Token, "oast-e2e", "적중 규칙", "출처 IP"} {
		if !strings.Contains(f.Evidence, want) {
			t.Fatalf("finding evidence 缺少 %q: %s", want, f.Evidence)
		}
	}

	// 동일 token의 두 번째 콜백은 같은 초안을 재사용한다(도배 방지).
	resp2, err := http.Get(tok.CallbackURL)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		items, _ := m.pg.ListOASTInteractions(tok.Token, 0, 10)
		if len(items) >= 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	items, err := m.pg.ListOASTInteractions(tok.Token, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) < 2 {
		t.Fatalf("interactions=%d want >=2", len(items))
	}
	if items[1].FindingID != findingID {
		t.Fatalf("second callback finding_id=%d want %d（同一 token 应复用同一条草稿）", items[1].FindingID, findingID)
	}

	// 초안을 수동 정리한다(manager 종료 전, cleanup 순서 문제 방지); token 행은
	// 위에서 등록한 t.Cleanup이 manager 종료 후 최선을 다해 정리한다(실패 무시, 테스트 DB는 일회용).
	if _, err := m.pg.DeleteFinding(findingID); err != nil {
		t.Fatalf("delete finding: %v", err)
	}
	// manager 종료 시 리스너가 중지된다(Close는 멱등이며 t.Cleanup에서의 재호출도 안전하다).
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
}
