package server

import (
	"os"
	"path/filepath"
	"testing"
)

// v0.4.99: 증거 경로는 ..로 작업 루트에 돌아가는 것을 허용(미니 프로그램 산출물이 tasks/<id>/miniapp/)하되
// 작업 디렉터리를 벗어나면 안 됨.
func TestResolveArtifactPath(t *testing.T) {
	// macOS의 임시 디렉터리는 심볼릭 링크라 실제 경로로 풀어 비교한다.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	taskRoot := filepath.Join(root, "tasks", "1")
	runDir := filepath.Join(taskRoot, "i2")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(taskRoot, "miniapp", "wx1234567890abcdef", "source")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(srcDir, "app-service.js")
	if err := os.WriteFile(target, []byte("var a=1"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got, err := resolveArtifactPath(taskRoot, runDir, "../miniapp/wx1234567890abcdef/source/app-service.js"); err != nil || got != target {
		t.Fatalf("任务根内 .. 应允许: got=%q err=%v", got, err)
	}
	if _, err := resolveArtifactPath(taskRoot, runDir, "../../etc/passwd"); err == nil {
		t.Fatal("越出任务根的 .. 应拒绝")
	}
	if _, err := resolveArtifactPath(taskRoot, runDir, target); err == nil {
		t.Fatal("绝对路径应拒绝")
	}
	if _, err := resolveArtifactPath(taskRoot, "", "a.js"); err == nil {
		t.Fatal("空 runDir 应拒绝")
	}
	if _, err := resolveArtifactPath(taskRoot, runDir, "   "); err == nil {
		t.Fatal("空 path 应拒绝")
	}
	// 이름이 ..로 시작하지만 부모 디렉터리가 아닌 것(..foo 등)은 허용.
	if err := os.WriteFile(filepath.Join(runDir, "..foo"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveArtifactPath(taskRoot, runDir, "..foo"); err != nil {
		t.Fatalf("..foo 不应被误判为越界: %v", err)
	}
}
