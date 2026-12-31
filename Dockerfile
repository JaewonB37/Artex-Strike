#
# 실행 이미지: 내장 도구를 모두 설치하고, 이미지 내부에서 빌드한 Linux 단일 바이너리를 포함한다.
# webbuild 단계에서 Next 정적 내보내기를 수행하고, bins 단계에서 go:embed로 프런트엔드를 artex-strike에 내장한다.
# 로컬 빌드는 `docker build -t artex-strike:local .` 또는 `docker compose up -d --build`만으로 충분하며,
# 호스트에 Node/Go를 미리 설치할 필요가 없다.
# kerbrute / waybackurls는 업스트림이 linux/arm64 아티팩트를 배포하지 않으므로 Go로 직접 빌드해 보완한다
# (builder가 대상 플랫폼의 golang 이미지를 사용하므로 아키텍처가 자동으로 맞으며, QEMU에서도 이 두 소형 도구만
# 컴파일하므로 빌드 시간 증가를 통제할 수 있다).
# ── 프런트엔드 빌드: Next 정적 내보내기, 결과물을 server/webui/dist를 통해 바이너리에 내장 ──
FROM node:22-bookworm-slim AS webbuild
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ .
RUN npm run build:static

# ── 주 바이너리 + 특권 도우미: 모두 이미지 내부에서 빌드하여 단일 파일로 산출 ──
FROM golang:1.26-bookworm AS bins
WORKDIR /src
COPY go.mod go.sum ./
# go.mod의 로컬 replace 대상(third_party/norma)이 먼저 있어야 go mod download가 동작한다.
COPY third_party/ third_party/
RUN go mod download
COPY . .
COPY --from=webbuild /src/web/out server/webui/dist
RUN CGO_ENABLED=0 go build -tags embedui -o /bins/artex_strike ./cmd/artex-strike \
    && CGO_ENABLED=0 go build -o /bins/artex-strike-hostd ./cmd/artex-strike-hostd

FROM golang:1.26-bookworm AS gobuild
ENV CGO_ENABLED=0 GOBIN=/go/bin
RUN go install github.com/ropnop/kerbrute@v1.0.3 \
    && go install github.com/tomnomnom/waybackurls@v0.1.0
# 미니프로그램 언패킹 폴백 도구(MIT): 공식 Linux 아티팩트가 없어 빌드 시 크로스 컴파일한다.
RUN git clone --depth 1 --branch v2.4.1 https://github.com/Ackites/KillWxapkg /tmp/killwxapkg \
    && cd /tmp/killwxapkg \
    && go build -trimpath -ldflags="-s -w" -o /go/bin/killwxapkg .

FROM python:3.11-slim-bookworm
ARG TARGETARCH
# 빌드 소스(기본값은 공식; 제한된 네트워크에서는 --build-arg로 재정의):
#   docker build --build-arg DEBIAN_MIRROR=mirror.kakao.com \
#                --build-arg PIP_INDEX_URL=https://mirror.kakao.com/pypi/simple/ .
ARG DEBIAN_MIRROR=deb.debian.org
ARG DEBIAN_SECURITY_MIRROR=deb.debian.org
ARG NODESOURCE_URL=https://deb.nodesource.com/setup_20.x
# 참고: NodeSource는 공식 미러 대체가 없다. 제한된 네트워크에서는 --build-arg NODESOURCE_URL=<신뢰할 수 있는 미러의 setup 스크립트 주소> 사용
ARG PIP_INDEX_URL=https://pypi.org/simple
ENV PIP_INDEX_URL=${PIP_INDEX_URL}
RUN if [ "$DEBIAN_MIRROR" != "deb.debian.org" ]; then \
      sed -i "s|deb.debian.org|$DEBIAN_MIRROR|g; s|security.debian.org|$DEBIAN_SECURITY_MIRROR|g" /etc/apt/sources.list.d/debian.sources 2>/dev/null || \
      sed -i "s|deb.debian.org|$DEBIAN_MIRROR|g; s|security.debian.org|$DEBIAN_SECURITY_MIRROR|g" /etc/apt/sources.list; \
    fi
