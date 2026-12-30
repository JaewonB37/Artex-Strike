// Package hosttools: 호스트 도구 점검 + 설치 레시피.
//
// 바이너리 배포 형태에서 POJUN은 운영체제에서 바로 실행된다 — 호스트에 설치된 침투 도구를
// worker가 Bash 도구로 바로 부를 수 있다. 여기서는 exec.LookPath로 흔한 도구 목록(사용 가능/누락+설치
// 안내)을 탐지해 graph_overview에 넣어 모델이 의도를 보낼 때 가진 것을 알게 하고,
// /api/tools/inventory로 프런트엔드에 보여준다.
//
// 같은 목록이 「원클릭 설치」도 움직인다: 도구마다 Kind + 레시피(apt 패키지 이름 /
// GitHub Release 자산 템플릿 / pip 패키지 / 수동 전용)가 있고 특권 도우미 pojun-hostd가 레시피대로
// 실행한다. **점검 목록과 설치기가 이 catalog 하나를 공유**해 "페이지에는 있는데 설치기는 못 깐다"는
// 어긋남이 없다.
//
// LookPath는 PATH만 훑고 마이크로초 단위라 캐시가 필요 없다.
package hosttools

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// init은 패키지 로드 때 PATH를 보충해 exec.LookPath가 Homebrew / usr/local/bin 등 흔한 설치
// 디렉터리의 도구를 찾게 한다(macOS LaunchAgent / 비대화형 SSH 시작은 /usr/bin:/bin 정도뿐).
func init() {
	augmentPATH()
}

// augmentPATH는 흔한 설치 디렉터리를 프로세스 PATH에 덧붙인다. 멱등: 이미 있는 것은 중복 안 함.
func augmentPATH() {
	extra := []string{
		"/usr/local/bin",
		"/usr/local/sbin",
		"/opt/homebrew/bin",
		"/opt/homebrew/sbin",
		"/snap/bin",
	}
	present := map[string]bool{}
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		present[d] = true
	}
	var added []string
	for _, d := range extra {
		if present[d] {
			continue
		}
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			added = append(added, d)
			present[d] = true
		}
	}
	if len(added) > 0 {
		os.Setenv("PATH", strings.Join(added, ":")+":"+os.Getenv("PATH"))
		log.Printf("[hosttools] PATH가 보완됨: %s", strings.Join(added, ":"))
	}
}

// Kind 설치 방식. manual = 공식이 대화형 설치기만 제공해 원클릭하지 않음.
type Kind string

const (
	KindApt    Kind = "apt"    // 시스템 패키지 관리자(apt/dnf)
	KindGitHub Kind = "github" // GitHub Release 단일 파일
	KindPip    Kind = "pip"    // pip / pipx
	KindScript Kind = "script" // catalog에 고정한 설치 스크립트(git clone / 다운로드 해제 / gem 등)
	KindManual Kind = "manual" // 원클릭 설치 없음
)

// Category 공격면 분류. Kind는 「어떻게 설치」, Category는 「어디에 쓰나」 —
// catalog에 도구가 39개라 한 표로 펼치면 보기 어렵다: 사용자가 답할 것은 「Web 쪽에 어떤 게 있나」이지
// 「모두 39줄」이 아니다. 페이지는 Category로 묶으며 모델 쪽 목록은 영향받지 않는다.
type Category string

const (
	CatNetwork Category = "network" // 포트 스캔/연결성/기본 네트워크
	CatWeb     Category = "web"     // Web 쪽 탐지, 브루트포스, 스캔
	CatDNS     Category = "dns"     // 자산 매핑과 도메인 열거
	CatCred    Category = "cred"    // 온라인 브루트포스, 오프라인 크래킹, 횡적 이동
	CatCode    Category = "code"    // 소스/키 유출, 코드 감사
	CatPivot   Category = "pivot"   // 내부망 터널링, 프록시 전달
	CatOOB     Category = "oob"     // 대역 외 채널, 알림
	CatExploit Category = "exploit" // 프레임워크와 바이너리 익스플로잇
	// CatMobile 모바일 리버스(v0.6): APK 해제/디컴파일/재패키징/동적 Hook.
	// 흑회색 산업의 배포물은 흔히 APK/설치 패키지 하나뿐이라, Web 밖의 이 면은 직접 분해할 수 있어야 한다.
	CatMobile   Category = "mobile"   // 모바일 리버스(APK/Android)
	CatMaterial Category = "material" // 사전, 말뭉치
	CatRuntime  Category = "runtime"  // 스크립트, 인증서, HTTP 등 기본 능력
	// CatMiddleware는 미들웨어 프로토콜 전용 도구다.
	//
	// 따로 분류하는 이유(2026-10-22 조사): 최근 30일 NVD의 CVSS≥9.0 고위험 취약점 중 미들웨어가
	// 큰 몫을 차지한다 — apache/http_server, apache/cxf(SOAP), mariadb, rabbitmq_server, moquette(MQTT),
	// gitlab, splunk, f5/big-ip, fortinet/fortimail… 범용 스캐너(nmap/nuclei)는 이런 **프로토콜형**
	// 미들웨어를 못 알아보거나 범용 탐지만 한다.
	//
	// 여기의 도구는 **프로토콜 클라이언트 라이브러리**다 — 「원클릭 공략」 익스플로잇이 아니라 Agent가
	// 미들웨어와 직접 대화하게 한다: 설정 열거, 큐 읽기, 토픽 구독, 관리 API 호출.
	// 「어떻게 공략할지」는 여전히 Agent가 취약점 정보를 바탕으로 정한다.
	CatMiddleware Category = "middleware" // 미들웨어 프로토콜 전용(MQTT/AMQP/DB/SOAP/장비 등)
)

// categoryOrder는 페이지의 그룹 순서를 정한다 — 공격 흐름 순: 먼저 면 파악(네트워크/DNS) →
// 공략(Web/자격 증명) → 심화(코드/익스플로잇) → 보조(터널/대역 외/자료/범용).
var categoryOrder = []Category{
	CatNetwork, CatDNS, CatWeb, CatCred, CatCode,
	CatExploit, CatMobile, CatMiddleware, CatPivot, CatOOB, CatMaterial, CatRuntime,
}

// CategoryLabel 분류의 표시 라벨(페이지 표시).
func CategoryLabel(c Category) string {
	switch c {
	case CatNetwork:
		return "네트워크와 호스트"
	case CatWeb:
		return "웹 애플리케이션"
	case CatDNS:
		return "서브도메인과 DNS"
	case CatCred:
		return "자격 증명과 비밀번호"
	case CatCode:
		return "코드와 키"
	case CatPivot:
		return "내부망과 터널"
	case CatOOB:
		return "외부 전송과 역연결"
	case CatExploit:
		return "익스플로잇"
	case CatMobile:
		return "모바일 리버싱"
	case CatMiddleware:
		return "미들웨어 프로토콜"
	case CatMaterial:
		return "자료와 사전"
	case CatRuntime:
		return "범용·런타임"
	default:
		return "기타"
	}
}

