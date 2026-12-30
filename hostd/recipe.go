// Package hostd: POJUN의 특권 설치 도우미(pojun-hostd).
//
// 필요한 이유: 주 서비스 systemd 유닛은 NoNewPrivileges=true + ProtectSystem=strict
// + CapabilityBoundingSet=CAP_NET_BIND_SERVICE라 프로세스가 권한을 올릴 수 없고 /usr는 읽기 전용이다 —
// 그래서 「원클릭 설치」는 Web 서비스가 직접 할 수 없다. hostd는 root로 상주하며 Unix socket 하나로만
// 요청을 받고, **hosttools 화이트리스트의 도구 id만 인정**하며 자유 명령은 절대 받지 않는다.
//
// 공격면 축소: TCP 포트 없음(AF_UNIX만). socket 0600/0660이며 실행 사용자 소유. 모든 동작은
// catalog의 고정 argv로 조립하고 프록시 주소는 URL 검사를 거친다. 실행한 모든 명령은 감사 로그에 남긴다.
package hostd

import (
	"fmt"
	"net/url"
	"os"
	"os/user"
	"strings"

	"github.com/chu0119/pojun/hosttools"
)

// PkgMgr 시스템 패키지 관리자.
type PkgMgr string

const (
	PkgApt  PkgMgr = "apt"
	PkgDnf  PkgMgr = "dnf"
	PkgNone PkgMgr = ""
)

// DetectPkgMgr는 로컬 패키지 관리자를 탐지한다(이 둘만 인정. 다른 배포판은 GitHub/pip 레시피).
func DetectPkgMgr() PkgMgr {
	for _, p := range []struct {
		mgr  PkgMgr
		path string
	}{{PkgApt, "/usr/bin/apt-get"}, {PkgApt, "/usr/local/bin/apt-get"}, {PkgDnf, "/usr/bin/dnf"}} {
		if st, err := os.Stat(p.path); err == nil && !st.IsDir() {
			return p.mgr
		}
	}
	return PkgNone
}

// ValidateProxy는 프록시 주소를 검사한다. http/https/socks5만 허용하고 host:port가 있어야 한다 —
// 프록시 문자열이 argv/env로 apt/자식 프로세스에 전달되므로 줄바꿈/공백 같은 주입면을 막아야 한다.
func ValidateProxy(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if strings.ContainsAny(raw, "\n\r\t ") {
		return "", fmt.Errorf("프록시 주소에 잘못된 공백 문자가 포함됨")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("프록시 주소를 해석할 수 없음: %v", err)
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", fmt.Errorf("프록시는 http/https/socks5만 지원, %q 받음", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("프록시 주소에 host:port가 없음")
	}
	return raw, nil
}

// APTProxyArgs는 프록시를 apt의 Acquire 옵션으로 바꾼다(전역 apt.conf를 두지 않아 지속 오염을 피함).
func APTProxyArgs(proxy string) []string {
	if proxy == "" {
		return nil
	}
	return []string{
		"-o", "Acquire::http::Proxy=" + proxy,
		"-o", "Acquire::https::Proxy=" + proxy,
	}
}

// aptArgv는 apt 설치 명령을 만든다. pkg는 catalog에서 오며(사용자 입력 아님) proxy는 검사됨.
func aptArgv(tool hosttools.Tool, mgr PkgMgr, proxy string) ([]string, error) {
	var pkg string
	switch mgr {
	case PkgApt:
		pkg = tool.Apt
	case PkgDnf:
		pkg = tool.Dnf
	default:
		return nil, fmt.Errorf("%s은(는) 시스템 패키지 관리자(apt/dnf)가 필요하나 이 머신에서 감지되지 않음", tool.Name)
	}
	if pkg == "" {
		return nil, fmt.Errorf("%s에 이 머신의 패키지 관리자에 맞는 패키지 이름이 없음", tool.Name)
	}
	// 도구 하나가 여러 시스템 패키지에 대응할 수 있어(LibreOffice의 세 구성 요소 등) 패키지 이름 필드는 공백 구분을 허용.
	pkgs := strings.Fields(pkg)
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("%s에 이 머신의 패키지 관리자에 맞는 패키지 이름이 없음", tool.Name)
	}
	if mgr == PkgApt {
		argv := append([]string{"apt-get"}, APTProxyArgs(proxy)...)
		argv = append(argv, "install", "-y")
		return append(argv, pkgs...), nil
	}
	argv := []string{"dnf"}
	if proxy != "" {
		argv = append(argv, "--setopt=proxy="+proxy)
	}
	argv = append(argv, "install", "-y")
	return append(argv, pkgs...), nil
}

// aptUpdateArgv apt 색인 갱신(apt 소스는 시간이 지나면 무효가 되므로 설치 전에 update).
func aptUpdateArgv(mgr PkgMgr, proxy string) []string {
	if mgr == PkgApt {
		argv := append([]string{"apt-get"}, APTProxyArgs(proxy)...)
		return append(argv, "update")
	}
	return []string{"dnf", "makecache"}
}