# 기본 패키지 + 침투 테스트 도구 그룹. 침투 도구 그룹은 패키지별 오류 허용: Debian bookworm 저장소에 없는 패키지(예: nikto,
# Kali 저장소에만 존재)는 건너뛰어 빌드를 중단하지 않으며, 런타임 「호스트 환경」 점검 페이지에 누락으로 그대로 표시된다.
# gobuster/gitleaks 등 더 최신·완전한 버전은 docker/install-tools.sh의 GitHub release를 사용한다.
# Node는 NodeSource에서 20.x를 설치한다: bookworm 기본 apt nodejs는 18이며, Playwright는 >=20을 요구한다.
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
         ca-certificates ripgrep curl wget vim git jq unzip openssl \
         dnsutils iputils-ping netcat-openbsd inetutils-telnet whois nmap \
         imagemagick libreoffice-writer libreoffice-calc libreoffice-impress poppler-utils \
         fonts-nanum \
    && for pkg in masscan sqlmap hydra whatweb nikto ffuf john python3-impacket socat proxychains4; do \
         apt-get install -y --no-install-recommends "$pkg" >/dev/null 2>&1 \
         || echo "[warn] apt 패키지를 사용할 수 없어 건너뛴다: $pkg"; \
       done \
    && curl -fsSL "$NODESOURCE_URL" | bash - \
    && apt-get install -y --no-install-recommends nodejs \
    && rm -rf /var/lib/apt/lists/*
# kerbrute/waybackurls(업스트림에 arm64 아티팩트가 없어 builder에서 직접 빌드)
COPY --from=gobuild /go/bin/kerbrute /usr/local/bin/kerbrute
COPY --from=gobuild /go/bin/waybackurls /usr/local/bin/waybackurls
# 미니프로그램 언패킹 폴백(KillWxapkg, MIT): Linux 버전을 builder에서 직접 빌드한다.
COPY --from=gobuild /go/bin/killwxapkg /usr/local/bin/killwxapkg
COPY --from=gobuild /tmp/killwxapkg/LICENSE /usr/share/licenses/KillWxapkg/LICENSE
# nuclei(취약점 템플릿 스캔 엔진, /app/nuclei-templates 인텔리전스 템플릿 저장소와 연동):
# 공식 release 단일 바이너리를 아키텍처별로 다운로드하며, 템플릿 트리는 artex-strike의 vulnintel 동기화기가 관리한다
# (/app/nuclei-templates에 git clone --depth 1 후 매 주기 git pull로 업데이트).
RUN set -eux; \
    arch="$(dpkg --print-architecture)"; \
    case "$arch" in \
      amd64) nuclei_arch="linux_amd64" ;; \
      arm64) nuclei_arch="linux_arm64" ;; \
      *) echo "unsupported arch: $arch"; exit 1 ;; \
    esac; \
    # 버전 조회 이중 경로: GitHub API는 CI runner 공유 IP에 대해 403 속도 제한이 잦다(실측
    # 2026-11-05 v0.4.54 빌드 실패 원인). 폴백으로 releases/latest의 302 Location을 사용한다
    # (브라우저와 동일한 경로로 API 할당량을 소모하지 않음). api.github.com도 행(hang) 방지를 위해 타임아웃을 설정한다.
    nuclei_ver="$(curl -fsSL --retry 3 --connect-timeout 15 --max-time 60 https://api.github.com/repos/projectdiscovery/nuclei/releases/latest | jq -r .tag_name)" || nuclei_ver=""; \
    [ -n "$nuclei_ver" ] && [ "$nuclei_ver" != "null" ] || \
      nuclei_ver="$(curl -fsSL --retry 3 --connect-timeout 15 --max-time 60 -o /dev/null -w '%{url_effective}' https://github.com/projectdiscovery/nuclei/releases/latest | sed 's|.*/tag/||')"; \
    [ -n "$nuclei_ver" ] || { echo "cannot resolve nuclei version"; exit 1; }; \
    curl -fsSL --retry 3 --connect-timeout 15 --max-time 300 "https://github.com/projectdiscovery/nuclei/releases/download/${nuclei_ver}/nuclei_${nuclei_ver#v}_${nuclei_arch}.zip" -o /tmp/nuclei.zip; \
    unzip -o /tmp/nuclei.zip -d /tmp/nuclei && install -m 0755 /tmp/nuclei/nuclei /usr/local/bin/nuclei \
    && nuclei -version && rm -rf /tmp/nuclei /tmp/nuclei.zip
# Playwright MCP 및 CLI 사전 설치(전역)로 런타임 npx 네트워크 다운로드를 없앤다.
# @playwright/mcp: browser MCP가 `npx @playwright/mcp`로 직접 실행(이미 전역 설치되어 -y/@latest 불필요).
# @playwright/cli: playwright-cli 제공, 설치 후 --help로 실행 가능 여부를 검증한다.
# 이어서 playwright(브라우저 관리)를 설치하고 --with-deps로 chromium과 시스템 의존성을 사전 배치해
# 컨테이너 내 MCP/CLI 최초 실행 시 네트워크 다운로드 없이 바로 동작하게 한다.
RUN npm install -g @playwright/mcp@latest @playwright/cli@latest playwright@latest \
    && playwright-cli --help \
    && playwright install --with-deps chromium \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