// Tool 점검 결과 하나 + 설치 레시피.
type Tool struct {
	ID   string `json:"id"`   // 안정 식별자(Bin과 같음)
	Name string `json:"name"` // 도구 이름(표시용)
	Bin  string `json:"bin"`  // PATH에서 탐지할 바이너리 이름

	Available   bool     `json:"available"`
	Installable bool     `json:"installable"`       // 원클릭 설치 가능 여부
	Purpose     string   `json:"purpose"`           // 용도(모델이 보는 것)
	Install     string   `json:"install,omitempty"` // 누락 때 보여줄 설치 안내
	Kind        Kind     `json:"kind"`
	Category    Category `json:"category"` // 공격면 분류(페이지 그룹용)

	// kind=apt: 패키지 관리자별 패키지 이름
	Apt string `json:"-"`
	Dnf string `json:"-"`

	// kind=github: owner/repo + 자산 이름 템플릿({ver}는 v 없음, {arch} = amd64|arm64)
	// + 압축 안의 바이너리 이름(비면 = Bin과 같음).
	// AssetTmpl은 "후보1||후보2" 다중 후보 지원: 404면 차례로 시도(자산 이름이 버전/아키텍처에 따라
	// 바뀌는 도구용. 예 feroxbuster v2.14부터 arm64는 .zip만).
	Repo      string `json:"-"`
	AssetTmpl string `json:"-"`
	BinInZip  string `json:"-"`

	// kind=pip
	Pip string `json:"-"`

	// kind=script: 고정 설치 스크립트(catalog가 관리, 사용자 입력 안 받음). 호스트 도우미가
	// /bin/sh -c로 실행한다. 스크립트는 보통 git clone, 다운로드 해제, gem/pip 설치, 심볼릭 링크를 한다.
	Script string `json:"-"`

	// Detect는 PATH가 아닌 도구의 가용성 탐지 방식을 지정:
	//   path:/opt/xxx       파일이 있으면 사용 가능
	//   dir:/opt/SecLists   디렉터리가 있으면 사용 가능
	//   python:module       python3가 그 모듈을 import할 수 있으면 사용 가능(순수 라이브러리)
	// 비면 Bin으로 exec.LookPath.
	Detect string `json:"-"`

	// Raw는 GitHub Release 자산 자체가 단일 파일(zip/tar/gz 아님)임을 뜻한다.
	// 예: pspy64 / linpeas_linux_amd64 / ysoserial-all.jar.
	Raw bool `json:"-"`

	// DestPath는 설치 대상 절대 경로. 비면 /usr/local/bin/<Bin>에 설치.
	// jar/Windows exe 등 bin 디렉터리에 맞지 않는 자산용.
	DestPath string `json:"-"`

	// PipLibrary는 이 pip 패키지가 **순수 라이브러리**(명령줄 진입점 없음)임을 표시한다.
	//
	// 이 구분이 필요한 이유(2026-10-22 실측): pipx는 「CLI 진입점이 있는 앱」만 설치할 수 있고
	// 순수 라이브러리를 설치하면 바로 실패하며 다음을 낸다:
	//
	//	No apps associated with package gmqtt or its dependencies. If you are
	//	attempting to install a library, pipx should not be used.
	//
	// 미들웨어 프로토콜 도구(gmqtt/pika/pymongo/zeep…)는 모두 순수 라이브러리다 — Agent가 스크립트에서
	// import하는 용도이며 명령줄 도구가 아니다. 반드시 pip로 설치해야 한다.
	//
	// CLI가 있는 기존 것들(wafw00f/netexec/semgrep/pwntools)은 계속 pipx를 쓴다:
	// 격리 환경이라 시스템 Python을 오염시키지 않아 원하는 방식이다.
	PipLibrary bool `json:"-"`
}

