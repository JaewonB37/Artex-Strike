package agent

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/JaewonB37/Artex-Strike/vulnintel"
)

// CWE→방법론 skill 연동(M1 닫힌 고리): relatedSkillsFor는 적중 CWE별로 중복 제거해
// skill 이름 목록을 반환. 색인 미주입이거나 적중 없으면 nil — 도구 출력에 related_skills가 안 나옴.
// 연동은 순수 증분이라 기존 형태를 바꾸면 안 됨.
func TestRelatedSkillsFor(t *testing.T) {
	// 색인 미주입: 항상 nil.
	if got := relatedSkillsFor([]string{"CWE-89"}); got != nil {
		t.Fatalf("未注入索引时应返回 nil，got=%v", got)
	}

	SetCweSkillIndex(map[string][]string{
		"CWE-89":  {"inj-skill"},
		"CWE-862": {"authz-skill"},
		"CWE-639": {"authz-skill"},
	})
	t.Cleanup(func() { SetCweSkillIndex(nil) })

	// 단일 CWE 적중.
	if got := relatedSkillsFor([]string{"CWE-89"}); !reflect.DeepEqual(got, []string{"inj-skill"}) {
		t.Fatalf("CWE-89 → %v", got)
	}
	// 다중 CWE 중복 제거: CWE 둘이 같은 skill을 가리키면 한 번만. 대소문자 무시.
	got := relatedSkillsFor([]string{"CWE-862", "cwe-639"})
	if !reflect.DeepEqual(got, []string{"authz-skill"}) {
		t.Fatalf("CWE-862+cwe-639 → %v，应为去重后的 [authz-skill]", got)
	}
	// 적중 없으면 nil.
	if got := relatedSkillsFor([]string{"CWE-999"}); got != nil {
		t.Fatalf("无命中应返回 nil，got=%v", got)
	}
}

// 연동 필드는 「없으면 빠짐」이어야 함: related_skills 없는 get_vuln 출력 형태가
// 기존 호출자(프롬프트에 적은 필드 이름)와 일치 유지.
func TestVulnDetailWithSkillsOmitsEmptyFields(t *testing.T) {
	b, err := json.Marshal(vulnDetailWithSkills{VulnDetail: nil})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["related_skills"]; ok {
		t.Fatal("无联动时 related_skills 不应出现在输出里")
	}
}

// TestNucleiScanArgsCarriesEgressProxy는 출구 배선을 잠금: egressProxy는 그대로
// ScanArgs.Proxy에 들어가야 함. 회귀(배선 누락) 때 운영 스캔이 조용히 직접 연결할 때까지 기다리지 않고 즉시 빨강.
func TestNucleiScanArgsCarriesEgressProxy(t *testing.T) {
	ts := &ToolSet{egressProxy: "http://127.0.0.1:8788"}
	a := ts.nucleiScanArgs("https://t/", "CVE-2021-41773", "critical,high")
	if a.Proxy != "http://127.0.0.1:8788" {
		t.Fatalf("Proxy = %q, want 出口代理原值", a.Proxy)
	}
	if a.TimeoutTotal != 10*time.Minute {
		t.Fatalf("TimeoutTotal = %v, want 10m", a.TimeoutTotal)
	}
	if a.Target != "https://t/" || a.CVEID != "CVE-2021-41773" || a.Severity != "critical,high" {
		t.Fatalf("入参未透传: %+v", a)
	}
	if empty := (&ToolSet{}).nucleiScanArgs("u", "", ""); empty.Proxy != "" {
		t.Fatalf("空代理应为空串, got %q", empty.Proxy)
	}
}

// TestNucleiBashCommand는 nuclei도 PG도 없는 머신에서 명령 문자열 전체를 단언:
// -proxy의 인접 위치, 인자별 작은따옴표, 빈 프록시는 안 냄, 쉼표 포함은 오류.
func TestNucleiBashCommand(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	run, err := nucleiBashCommand(dir, vulnintel.ScanArgs{
		Target:       "https://t/api?a=1&b=2",
		TimeoutTotal: 10 * time.Minute,
		Proxy:        "http://127.0.0.1:8788",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 접두는 실제 환경대로 계산: Linux/CI에서 PATH에 GNU timeout이 있으면
	// "'<timeout>' 600 "이 앞에 붙음(CI는 ubuntu-latest라 반드시 이 분기),
	// 'nuclei'를 하드코드하면 게이트가 확정적으로 빨강.
	wantPrefix := "'nuclei'"
	tp, terr := exec.LookPath("timeout")
	if terr == nil && runtime.GOOS != "windows" {
		wantPrefix = quoteShell(tp) + " 600 'nuclei'"
	}
	if !strings.HasPrefix(run, wantPrefix) {
		t.Fatalf("命令应以 %q 开头, got %q", wantPrefix, run)
	}
	if n := strings.Count(run, "'-proxy'"); n != 1 {
		t.Fatalf("-proxy 应恰好出现一次, got %d: %q", n, run)
	}
	if !strings.Contains(run, "'-proxy' 'http://127.0.0.1:8788'") {
		t.Fatalf("缺少 -proxy 与其值相邻两段: %q", run)
	}
	if !strings.Contains(run, "'https://t/api?a=1&b=2'") {
		t.Fatalf("target 应整体单引号包裹: %q", run)
	}

	// timeout 감싸기와 -proxy의 조합 경로: 30m은 1800초로 유도해야 하며 600을 박으면 안 됨.
	// Windows에는 GNU timeout 분기가 없고 유도 규칙은 vulnintel.TestEffectiveTimeout이 덮음.
	if terr == nil && runtime.GOOS != "windows" {
		run30, err := nucleiBashCommand(dir, vulnintel.ScanArgs{Target: "https://t/", TimeoutTotal: 30 * time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(run30, quoteShell(tp)+" 1800 ") {
			t.Fatalf("30m 应推导为 timeout 1800 秒前缀, got %q", run30)
		}
	}

	run, err = nucleiBashCommand(dir, vulnintel.ScanArgs{Target: "https://t/", TimeoutTotal: 10 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(run, "-proxy") {
		t.Fatalf("无代理命令不应含 -proxy: %q", run)
	}

	if _, err := nucleiBashCommand(dir, vulnintel.ScanArgs{
		Target:       "https://t/",
		TimeoutTotal: 10 * time.Minute,
		Proxy:        "http://a,b:1",
	}); err == nil {
		t.Fatal("含逗号代理应返回错误")
	}
}

// TestNucleiEgressNote는 출구 조사 안내를 잠금: 프록시를 설정했을 때만 앞에 붙으며
// proxy_status를 안내해야 함.
func TestNucleiEgressNote(t *testing.T) {
	if got := nucleiEgressNote(""); got != "" {
		t.Fatalf("空代理应返回空串, got %q", got)
	}
	if got := nucleiEgressNote("   "); got != "" {
		t.Fatalf("空白代理应返回空串, got %q", got)
	}
	got := nucleiEgressNote("http://127.0.0.1:8788")
	if !strings.Contains(got, "-proxy") || !strings.Contains(got, "proxy_status") {
		t.Fatalf("非空代理提示应含 -proxy 与 proxy_status, got %q", got)
	}
}
