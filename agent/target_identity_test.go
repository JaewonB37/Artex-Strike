package agent

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JaewonB37/Artex-Strike/agent/validators"
)

// brandTokens는 **target-facing 산출물**에 나오면 안 되는 플랫폼/능력 식별자.
//
// 이 가드가 필요한 이유: 이 문자열은 로그나 내부 주석이 아니라 — 대상에게 보내는
// HTTP 요청(SSRF 인자 값, multipart boundary, 업로드 본문), 대상 업무 DB에 쓰는 테스트
// 객체 이름이 되거나 agent 손의 스크립트가 되어 모델이 후속 명령에 베낀다. 고객 쪽 블루팀은 이를
// 공격자 서명으로 보고 이 제품을 가리키는 가짜 IoC를 만든다.
//
// 범위는 일부러 target-facing과 모델이 보는 산출물로 한정하며 **전 저장소를 안 훑음**: 로그, 오류 문구,
// CLI 이름, 보고서 내보내기, GitHub/GHSA 등 제3자에게 보내는 UA는 대상 아님 — 대상에
// 닿지 않거나 스스로 신원을 밝히는 것이 오히려 정상이고 유익하다. 오탐하는 lint는 결국 꺼진다.
var brandTokens = []string{"artex-strike", "破军", "spa-api-recon"}

func assertNoBrand(t *testing.T, what, body string) {
	t.Helper()
	low := strings.ToLower(body)
	for _, tok := range brandTokens {
		if strings.Contains(low, strings.ToLower(tok)) {
			t.Fatalf("%s 含平台/能力标识 %q —— 它会随请求或脚本到达目标侧", what, tok)
		}
	}
}

// PoC 스캐폴드의 템플릿 본문은 대상에게 보내는 요청에 그대로 들어감:
// SSRF의 인자 값, 업로드 요청의 multipart boundary, 대상 디스크에 쓰는 파일 본문.
func TestPocScaffoldHasNoBrand(t *testing.T) {
	assertNoBrand(t, "pocCommon", pocCommon)
	if len(pocTemplates) == 0 {
		t.Fatal("pocTemplates 为空，这条守卫失去意义")
	}
	for class, body := range pocTemplates {
		assertNoBrand(t, "pocTemplates["+class+"]", body)
	}
}

// 저장한 스크립트 본문은 agent 작업 디렉터리에 나타나며 반환 값은 경로와 명령을 그대로 모델에게 줌.
func TestGeneratedScriptsHaveNoBrand(t *testing.T) {
	assertNoBrand(t, "httpProbeScript", httpProbeScript)
	assertNoBrand(t, "jsAuditScript", jsAuditScript)
	assertNoBrand(t, "contractScriptSource", contractScriptSource)
	assertNoBrand(t, "diffScriptSource", diffScriptSource)
}

// 스크립트 파일 이름도 도구 반환 값에 다시 나타남.
func TestGeneratedScriptNamesHaveNoBrand(t *testing.T) {
	names := []string{probeScriptName, jsAuditScriptName, contractScriptName, diffScriptName}
	for _, name := range names {
		assertNoBrand(t, "script name "+name, name)
	}
}

// 코드 내장이며 라운드마다 agent 시스템 프롬프트에 덧붙는 단락.
//
// 대상에게 보내는 바이트는 아니지만 모델의 글감: 단락에 반복되는 브랜드 단어는
// 모델이 손쉽게 페이로드에 재사용. 공급을 줄이는 편이 사후 차단보다 믿을 만함.
func TestInjectedPromptFragmentsHaveNoBrand(t *testing.T) {
	frags := map[string]string{
		"engagementFraming":             engagementFraming,
		"impactVerificationGuidance":    impactVerificationGuidance,
		"impactOrchestrationGuidance":   impactOrchestrationGuidance,
		"srcReportAnnex":                srcReportAnnex,
		"srcTaskBookGuidance":           srcTaskBookGuidance,
		"goalsVerificationTail":         goalsVerificationTail,
		"scannerFirstGuidance":          scannerFirstGuidance,
		"skillRoutingGuidance":          skillRoutingGuidance,
		"coverageMatrixPlannerGuidance": coverageMatrixPlannerGuidance,
		"scopeVerifyPlannerGuidance":    scopeVerifyPlannerGuidance,
		"execFaceWorkerGuidance":        execFaceWorkerGuidance,
		"execFacePlannerGuidance":       execFacePlannerGuidance,
	}
	for name, body := range frags {
		if strings.TrimSpace(body) == "" {
			t.Fatalf("%s 为空，守卫失去意义", name)
		}
		assertNoBrand(t, name, body)
	}
}

// 스킬 스크립트는 스킬과 함께 agent 작업 디렉터리에 배포되며 모델이 직접 실행.
// 그 안의 UA 등 리터럴은 대상 쪽 접근 로그에 나타남.
func TestSkillScriptsHaveNoBrand(t *testing.T) {
	files, err := filepath.Glob("../skills/*/scripts/*.py")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if len(files) == 0 {
		t.Skip("没有技能脚本，跳过")
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("读取 %s: %v", f, err)
		}
		assertNoBrand(t, f, string(b))
	}
}

// 도구 설명은 모델의 글감(system prompt 구성 요소) — 설명의 브랜드 단어는
// 모델이 손쉽게 페이로드에 재사용. worker가 전량 등록하는 도구의 Description을 열거해 단언.
func TestToolDescriptionsHaveNoBrand(t *testing.T) {
	ts := &ToolSet{}
	for _, tool := range ts.WorkerTools() {
		assertNoBrand(t, "tool desc "+tool.Name(), tool.Description())
	}
}

// 스킬 방법론 markdown(SKILL.md와 references/*.md)은 모델이 읽을 수 있는 소재 —
// 스킬 스크립트와 같은 유출 면.
func TestSkillMarkdownHaveNoBrand(t *testing.T) {
	patterns := []string{
		"../skills/*/SKILL.md",
		"../skills/*/references/*.md",
	}
	total := 0
	for _, pattern := range patterns {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatalf("glob %s: %v", pattern, err)
		}
		for _, f := range files {
			total++
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatalf("读取 %s: %v", f, err)
			}
			assertNoBrand(t, f, string(b))
		}
	}
	if total < 40 {
		t.Fatalf("技能 md 覆盖数异常（%d），glob 失效？", total)
	}
}

// validators 탐침 페이로드는 인자 값으로 대상에 바로 보냄(URL 인자 값/탐침 페이지 내용) —
// 플랫폼 식별자가 있으면 안 됨.
func TestValidatorsProbesHaveNoBrand(t *testing.T) {
	res := validators.RunRCE(context.Background(), http.DefaultClient, "http://t.invalid/a?q=1", "q", validators.NewToken())
	for _, p := range res.Probes {
		assertNoBrand(t, "rce probe "+p.Name, p.Injected)
	}
	res = validators.RunXSS(context.Background(), http.DefaultClient, "http://t.invalid/a?q=1", "q", validators.NewToken())
	for _, p := range res.Probes {
		assertNoBrand(t, "xss probe "+p.Name, p.Injected)
	}
	res = validators.RunSSRF(context.Background(), http.DefaultClient, "http://t.invalid/a?q=1", "q", validators.NewToken(), validators.SSRFOOB{})
	for _, p := range res.Probes {
		assertNoBrand(t, "ssrf probe "+p.Name, p.Injected)
	}
}