// catalog 흔한 침투 도구 목록. 설치 방식은 「자체 완결형」을 우선한다: GitHub Release 단일 파일로
// 되면 go install에 의존하지 않는다(호스트에 Go 도구 체인이 없을 수 있다).
var catalog = []Tool{
	{Name: "nmap", Purpose: "포트 스캔/서비스 지문", Kind: KindApt, Category: CatNetwork, Apt: "nmap", Dnf: "nmap"},
	{Name: "masscan", Purpose: "대규모 포트 빠른 스캔", Kind: KindApt, Category: CatNetwork, Apt: "masscan", Dnf: "masscan"},
	{Name: "sqlmap", Purpose: "SQL 주입 탐지와 익스플로잇", Kind: KindApt, Category: CatWeb, Apt: "sqlmap", Dnf: "sqlmap"},
	{Name: "imagemagick", Bin: "magick", Purpose: "증거 이미지 처리: 합성/워터마크/마스킹(보고서 사진 증거에 필수)", Kind: KindApt, Category: CatRuntime, Apt: "imagemagick", Dnf: "ImageMagick",
		Detect: "any:path:/usr/bin/magick,path:/usr/bin/convert,path:/usr/local/bin/magick,path:/usr/local/bin/convert"},
	{Name: "libreoffice", Purpose: "문서 증거 미리보기: Word/Excel/PPT→PDF(첨부 썸네일과 보고서 미리보기)", Kind: KindApt, Category: CatRuntime, Apt: "libreoffice-writer libreoffice-calc libreoffice-impress", Dnf: "libreoffice-writer libreoffice-calc libreoffice-impress"},
	{Name: "poppler", Bin: "pdftoppm", Purpose: "PDF→이미지 변환(문서 증거 미리보기에 필수)", Kind: KindApt, Category: CatRuntime, Apt: "poppler-utils", Dnf: "poppler-utils"},
	{Name: "ffuf", Purpose: "디렉터리/파라미터 퍼징 열거", Kind: KindApt, Category: CatWeb, Apt: "ffuf", Dnf: "ffuf"},
	{Name: "gobuster", Purpose: "디렉터리/DNS/vhost 무차별 대입", Kind: KindApt, Category: CatWeb, Apt: "gobuster", Dnf: "gobuster"},
	{Name: "nikto", Purpose: "Web 서버 흔한 문제 스캔", Kind: KindScript, Category: CatWeb,
		Script: `if ! command -v nikto >/dev/null 2>&1; then rm -rf /opt/nikto && git clone --depth 1 https://github.com/sullo/nikto.git /opt/nikto && chmod +x /opt/nikto/program/nikto.pl && ln -sf /opt/nikto/program/nikto.pl /usr/local/bin/nikto && nikto -Version >/dev/null 2>&1; fi`},
	{Name: "whatweb", Purpose: "Web 지문 식별", Kind: KindApt, Category: CatWeb, Apt: "whatweb", Dnf: "whatweb"},
	{Name: "hydra", Purpose: "온라인 비밀번호 무차별 대입(ssh/로그인 폼 등)", Kind: KindApt, Category: CatCred, Apt: "hydra", Dnf: "hydra"},
	{Name: "john", Purpose: "오프라인 비밀번호 크래킹", Kind: KindApt, Category: CatCred, Apt: "john", Dnf: "john"},
	{Name: "hashcat", Purpose: "GPU 비밀번호 크래킹", Kind: KindApt, Category: CatCred, Apt: "hashcat", Dnf: "hashcat"},
	{Name: "curl", Purpose: "HTTP 요청과 디버깅", Kind: KindApt, Category: CatRuntime, Apt: "curl", Dnf: "curl"},
	{Name: "openssl", Purpose: "TLS 인증서 점검/암복호화", Kind: KindApt, Category: CatNetwork, Apt: "openssl", Dnf: "openssl"},
	{Name: "python3", Purpose: "스크립트 실행/사용자 정의 PoC", Kind: KindApt, Category: CatRuntime, Apt: "python3", Dnf: "python3"},
	{Name: "nc", Purpose: "TCP/UDP 연결과 리스닝(리버스 연결 대화)", Kind: KindApt, Category: CatNetwork, Apt: "netcat-openbsd", Dnf: "nmap-ncat"},
	{Name: "dig", Purpose: "DNS 조회", Kind: KindApt, Category: CatDNS, Apt: "dnsutils", Dnf: "bind-utils"},
	{Name: "ssh", Purpose: "로그인 검증/터널", Kind: KindApt, Category: CatNetwork, Apt: "openssh-client", Dnf: "openssh-clients"},
	{Name: "testssl.sh", Bin: "testssl", Purpose: "TLS 설정 취약점 스캔", Kind: KindApt, Category: CatNetwork, Apt: "testssl.sh", Dnf: "testssl"},
	// nodejs는 npx까지 함께 설치: MCP에서 `npx @playwright/mcp`로 browser 서버를 띄우는데,
	// 장비에 node가 없으면 그 MCP는 영원히 연결되지 않는다(실측 worker 시작마다
	// "npx: executable file not found in $PATH").
	{Name: "nodejs", Bin: "node", Purpose: "Node 런타임(npx 자동 설치, MCP 서버용)", Kind: KindApt, Category: CatRuntime, Apt: "nodejs", Dnf: "nodejs"},

	{Name: "nuclei", Purpose: "템플릿 기반 취약점 스캔(취약점 정보 연동)", Kind: KindGitHub, Category: CatWeb,
		Repo: "projectdiscovery/nuclei", AssetTmpl: "nuclei_{ver}_linux_{arch}.zip"},
	{Name: "httpx", Purpose: "Web 생존/지문 일괄 탐지(projectdiscovery 버전)", Kind: KindGitHub, Category: CatWeb,
		Repo: "projectdiscovery/httpx", AssetTmpl: "httpx_{ver}_linux_{arch}.zip"},
	{Name: "subfinder", Purpose: "서브도메인 열거", Kind: KindGitHub, Category: CatDNS,
		Repo: "projectdiscovery/subfinder", AssetTmpl: "subfinder_{ver}_linux_{arch}.zip"},
	// ProjectDiscovery 계열의 다른 셋: naabu(포트 스캔), dnsx(DNS 해석/브루트포스),
	// katana(크롤러), tlsx(TLS 인증서 탐지). 자산 이름이 위 셋과 같은 구조
	// ({tool}_{ver}_linux_{arch}.zip)라 AssetTmpl 템플릿 하나면 된다.
	{Name: "naabu", Purpose: "빠른 포트 스캔(httpx와 연동해 생존 선별)", Kind: KindGitHub, Category: CatNetwork,
		Repo: "projectdiscovery/naabu", AssetTmpl: "naabu_{ver}_linux_{arch}.zip"},
	{Name: "dnsx", Purpose: "DNS 해석/무차별 대입/레코드 추출", Kind: KindGitHub, Category: CatDNS,
		Repo: "projectdiscovery/dnsx", AssetTmpl: "dnsx_{ver}_linux_{arch}.zip"},
	{Name: "katana", Purpose: "Web 크롤러(심층 경로와 파라미터 수집)", Kind: KindGitHub, Category: CatWeb,
		Repo: "projectdiscovery/katana", AssetTmpl: "katana_{ver}_linux_{arch}.zip"},
	{Name: "tlsx", Purpose: "TLS 인증서 정보 추출(인증서/SAN/만료)", Kind: KindGitHub, Category: CatNetwork,
		Repo: "projectdiscovery/tlsx", AssetTmpl: "tlsx_{ver}_linux_{arch}.zip"},

	// ── 모바일 리버스(v0.6): 정적 체인(apktool/aapt/jadx) + 동적 체인(adb/frida/objection)──
	// 서버에 실기기가 없으면 동적 체인은 「기기가 있으면 adb 직결, 없으면 정적+트래픽 모사」로 쓴다.
	{Name: "java", Purpose: "JVM 런타임(apktool/jadx 의존)", Kind: KindApt, Category: CatMobile, Apt: "openjdk-17-jre-headless", Dnf: "java-17-openjdk-headless"},
	{Name: "apktool", Purpose: "APK 언패킹/재패킹(리소스 + smali)", Kind: KindApt, Category: CatMobile, Apt: "apktool", Dnf: "apktool"},
	{Name: "aapt", Purpose: "APK manifest/리소스 목록 파싱", Kind: KindApt, Category: CatMobile, Apt: "aapt", Dnf: "android-tools"},
	{Name: "adb", Purpose: "Android 기기 직접 연결: 설치/풀/로그/포트 포워딩", Kind: KindApt, Category: CatMobile, Apt: "adb", Dnf: "android-tools"},
	{Name: "jadx", Purpose: "APK→Java 디컴파일(인터페이스/키/비즈니스 로직)", Kind: KindScript, Category: CatMobile,
		Script: `set -e
curl -fsSL --retry 3 --connect-timeout 15 --max-time 600 https://api.github.com/repos/skylot/jadx/releases/latest | grep -o '"tag_name": *"[^"]*"' | head -1 | cut -d'"' -f4 > /tmp/jadx.tag
TAG=$(cat /tmp/jadx.tag); VER=${TAG#v}
curl -fsSL --retry 3 --connect-timeout 15 --max-time 600 -o /tmp/jadx.zip "https://github.com/skylot/jadx/releases/download/${TAG}/jadx-${VER}.zip"
rm -rf /opt/jadx && mkdir -p /opt/jadx && unzip -q -o /tmp/jadx.zip -d /opt/jadx
	ln -sf /opt/jadx/bin/jadx /usr/local/bin/jadx
	ln -sf /opt/jadx/bin/jadx-gui /usr/local/bin/jadx-gui 2>/dev/null || true
`},
	{Name: "killwxapkg", Bin: "killwxapkg", Purpose: "위챗 미니 프로그램 언패킹(자동 복호화/서브패키지/프로젝트 복원)", Kind: KindScript, Category: CatMobile,
		Script: `set -e
case "$(uname -m)" in
  x86_64|amd64) WXARCH=amd64 ;;
  aarch64|arm64) WXARCH=arm64 ;;
  *) echo "killwxapkg: unsupported arch $(uname -m)" >&2; exit 1 ;;
esac
TAG=$(curl -fsSL --retry 3 --connect-timeout 15 --max-time 120 https://api.github.com/repos/JaewonB37/Artex-Strike/releases/latest 2>/dev/null | grep -o '"tag_name": *"[^"]*"' | head -1 | cut -d'"' -f4 || true)
if [ -n "$TAG" ]; then
  if curl -fsSL --retry 3 --connect-timeout 15 --max-time 300 -o /tmp/killwxapkg "https://github.com/JaewonB37/Artex-Strike/releases/download/${TAG}/killwxapkg_linux_${WXARCH}"; then
    install -m 0755 /tmp/killwxapkg /usr/local/bin/killwxapkg
    rm -f /tmp/killwxapkg
    exit 0
  fi
fi
if command -v go >/dev/null 2>&1 && command -v git >/dev/null 2>&1; then
  rm -rf /tmp/killwxapkg-src
  git clone --depth 1 --branch v2.4.1 https://github.com/Ackites/KillWxapkg /tmp/killwxapkg-src
  cd /tmp/killwxapkg-src
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /usr/local/bin/killwxapkg .
  exit 0
fi
echo "killwxapkg: Release 자산이 없고 호스트에 Go 툴체인도 없음" >&2
exit 1
`},
	// wedecode는 GPL-3.0 외부 도구다: 독립 명령으로만 호출하며 주 프로그램에 링크하지 않는다.
	// 설치 때 npm 상위에서 받으며 사용자는 해당 라이선스를 준수해야 한다.
	{Name: "wedecode", Bin: "wedecode", Purpose: "미니 프로그램 고품질 언패킹(WXML/WXS/WASM/4.x; GPL-3.0 외부 도구)", Kind: KindScript, Category: CatMobile,
		Script: `set -e
command -v npm >/dev/null 2>&1 || { echo "wedecode: Node/npm 필요" >&2; exit 1; }
npm install -g wedecode@0.10.6
`},
	{Name: "frida", Bin: "frida", Purpose: "동적 Hook(SSL pinning/암호화/위험 관리 우회)", Kind: KindPip, Category: CatMobile, Pip: "frida-tools"},
	{Name: "objection", Purpose: "Frida 래퍼: 원클릭 pinning/root 탐지 우회", Kind: KindPip, Category: CatMobile, Pip: "objection"},

	{Name: "wafw00f", Purpose: "WAF 식별", Kind: KindPip, Category: CatWeb, Pip: "wafw00f"},
	// impacket: SMB/NTLM/티켓 도구 모음(smbexec/wmiexec/secretsdump 등).
	// 주의(2026-11 실측): apt의 python3-impacket은 Kali만 examples 명령을 포함하고
	// Debian은 라이브러리만 있다. PyPI의 wheel/sdist는 0.11이든 0.12+든 명령을 등록하지 않는다.
	// 그래서 점검은 impacket-smbexec 명령 기준이며, 없으면 아래 Install 레시피로 설치된 패키지의
	// examples 디렉터리에서 래퍼를 만든다(Docker 이미지 빌드 때 이미 자동 수행).
	{Name: "impacket", Bin: "impacket-smbexec", Purpose: "SMB/NTLM 프로토콜 도구 모음(smbexec/wmiexec/secretsdump 등)", Kind: KindScript, Category: CatCred,
		Script: `set -e
python3 -m pip install --break-system-packages impacket
EX=$(python3 -c 'import impacket,os;print(os.path.join(os.path.dirname(impacket.__file__),"examples"))')
for f in "$EX"/*.py; do b=$(basename "$f" .py); printf '#!/bin/sh\nexec python3 "%s/%s.py" "$@"\n' "$EX" "$b" > "/usr/local/bin/impacket-$b"; chmod +x "/usr/local/bin/impacket-$b"; done
ln -sfn "$EX" /opt/impacket-examples
ln -sf /usr/local/bin/smbexec.py /usr/local/bin/impacket-smbexec
for b in psexec wmiexec secretsdump atexec smbclient; do [ -f "/usr/local/bin/$b.py" ] && ln -sf "/usr/local/bin/$b.py" "/usr/local/bin/impacket-$b"; done
`},
	// AD 심화(v0.7): 인증서 서비스, BloodHound 수집, LDAP 열거와 비밀번호 스프레이 사전 작업.
	{Name: "certipy", Bin: "certipy", Purpose: "AD CS 열거와 익스플로잇(ESC1-ESC17, 인증서 신청/릴레이)", Kind: KindPip, Category: CatCred, Pip: "certipy-ad"},
	{Name: "bloodhound-python", Purpose: "BloodHound 데이터 수집(ACL/위임/세션 경로)", Kind: KindPip, Category: CatCred, Pip: "bloodhound"},
	{Name: "ldapdomaindump", Purpose: "LDAP 도메인 정보 일괄 내보내기(사용자/그룹/정책)", Kind: KindPip, Category: CatCred, Pip: "ldapdomaindump"},
	{Name: "adidnsdump", Purpose: "ADIDNS 레코드 열거(내부망 호스트 이름 발견)", Kind: KindPip, Category: CatCred, Pip: "adidnsdump"},
	{Name: "kerbrute", Purpose: "Kerberos 사용자 이름 열거/스프레이(계정 잠금 위험 관리)", Kind: KindGitHub, Category: CatCred,
		Repo: "ropnop/kerbrute", AssetTmpl: "kerbrute_linux_{arch}", Raw: true},
	{Name: "winpeas", Purpose: "Windows 권한 상승 열거(PEASS 시리즈)", Kind: KindScript, Category: CatCred,
		Detect: "path:/opt/winpeas/winPEASx64.exe",
		Script: `set -e
mkdir -p /opt/winpeas
curl -fsSL --retry 3 --connect-timeout 15 --max-time 600 -o /opt/winpeas/winPEASx64.exe https://github.com/peass-ng/PEASS-ng/releases/latest/download/winPEASx64.exe
chmod +x /opt/winpeas/winPEASx64.exe
`},
	// SecLists는 가장 큰 범용 사전 모음(디렉터리 브루트포스/파라미터 fuzz의 말뭉치). apt 소스에 안정된
	// 패키지 이름이 없어 GitHub에서 clone하며, 탐지는 디렉터리 존재로 판정한다.
	{Name: "seclists", Purpose: "범용 사전 모음(디렉터리/파라미터/사용자 이름 무차별 대입 코퍼스)", Kind: KindScript, Category: CatMaterial,
		Detect: "dir:/opt/SecLists",
		Script: `set -e
if [ ! -d /opt/SecLists/.git ]; then rm -rf /opt/SecLists; git clone --depth 1 https://github.com/danielmiessler/SecLists.git /opt/SecLists; fi
`},

	// ── 자산 이름이 위와 다른 프로젝트 ──
	// 프로젝트마다 release 자산 이름 규칙이 제각각(아키텍처 앞/뒤, 버전 v 유무,
	// 확장자 .zip/.tar.gz/.gz)이라 템플릿은 실측 자산 이름대로 하나씩 써야 한다.
	// 이 자산 이름은 모두 2026-10 GitHub API 실측으로 얻은 것이며 추측이 아니다.

	// gitleaks: 자산 이름이 x64(x86_64 아님)를 쓰고 .tar.gz다.
	{Name: "gitleaks", Purpose: "코드/설정 속 키 스캔(하드코딩 자격 증명 탐지)", Kind: KindGitHub, Category: CatCode,
		Repo: "gitleaks/gitleaks", AssetTmpl: "gitleaks_{ver}_linux_{arch4}.tar.gz"},
	// ── v0.7 무기고 보충: Web 심화 / 익스플로잇 / 클라우드 네이티브 / 정찰 ──
	// 일괄 manual(공식 주소 첨부): 이 프로젝트들의 release 자산 이름이 불규칙해 원클릭 레시피를 박아 두면
	// 잘못된 버전을 설치하기 쉽다. 먼저 「가진 것 가시화 + 설치 경로 명확」을 보장하고 이후 하나씩 사람이 검증한다.
	{Name: "arjun", Purpose: "HTTP 파라미터 발견(숨은 파라미터 열거)", Kind: KindPip, Category: CatWeb, Pip: "arjun"},
	{Name: "jwt_tool", Purpose: "JWT 테스트(alg 혼동/kid 주입/키 무차별 대입)", Kind: KindScript, Category: CatWeb,
		Script: `set -e
if [ ! -d /opt/jwt_tool/.git ]; then rm -rf /opt/jwt_tool; git clone --depth 1 https://github.com/ticarpi/jwt_tool /opt/jwt_tool; fi
ln -sf /opt/jwt_tool/jwt_tool.py /usr/local/bin/jwt_tool
chmod +x /opt/jwt_tool/jwt_tool.py
`},
	{Name: "ysoserial", Purpose: "Java 역직렬화 payload 생성(대상 classpath에 맞게 체인 선택 필요)", Kind: KindGitHub, Category: CatExploit,
		Repo: "frohoff/ysoserial", AssetTmpl: "ysoserial-all.jar", Raw: true,
		DestPath: "/opt/ysoserial.jar", Detect: "path:/opt/ysoserial.jar"},
	{Name: "ysoserial.net", Purpose: ".NET 역직렬화/ViewState payload 생성(Windows 측 실행)", Kind: KindScript, Category: CatExploit,
		Detect: "dir:/opt/ysoserial.net",
		Script: `set -e
mkdir -p /opt/ysoserial.net
API=$(curl -fsSL --retry 3 --connect-timeout 15 --max-time 600 https://api.github.com/repos/pwntester/ysoserial.net/releases/latest)
URL=$(printf '%s' "$API" | grep -o '"browser_download_url": *"[^"]*\.zip"' | head -1 | cut -d'"' -f4)
[ -n "$URL" ] && curl -fsSL --retry 3 --connect-timeout 15 --max-time 600 -o /tmp/ysnet.zip "$URL" && unzip -q -o /tmp/ysnet.zip -d /opt/ysoserial.net
`},
	{Name: "searchsploit", Purpose: "ExploitDB 로컬 검색(컴포넌트/CVE에 해당하는 PoC)", Kind: KindScript, Category: CatExploit,
		Script: `set -e
if [ ! -d /opt/exploitdb/exploits ]; then rm -rf /opt/exploitdb; git clone --depth 1 https://gitlab.com/exploit-database/exploitdb.git /opt/exploitdb; fi
curl -fsSL --retry 3 --connect-timeout 15 --max-time 600 -o /usr/local/bin/searchsploit https://gitlab.com/exploit-database/exploitdb/-/raw/main/searchsploit
chmod +x /usr/local/bin/searchsploit
`},
	{Name: "trivy", Purpose: "이미지/의존성/IaC 취약점과 키 스캔", Kind: KindGitHub, Category: CatCode,
		Repo: "aquasecurity/trivy", AssetTmpl: "trivy_{ver}_Linux-{arch5}.tar.gz"},
	{Name: "kubectl", Purpose: "K8s 클러스터 조작과 RBAC 탐지", Kind: KindScript, Category: CatNetwork,
		Script: `set -e
VER=$(curl -fsSL --retry 3 --connect-timeout 15 --max-time 600 https://dl.k8s.io/release/stable.txt)
curl -fsSL --retry 3 --connect-timeout 15 --max-time 600 -o /usr/local/bin/kubectl "https://dl.k8s.io/release/${VER}/bin/linux/amd64/kubectl"
chmod +x /usr/local/bin/kubectl
`},
	{Name: "kube-hunter", Purpose: "K8s 공격 면 탐지(원격/클러스터 내)", Kind: KindPip, Category: CatNetwork, Pip: "kube-hunter"},
	{Name: "awscli", Bin: "aws", Purpose: "AWS 자격 증명 검증과 리소스 열거(읽기 전용)", Kind: KindApt, Category: CatNetwork, Apt: "awscli", Dnf: "awscli"},
	{Name: "gau", Purpose: "수동 URL 수집(wayback/commoncrawl/otx)", Kind: KindGitHub, Category: CatDNS,
		Repo: "lc/gau", AssetTmpl: "gau_{ver}_linux_{arch}.tar.gz"},
	{Name: "waybackurls", Purpose: "Wayback 과거 URL 추출", Kind: KindGitHub, Category: CatDNS,
		Repo: "tomnomnom/waybackurls", AssetTmpl: "waybackurls-linux-{arch}-{ver}.tgz"},
	// chisel: 내부망 터널링 도구(SOCKS 터널, 역터널 모두 이것).
	{Name: "chisel", Purpose: "내부망 관통과 터널(TCP/UDP/SOCKS 터널)", Kind: KindGitHub, Category: CatPivot,
		Repo: "jpillora/chisel", AssetTmpl: "chisel_{ver}_linux_{arch}.gz"},
	// amass: 서브도메인 열거(OWASP). 자산 이름에 **버전 번호가 없어** 템플릿에 {ver}가 없다.
	{Name: "amass", Purpose: "서브도메인 열거(OWASP, 능동+수동 해석)", Kind: KindGitHub, Category: CatDNS,
		Repo: "OWASP/Amass", AssetTmpl: "amass_linux_{arch}.tar.gz"},
	// dalfox: XSS 스캔과 익스플로잇. 자산 이름에 v 접두, 아키텍처는 x86_64/aarch64.
	{Name: "dalfox", Purpose: "XSS 스캔과 익스플로잇(반사형/저장형/DOM)", Kind: KindGitHub, Category: CatWeb,
		Repo: "hahwul/dalfox", AssetTmpl: "dalfox-{verv}-linux-{arch2}.tar.gz"},
	// feroxbuster: 디렉터리/파일 브루트포스(Rust판 gobuster 대체).
	// 자산 이름은 **아키텍처가 앞**이며 amd64는 x86_64, arm64는 aarch64.
	// v2.14부터 arm64는 .zip만(amd64는 둘 다) — 자산 이름을 ||로 다중 후보 구분,
	// 다운로드 쪽은 404면 차례로 시도(hostd와 install.sh의 표 구동 모두 이 의미를 구현).
	{Name: "feroxbuster", Purpose: "디렉터리/파일 무차별 대입(Rust 버전, 멀티스레드와 재귀 지원)", Kind: KindGitHub, Category: CatWeb,
		Repo: "epi052/feroxbuster", AssetTmpl: "{arch2}-linux-feroxbuster.zip||{arch2}-linux-feroxbuster.tar.gz"},
	// ── 레드팀 후속 침투 보충(2026-10-30): 권한 유지/횡적 이동/터널/자격 증명 ──
	// socat: nc의 만능 대체(양방향 파이프, TLS, 전달), 리버스 shell 안정화의 표준.
	{Name: "socat", Purpose: "다용도 네트워크 릴레이(리버스 shell 안정화/포트 포워딩)", Kind: KindApt, Category: CatPivot,
		Apt: "socat", Dnf: "socat"},
	// proxychains4: 임의 TCP 도구를 SOCKS 터널로 보냄(chisel/ligolo 터널 입구와 함께).
	{Name: "proxychains4", Bin: "proxychains4", Purpose: "임의 TCP 도구를 SOCKS 프록시로(터널 출구)", Kind: KindApt, Category: CatPivot,
		Apt: "proxychains4", Dnf: "proxychains-ng"},
	// evil-winrm: Windows 대상 WinRM 착지 shell(횡적 이동의 표준 착지점).
	// GitHub release에는 소스만(바이너리 없음) 있어 Kali/Debian은 apt 패키지.
	{Name: "evil-winrm", Purpose: "WinRM 셸 확보(Windows 횡적 확보)", Kind: KindScript, Category: CatPivot,
		Script: `set -e
if command -v apt-get >/dev/null 2>&1; then apt-get update -qq || true; apt-get install -y ruby-dev build-essential libreadline-dev libedit-dev libssl-dev; fi
gem install evil-winrm --no-document
`},
	// ligolo-ng: TUN 방식 리버스 프록시(SOCKS보다 편한 내부망 직접 접근).
	// 자산 이름 2026-10-30 실측: ligolo-ng_proxy_<ver>_linux_amd64.tar.gz(공식
	// 저장소는 nicocha30/ligolo-ng — fork 이름을 추측하면 404).
	{Name: "ligolo-ng", Purpose: "TUN 리버스 프록시(내부망 직결/이중 bind)", Kind: KindGitHub, Category: CatPivot,
		Repo: "nicocha30/ligolo-ng", AssetTmpl: "ligolo-ng_proxy_{ver}_linux_{arch}.tar.gz", BinInZip: "proxy"},
	// responder: LLMNR/NBT-NS 포이즈닝(Windows 내부망 자격 증명 포획). GitHub release가 없고
	// Kali/Debian에는 apt 패키지(상위 소스 형태가 디렉터리라 GitHub 레시피로는 설치 불가).
	{Name: "responder", Purpose: "LLMNR/NBT-NS 포이즈닝(내부망 자격 증명 캡처)", Kind: KindScript, Category: CatCred,
		Script: `set -e
if [ ! -d /opt/Responder/.git ]; then rm -rf /opt/Responder; git clone --depth 1 https://github.com/lgandx/Responder /opt/Responder; fi
python3 -m pip install --break-system-packages -r /opt/Responder/requirements.txt
ln -sf /opt/Responder/Responder.py /usr/local/bin/responder
chmod +x /opt/Responder/Responder.py
`},
	// tcpdump: 내부망 패킷 캡처(트래픽 포렌식/자격 증명 스니핑의 증거면).
	{Name: "tcpdump", Purpose: "네트워크 패킷 캡처(트래픽 포렌식)", Kind: KindApt, Category: CatNetwork,
		Apt: "tcpdump", Dnf: "tcpdump"},
	// pspy: 비특권 프로세스 감시(cron/서비스류 권한 유지 지점 발견). 자산 이름 고정
	// pspy64/pspy32(2026-10-30 실측, 버전 번호 없음, repo 보관됨=마지막 버전 불변).
	{Name: "pspy", Bin: "pspy64", Purpose: "비특권 프로세스 감시(권한 유지 지점 발견)", Kind: KindGitHub, Category: CatExploit,
		Repo: "DominicBreuker/pspy", AssetTmpl: "pspy64", Raw: true},
	// linpeas: Linux 권한 상승 열거(후속 침투 첫 스크립트의 업계 표준). 자산 실측
	// linpeas_linux_amd64(확장자 없음, arch 템플릿 정렬).
	{Name: "linpeas", Bin: "linpeas", Purpose: "Linux 권한 상승 열거(PEASS 시리즈)", Kind: KindGitHub, Category: CatExploit,
		Repo: "peass-ng/PEASS-ng", AssetTmpl: "linpeas_linux_{arch}", Raw: true},
	// sshuttle: SSH 넘어가기(원격 대역을 로컬 라우팅 표로 끌어옴).
	{Name: "sshuttle", Purpose: "SSH 터널로 원격 대역 직결(라우팅 수준 pivot)", Kind: KindApt, Category: CatPivot,
		Apt: "sshuttle", Dnf: "sshuttle"},

	// notify: 대역 외/역연결 데이터 수신(DNS/HTTP/TLS 여러 채널).
	{Name: "notify", Purpose: "대역 외 데이터 수신(DNS/HTTP/TLS 다중 채널)", Kind: KindGitHub, Category: CatOOB,
		Repo: "projectdiscovery/notify", AssetTmpl: "notify_{ver}_linux_{arch}.zip"},
	// interactsh-client: OOB 상호작용 탐지 클라이언트(nuclei의 oob 템플릿과 함께).
	{Name: "interactsh-client", Bin: "interactsh-client", Purpose: "OOB 콜백 클라이언트(nuclei의 oob 템플릿과 연동)", Kind: KindGitHub, Category: CatOOB,
		Repo: "projectdiscovery/interactsh", AssetTmpl: "interactsh-client_{ver}_linux_{arch}.zip"},
	// netexec: SMB/Windows 프로토콜 횡적 이동(CrackMapExec의 현대적 대체).
	// 주의(2026-11 실측): NetExec이 상업화하면서 PyPI의 배포 파일을 모두 내렸다
	// (/simple/netexec 404). pip 레시피는 반드시 실패한다 — 점검은 누락을 사실대로 표시한다.
	// 필요하면 https://github.com/Pennyw0rth/NetExec 소스에서 설치(uv/pipx + git).
	{Name: "netexec", Bin: "netexec", Purpose: "SMB/WinRM 횡적 이동과 자격 증명 스프레이(현대판 CrackMapExec; PyPI에서 패키지가 내려가 소스 설치 필요)", Kind: KindScript, Category: CatCred,
		Script: `set -e
python3 -m pip install --break-system-packages "git+https://github.com/Pennyw0rth/NetExec.git"
`},
	// semgrep: SAST 규칙 스캔(내려받은 소스에 규칙 매칭).
	{Name: "semgrep", Purpose: "소스 정적 규칙 스캔(SAST)", Kind: KindPip, Category: CatCode, Pip: "semgrep"},
	// pwntools: 익스플로잇 스크립트 프레임워크(agent가 exploit을 쓸 때).
	{Name: "pwntools", Bin: "pwn", Purpose: "익스플로잇 스크립트 프레임워크(exploit 작성용)", Kind: KindPip, Category: CatExploit, Pip: "pwntools"},

	// ── 미들웨어 프로토콜 전용(2026-10-22 조사 추가) ──────────────────────────
	//
	// 근거: 최근 30일 NVD의 CVSS≥9.0 고위험 취약점 중 미들웨어 비중이 크다
	// (apache/http_server, apache/cxf, mariadb, rabbitmq_server,
	// moquette(MQTT), gitlab, splunk, f5/big-ip, fortinet/fortimail…).
	// 범용 스캐너(nmap/nuclei)는 이런 프로토콜형 미들웨어를 못 알아보거나 범용 탐지만 한다.
	//
	// 이들은 **프로토콜 클라이언트 라이브러리**이지 「원클릭 공략」 익스플로잇이 아니다: Agent가 미들웨어와
	// 직접 대화하게 한다 — 설정 열거, 큐 읽기, 토픽 구독, 관리 API 호출. 「어떻게 공략할지」는 Agent가
	// 취약점 정보(search_vulns / search_recent_critical)로 정한다.
	//
	// 패키지 이름은 모두 PyPI API로 존재를 확인했다(2026-10-22). 걸리기 쉬운 함정 둘:
	//   - MQTT의 패키지 이름은 **paho-mqtt**(paho 아님 — paho는 PyPI에 없으며,
	//     이름이 비슷한 패키지는 공급망 포이즈닝의 흔한 입구다);
	//   - PostgreSQL 드라이버는 **psycopg2-binary**를 쓴다(psycopg2는 순수 sdist라
	//     원클릭 설치가 소스 컴파일로 퇴화해 많은 장비에서 바로 실패).

	// MQTT: broker 열거, 토픽 구독/발행.
	{Name: "gmqtt", Purpose: "MQTT 프로토콜 클라이언트(broker 열거/구독/발행)", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "gmqtt", Detect: "python:gmqtt"},
	{Name: "paho-mqtt", Purpose: "MQTT 프로토콜 클라이언트(스크립트용, v3.1.1/v5 지원)", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "paho-mqtt", Detect: "python:paho"},
	// 메시지 큐: AMQP / Kafka / 다중 프로토콜.
	{Name: "pika", Purpose: "RabbitMQ AMQP 프로토콜 클라이언트(큐 읽기/투입)", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "pika", Detect: "python:pika"},
	{Name: "amqpstorm", Purpose: "RabbitMQ 관리 API + AMQP 클라이언트", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "amqpstorm", Detect: "python:amqpstorm"},
	{Name: "confluent-kafka", Purpose: "Kafka 프로토콜 클라이언트(topic/컨슈머 그룹 읽기)", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "confluent-kafka", Detect: "python:confluent_kafka"},
	{Name: "kombu", Purpose: "다중 프로토콜 메시지 큐 클라이언트(AMQP/Redis/SQS 등)", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "kombu", Detect: "python:kombu"},
	// DB 프로토콜: 직접 연결 열거와 데이터 읽기.
	{Name: "pymongo", Purpose: "MongoDB 프로토콜 클라이언트(DB 열거/컬렉션 읽기)", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "pymongo", Detect: "python:pymongo"},
	{Name: "pymysql", Purpose: "MySQL 프로토콜 클라이언트(DB 열거/테이블 읽기)", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "pymysql", Detect: "python:pymysql"},
	{Name: "psycopg2-binary", Purpose: "PostgreSQL 프로토콜 클라이언트(DB 열거/테이블 읽기)", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "psycopg2-binary", Detect: "python:psycopg2"},
	{Name: "redis-py", Bin: "redis", Purpose: "Redis 프로토콜 클라이언트(키 열거/설정 읽기)", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "redis", Detect: "python:redis"},
	// SOAP/XML 미들웨어: Apache CXF 같은 SOAP 서비스의 프로토콜 클라이언트.
	{Name: "zeep", Purpose: "SOAP 클라이언트(WSDL 열거/인터페이스 호출, CXF 등에 적용)", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "zeep", Detect: "python:zeep"},
	// 코드 호스팅 플랫폼: GitLab의 REST/GraphQL API.
	{Name: "python-gitlab", Purpose: "GitLab API 클라이언트(프로젝트/사용자/파이프라인 열거)", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "python-gitlab", Detect: "python:gitlab"},
	// 네트워크 장비: 스위치/라우터의 CLI 상호작용과 자동화.
	{Name: "netmiko", Purpose: "네트워크 장비 CLI 대화(다중 벤더 SSH)", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "netmiko", Detect: "python:netmiko"},
	{Name: "napalm", Purpose: "다중 벤더 네트워크 장비 자동화(설정/라우팅 테이블 가져오기)", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "napalm", Detect: "python:napalm"},
	// 로그/SIEM: Splunk의 REST API.
	{Name: "splunk-sdk", Purpose: "Splunk API 클라이언트(검색/열거)", Kind: KindPip, Category: CatMiddleware, PipLibrary: true, Pip: "splunk-sdk", Detect: "python:splunklib"},

	{Name: "msfconsole", Purpose: "Metasploit 프레임워크(exploit/encoder)", Kind: KindScript, Category: CatExploit,
		Script: `set -e
curl -fsSL --retry 3 --connect-timeout 15 --max-time 600 -o /tmp/msfinstall https://raw.githubusercontent.com/rapid7/metasploit-omnibus/master/config/templates/metasploit-framework-wrappers/msfupdate.erb
chmod +x /tmp/msfinstall
/tmp/msfinstall
`},
}

