package server

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/JaewonB37/Artex-Strike/db"
)

// 진단 패키지 v2는 findings를 실제로 내보낼 수 있어야 함(v1의 COALESCE(bigint,”)는 항상 [] 만듦).
func TestDiagnosticsV2IncludesFindingsAndEntities(t *testing.T) {
	dsn, _, err := db.TestDSN()
	if err != nil {
		t.Skip("no test database configured")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTask("diag-v2", "验证诊断包", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	store := d.Exploration(task.ExplorationID)
	if _, err := store.AddNode(db.KindGoal, map[string]any{"text": "拿到 root", "criteria": "whoami uid=0"}, 0, "open", "goals", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddNode(db.KindIntent, map[string]any{"summary": "探测登录口"}, 5, "exhausted", "planner", nil); err != nil {
		t.Fatal(err)
	}
	fid, err := d.AddFinding(task.ID, 0, "SQL注入", "登录口 SQLi", "high", "summary", "curl -d x=1 http://t/?id=1 HTTP/1.1 200", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fid == 0 {
		t.Fatal("finding 未写入")
	}

	s := &Server{m: &Manager{pg: d}, engine: &Engine{}}
	b := s.collectDiagnostics(diagnosticsOptions{Since: time.Now().Add(-24 * time.Hour)})

	findings, ok := b.sections["findings"]
	if !ok {
		t.Fatal("缺少 findings 节")
	}
	if findings.Error != "" {
		t.Fatalf("findings 节报错: %s", findings.Error)
	}
	if findings.Rows == 0 {
		t.Fatalf("findings 节为空（BIGINT 类型 bug 可能复发）")
	}
	if _, ok := b.sections["findings_debug"]; !ok {
		t.Fatal("缺少 findings_debug 对账节")
	}
	tasks := b.sections["tasks"]
	if tasks.Error != "" || tasks.Rows == 0 {
		t.Fatalf("tasks 节异常: err=%q rows=%d", tasks.Error, tasks.Rows)
	}
	goals := b.sections["goals"]
	if goals.Rows == 0 {
		t.Fatal("goals 节为空")
	}
	intents := b.sections["intents"]
	if intents.Rows == 0 {
		t.Fatal("intents 节为空")
	}
	for _, key := range []string{"integrity", "llm_usage", "logs", "timeline", "proxy_pool", "engine"} {
		if _, ok := b.sections[key]; !ok {
			t.Fatalf("缺少 %s 节", key)
		}
	}
}

// v0.8: 진단 패키지는 더는 마스킹하지 않고 프록시 설정은 전량 내보냄(사용자가 전량 진단을 명시 요구).
func TestDiagSettingsMasksProxyCredentials(t *testing.T) {
	dsn, _, err := db.TestDSN()
	if err != nil {
		t.Skip("no test database configured")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	m := &Manager{pg: d}
	m.globalProxy = "http://alice:secret@127.0.0.1:8888"
	s := &Server{m: m}
	v, _ := s.diagSettings()["global_proxy"].(string)
	if v == "" {
		t.Fatal("global_proxy 丢字段")
	}
	if strings.Contains(v, "secret") || strings.Contains(v, "alice") {
		t.Fatalf("诊断包必须掩码代理凭据，得到 %q", v)
	}
}

// 내보낸 zip은 findings/manifest를 실제로 담아야 하며 manifest는 절마다 상태 표시.
func TestDiagnosticsExportZip(t *testing.T) {
	dsn, _, err := db.TestDSN()
	if err != nil {
		t.Skip("no test database configured")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	s := &Server{m: &Manager{pg: d}, engine: &Engine{}}
	req := httptest.NewRequest(http.MethodGet, "/api/diagnostics/export?detail=1", nil)
	rec := httptest.NewRecorder()
	s.handleDiagnosticsExport(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("zip 解析失败: %v", err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	for _, want := range []string{"manifest.json", "findings.json", "tasks.json", "intents.json", "logs.json", "traffic.json"} {
		if !names[want] {
			t.Fatalf("zip 缺 %s（实际: %v）", want, names)
		}
	}
}

// 관리 면 보강 설정(Host 목록/접두)과 TOTP 상태는 진단 패키지에 들어가면 안 됨:
// Host 목록은 배포 토폴로지, TOTP 씨앗/복구 코드는 로그인 자격 증명.
func TestDiagnosticsExcludeAdminHardeningAndMFA(t *testing.T) {
	dsn, _, err := db.TestDSN()
	if err != nil {
		t.Skip("no test database configured")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	const hostSentinel = "diag-secret-host.example"
	const prefixSentinel = "/p-diagsecret"
	keys := []string{adminHostsEnabledKey, adminHostsKey, adminPrefixEnabledKey, adminPrefixKey}
	for k, v := range map[string]string{
		adminHostsEnabledKey:  "true",
		adminHostsKey:         hostSentinel,
		adminPrefixEnabledKey: "true",
		adminPrefixKey:        prefixSentinel,
	} {
		if err := d.SetSetting(k, v); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, k := range keys {
			_ = d.DeleteSetting(k)
		}
	})

	dir := t.TempDir()
	totp := newTOTPStore(dir)
	secret, err := generateTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := totp.setPending(secret, time.Now()); err != nil {
		t.Fatal(err)
	}

	s := &Server{m: &Manager{pg: d}, engine: &Engine{}, totp: totp}
	req := httptest.NewRequest(http.MethodGet, "/api/diagnostics/export?detail=1", nil)
	rec := httptest.NewRecorder()
	s.handleDiagnosticsExport(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("zip 解析失败: %v", err)
	}
	for _, f := range zr.File {
		name := strings.ToLower(f.Name)
		if strings.Contains(name, "mfa") || strings.Contains(name, "totp") {
			t.Fatalf("诊断包出现第二因子文件：%s", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, needle := range []string{hostSentinel, prefixSentinel, secret} {
			if bytes.Contains(data, []byte(needle)) {
				t.Fatalf("%s 泄漏敏感值 %q", f.Name, needle)
			}
		}
		if bytes.Contains(data, []byte(`"admin.`)) {
			t.Fatalf("%s 出现管理面加固设置键", f.Name)
		}
	}
}
