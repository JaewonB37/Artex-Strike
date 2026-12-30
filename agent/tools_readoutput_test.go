package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// read_output(v0.4.92): 줄 창 다시 읽기 + 경로 조임(basename, 범위 이탈 방지).
func TestReadOutputWindowAndScope(t *testing.T) {
	dir := t.TempDir()
	ts := &ToolSet{runDir: dir}
	outDir := cmdOutDir(dir)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := 1; i <= 250; i++ {
		b.WriteString("line-")
		b.WriteString(strings.Repeat("x", 0))
		b.WriteString(itoa2(i))
		b.WriteString("\n")
	}
	if err := os.WriteFile(filepath.Join(outDir, "output-1.txt"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	// 범위 밖 파일(cmd-output이 아닌 runDir 루트)
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("top secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	call := func(args string) string {
		res, err := ts.readOutput().Call(context.Background(), json.RawMessage(args), nil)
		if err != nil {
			t.Fatalf("Call err: %v", err)
		}
		return res.Flatten()
	}

	// 1) 기본 창(1–100)
	out := call(`{"file":"output-1.txt"}`)
	if !strings.Contains(out, "총 250줄") || !strings.Contains(out, "1–100줄") {
		t.Fatalf("默认窗口不符: %s", clipStrTest(out, 200))
	}
	// 2) 페이지 넘기기
	out = call(`{"file":"output-1.txt","offset":200,"lines":60}`)
	if !strings.Contains(out, "200–250줄") || !strings.Contains(out, "line-250") {
		t.Fatalf("翻页不符: %s", clipStrTest(out, 300))
	}
	// 3) 범위 밖 offset 안내
	out = call(`{"file":"output-1.txt","offset":9999}`)
	if !strings.Contains(out, "전체 줄 수") {
		t.Fatalf("越界 offset 应提示: %s", out)
	}
	// 4) 경로 조임: runDir 루트의 secret.txt 전달(basename이 cmd-output 아래 없음)
	out = call(`{"file":"secret.txt"}`)
	if !strings.Contains(out, "파일이 없거나") {
		t.Fatalf("夹逼失败（读到了目录外文件）: %s", out)
	}
	// 5) 전체 경로도 basename화 처리(JSON Marshal이 Windows 역슬래시 처리)
	fullPathArgs, _ := json.Marshal(map[string]string{"file": filepath.Join(dir, "cmd-output", "output-1.txt")})
	out = call(string(fullPathArgs))
	if !strings.Contains(out, "총 250줄") {
		t.Fatalf("完整路径应 basename 化后可读: %s", clipStrTest(out, 150))
	}
	// 6) runDir 없음
	ts2 := &ToolSet{}
	if res, _ := ts2.readOutput().Call(context.Background(), json.RawMessage(`{"file":"a.txt"}`), nil); !strings.Contains(res.Flatten(), "작업 디렉터리가 없습니다") {
		t.Fatal("无 runDir 应报错")
	}
}

// clipStr은 Fatalf에서 slice panic이 나지 않게 문자열을 자름.
func clipStrTest(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// itoa2는 테스트 내 정수→문자열(agent 패키지 도구와 이름 중복 방지).
func itoa2(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