// normalize는 파생 필드를 채우고 경로 탐지를 한다.
func normalize(t Tool) Tool {
	if t.Bin == "" {
		t.Bin = t.Name
	}
	t.ID = t.Bin
	if t.BinInZip == "" {
		t.BinInZip = t.Bin
	}
	t.Installable = t.Kind != KindManual
	return t
}

// humanInstall은 누락 항목의 사람이 읽을 설치 안내를 만든다(레시피가 없으면 시스템 패키지 이름).
func humanInstall(t Tool) string {
	switch t.Kind {
	case KindApt:
		return "apt install " + t.Apt
	case KindGitHub:
		return "GitHub Release: https://github.com/" + t.Repo + "/releases"
	case KindPip:
		return "pip install " + t.Pip
	case KindScript:
		return "원클릭 스크립트 설치(git clone / 다운로드 압축 해제 / gem 등)"
	}
	if t.Install != "" {
		return t.Install
	}
	return ""
}

// Catalog는 목록의 사본(파생 필드 포함, 가용성 미탐지)을 반환한다.
func Catalog() []Tool {
	out := make([]Tool, len(catalog))
	for i, t := range catalog {
		out[i] = normalize(t)
	}
	return out
}

// Lookup은 id로 레시피를 가져온다. ok=false는 화이트리스트에 없다는 뜻 — 특권 도우미의 유일한
// 입력 검사 근거다: 여기서 못 찾는 id는 모두 실행을 거부한다.
func Lookup(id string) (Tool, bool) {
	for _, t := range catalog {
		n := normalize(t)
		if n.ID == id {
			return n, true
		}
	}
	return Tool{}, false
}

