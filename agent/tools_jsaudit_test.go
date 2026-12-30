package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
)

// v0.4.59: js_audit SPA/webpack 소스 유출 감사 — 스크립트 저장 + 명령 조립만, 스스로 요청 안 보냄.
func TestJsAuditComposesCommand(t *testing.T) {
	dir := t.TempDir()
	ts := NewToolSet(nil, "worker")
	ts.SetRunDir(dir)
	tool := ts.jsAudit()
	in, _ := json.Marshal(map[string]any{"urls": []string{
		"https://a.example.com/", "https://a.example.com/static/js/app.9f2c1d.js", "bad", "https://a.example.com/",
	}})
	res, err := tool.Call(context.Background(), in, nil)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	var out struct {
		RunWithBash string `json:"run_with_bash"`
		Count       int    `json:"count"`
	}
	if err := json.Unmarshal([]byte(toolResultText(t, res)), &out); err != nil {
		t.Fatalf("decode: %v (%s)", err, toolResultText(t, res))
	}
	if out.Count != 2 {
		t.Fatalf("count=%d want 2（非法 URL 与重复项应剔除）", out.Count)
	}
	if !strings.Contains(out.RunWithBash, "js_audit.py") ||
		!strings.Contains(out.RunWithBash, "--out") ||
		!strings.Contains(out.RunWithBash, "app.9f2c1d.js") {
		t.Fatalf("command=%q", out.RunWithBash)
	}
	// 스크립트가 저장되고 합법 python(py_compile은 CI 외부에서 검증. 여기서는 비어 있지 않은지만).
	p := filepath.Join(dir, "js_audit.py")
	info, err := os.Stat(p)
	if err != nil {
		t.Fatalf("script missing: %v", err)
	}
	if info.Size() < 2000 {
		t.Fatalf("script too small: %d", info.Size())
	}
}

// runDir이 없으면 조용히 성공하지 않고 명확히 오류.
func TestJsAuditRequiresRunDir(t *testing.T) {
	ts := NewToolSet(nil, "reporter")
	tool := ts.jsAudit()
	in, _ := json.Marshal(map[string]any{"urls": []string{"https://a.example.com/"}})
	res, err := tool.Call(context.Background(), in, nil)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if !strings.Contains(toolResultText(t, res), "비활성") {
		t.Fatalf("expected 未启用 error, got: %s", toolResultText(t, res))
	}
}

// js_audit의 user_agent: 기본 명령 golden, 빈 문자열 동등, --ua 주입, 옵션 모양 값, 불법 거부.
func TestJsAuditUserAgentCommand(t *testing.T) {
	// 동치류가 같은 dir 공유(스크립트는 매번 덮어써 서로 영향 없음). 명령의 절대 경로라야 비교 가능.
	runTool := func(t *testing.T, dir string, ua any) (map[string]any, actool.Result) {
		t.Helper()
		ts := NewToolSet(nil, "worker")
		ts.SetRunDir(dir)
		tool := ts.jsAudit()
		in := map[string]any{"urls": []string{"https://a.example.com/"}}
		if ua != nil {
			in["user_agent"] = ua
		}
		raw, _ := json.Marshal(in)
		res, err := tool.Call(context.Background(), raw, nil)
		if err != nil {
			t.Fatalf("Call: %v", err)
		}
		if res.IsError {
			return nil, res // 오류 결과는 순수 텍스트이며 JSON 아님
		}
		return toolResultJSON(t, res), res
	}

	// 기본(안 줌): --ua 없음. 명시 빈 문자열과 순수 공백은 안 준 것과 완전 동등.
	dir := t.TempDir()
	base, baseRes := runTool(t, dir, nil)
	if baseRes.IsError {
		t.Fatalf("默认调用不应报错: %s", toolResultText(t, baseRes))
	}
	baseCmd, _ := base["run_with_bash"].(string)
	if strings.Contains(baseCmd, "--ua") {
		t.Fatalf("默认命令不应含 --ua: %s", baseCmd)
	}

	for _, name := range []string{"empty", "blank"} {
		v := ""
		if name == "blank" {
			v = "   "
		}
		m, res := runTool(t, dir, v)
		if res.IsError {
			t.Fatalf("%s 不应报错: %s", name, toolResultText(t, res))
		}
		cmd, _ := m["run_with_bash"].(string)
		if cmd != baseCmd {
			t.Fatalf("%s 的命令应与默认完全一致:\n got: %s\nwant: %s", name, cmd, baseCmd)
		}
	}

	// 비어 있지 않음: --ua 한 번 나오고 값이 quoteShell로 감싸짐. 스크립트는 여전히 저장.
	m, res := runTool(t, dir, "MyUA/1.0")
	if res.IsError {
		t.Fatalf("合法 UA 不应报错: %s", toolResultText(t, res))
	}
	cmd, _ := m["run_with_bash"].(string)
	if !strings.Contains(cmd, "--ua 'MyUA/1.0'") {
		t.Fatalf("命令应含 --ua 'MyUA/1.0': %s", cmd)
	}
	if n := strings.Count(cmd, "--ua"); n != 1 {
		t.Fatalf("--ua 只应出现一次（实际 %d 次）: %s", n, cmd)
	}
	if !strings.Contains(cmd, "https://a.example.com/") {
		t.Fatalf("URL 不应被吞: %s", cmd)
	}
	if _, err := os.Stat(filepath.Join(dir, jsAuditScriptName)); err != nil {
		t.Fatalf("合法 UA 应照常落脚本: %v", err)
	}

	// 옵션 모양 값: --ua 뒤 값이 -로 시작하거나 옵션과 같은 이름이어도 값으로 소비되고 URL이 안 어긋남.
	for _, v := range []string{"--out", "--ua", "-A", "-Mozilla/5.0"} {
		m, res := runTool(t, dir, v)
		if res.IsError {
			t.Fatalf("选项样值 %q 不应报错: %s", v, toolResultText(t, res))
		}
		cmd, _ := m["run_with_bash"].(string)
		if !strings.Contains(cmd, "--ua '"+v+"' 'https://a.example.com/'") {
			t.Fatalf("选项样值 %q 应作为完整 argv 出现在 URL 之前: %s", v, cmd)
		}
	}

	// 불법 값: 새 dir, 오류에 user_agent와 오프셋, 스크립트 미저장.
	badDir := t.TempDir()
	_, res = runTool(t, badDir, "a\r\nX-Injected: 1")
	if !res.IsError {
		t.Fatal("CRLF UA 应被拒绝")
	}
	if msg := toolResultText(t, res); !strings.Contains(msg, "user_agent") || !strings.Contains(msg, "0-based") {
		t.Fatalf("错误应含 user_agent 与偏移: %s", msg)
	}
	if _, err := os.Stat(filepath.Join(badDir, jsAuditScriptName)); !os.IsNotExist(err) {
		t.Fatal("非法 UA 不应写出脚本")
	}
}
