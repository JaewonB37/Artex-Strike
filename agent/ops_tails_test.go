package agent

import (
	"regexp"
	"strings"
	"testing"
)

// OPSEC P0-3 가드(docs/opsec-trace-governance-research-2026-11-19.md):
// sqlmap/ffuf/gobuster/nuclei의 기본 UA는 모두 OWASP CRS 913(scanners-user-agents.data)에 들어가
// PL1 기준선에서 바로 차단. 고정 꼬리의 명령 템플릿은 플랫폼 통일 UA + 타이밍 수렴 인자를 명시해야 함 —
// 여기서는 「템플릿에 맨 도구 호출 없음」을 회귀 단언으로 고정해 이후 문구를 고치며 조용히 되돌리는 것을 방지.

func TestScannerGuidanceInjectsPlatformUA(t *testing.T) {
	if !strings.Contains(scannerFirstGuidance, DefaultTargetUserAgent) {
		t.Fatal("scannerFirstGuidance 必须内嵌平台统一 UA（与 http_request 默认同源）")
	}
	if !strings.Contains(toolOpsecGuidance, DefaultTargetUserAgent) {
		t.Fatal("toolOpsecGuidance 必须内嵌平台统一 UA")
	}
}

// TestScannerGuidanceNoBareToolCalls: sqlmap 명령마다 --user-agent와
// 단일 스레드 기본이 있어야 하며 ffuf/gobuster/nuclei는 UA 덮어쓰기가 있어야 함.
func TestScannerGuidanceNoBareToolCalls(t *testing.T) {
	// guidance의 모든 sqlmap 명령 구간을 취함(백틱 안의 명령).
	cmds := backtickedCommands(scannerFirstGuidance)
	var sqlmaps []string
	for _, c := range cmds {
		if strings.HasPrefix(strings.TrimSpace(c), "sqlmap ") {
			sqlmaps = append(sqlmaps, c)
		}
	}
	if len(sqlmaps) == 0 {
		t.Fatal("scannerFirstGuidance 应包含 sqlmap 命令模板")
	}
	for _, c := range sqlmaps {
		if !strings.Contains(c, `--user-agent="`) {
			t.Fatalf("sqlmap 模板缺 --user-agent（CRS 913 会按默认 UA 拦截）: %s", c)
		}
		if !strings.Contains(c, "--threads=1") {
			t.Fatalf("sqlmap 模板缺单线程默认（--threads=1）: %s", c)
		}
		// 내부판 실측(v0.10.16): --delay=1은 blind SQLi를 시간 단위로 끌어
		// 템플릿이 하드 필수로 담으면 안 됨. 속도 올림/느린 스캔의 절충은 글 설명이어야 함.
		if strings.Contains(c, "--delay=") {
			t.Fatalf("sqlmap 命令模板不得硬性注入 --delay（blind 注入取数被成倍拖长）: %s", c)
		}
	}
	for _, tool := range []string{"ffuf", "nuclei"} {
		var found bool
		for _, c := range cmds {
			if strings.HasPrefix(strings.TrimSpace(c), tool+" ") {
				found = true
				if !strings.Contains(c, "User-Agent") {
					t.Fatalf("%s 模板缺 UA 覆盖: %s", tool, c)
				}
			}
		}
		if !found {
			t.Fatalf("scannerFirstGuidance 应包含 %s 命令模板", tool)
		}
	}
	var gobuster string
	for _, c := range cmds {
		if strings.HasPrefix(strings.TrimSpace(c), "gobuster ") {
			gobuster = c
		}
	}
	if gobuster == "" {
		t.Fatal("scannerFirstGuidance 应包含 gobuster 命令模板")
	}
	if !strings.Contains(gobuster, `-a "`) {
		t.Fatalf("gobuster 模板缺 -a UA 覆盖: %s", gobuster)
	}
	if !strings.Contains(gobuster, "--randomized") {
		t.Fatalf("gobuster 模板缺字典乱序（--randomized，防固定序列行为指纹）: %s", gobuster)
	}
}

// TestToolOpsecGuidanceCoversCRS913Family: dalfox/nmap의 UA 주입 기준이 꼬리에 있어야 하고
// 「명확히 안 함」 3가지 금지선(요청마다 무작위 UA / tamper 사슬 / -D 디코이)의 선언을 유지.
func TestToolOpsecGuidanceCoversCRS913Family(t *testing.T) {
	for _, want := range []string{"dalfox", "nmap", "--script-args http.useragent"} {
		if !strings.Contains(toolOpsecGuidance, want) {
			t.Fatalf("toolOpsecGuidance 缺 %s 口径", want)
		}
	}
	for _, want := range []string{"요청마다 무작위 UA", "tamper", "-D"} {
		if !strings.Contains(toolOpsecGuidance, want) {
			t.Fatalf("toolOpsecGuidance 缺「明确不做」声明 %q", want)
		}
	}
	// 우선순위 선언: 스킬 references의 예시 템플릿이 이 꼬리와 충돌하면 이 꼬리가 우선.
	if !strings.Contains(skillRoutingGuidance+toolOpsecGuidance, "스킬 내 템플릿보다 우선") {
		t.Fatal("缺「优先级高于技能内模板」声明（技能示例多为裸调用，会被 CRS 913 拦）")
	}
}

// OPSEC P0-4 가드: 페이로드 계층 위생.