// AvailableInPath는 도구의 현재 사용 가능 여부. Detect가 있으면 그것(파일/디렉터리/Python 모듈)으로,
// 아니면 PATH 조회.
//
// Detect는 쉼표로 구분하는 다중 후보 접두 "any:"를 지원하며 하나라도 맞으면 사용 가능(배포판마다 같은
// 도구의 명령 이름이 다를 때: ImageMagick 7은 magick, Debian 6.x는 convert만).
func (t Tool) AvailableInPath() bool {
	if t.Detect != "" {
		if rest, ok := strings.CutPrefix(t.Detect, "any:"); ok {
			for _, cand := range strings.Split(rest, ",") {
				cand = strings.TrimSpace(cand)
				if cand == "" {
					continue
				}
				if detectOne(cand) {
					return true
				}
			}
			return false
		}
		return detectOne(t.Detect)
	}
	_, err := exec.LookPath(t.Bin)
	return err == nil
}

// detectOne은 탐지식 하나(path:/dir:/python:)를 판정한다.
func detectOne(detect string) bool {
	kind, target, ok := strings.Cut(detect, ":")
	if !ok || target == "" {
		return false
	}
	switch kind {
	case "path", "dir":
		_, err := os.Stat(target)
		return err == nil
	case "python":
		return pythonModuleAvailable(target)
	}
	return false
}

