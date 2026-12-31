package native

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeneratePythonPayloadCompiles(t *testing.T) {
	script, err := GeneratePayload("linux", "python", PayloadParams{
		BaseURL: "https://203.0.113.10:8443", PathToken: "pt", PayloadToken: "tok", Secret: "sec", PollSeconds: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"artex-strike", "破军", "spa-api-recon"} {
		if strings.Contains(strings.ToLower(script), banned) {
			t.Fatalf("payload 不应包含平台标识 %q", banned)
		}
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "implant.py")
	if err := os.WriteFile(file, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	py, err := exec.LookPath("python")
	if err != nil {
		py, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python not available")
	}
	if out, err := exec.Command(py, "-m", "py_compile", file).CombinedOutput(); err != nil {
		t.Fatalf("python syntax: %v\n%s", err, out)
	}
}

func TestGeneratePowerShellPayloadParses(t *testing.T) {
	script, err := GeneratePayload("windows", "powershell", PayloadParams{
		BaseURL: "https://203.0.113.10:8443", PathToken: "pt", PayloadToken: "tok", Secret: "sec", PollSeconds: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "implant.ps1")
	if err := os.WriteFile(file, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh not available")
	}
	check := `$e=$null; [void][System.Management.Automation.Language.Parser]::ParseFile('` + strings.ReplaceAll(file, `'`, `''`) + `',[ref]$null,[ref]$e); if($e.Count){$e|%{$_.Message}; exit 1}`
	if out, err := exec.Command(pwsh, "-NoProfile", "-Command", check).CombinedOutput(); err != nil {
		t.Fatalf("powershell parse: %v\n%s", err, out)
	}
}

// 회귀: poll 응답은 {data: <sealed>}라 스크립트가 복호화한 뒤 tasks를 꺼내야 함. PowerShell
// 변수 이름은 대소문자를 안 가려 응답 변수를 $poll이라 하면 안 됨($POLL 간격을 덮음).
func TestPayloadsDecryptPollResponse(t *testing.T) {
	py, _ := GeneratePayload("linux", "python", PayloadParams{BaseURL: "https://x", PathToken: "p", PayloadToken: "t", Secret: "s"})
	if !strings.Contains(py, `open_env(resp["data"])`) {
		t.Fatal("python implant does not open the poll envelope")
	}
	ps, _ := GeneratePayload("windows", "powershell", PayloadParams{BaseURL: "https://x", PathToken: "p", PayloadToken: "t", Secret: "s"})
	if !strings.Contains(ps, "OpenEnv $resp.data") || strings.Contains(ps, "$poll = Send") {
		t.Fatal("powershell implant must decrypt poll data without shadowing $POLL")
	}
}

// 회귀: 컨테이너/비대화형 shell에서는 USER/USERNAME이 흔히 비어 username이 getpass로 폴백해야 함.
// 아니면 세션 목록 열 전체가 빈 사용자 이름(로컬 훈련장 실측).
func TestPythonPayloadUsernameFallsBackToGetpass(t *testing.T) {
	py, err := GeneratePayload("linux", "python", PayloadParams{BaseURL: "https://x", PathToken: "p", PayloadToken: "t", Secret: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(py, "getpass.getuser") || !strings.Contains(py, `"username": whoami()`) {
		t.Fatal("python implant must fall back to getpass for username")
	}
}

// 회귀: 첫 등록이 네트워크 흔들림/리스너 재시작 창에 걸려도 바로 종료하면 안 됨(로컬 컨테이너 실측:
// 서비스 재시작 후 host.docker.internal이 잠시 안 닿아 스크립트 register가 URLError를 던지고 바로 죽음).
// 두 템플릿 모두 지수 백오프 등록 재시도가 있어야 하며 타임스탬프/서명은 매번 다시 계산.
func TestPayloadsRetryInitialRegister(t *testing.T) {
	py, err := GeneratePayload("linux", "python", PayloadParams{BaseURL: "https://x", PathToken: "p", PayloadToken: "t", Secret: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(py, "def register_forever") || !strings.Contains(py, "SID = register_forever()") {
		t.Fatal("python implant must retry initial registration")
	}
	ps, err := GeneratePayload("windows", "powershell", PayloadParams{BaseURL: "https://x", PathToken: "p", PayloadToken: "t", Secret: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ps, "function Register-Implant") || !strings.Contains(ps, "while (-not $script:SID)") {
		t.Fatal("powershell implant must retry initial registration")
	}
}

// 회귀: 서버가 재시작하면 메모리의 세션 키가 사라져 옛 SID는 이후 모두 401. 임플란트는 다시 등록해야 하며
// 아니면 UI에서 오프라인이 되고 스크립트만 살아 헛돌아 작업이 영영 안 내려감.
func TestPayloadsReRegisterAfterSessionLost(t *testing.T) {
	py, err := GeneratePayload("linux", "python", PayloadParams{BaseURL: "https://x", PathToken: "p", PayloadToken: "t", Secret: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(py, "def establish") || !strings.Contains(py, `getattr(e, "code", None) == 401`) {
		t.Fatal("python implant must re-register on 401")
	}
	ps, err := GeneratePayload("windows", "powershell", PayloadParams{BaseURL: "https://x", PathToken: "p", PayloadToken: "t", Secret: "s"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ps, "function Establish") || !strings.Contains(ps, "$code -eq 401") {
		t.Fatal("powershell implant must re-register on 401")
	}
}