// TestSSRFTemplateBansPublicOastDomains: SSRF 뼈대는 플랫폼 콜백 리스너를 유도하고
// 공개 콜백 도메인(webhook.site/interact.sh는 공개 지문)을 명시 금지해야 함.
func TestSSRFTemplateBansPublicOastDomains(t *testing.T) {
	tpl := pocTemplates["ssrf"]
	if !strings.Contains(tpl, "listener_start") {
		t.Fatal("ssrf 模板必须引导用平台回连监听器（listener_start）")
	}
	for _, banned := range []string{"webhook.site", "interact.sh", "oast."} {
		if !strings.Contains(tpl, banned) {
			t.Fatalf("ssrf 模板必须点名禁用公共回连域名 %q", banned)
		}
	}
}

// TestDefaultScriptNameNotCorrelatable: 기본 파일 이름에 타임스탬프 없음 — 작업 간 타임스탬프
// 패턴은 외부에서 연관 가능(OPSEC P0-4). 무작위 구간 + 유형 접두.
func TestDefaultScriptNameNotCorrelatable(t *testing.T) {
	pattern := regexp.MustCompile(`^[a-z]+-[0-9a-f]{6}\.py$`)
	seen := map[string]bool{}
	for i := 0; i < 8; i++ {
		name := defaultScriptName("sqli")
		if !pattern.MatchString(name) {
			t.Fatalf("默认文件名 %q 不符合 <class>-<6位随机段>.py 口径", name)
		}
		seen[name] = true
	}
	if len(seen) < 6 {
		t.Fatalf("随机段熵不足，8 次只出现 %d 个不同名字", len(seen))
	}
}

// TestPocCommonHasOutputHygiene: 출력 위생과 중립 이름 규율은 스크립트 본문과 함께 가야 함
// （모델이 뼈대를 고칠 때 보임).
func TestPocCommonHasOutputHygiene(t *testing.T) {
	for _, want := range []string{"<sandbox>", "출력 위생", "중립적 이름"} {
		if !strings.Contains(pocCommon, want) {
			t.Fatalf("pocCommon 缺输出卫生口径 %q", want)
		}
	}
}

// backtickedCommands는 텍스트의 백틱 안 명령 구간을 뽑음(ops_tails 템플릿의 명령은 모두 백틱 안).
func backtickedCommands(s string) []string {
	var out []string
	for {
		i := strings.Index(s, "`")
		if i < 0 {
			return out
		}
		s = s[i+1:]
		j := strings.Index(s, "`")
		if j < 0 {
			return out
		}
		out = append(out, s[:j])
		s = s[j+1:]
	}
}

// ── 스캔 산출 수정(#129 / 내부판 v0.10.16 교훈 하향) 가드 ──

// TestForegroundTimeoutDiscipline: Bash 전경 120초 × 30k 사전은 반드시 잘림 —
// 고정 꼬리는 타임아웃 사실, job_start 백그라운드 실행법, 「작은 사전 먼저」를 알려야 함.
func TestForegroundTimeoutDiscipline(t *testing.T) {
	for _, want := range []string{"120초", "job_start", "작은 사전", "종료 상태가 될 때까지 폴링"} {
		if !strings.Contains(scannerFirstGuidance, want) {
			t.Fatalf("scannerFirstGuidance 缺前台超时纪律关键词 %q", want)
		}
	}
	// 「타임아웃 잘림 ≠ 적중 없음」은 worker와 planner 양쪽에 모두 나와야 함.
	if !strings.Contains(scannerFirstGuidance, "시간 초과로 잘린") {
		t.Fatal("worker 侧缺「超时截断不算结论」口径")
	}
	for _, want := range []string{"대조", "종료 코드", "재검토 의도"} {
		if !strings.Contains(coverageMatrixPlannerGuidance, want) {
			t.Fatalf("planner 侧缺「无命中核对」纪律关键词 %q", want)
		}
	}
}

// TestFindingMustReportInIntent: 확인된 취약점은 그 의도에서 건으로 만들어야 함(아니면 방향이 완료 판정되고
// fact에만 있는 취약점이 유실 — 내부판 실측 교훈).
func TestFindingMustReportInIntent(t *testing.T) {
	if !strings.Contains(scannerFirstGuidance, "report_finding으로 등록") {
		t.Fatal("worker 缺「已确认漏洞必须本意图 report_finding 成单」纪律")
	}
}

// TestCoverageMatrixCapsBreadth: 커버리지 행렬은 면 넓히기를 수렴 — 같은 라운드 ≤2건 유형 보충, 심층 우선.
func TestCoverageMatrixCapsBreadth(t *testing.T) {
	if !strings.Contains(coverageMatrixPlannerGuidance, "최대 2개") {
		t.Fatal("planner 缺「同轮矩阵补类最多 2 条」上限")
	}
	if !strings.Contains(coverageMatrixPlannerGuidance, "깊이") {
		t.Fatal("planner 缺纵深优先口径")
	}
	// 과도한 조기 중단 방지: WAF/1회 실패/벡터를 안 바꿈 ≠ 전제 무효.
	for _, want := range []string{"WAF", "본질적으로 다른"} {
		if !strings.Contains(coverageMatrixPlannerGuidance, want) {
			t.Fatalf("planner 缺「前提核对不过度早停」关键词 %q", want)
		}
	}
}
