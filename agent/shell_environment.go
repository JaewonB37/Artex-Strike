package agent

import "runtime"

// shellEnvironmentGuidance tells the model which shell the Bash tool actually
// runs on this host. On Windows the SDK executes Bash via PowerShell (-Command),
// while the prompt/examples are POSIX-oriented; without this workers burn steps
// on parser errors such as `cd /e/... 2>/dev/null || ...`(내부 버전 v0.12.68의 장점 도입,
// 작업 #115에서 실측). Non-Windows hosts return ""(비용 없음).
func shellEnvironmentGuidance() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	return `
【로컬 shell(코드 내장)】
- 이 플랫폼의 Windows에서 Bash 도구는 실제로 bash가 아니라 PowerShell로 실행됩니다: PowerShell 문법(Set-Location, Get-ChildItem, Get-Content, Invoke-WebRequest/curl.exe; 여러 명령은 줄바꿈이나 세미콜론으로 구분)을 바로 쓰고, POSIX의 2>/dev/null, ||, && 또는 $(...)를 명령 구분자로 쓰지 마세요.
- Linux 도구/bash가 꼭 필요하면 Git Bash를 명시적으로 호출하세요: & 'C:\Program Files\Git\usr\bin\bash.exe' -lc "..."(PowerShell 따옴표 이스케이프에 주의). bash 문법을 Bash 도구 파라미터로 바로 쓰지 마세요.
- 스캐너/사전/도구를 찾으려고 호스트 C:/E: 드라이브를 재귀 검색하지 마세요: 먼저 기존 도구/discovery_plan을 쓰고, 사전이 없으면 소수의 고가치 경로를 수동 테스트하며, 찾지 못하면 사실대로 fact를 쓰세요.
`
}
