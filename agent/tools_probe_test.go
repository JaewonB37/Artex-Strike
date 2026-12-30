package agent

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// v0.4.27: http_probe 일괄 생존 확인 도구 — 스크립트 저장 + 명령 조립만, 스스로 요청 안 보냄.
func TestHTTPProbeComposesCommand(t *testing.T) {
	dir := t.TempDir()
	ts := NewToolSet(nil, "worker")
	ts.SetRunDir(dir)
	tool := ts.httpProbe()
	in, _ := json.Marshal(map[string]any{"urls": []string{
		"https://a.example.com/x", "https://b.example.com/y?q=1", "not-a-url", "https://a.example.com/x",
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
	if !strings.Contains(out.RunWithBash, "probe.sh") || !strings.Contains(out.RunWithBash, "https://b.example.com/y?q=1") {
		t.Fatalf("command=%q", out.RunWithBash)
	}
	// 스크립트가 저장됨(호출 방식은 `bash <script>`라 실행 비트에 의존 안 함 — Windows에는 exec 비트 없음).
	script := filepath.Join(dir, "probe.sh")
	info, err := os.Stat(script)
	if err != nil {
		t.Fatalf("script missing: %v", err)
	}
	if info.Size() == 0 {
		t.Fatalf("script empty")
	}
	// 두 번째 호출은 같은 스크립트 재사용(멱등 저장).
	res2, _ := tool.Call(context.Background(), in, nil)
	var out2 struct {
		RunWithBash string `json:"run_with_bash"`
	}
	_ = json.Unmarshal([]byte(toolResultText(t, res2)), &out2)
	if out2.RunWithBash != out.RunWithBash {
		t.Fatalf("command not stable across calls:\n%s\n%s", out.RunWithBash, out2.RunWithBash)
	}
}

// runDir이 없으면(reporter chat 도구 집합 등) 조용히 성공하지 않고 명확히 오류.
func TestHTTPProbeRequiresRunDir(t *testing.T) {
	ts := NewToolSet(nil, "reporter")
	tool := ts.httpProbe()
	in, _ := json.Marshal(map[string]any{"urls": []string{"https://a.example.com/"}})
	res, err := tool.Call(context.Background(), in, nil)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if !strings.Contains(toolResultText(t, res), "비활성") {
		t.Fatalf("expected 未启用 error, got: %s", toolResultText(t, res))
	}
}

// user_agent 3상태: 생략/빈 문자열/순수 공백은 현상과 바이트 단위 일치. 비어 있지 않을 때만 --ua 주입.
func TestHTTPProbeUserAgentCommand(t *testing.T) {
	dir := t.TempDir()
	ts := NewToolSet(nil, "worker")
	ts.SetRunDir(dir)
	tool := ts.httpProbe()

	call := func(extra map[string]any) (string, bool) {
		in := map[string]any{"urls": []string{"https://a.example.com/x"}}
		for k, v := range extra {
			in[k] = v
		}
		raw, _ := json.Marshal(in)
		res, err := tool.Call(context.Background(), raw, nil)
		if err != nil {
			t.Fatalf("Call: %v", err)
		}
		if res.IsError {
			return toolResultText(t, res), true
		}
		var out struct {
			RunWithBash string `json:"run_with_bash"`
		}
		if err := json.Unmarshal([]byte(toolResultText(t, res)), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return out.RunWithBash, false
	}

	base, isErr := call(nil)
	if isErr {
		t.Fatalf("默认调用不应报错: %s", base)
	}
	if strings.Contains(base, "--ua") {
		t.Fatalf("默认命令不应含 --ua: %s", base)
	}
	for _, v := range []string{"", "   "} {
		got, isErr := call(map[string]any{"user_agent": v})
		if isErr {
			t.Fatalf("user_agent=%q 不应报错: %s", v, got)
		}
		if got != base {
			t.Fatalf("user_agent=%q 的命令应与默认逐字节一致:\n%s\n%s", v, base, got)
		}
	}

	// 합법 UA의 명령 형태. 옵션 모양 값은 완전한 argv 하나로 취급되며 curl 옵션으로 쪼개지면 안 됨.
	//（「불법 값은 스크립트를 안 씀」 앞에 둠: ensureProbeScript가 첫 합법 호출에서 저장하므로
	//  불법 사례는 스크립트가 아직 없는 디렉터리에서 「안 씀」을 단언해야 함.)
	for _, v := range []string{"MyUA/1.0", "x -o /tmp/pwn", "-A", "--ua", "--out", "-Mozilla/5.0"} {
		got, isErr := call(map[string]any{"user_agent": v})
		if isErr {
			t.Fatalf("user_agent=%q 不应报错: %s", v, got)
		}
		if !strings.Contains(got, "--ua '"+v+"'") {
			t.Fatalf("UA 应被单引号包成单个参数（--ua '%s'）: %s", v, got)
		}
	}
	if strings.Count(callOnce(t, ts, "https://a.example.com/x", "MyUA/1.0"), "--ua") != 1 {
		t.Fatalf("--ua 只应出现一次（flag），URL 里的 --ua 不应参与解析")
	}

	// 불법 값: 오류, 스크립트 미저장. 새 디렉터리로 바꿈 — 이 테스트의 앞선 합법 호출이 probe.sh를
	// dir에 써 둬 「스크립트 없음」은 합법 호출에 오염 안 된 디렉터리에서만 단언 가능.
	badDir := t.TempDir()
	badTS := NewToolSet(nil, "worker")
	badTS.SetRunDir(badDir)
	badTool := badTS.httpProbe()
	badIn, _ := json.Marshal(map[string]any{
		"urls":       []string{"https://a.example.com/x"},
		"user_agent": "a\r\nX-Injected: 1",
	})
	badRes, err := badTool.Call(context.Background(), badIn, nil)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if !badRes.IsError {
		t.Fatalf("CRLF UA 应被拒绝，实际: %s", toolResultText(t, badRes))
	}
	bad := toolResultText(t, badRes)
	if !strings.Contains(bad, "0-based") || !strings.Contains(bad, "0x0D") {
		t.Fatalf("错误信息应带偏移与字节值: %s", bad)
	}
	if _, err := os.Stat(filepath.Join(badDir, probeScriptName)); !os.IsNotExist(err) {
		t.Fatalf("非法 UA 不应写出脚本")
	}

	// 스크립트 본문에 지연 분기와 따옴표 배열 전개가 있고 합법 bash여야 함(bash -n).
	_, _ = call(map[string]any{"user_agent": "MyUA/1.0"})
	body, err := os.ReadFile(filepath.Join(dir, probeScriptName))
	if err != nil {
		t.Fatalf("读脚本: %v", err)
	}
	for _, want := range []string{"ua_args=()", `"${ua_args[@]}"`, `[ "$1" = "--ua" ]`} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("脚本应含 %q", want)
		}
	}
	if bash, lookErr := exec.LookPath("bash"); lookErr == nil {
		if out, runErr := exec.Command(bash, "-n", filepath.Join(dir, probeScriptName)).CombinedOutput(); runErr != nil {
			t.Fatalf("脚本语法检查失败: %v\n%s", runErr, out)
		}
	}
}

// callOnce는 일회성 도구 호출(테스트 내부 보조).
func callOnce(t *testing.T, ts *ToolSet, url, ua string) string {
	t.Helper()
	in, _ := json.Marshal(map[string]any{"urls": []string{url}, "user_agent": ua})
	res, err := ts.httpProbe().Call(context.Background(), in, nil)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if res.IsError {
		t.Fatalf("不应报错: %s", toolResultText(t, res))
	}
	return toolResultText(t, res)
}

// 실제 실행: 가짜 curl로 argv를 기록해 -A 뒤가 정확히 완전한 UA이고 URL은 여전히 위치 인자임을 확인.
func TestHTTPProbeUserAgentPassesSingleArgv(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("未找到 bash")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, "argv.txt")
	script := "#!/usr/bin/env bash\nprintf '%s\\n' \"$@\" > " + quoteShell(record) + "\necho '200 0.001'\n"
	if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	ts := NewToolSet(nil, "worker")
	ts.SetRunDir(dir)
	tool := ts.httpProbe()
	in, _ := json.Marshal(map[string]any{
		"urls":       []string{"https://a.example.com/x"},
		"user_agent": "My UA/1.0 -o /tmp/pwn",
	})
	res, err := tool.Call(context.Background(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		RunWithBash string `json:"run_with_bash"`
	}
	if err := json.Unmarshal([]byte(toolResultText(t, res)), &out); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bash, "-c", strings.ReplaceAll(out.RunWithBash, `\`, `/`))
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("命令执行失败: %v\n%s", err, b)
	}
	raw, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("假 curl 未记录 argv: %v", err)
	}
	args := strings.Split(strings.TrimSpace(string(raw)), "\n")
	found := false
	for i, a := range args {
		if a == "-A" {
			if i+1 >= len(args) || args[i+1] != "My UA/1.0 -o /tmp/pwn" {
				t.Fatalf("-A 后应是完整 UA，实际 argv=%q", args)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("argv 里没有 -A: %q", args)
	}
	if args[len(args)-1] != "https://a.example.com/x" {
		t.Fatalf("URL 应是最后一个位置参数: %q", args)
	}
}