// pythonModuleAvailable은 python3 -c import로 순수 라이브러리 가용성을 탐지한다.
// 순수 라이브러리는 PATH 진입점이 없어 exec.LookPath가 영원히 못 찾는다. 하나씩 fork하는 비용은
// 60s 캐시로 분산한다(점검 페이지/프롬프트 주입이 Inventory를 반복 호출).
var (
	pythonProbeMu    sync.Mutex
	pythonProbeCache = map[string]pythonProbeEntry{}
)

type pythonProbeEntry struct {
	ok      bool
	expires time.Time
}

func pythonModuleAvailable(module string) bool {
	pythonProbeMu.Lock()
	defer pythonProbeMu.Unlock()
	if e, ok := pythonProbeCache[module]; ok && time.Now().Before(e.expires) {
		return e.ok
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		return false
	}
	code := "import importlib.util,sys;sys.exit(0 if importlib.util.find_spec(" + strconv.Quote(module) + ") else 1)"
	err = exec.Command(py, "-c", code).Run()
	ok := err == nil
	pythonProbeCache[module] = pythonProbeEntry{ok: ok, expires: time.Now().Add(60 * time.Second)}
	return ok
}

// Inventory는 목록 전체를 탐지한다(순서는 catalog와 같음).
func Inventory() []Tool {
	out := make([]Tool, len(catalog))
	for i, t := range catalog {
		n := normalize(t)
		n.Available = false
		if n.AvailableInPath() {
			n.Available = true
			n.Install = ""
		} else {
			n.Install = humanInstall(n)
		}
		out[i] = n
	}
	return out
}