# 해당 아키텍처의 주 바이너리(bins 단계에서 이미지 내 빌드, 프런트엔드 내장)
COPY --from=bins /bins/artex_strike /app/artex_strike
# 특권 설치 도우미: 컨테이너 내 root로 unix socket 상주, 「호스트 환경」 페이지에서 런타임 도구 설치/재설치 지원.
# 빌드 시에도 이를 사용해 catalog 누락 항목을 한 번에 설치할 수 있다(즉시 사용 가능, 아래 install-all 참조).
COPY --from=bins /bins/artex-strike-hostd /app/artex-strike-hostd
# 데몬 시작 스크립트: 프로세스 종료 시 종료 코드에 따라 재기동 여부를 결정하며, UI 원클릭 업데이트 교체를 담당한다.
# 동시에 SIGTERM을 artex-strike으로 전달한다 — docker stop은 PID 1에만 시그널을 보내므로
# 전달하지 않으면 artex-strike이 시그널을 받지 못해 정상 종료하지 못하고 10초 후 SIGKILL로 강제 종료된다.
COPY start.sh /app/start.sh
RUN chmod +x /app/artex_strike /app/artex-strike-hostd /app/start.sh
COPY skills/ /app/skills/
# 공문서 글꼴: docx→PDF 렌더링에 필요(install.sh 바이너리 형태는 raw에서 다운로드하며, 이미지는 저장소 파일을 직접 COPY)
COPY report/fonts/ /usr/share/fonts/gongwen/
RUN fc-cache -f /usr/share/fonts/gongwen >/dev/null 2>&1 || true
# 내장 침투 테스트 도구 및 사전 파일(install.sh --with-tools와 동일; 상세는 docker/install-tools.sh 참조):
# projectdiscovery 전체 도구 / gobuster / gitleaks / chisel / amass / dalfox /
# feroxbuster + pip 그룹(wafw00f/netexec/semgrep/pwntools) + SecLists → /opt/SecLists
COPY docker/install-tools.sh /tmp/install-tools.sh
# 플랫폼 내장 MCP 서버(Shodan 자산 매핑 등); 상대 경로는 start.sh의 cwd(/app) 기준으로 해석
COPY mcp-servers/ /app/mcp-servers/
# uv: MCP 프리셋 「Shodan 자산 매핑」에서 Python stdio server를 기동할 때 사용
# cryptography: 미니프로그램 wxapkg의 V1MMWX 복호화(wxapkg_safe.py가 우선 사용하며 없으면 openssl로 폴백)
RUN python3 -m pip install --no-cache-dir --quiet uv cryptography && uv --version
RUN bash /tmp/install-tools.sh && rm -f /tmp/install-tools.sh
# 참고: catalog 전체 90개 항목 보완은 **빌드 시점에 수행하지 않는다**(이미지가 1~2GB 더 커지고 빌드 시간이 두 배가 됨).
# 대신 컨테이너 최초 기동 시 백그라운드 사전 설치로 처리한다(docker/docker-entrypoint.sh 참조): 주 서비스가 차단되지 않으며,
# 설치 로그는 data/tools-preinstall.log에 기록되고 「호스트 환경」 페이지에 진행률이 실시간 표시된다.
# 이미 설치된 항목은 건너뛴다(멱등). 백그라운드 사전 설치를 끄려면 environment에 ARTEX_PREINSTALL_TOOLS=0을 설정한다.
# entrypoint: 먼저 백그라운드로 hostd를 기동(root 상주, 「호스트 환경」 페이지 원클릭 도구 설치)한 뒤 start.sh를 exec한다
COPY docker/docker-entrypoint.sh /app/docker-entrypoint.sh
RUN chmod +x /app/docker-entrypoint.sh
# data/(SQLite + jwt.key) 영속화 지점
VOLUME ["/app/data"]
# ── 비 root 실행 지원(issue #118 허니팟 대응 강화)────────────────────────────
# 기본 이미지는 여전히 root로 실행된다(침투 도구가 RAW socket / 저포트 바인딩 등의 권한을 필요로 함).
# 강화 배포에서는 docker-compose.hardened.yml의 `user: "10001:10001"`로 이 사용자로 전환해
# 실행한다 — 허니팟 대응의 핵심: 대상이 agent 컨테이너 코드 실행 권한을 얻더라도 root 권한을 얻지 못하며,
# 권한 상승/드라이버 설치/시스템 파일 변경이 모두 차단된다. 사용자를 미리 생성하고 데이터 디렉터리 권한을 부여해
# 비 root 상태에서도 주 프로그램이 /app/data를 읽고 쓸 수 있다(호스트 측 bind mount된 data/ 디렉터리는 직접
# chown 10001:10001을 적용해야 함, docs/honeypot-counterattack-defense.md 참조).
RUN groupadd -g 10001 artex-strike \
    && useradd -u 10001 -g artex-strike -d /app -s /bin/bash artex-strike \
    && mkdir -p /app/data \
    && chown -R artex-strike:artex-strike /app/data /app/skills \
    && chmod 0755 /app
# EXPOSE는 이미지 메타데이터일 뿐 바인딩을 제어하지 않는다. 실제 접근 가능 여부는 compose의 호스트 측 포트 게시가 결정한다.
# CMD는 컨테이너 내부 0.0.0.0(:8787)을 유지해야 한다 — 127.0.0.1로 바꾸면 published port에
# 접근할 수 없게 된다. 호스트의 「로컬 전용」은 docker-compose.yml의 호스트 바인딩 주소가 담당한다.
EXPOSE 8787 8788
ENTRYPOINT ["/app/docker-entrypoint.sh"]
CMD ["-addr", ":8787", "-proxy", ":8788"]
