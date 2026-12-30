package hosttools

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInventoryCoversCatalog(t *testing.T) {
	inv := Inventory()
	// 목록 항목 수는 도구 증감에 따라 변해 「기준선 이상」만 단언하고 항목별 필드 완전성 검사.
	if len(inv) < 22 {
		t.Fatalf("目录不应少于 22 项,得到 %d", len(inv))
	}
	// curl은 어떤 테스트 환경에도 있어야 함(Git/CI 이미지 내장), 이것으로 탐지 참 확인
	foundCurl := false
	for _, t2 := range inv {
		if t2.Bin == "" {
			t.Errorf("%s: Bin 未回填", t2.Name)
		}
		if t2.Name == "curl" {
			foundCurl = true
			if !t2.Available {
				t.Error("curl 应被探测为可用")
			}
			if t2.Install != "" {
				t.Error("可用工具不应带安装提示")
			}
		}
	}
	if !foundCurl {
		t.Fatal("目录里没有 curl")
	}
}

func TestSummaryShape(t *testing.T) {
	s := Summary()
	avail, ok := s["available"].([]string)
	if !ok || len(avail) == 0 {
		t.Fatalf("available 应为非空字符串数组: %#v", s["available"])
	}
	// missing은 이름만: 설치 안내는 사람이 보는 것(호스트 환경 페이지)이고 모델은 설치할 수도
	// 방법을 알 필요도 없어 설치 명령 수십 줄을 주면 라운드마다 컨텍스트만 태움.
	missing, ok := s["missing"].([]string)
	if !ok {
		t.Fatalf("missing 类型不对: %#v", s["missing"])
	}
	for _, m := range missing {
		if m == "" {
			t.Error("缺失项不应为空串")
		}
	}
	// available 항목마다 용도를 달아야 함: 이름만 보면 모델이 도구를 못 씀.
	for _, a := range avail {
		if !strings.Contains(a, ": ") {
			t.Errorf("available 项 %q 应带用途", a)
		}
	}
	if s["hint"] == "" {
		t.Fatal("hint 不能为空")
	}
}

func TestSummaryTextMarksAvailability(t *testing.T) {
	// 빈 디렉터리만 있는 임시 PATH로 모든 도구를 없음 처리(환경 의존 없음)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	txt := SummaryText()
	// PATH류 도구는 빈 PATH에서 반드시 없음. python:module 탐지류(kombu/pymysql/redis)는
	// python3 -c import로 PATH 영향 없음 — 로컬에 모듈이 있으면 사용 가능으로 표시.
	// 여기서는 PATH류 도구가 안 나옴만 단언(이름 매칭), 문자열 전체가 빌 것을 요구 안 함.
	for _, name := range []string{"curl", "nmap"} {
		if strings.Contains(txt, "✓ "+name+" ") || strings.Contains(txt, "✓ "+name+"\n") {
			t.Errorf("空 PATH 下不应出现 PATH 类工具 %s: %s", name, txt)
		}
	}
	// 도구가 있으면 용도를 달아야 함 —— 이름만 주면 모델이 어떤 상황에 뭘 부를지 판단 못 함.
	dir2 := t.TempDir()
	fake := dir2 + string(os.PathSeparator) + "curl"
	if runtime.GOOS == "windows" {
		fake += ".exe"
	}
	if err := os.WriteFile(fake, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir2)
	txt2 := SummaryText()
	if !strings.Contains(txt2, "curl") {
		t.Errorf("有工具时应列出 curl: %s", txt2)
	}
	if !strings.Contains(txt2, "HTTP") {
		t.Errorf("可用项应带用途: %s", txt2)
	}
	if strings.Contains(txt2, "nmap") {
		t.Errorf("缺失的工具不该出现在清单里: %s", txt2)
	}
	// 가짜 curl을 PATH에 넣으면 사용 가능으로 뒤집혀야 함(Windows의 LookPath는 .exe 등 실행 확장자만 인정)
	name := "curl"
	if runtime.GOOS == "windows" {
		name = "curl.exe"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	txt = SummaryText()
	if !containsAll(txt, "✓ curl") {
		t.Errorf("假 curl 应被标记可用: %s", txt)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}