// Summary는 graph_overview / API에 넣는 압축 형태:
// available은 바로 부를 수 있는 바이너리 이름 목록, missing은 설치 안내 포함,
// hint는 모델에게 한 줄 사용 규약.
//
// available의 각 항목은 이름만이 아니라 **용도**("name: 용도")를 함께 준다.
// 이유는 현실적이다: 목록에 도구가 30개 넘는데 모델이 이름(chisel / dalfox /
// feroxbuster…)만 보면 어떤 상황에 무엇을 부를지 판단할 수 없어 마구 시도하거나 아예 안 쓴다.
// 용도가 있어야 「의도 파견은 가진 것을 기준으로 수단을 고른다」가 실제로 성립한다.
func Summary() map[string]any {
	inv := Inventory()
	avail := make([]string, 0, len(inv))
	missing := make([]string, 0, len(inv))
	for _, t := range inv {
		if t.Available {
			if t.Purpose != "" {
				avail = append(avail, t.Bin+": "+t.Purpose)
			} else {
				avail = append(avail, t.Bin)
			}
		} else {
			// 누락 항목은 이름만 준다 — 설치 안내는 사람용(호스트 환경 페이지)이고, 모델은 설치할 수도
			// 알 필요도 없으며 설치 명령 27개를 주면 라운드마다 컨텍스트만 태운다.
			missing = append(missing, t.Name)
		}
	}
	return map[string]any{
		"available": avail,
		"missing":   missing,
		"hint":      "available은 이 머신 PATH에서 Bash로 바로 호출할 수 있는 도구이며 형식은 「명령 이름: 용도」입니다 — 의도를 배정하고 수단을 고를 때 용도로 고르세요, 이름만 알아보지 말고. missing은 이 머신에 없는 도구이니 존재를 억측하지 마세요. 누락 도구가 필요하면 의도/요약에서 사용자에게 설치 명령을 안내하고, 직접 설치하지 마세요.",
	}
}