// pipArgv는 pip 설치 명령을 만든다.
//
// 두 모드:
//
//   - **순수 라이브러리**(tool.PipLibrary=true): `python3 -m pip install`을 쓴다. pipx는 순수 라이브러리를
//     설치할 수 없다 — "No apps associated with package X ... pipx should not be
//     used"가 난다(2026-10-22 Kali 실측: gmqtt/pika/pymongo/zeep 모두 이렇게 실패).
//     --break-system-packages는 PEP668의 externally-managed 제한을 피하기 위해서다
//     (Debian/Ubuntu/Kali의 시스템 Python에는 이 표시가 있다).
//
//   - **CLI 진입점 있음**(기본): pipx 우선. 격리 환경이라 시스템 Python을 오염시키지 않아 원하는 방식이며,
//     pipx가 없으면 pip로 대체한다.
//
// tool.Pip은 **공백으로 구분한 여러 패키지**일 수 있다(미들웨어류 도구는 라이브러리 묶음이 자주 필요).
// 공백으로 argv 원소를 나눈다 — 안 나누면 "pika amqpstorm"이 패키지 이름 하나로 취급되어 설치 실패.
func pipArgv(tool hosttools.Tool, proxy string) []string {
	pkgs := strings.Fields(tool.Pip)
	if len(pkgs) == 0 {
		pkgs = []string{tool.Name}
	}
	if !tool.PipLibrary {
		if _, err := os.Stat("/usr/bin/pipx"); err == nil {
			argv := []string{"pipx", "install"}
			// root에서는 반드시 --global: 아니면 진입 스크립트가 /root/.local/bin에 놓여,
			// 서비스 사용자 pojun은 /root를 통과하지 못하고 PATH에도 없다(install.sh와 같은 함정).
			if runningAsRoot() {
				argv = append(argv, "--global")
			}
			pipArgs := "--no-cache-dir"
			if proxy != "" {
				pipArgs += " --proxy=" + proxy
			}
			argv = append(argv, "--pip-args="+pipArgs)
			return append(argv, pkgs...)
		}
	}
	argv := []string{"python3", "-m", "pip", "install", "--break-system-packages", "--no-cache-dir"}
	if proxy != "" {
		argv = append(argv, "--proxy", proxy)
	}
	return append(argv, pkgs...)
}

// GitHubAssetURL은 자산 템플릿으로 다운로드 주소를 만든다. tag는 v3.4.10 형태이며 자산 이름에는 v가 없다.
//
// 템플릿 자리표시자:
//
//	{ver}   버전(v 없음), 예 3.4.10
//	{verv}  버전(v 있음), 예 v3.4.10
//	{arch}  아키텍처, amd64 / arm64(Go의 GOARCH 표기)
//	{arch2} 아키텍처, x86_64 / aarch64(일부 프로젝트가 사용, gitleaks/amass 등)
//	{arch3} 아키텍처, x86 / arm(또 다른 표기, chisel의 일부 자산 등)
//	{arch4}  아키텍처, x64 / arm64(gitleaks가 사용)
//	{arch5}  아키텍처, 64bit / ARM64(trivy가 사용)
//
// 프로젝트마다 자산 이름 규칙이 크게 다르다(아키텍처 앞/뒤, 버전 v 유무, 확장자 .zip/.tar.gz/.gz).
// 템플릿이 이 차이를 덮어야 하며, 아니면 「원클릭 설치」는 절반의 프로젝트에서만 동작한다.
func GitHubAssetURL(tool hosttools.Tool, assetTmpl, tag string) string {
	ver := strings.TrimPrefix(tag, "v")
	asset := strings.ReplaceAll(assetTmpl, "{ver}", ver)
	asset = strings.ReplaceAll(asset, "{verv}", tag)
	asset = strings.ReplaceAll(asset, "{arch}", hosttools.Arch())
	asset = strings.ReplaceAll(asset, "{arch2}", hosttools.ArchAlt())
	asset = strings.ReplaceAll(asset, "{arch3}", hosttools.ArchShort())
	asset = strings.ReplaceAll(asset, "{arch4}", hosttools.ArchX64())
	asset = strings.ReplaceAll(asset, "{arch5}", hosttools.ArchLong())
	return fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", tool.Repo, tag, asset)
}

// GitHubAPITagURL 최신 tag를 가져오는 API 주소.
func GitHubAPITagURL(tool hosttools.Tool) string {
	return fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", tool.Repo)
}

// runningAsRoot는 현재 프로세스가 root인지 판단한다. hostd는 systemd가 root로 시작하며,
// root가 아니면 pipx에 --global을 붙이지 않는다(사용자 수준 설치 의미 유지).
func runningAsRoot() bool {
	u, err := user.Current()
	return err == nil && u.Uid == "0"
}