// SummaryText는 순수 텍스트 형태(프롬프트 주입용): 사용 가능 도구를 한 줄에 하나, 용도 포함.
//
// 【사용 가능】한 것만 나열한다: 누락 도구는 모델이 부를 수 없고 프롬프트 자리를 차지해서도 안 된다
// (worker 실행 한 번의 system prompt에 「미설치」 수십 개는 순수한 컨텍스트 낭비).
// 용도는 반드시 넣는다 — 이름만 주면 어떤 상황에 무엇을 부를지 판단 못 한다
// (chisel / dalfox / feroxbuster 류가 특히).
//
// 예전에는 이 함수를 정의하고도 호출하는 곳이 없었다: 도구 목록이 planner의 기상 프롬프트에만 들어가
// 실제로 손을 쓰는 worker는 못 봤고, 그래서 새로 설치한 도구 묶음이 한 번도 쓰이지 않았다.
func SummaryText() string {
	var b strings.Builder
	avail := 0
	for _, t := range Inventory() {
		if !t.Available {
			continue
		}
		avail++
		if t.Purpose != "" {
			b.WriteString("✓ " + t.Bin + " —— " + t.Purpose + "\n")
		} else {
			b.WriteString("✓ " + t.Bin + "\n")
		}
	}
	if avail == 0 {
		return ""
	}
	return "사용 가능한 도구 " + strconv.Itoa(avail) + "개(모두 이 머신 PATH에서 Bash로 바로 호출할 수 있는 명령):\n" + b.String() +
		"\n착수하기 전에 이 도구들로 문제를 바로 해결할 수 있는지 먼저 생각하세요 — python3로 처음부터 바퀴를 새로 만들지 말고," +
		"어떤 도구의 이름을 모른다고 무시하지도 마세요. 이 머신에 없는 도구가 정말 필요하면," +
		"의도/요약에 무엇을 설치해야 하는지 명확히 쓰고, 직접 설치하지 마세요."
}

// Arch는 Release 자산에 쓰는 아키텍처 이름으로 정규화한다.
func Arch() string {
	switch runtime.GOARCH {
	case "amd64", "arm64":
		return runtime.GOARCH
	default:
		return runtime.GOARCH
	}
}

// ArchAlt는 다른 아키텍처 표기를 반환한다: amd64→x86_64, arm64→aarch64.
//
// GitHub 프로젝트의 자산 이름은 제각각이다: ProjectDiscovery 계열은 amd64/arm64,
// gitleaks/amass는 x86_64/aarch64, chisel의 일부 자산은 x86/arm.
// 템플릿의 {arch}/{arch2}/{arch3}가 이 세 가지에 대응한다.
func ArchAlt() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	default:
		return runtime.GOARCH
	}
}

// ArchShort는 더 짧은 아키텍처 표기: amd64→x86, arm64→arm.
func ArchShort() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86"
	case "arm64":
		return "arm"
	default:
		return runtime.GOARCH
	}
}

// ArchLong은 trivy의 표기: amd64→64bit, arm64→ARM64, 386→32bit.
func ArchLong() string {
	switch runtime.GOARCH {
	case "amd64":
		return "64bit"
	case "arm64":
		return "ARM64"
	case "386":
		return "32bit"
	default:
		return runtime.GOARCH
	}
}

// ArchX64는 gitleaks의 표기: amd64→x64, arm64→arm64.
//
// 네 번째 표기다 — 실측 gitleaks 자산은 gitleaks_8.30.1_linux_x64.tar.gz와
// ..._linux_arm64.tar.gz, 즉 amd64는 x64, arm64는 arm64.
func ArchX64() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	default:
		return runtime.GOARCH
	}
}
