#!/usr/bin/env bash
# ARTEX 설치 / 배포 스크립트 (단일 진입점)
#
# 실행 후 배포 방식을 선택하여 해당 절차를 진행하며, --mode로 직접 지정할 수도 있습니다.
#
#   sudo ./install.sh                     대화형 선택 (바이너리 / Docker)
#   sudo ./install.sh --mode=binary       바이너리: 단일 파일 + systemd + 시스템 PostgreSQL
#                                         (macOS에서는 launchd + Homebrew PostgreSQL 자동 사용,
#                                          sudo 불필요: brew와 사용자 수준 launchd는 현재 사용자 권한으로 동작)
#   sudo ./install.sh --mode=docker       Docker Compose: 컨테이너 + 컨테이너 내 PostgreSQL
#   sudo ./install.sh --mode=binary --with-tools
#
#   curl -fsSL .../install.sh | sudo bash    # 한 줄 명령, 대화형 (모드/프록시 모두 /dev/tty에서 선택 가능)
#
# 멱등성: 반복 실행 시 프로그램을 업그레이드하며 데이터(config.json / jwt.key / data / 데이터베이스 / .env)를 보존합니다.
#
# 제거: 바이너리 systemctl disable --now artex-strike artex-strike-hostd && rm -rf /opt/artex_strike \
#       /etc/systemd/system/artex_strike.service /etc/systemd/system/artex-strike-hostd.service \
#       /usr/local/bin/artex-strike-hostd && systemctl daemon-reload
#       (엔지니어링 리뷰 PJ-008: 기존 안내에서 artex-strike-hostd 서비스 유닛과 바이너리가 누락되어 제거 시 잔여 파일 발생)
#       Docker   cd /opt/artex_strike && docker compose down -v && rm -rf /opt/artex_strike
#       ⚠️ Docker의 down -v는 데이터베이스 볼륨까지 함께 삭제합니다(모든 작업/발견 항목 복구 불가) — 먼저 백업하세요.
set -euo pipefail

# git 살균(허니팟 대응, issue #118): 본 스크립트가 clone하는 대상은 모두 고정된 공식 저장소(SecLists 등)이며,
# 공급망 오염을 방지하기 위해 저장소 config의 외부 프로그램 실행면(filter/ext/fsmonitor/hooks)을 차단합니다.
# 사용자의 전역 config(프록시 설정 등이 있을 수 있음)는 유지하므로 GIT_CONFIG_GLOBAL은 설정하지 않습니다.
export GIT_CONFIG_NOSYSTEM=1 GIT_PROTOCOL_FROM_USER=0 GIT_TERMINAL_PROMPT=0

REPO="JaewonB37/Artex-Strike"
INSTALL_DIR="/opt/artex_strike"
SERVICE="artex-strike"
RUN_USER="artex-strike"
VERSION="latest"
MODE="${MODE:-}"
WITH_TOOLS=0
# 리슨 주소. 기본값은 로컬 전용(콘솔에서 명령 실행이 가능하므로 외부 노출은 명시적으로 선택해야 함).
# 환경 변수 LISTEN_ADDR와 --listen 모두 명시적 지정으로 간주하며, 정규화는 normalize_listen에서 수행합니다.
LISTEN_EXPLICIT=0
if [ -n "${LISTEN_ADDR:-}" ]; then LISTEN_EXPLICIT=1; fi
LISTEN_ADDR="${LISTEN_ADDR:-127.0.0.1:8787}"
PROXY_ADDR="${PROXY_ADDR:-127.0.0.1:8788}"
PG_SUPER="${PG_SUPER:-postgres}"
# 설치 중 아웃바운드 프록시(apt / curl / go 다운로드에 사용). 비우면 직접 연결.
# 패키지/파일 설치에만 적용되며, 런타임 Agent의 대상 프록시 및 LLM 프록시와는 무관합니다.
INSTALL_PROXY="${INSTALL_PROXY:-${HTTPS_PROXY:-}}"
# GitHub 가속 미러 접두사 후보(쉼표/세미콜론 구분, 예: https://mirror.example.com).
# 비우면 내장 후보와 공식 소스만 시도합니다. 미러는 대용량 zip 다운로드 가속에만 사용되며,
# SHA256SUMS는 항상 공식 소스에서 받습니다(미러 파일은 공식 체크섬을 통과해야만 저장되므로 공급망 신뢰 앵커가 약화되지 않음).
MIRROR="${ARTEX_MIRROR:-}"
# macOS 기본 bash 3.2(${var,,} 소문자 변환 미지원) 호환을 위해 tr 사용
IMAGE="ghcr.io/$(printf '%s' "$REPO" | tr '[:upper:]' '[:lower:]')"
# 도구 체인 설치 그룹 스위치(choose_tool_groups에서 대화형 변경; ASSUME_YES/기본값=전체 설치)
TOOLS_BASE=1; TOOLS_PENTEST=1; TOOLS_DOCS=1; TOOLS_GITHUB=1; TOOLS_CATALOG=1
TOOLS_CHOSEN=0
ASSUME_YES=0
UI_LANG=""   # 비어 있음=$LANG에서 자동 감지; ask=대화형 선택; zh-CN/en/ru/ja/ko=명시적 지정
# 권한 보조 데몬 artex-strike-hostd 설치 여부(웹「시스템 → 호스트 환경」페이지의 원클릭 설치 제공).
# 기본값은 설치; 웹에서 패키지 설치 기능을 끄려면 --no-installer 사용.
WITH_INSTALLER=1

# 파이프 실행(curl ... | sudo bash) 시 stdin은 스크립트 자체이므로 사용자 입력을 읽을 수 없습니다.
# /dev/tty를 읽을 수 있으면 여전히 대화형 질문을 할 수 있습니다.
CAN_PROMPT=0
if [ -r /dev/tty ]; then CAN_PROMPT=1; fi

info(){ printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok(){   printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn(){ printf '\033[33m[!]\033[0m %s\n' "$*"; }
die(){  printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }

usage(){
  cat <<EOF
ARTEX 설치 스크립트

사용법: $0 [옵션]

권장 OS: Debian 12 / Ubuntu 22.04+ LTS (안정적); Kali는 기본 도구 구성에 적합 (롤링 업데이트 리스크 존재)
         최소 2C4G/20G, 권장 4C8G/60G (도구, 사전 및 브라우저 포함)

배포 방식:
  --mode=binary|docker   바이너리(기본, 권장) 또는 Docker. 미지정 시 대화형 선택
                         (curl ... | bash 파이프 실행 시에도 /dev/tty로 대화형 선택 가능)
  --with-tools           주요 침투 도구 함께 설치 (Docker 방식은 이미지에 도구가 고정됨, 안내 참고)

공통:
  --version=VER          버전, 기본값 latest (예: v0.3.20)
  --dir=PATH             설치 디렉터리 (기본값 /opt/artex_strike)
  --listen=ADDR          리슨 주소 (기본값 127.0.0.1:8787, 로컬 전용; 0.0.0.0:8787은 모든 인터페이스 개방;
                         Docker 방식은 호스트 게시 주소; 포트만 입력 시 127.0.0.1:포트와 동일)
  --proxy=ADDR           트래픽 기록 프록시 주소 (기본값 127.0.0.1:8788)
  --install-proxy=URL    설치 중 아웃바운드 프록시, 예: http://10.0.0.14:7897 (기본값 \$HTTPS_PROXY)
  -y, --yes              비대화형, 모든 항목에 기본값 사용
  -h, --help             도움말 표시

바이너리 방식 전용:
  --user=NAME            실행 사용자 (기본값 artex-strike)
  --pg-super=NAME        PostgreSQL 슈퍼유저 (기본값 postgres)
  --no-installer         권한 보조 데몬 artex-strike-hostd 미설치 (웹 원클릭 설치 비활성화)

리소스 가드레일 (환경 변수, 바이너리/systemd 전용; 앱 내 자동 스케줄링은 설정 페이지에서 별도 제어):
  ARTEX_RESOURCE_LIMITS=0   install.sh가 기록하는 systemd 리소스 제한 비활성화
  ARTEX_MEM_HIGH=16G        메모리 소프트 제한 (기본값 물리 메모리의 65%)
  ARTEX_MEM_MAX=24G         메모리 하드 제한 (기본값 물리 메모리의 80%; 초과 시 OOM이 본 서비스만 종료)
  ARTEX_CPU_QUOTA=6         6코어 → 600% (600% 직접 입력도 가능); 기본값 CPU 코어 수 ×80%
  ARTEX_TASKS_MAX=4096      프로세스/스레드 상한; 0/off = 제한 없음 (기본값 4096)
  예: sudo ARTEX_MEM_MAX=24G ARTEX_CPU_QUOTA=600% ./install.sh --mode=binary

Docker 방식 전용:
  --image=REF            이미지 이름 (기본값 $IMAGE)

예시:
  sudo ./install.sh --mode=binary --with-tools
  sudo ./install.sh --mode=docker --version=v0.3.20
  sudo ./install.sh --mode=binary --install-proxy=http://10.0.0.14:7897 --with-tools
EOF
}

# ── 인자 파싱 ─────────────────────────────────────
for arg in "$@"; do
  case "$arg" in
    --mode=*)          MODE="${arg#--mode=}" ;;
    --lang=*)          UI_LANG="${arg#--lang=}"; LANG_EXPLICIT=1 ;;
    --lang)            UI_LANG="ask" ;;
    --with-tools)      WITH_TOOLS=1 ;;
    --version=*)       VERSION="${arg#--version=}" ;;
    --dir=*)           INSTALL_DIR="${arg#--dir=}"; DIR_EXPLICIT=1 ;;
    --listen=*)        LISTEN_ADDR="${arg#--listen=}"; LISTEN_EXPLICIT=1 ;;
    --proxy=*)         PROXY_ADDR="${arg#--proxy=}" ;;
    --install-proxy=*) INSTALL_PROXY="${arg#--install-proxy=}" ;;
    --user=*)          RUN_USER="${arg#--user=}" ;;
    --pg-super=*)      PG_SUPER="${arg#--pg-super=}" ;;
    --image=*)         IMAGE="${arg#--image=}" ;;
    --no-installer)    WITH_INSTALLER=0 ;;
    -y|--yes)          ASSUME_YES=1 ;;
    -h|--help)         usage; exit 0 ;;
    *) die "알 수 없는 인자: $arg (--help로 도움말 확인)" ;;
  esac
done

# ── 사전 점검 ─────────────────────────────────────
DIR_EXPLICIT="${DIR_EXPLICIT:-0}"
LANG_EXPLICIT="${LANG_EXPLICIT:-0}"
IS_MAC=0
case "$(uname -s)" in
  Linux)  : ;;
  Darwin) IS_MAC=1 ;;
  *) die "Linux / macOS만 지원합니다" ;;
esac

ARCH="$(uname -m)"
if [ "$IS_MAC" = "1" ]; then
  # macOS: brew와 사용자 수준 launchd 모두 현재 사용자 체계이므로 sudo가 전혀 필요 없습니다.
  # 명시적으로 sudo를 쓰면 root의 brew/HOME이 사용자와 불일치하여 서비스가 root의
  # LaunchAgents에 생성되어 실행되지 않습니다. 기본 디렉터리도 $HOME/artex_strike을 사용합니다(/opt는 권한 필요).
  [ "$(id -u)" = "0" ] && die "macOS에서는 이 스크립트를 직접 실행하세요 (sudo를 붙이지 마세요)"
  case "$ARCH" in
    arm64)  PKG_ARCH="darwin-arm64" ;;
    x86_64) PKG_ARCH="darwin-amd64" ;;
    *) die "지원하지 않는 Mac 아키텍처: $ARCH (arm64/x86_64 지원)" ;;
  esac
  # macOS에서 /opt는 권한이 필요하므로 기본값은 홈 디렉터리이며, --dir 지정 시 우선 적용
  if [ "$DIR_EXPLICIT" != "1" ]; then
    INSTALL_DIR="$HOME/artex_strike"
  fi
else
  [ "$(id -u)" = "0" ] || die "root/sudo 권한으로 실행하세요"
  case "$ARCH" in
    x86_64)  PKG_ARCH="linux-amd64" ;;
    aarch64) PKG_ARCH="linux-arm64" ;;
    *) die "지원하지 않는 아키텍처: $ARCH (x86_64/aarch64 지원)" ;;
  esac
fi

# curl은 두 배포 방식의 공통 의존성
if ! command -v curl >/dev/null 2>&1; then
  command -v apt-get >/dev/null 2>&1 && { apt-get update -qq || true; apt-get install -y curl >/dev/null || true; }
  command -v dnf >/dev/null 2>&1 && dnf install -y curl >/dev/null || true
fi
command -v curl >/dev/null 2>&1 || die "curl 설치에 실패했습니다. 수동으로 설치해 주세요"

# CA 인증서는 이후 모든 HTTPS 요청의 전제 조건입니다. 최소 구성 시스템(--no-install-recommends로
# curl을 설치해 ca-certificates가 빠진 경우 등)에서는 curl: (77) "error setting certificate file"가
# 발생하며 모든 HTTPS 요청이 실패합니다.
# 주요 배포판의 CA 번들 경로를 확인해 없으면 설치하며, macOS는 /etc/ssl/cert.pem이 기본 내장되어 Linux에서만 수행합니다.
if [ "$IS_MAC" != "1" ] && \
   [ ! -e /etc/ssl/certs/ca-certificates.crt ] && [ ! -e /etc/pki/tls/certs/ca-bundle.crt ]; then
  info "CA 인증서 패키지가 감지되지 않았습니다. ca-certificates 설치를 시도합니다..."
  if command -v apt-get >/dev/null 2>&1; then
    apt-get update -qq >/dev/null 2>&1 || true
    apt-get install -y ca-certificates >/dev/null 2>&1 || true
  elif command -v dnf >/dev/null 2>&1; then
    dnf install -y ca-certificates >/dev/null 2>&1 || true
  fi
  [ -e /etc/ssl/certs/ca-certificates.crt ] || [ -e /etc/pki/tls/certs/ca-bundle.crt ] \
    || die "CA 인증서 패키지가 없으며 자동 설치에 실패했습니다. ca-certificates를 수동 설치한 후 다시 시도하세요"
  ok "CA 인증서 패키지 준비 완료"
fi

# ── 리소스 사전 점검 (경고만 표시, 중단하지 않음) ────────────────────
mem_kb="$(awk '/MemTotal/{print $2}' /proc/meminfo 2>/dev/null || echo 0)"
if [ "${mem_kb:-0}" -gt 0 ] && [ "$mem_kb" -lt 3800000 ]; then
  warn "메모리 < 4G: 다중 worker 동시 실행 + 압축기 사용 시 부족할 수 있습니다 (4C8G 이상 권장)"
fi
disk_avail="$(df -Pk / 2>/dev/null | awk 'NR==2{print $4}')"
if [ -n "${disk_avail:-}" ] && [ "$disk_avail" -lt 10485760 ]; then
  warn "루트 파티션 여유 공간 < 10G: 도구/SecLists(약 2.5G)/nuclei 템플릿/chromium 설치에 부족할 수 있습니다 (40G 이상 권장)"
fi
if command -v python3 >/dev/null 2>&1; then
  pyver="$(python3 -c 'import sys;print("%d.%d"%sys.version_info[:2])' 2>/dev/null || echo "0.0")"
  case "$pyver" in
    3.10|3.11|3.12|3.13|3.14) ;;
    *) warn "python3 버전 ${pyver}: 내장 Shodan MCP는 3.10 이상이 필요합니다 (메인 서비스에는 영향 없음)" ;;
  esac
else
  warn "python3가 감지되지 않았습니다: 내장 Shodan MCP는 Python 3.10 이상이 필요합니다 (메인 서비스에는 영향 없음)"
fi

# ── 아웃바운드 프록시: 대화형 설정 + 자동 검증 ────────────────
#
# 대화형으로 구성한 이유: 설치 중 가장 흔한 막힘은 GitHub / apt 저장소 연결 실패입니다.
# 사용자가 표준 형식의 프록시(http / https / socks5 / socks5h)를 입력하면
# 스크립트가 직접 연결을 검증한 뒤 진행하므로, 나중에 로그에서 "curl: (7) Failed to connect"를
# 찾는 것보다 훨씬 빠릅니다.
#
# 프록시를 설정하면 모든 외부 다운로드 경로(apt / curl / npm / git / pip / go install)가 이를 통해 나갑니다.
# 검증 실패 시 재입력하거나 건너뛸 수 있습니다(건너뛰기=직접 연결).
normalize_proxy(){
  local p="$1"
  p="$(printf '%s' "$p" | tr -d ' \t"'"'"'' | sed 's|/*$||')"
  [ -z "$p" ] && return 0
  # 스킴 없는 host:port → 기본값 http로 처리(대부분의 로컬 프록시는 http 혼합 포트)
  case "$p" in
    *://*) : ;;
    *) p="http://$p" ;;
  esac
  printf '%s' "$p"
}

# proxy_scheme_ok 프로토콜 검증: http/https/socks5/socks5h만 유효합니다.
proxy_scheme_ok(){
  case "$1" in
    http://*|https://*|socks5://*|socks5h://*) return 0 ;;
    *) return 1 ;;
  esac
}

# proxy_has_hostport host:port 형식 검증.
proxy_has_hostport(){
  local rest="${1#*://}"
  rest="${rest%%/*}"
  case "$rest" in
    *@*) rest="${rest#*@}" ;;
  esac
  case "$rest" in
    *:*) [ -n "${rest%%:*}" ] && [ -n "${rest##*:}" ] ;;
    *) return 1 ;;
  esac
}

# proxy_curl_args 프로토콜에 따라 curl 프록시 인자를 구성합니다.
# curl의 -x는 socks5:// URL 형식을 인식하지 못하므로("unsupported protocol scheme"),
# --socks5-hostname host:port 형식을 사용해야 합니다.
#
# --socks5-hostname vs --socks5: 전자는 도메인 해석도 프록시에 위임(= socks5h)하고,
# 후자는 로컬 DNS로 해석합니다. 로컬 DNS가 해외 도메인을 해석하지 못하는 환경을 고려해 전자를 사용합니다.
proxy_curl_args(){
  local p="$1"
  case "$p" in
    socks5://*|socks5h://*)
      local _p="${p#*://}" _auth=""
      case "$_p" in
        *@*) _auth="${_p%%@*}"; _p="${_p#*@}" ;;
      esac
      _p="${_p%%/*}"
      printf '%s\n' --socks5-hostname "$_p"
      [ -n "$_auth" ] && printf '%s\n' --socks5-basic -U "$_auth"
      ;;
    *)
      printf '%s\n' -x "$p"
      ;;
  esac
}

# verify_proxy 프록시로 실제 요청을 보내 정상 동작 여부를 검증합니다.
# 설치 과정에서 접근해야 하는 GitHub API를 대상으로 검증합니다.
verify_proxy(){
  local p="$1"
  local -a pargs=()
  while IFS= read -r line; do pargs+=("$line"); done < <(proxy_curl_args "$p")
  local code
  code="$(curl -fsSL "${pargs[@]}" -o /dev/null -w '%{http_code}' \
        --connect-timeout 8 --max-time 20 \
        https://api.github.com/repos/projectdiscovery/nuclei/releases/latest 2>/dev/null)" || code="000"
  case "$code" in
    200|301|302|403) return 0 ;;   # 403 = GitHub 요청 제한이지만 네트워크 경로는 정상
    *) return 1 ;;
  esac
}

# configure_proxy 대화형 질문 + 정규화.
# 여기서는 입력과 형식 검증만 수행하며, 실제 연결 검증은 CURL 구성 이후에 진행합니다.
#
# --install-proxy를 명시한 경우에도 동일한 검증을 거칩니다.
configure_proxy(){
  if [ -n "$INSTALL_PROXY" ]; then
    INSTALL_PROXY="$(normalize_proxy "$INSTALL_PROXY")"
    if ! proxy_scheme_ok "$INSTALL_PROXY"; then
      die "지원하지 않는 프록시 프로토콜: $INSTALL_PROXY (http/https/socks5/socks5h 지원)"
    fi
    if ! proxy_has_hostport "$INSTALL_PROXY"; then
      die "프록시에 host:port가 누락되었습니다: $INSTALL_PROXY"
    fi
    return 0
  fi

  # 비대화형 환경에서는 묻지 않고 직접 연결합니다.
  [ "$ASSUME_YES" = "1" ] && return 0
  [ "$CAN_PROMPT" = "0" ] && return 0

  t proxy.title
  t proxy.explain
  t proxy.format
  t proxy.auth
  printf '%s' "$(t proxy.prompt)"
  local ans=""
  read -r ans </dev/tty || ans=""
  ans="$(printf '%s' "$ans" | tr -d ' \t"'"'"'')"
  [ -z "$ans" ] && { info "$(t proxy.direct)"; return 0; }

  ans="$(normalize_proxy "$ans")"
  if ! proxy_scheme_ok "$ans"; then
    warn "$(printf "$(t proxy.bad)" "$ans")"
    return 0
  fi
  if ! proxy_has_hostport "$ans"; then
    warn "host:port가 누락되었습니다: $ans"
    return 0
  fi
  INSTALL_PROXY="$ans"
  return 0
}



# ── 설치 사전 점검 (환경을 먼저 확인해 문제를 조기에 노출) ────────────
# 모드 선택 전에 OS/메모리/디스크/systemd/네트워크 연결성/포트 점유를 확인합니다.
# 대부분은 보고와 권장 사항 안내이며, 바이너리 모드에서 systemd가 없을 때만 즉시 중단합니다.

# ── 인터페이스 언어 / Interface language ──
# 한국어 포크 기본값은 ko입니다. 다른 언어가 필요하면 --lang=<en|ru|ja|zh-CN>로 지정합니다.
if [ -z "$UI_LANG" ]; then
  UI_LANG="ko"
fi
# ==================================================
# 설치 스크립트 5개 국어 메시지 레이어: 언어 선택 후 해당 언어로 메뉴/주요 단계 출력
# t <key> — UI_LANG에 따라 출력. bash 3.2 호환(순수 case 문).
# ==================================================
t(){
  local key="$1"; shift
  case "${UI_LANG}:${key}" in
    zh-CN:lang.prompt) printf '选择 [1-5, 默认=1]: ' ;;
    en:lang.prompt) printf 'Choose [1-5, default=1]: ' ;;
    ru:lang.prompt) printf 'Выберите [1-5, по умолчанию 1]: ' ;;
    ja:lang.prompt) printf '選択 [1-5, 既定=1]: ' ;;
    ko:lang.prompt) printf '선택 [1-5, 기본값=1]: ' ;;
    ask:lang.prompt) printf '선택 / Choose [1-5, default=1]: ' ;;
    zh-CN:mode.title) printf '\n请选择部署形态：\n' ;;
    en:mode.title) printf '\nChoose deployment mode:\n' ;;
    ru:mode.title) printf '\nВыберите способ развертывания:\n' ;;
    ja:mode.title) printf '\nデプロイ方式を選択：\n' ;;
    ko:mode.title) printf '\n배포 방식 선택:\n' ;;
    zh-CN:mode.opt1) printf '  1) 二进制部署（推荐）  单文件 + systemd + 系统 PostgreSQL，运行时零依赖\n' ;;
    en:mode.opt1) printf '  1) Binary (recommended)  single file + systemd + system PostgreSQL, zero runtime deps\n' ;;
    ru:mode.opt1) printf '  1) Бинарная установка (рекомендуется)  один файл + systemd + системный PostgreSQL\n' ;;
    ja:mode.opt1) printf '  1) バイナリ（推奨）  単一ファイル + systemd + システム PostgreSQL\n' ;;
    ko:mode.opt1) printf '  1) 바이너리(권장)  단일 파일 + systemd + 시스템 PostgreSQL\n' ;;
    zh-CN:mode.opt2) printf '  2) Docker 部署         容器编排，工具随镜像固定\n' ;;
    en:mode.opt2) printf '  2) Docker                containerized, toolchain fixed in image\n' ;;
    ru:mode.opt2) printf '  2) Docker  контейнеры, инструменты зафиксированы в образе\n' ;;
    ja:mode.opt2) printf '  2) Docker  コンテナ構成、ツールはイメージ内\n' ;;
    ko:mode.opt2) printf '  2) Docker  컨테이너 구성, 도구는 이미지에 포함\n' ;;
    zh-CN:mode.prompt) printf '选择 [1]: ' ;;
    en:mode.prompt) printf 'Choose [1]: ' ;;
    ru:mode.prompt) printf 'Выберите [1]: ' ;;
    ja:mode.prompt) printf '選択 [1]: ' ;;
    ko:mode.prompt) printf '선택 [1]: ' ;;
    zh-CN:noninteractive) printf '非交互模式，默认使用二进制部署（--mode 可显式指定）\n' ;;
    en:noninteractive) printf 'Non-interactive mode: binary deployment by default (--mode to override)\n' ;;
    ru:noninteractive) printf 'Неинтерактивный режим: бинарная установка по умолчанию (--mode чтобы изменить)\n' ;;
    ja:noninteractive) printf '非対話モード：バイナリ配備が既定（--mode で変更可）\n' ;;
    ko:noninteractive) printf '비대화형 모드: 바이너리 배포 기본(--mode로 변경 가능)\n' ;;
    zh-CN:proxy.title) printf '\n是否配置出网代理？\n' ;;
    en:proxy.title) printf '\nConfigure an outbound proxy?\n' ;;
    ru:proxy.title) printf '\nНастроить исходящий прокси?\n' ;;
    ja:proxy.title) printf '\nアウトバウンドプロキシを設定しますか？\n' ;;
    ko:proxy.title) printf '\n아웃바운드 프록시를 설정하시겠습니까?\n' ;;
    zh-CN:proxy.explain) printf '  装机要访问 apt 源 / GitHub / npm / pypi；直连不通时在这里填一个代理最省事。\n' ;;
    en:proxy.explain) printf '  The installer reaches apt repos / GitHub / npm / pypi; a proxy here saves time when direct access is blocked.\n' ;;
    ru:proxy.explain) printf '  Установщику нужны apt-репозитории / GitHub / npm / pypi; прокси экономит время при заблокированном прямом доступе.\n' ;;
    ja:proxy.explain) printf '  インストールには apt リポジトリ / GitHub / npm / pypi へのアクセスが必要です。直接接続できない場合はプロキシを入力。\n' ;;
    ko:proxy.explain) printf '  설치 중 apt 저장소 / GitHub / npm / pypi 접근이 필요합니다. 직접 연결이 막힌 경우 프록시를 입력하세요.\n' ;;
    zh-CN:proxy.format) printf '  支持格式：http://host:port 、https://host:port 、socks5://host:port 、socks5h://host:port\n' ;;
    en:proxy.format) printf '  Formats: http://host:port , https://host:port , socks5://host:port , socks5h://host:port\n' ;;
    ru:proxy.format) printf '  Форматы: http://host:port , https://host:port , socks5://host:port , socks5h://host:port\n' ;;
    ja:proxy.format) printf '  書式：http://host:port 、https://host:port 、socks5://host:port 、socks5h://host:port\n' ;;
    ko:proxy.format) printf '  형식: http://host:port , https://host:port , socks5://host:port , socks5h://host:port\n' ;;
    zh-CN:proxy.auth) printf '  带认证：http://user:pass@host:port ；留空 = 直连\n' ;;
    en:proxy.auth) printf '  With auth: http://user:pass@host:port ; empty = direct\n' ;;
    ru:proxy.auth) printf '  С авторизацией: http://user:pass@host:port ; пусто = напрямую\n' ;;
    ja:proxy.auth) printf '  認証付き：http://user:pass@host:port ；空 = 直接接続\n' ;;
    ko:proxy.auth) printf '  인증 포함: http://user:pass@host:port ; 비우면 직접 연결\n' ;;
    zh-CN:proxy.prompt) printf '代理地址（留空直连）: ' ;;
    en:proxy.prompt) printf 'Proxy address (empty = direct): ' ;;
    ru:proxy.prompt) printf 'Адрес прокси (пусто = напрямую): ' ;;
    ja:proxy.prompt) printf 'プロキシアドレス（空 = 直接接続）: ' ;;
    ko:proxy.prompt) printf '프록시 주소(비우면 직접 연결): ' ;;
    zh-CN:proxy.direct) printf '使用直连\n' ;;
    en:proxy.direct) printf 'Using direct connection\n' ;;
    ru:proxy.direct) printf 'Используется прямое соединение\n' ;;
    ja:proxy.direct) printf '直接接続を使用\n' ;;
    ko:proxy.direct) printf '직접 연결 사용\n' ;;
    zh-CN:proxy.bad) printf '协议不支持: %s\n' ;;
    en:proxy.bad) printf 'Unsupported scheme: %s\n' ;;
    ru:proxy.bad) printf 'Схема не поддерживается: %s\n' ;;
    ja:proxy.bad) printf '未対応のスキーム: %s\n' ;;
    ko:proxy.bad) printf '지원하지 않는 스킴: %s\n' ;;
    zh-CN:proxy.retry) printf '验证失败，仍使用该代理继续？(y/N) ' ;;
    en:proxy.retry) printf 'Verification failed; keep this proxy and continue? (y/N) ' ;;
    ru:proxy.retry) printf 'Проверка не удалась; всё равно использовать этот прокси? (y/N) ' ;;
    ja:proxy.retry) printf '検証失敗。このプロキシのまま続行しますか？(y/N) ' ;;
    ko:proxy.retry) printf '검증 실패. 이 프록시를 그대로 사용할까요? (y/N) ' ;;
    zh-CN:tools.title) printf '渗透工具链安装方式：\n' ;;
    en:tools.title) printf 'Penetration toolchain installation:\n' ;;
    ru:tools.title) printf 'Установка набора пентест-инструментов:\n' ;;
    ja:tools.title) printf 'ペネトレ工具チェーンの導入：\n' ;;
    ko:tools.title) printf '침투 도구 체인 설치 방식:\n' ;;
    zh-CN:tools.opt1) printf '  1) 全量安装（基础 + 渗透工具 + 文档渲染 + GitHub 系 + catalog 预装）\n' ;;
    en:tools.opt1) printf '  1) Full install (base + pentest tools + document rendering + GitHub suites + catalog)\n' ;;
    ru:tools.opt1) printf '  1) Полная установка (база + пентест-инструменты + рендеринг документов + GitHub + каталог)\n' ;;
    ja:tools.opt1) printf '  1) フルインストール（基本 + ペネトレ工具 + ドキュメント描画 + GitHub 系 + catalog）\n' ;;
    ko:tools.opt1) printf '  1) 전체 설치(기본 + 침투 도구 + 문서 렌더링 + GitHub 계열 + catalog)\n' ;;
    zh-CN:tools.opt1d) printf '     最完整；弱网下约 30 分钟～2 小时，失败项自动三轮重试\n' ;;
    en:tools.opt1d) printf '     Most complete; ~30min-2h on slow links, three automatic retries per item\n' ;;
    ru:tools.opt1d) printf '     Самая полная; 30 мин-2 ч на медленных каналах, три автоповтора на сбой\n' ;;
    ja:tools.opt1d) printf '     最も完全。低速回線で 30 分〜2 時間、失敗は 3 回自動リトライ\n' ;;
    ko:tools.opt1d) printf '     가장 완전. 느린 망에서 30분~2시간, 실패 항목 3회 자동 재시도\n' ;;
    zh-CN:tools.opt2) printf '  2) 精简安装（基础 + 渗透工具组）\n' ;;
    en:tools.opt2) printf '  2) Lean install (base + pentest tools)\n' ;;
    ru:tools.opt2) printf '  2) Компактная (база + пентест-инструменты)\n' ;;
    ja:tools.opt2) printf '  2) 最小インストール（基本 + ペネトレ工具）\n' ;;
    ko:tools.opt2) printf '  2) 경량 설치(기본 + 침투 도구)\n' ;;
    zh-CN:tools.opt2d) printf '     约 5～15 分钟；文档渲染/GitHub 系/catalog 随后在 Web「宿主环境」页按需补\n' ;;
    en:tools.opt2d) printf '     ~5-15min; document rendering / GitHub suites / catalog installed later from the web UI\n' ;;
    ru:tools.opt2d) printf '     5-15 мин; остальное доустанавливается из веб-интерфейса\n' ;;
    ja:tools.opt2d) printf '     5〜15 分。描画/GitHub 系/catalog は後から Web UI で導入\n' ;;
    ko:tools.opt2d) printf '     5~15분. 문서 렌더링/GitHub 계열/catalog는 웹 UI에서 추가\n' ;;
    zh-CN:tools.opt3) printf '  3) 暂不安装（只装平台本体）\n' ;;
    en:tools.opt3) printf '  3) Skip for now (platform only)\n' ;;
    ru:tools.opt3) printf '  3) Пока не устанавливать (только платформа)\n' ;;
    ja:tools.opt3) printf '  3) 今は導入しない（プラットフォームのみ）\n' ;;
    ko:tools.opt3) printf '  3) 지금 설치하지 않음(플랫폼만)\n' ;;
    zh-CN:tools.opt3d) printf '     最快跑起来；工具全部在 Web「宿主环境」页按需一键安装\n' ;;
    en:tools.opt3d) printf '     Fastest path to running; all tools installable on-demand from the web UI\n' ;;
    ru:tools.opt3d) printf '     Быстрейший запуск; инструменты доустанавливаются из веб-интерфейса\n' ;;
    ja:tools.opt3d) printf '     最速で起動。ツールは Web UI から必要に応じて導入\n' ;;
    ko:tools.opt3d) printf '     가장 빠르게 기동. 도구는 웹 UI에서 필요 시 설치\n' ;;
    zh-CN:apt.switch) printf '是否切换 apt 源到 Kakao 镜像并重试？（原源自动备份）[y/N]: ' ;;
    en:apt.switch) printf 'Switch apt sources to the Kakao mirror and retry? (original backed up) [y/N]: ' ;;
    ru:apt.switch) printf 'Переключить apt на зеркало Kakao и повторить? (старые источники сохранены) [y/N]: ' ;;
    ja:apt.switch) printf 'apt ソースを Kakao ミラーに切り替えて再試行しますか？（既存は自動バックアップ）[y/N]: ' ;;
    ko:apt.switch) printf 'apt 소스를 카카오 미러로 전환 후 재시도할까요？（기존 소스 자동 백업）[y/N]: ' ;;
    zh-CN:port.busy) printf '端口 %s 已被占用：若为旧版 Artex Strike 服务，安装会自动接管；否则请调整 --listen\n' ;;
    en:port.busy) printf 'Port %s is already in use: an existing Artex Strike install will take it over; otherwise adjust --listen\n' ;;
    ru:port.busy) printf 'Порт %s занят: существующая установка Artex Strike перехватит его; иначе измените --listen\n' ;;
    ja:port.busy) printf 'ポート %s は使用中：旧 Artex Strike ならインストールが引き継ぎます。それ以外は --listen を調整\n' ;;
    ko:port.busy) printf '포트 %s 사용 중: 기존 Artex Strike 설치가 인수합니다. 그 외에는 --listen 조정\n' ;;
    zh-CN:ready) printf '服务已就绪 → http://%s:%s（首次访问设置管理员密码）\n' ;;
    en:ready) printf 'Service is ready → http://%s:%s (set the admin password on first visit)\n' ;;
    ru:ready) printf 'Сервис готов → http://%s:%s (задайте пароль администратора при первом входе)\n' ;;
    ja:ready) printf 'サービス準備完了 → http://%s:%s（初回アクセスで管理者パスワードを設定）\n' ;;
    ko:ready) printf '서비스 준비 완료 → http://%s:%s(첫 접속 시 관리자 비밀번호 설정)\n' ;;
    zh-CN:next.steps) printf '下一步：①设置管理员密码 ②「LLM 配置」配通道 ③「系统→MCP」用预设接入 Shodan/Playwright ④建任务可套用内置 Playbook\n' ;;
    en:next.steps) printf 'Next steps: 1) set the admin password 2) configure LLM channels 3) connect MCP presets (Shodan/Playwright) 4) create a task from a built-in playbook\n' ;;
    ru:next.steps) printf 'Далее: 1) задайте пароль администратора 2) настройте LLM-каналы 3) подключите MCP-пресеты (Shodan/Playwright) 4) создайте задачу из встроенного плейбука\n' ;;
    ja:next.steps) printf '次のステップ：①管理者パスワード設定 ②「LLM 設定」でチャネル構成 ③「システム→MCP」でプリセット接続（Shodan/Playwright） ④内蔵プレイブックでタスク作成\n' ;;
    ko:next.steps) printf '다음 단계: ①관리자 비밀번호 설정 ②「LLM 구성」에서 채널 구성 ③「시스템→MCP」프리셋 연결(Shodan/Playwright) ④내장 플레이북으로 작업 생성\n' ;;
    *) ;;
  esac
}
# 대화형 모드에서는 언어 메뉴가 항상 표시됩니다(감지된 값이 기본 항목이며 Enter 입력 시 유지).
# --lang=<x>를 명시했거나 비대화형(-y / TTY 없음)인 경우에만 건너뜁니다.
if [ "$LANG_EXPLICIT" != "1" ] && [ "$ASSUME_YES" != "1" ] && [ "$CAN_PROMPT" = "1" ]; then
  echo "── 인터페이스 언어 / Interface language ──"
  echo "  1) 한국어 (기본값)"
  echo "  2) English"
  echo "  3) Русский"
  echo "  4) 日本語"
  echo "  5) 中文"
  printf "%s" "$(t lang.prompt)"
  read -r lang_ans </dev/tty || lang_ans=""
  case "$lang_ans" in
    1) UI_LANG="ko" ;;
    2) UI_LANG="en" ;;
    3) UI_LANG="ru" ;;
    4) UI_LANG="ja" ;;
    5) UI_LANG="zh-CN" ;;
    "") : ;;
    *) UI_LANG="ko" ;;
  esac
fi
case "$UI_LANG" in
  en|ru|ja|ko|zh-CN) ;;
  *) UI_LANG="ko" ;;
esac
UI_JSON=',
  "ui": { "locale": "'"$UI_LANG"'" }'
ok "인터페이스 언어 / UI language: $UI_LANG"

configure_proxy  # 언어가 확정된 뒤 프록시를 질문: 안내 문구가 선택한 언어를 따름
preflight(){
  info "── 설치 사전 점검 ──"
  # 사전 점검은 set -e + pipefail 환경에서 실행되므로 각 점검 항목에 오류 허용(|| true)이 필요합니다.
  # 1) 시스템 및 아키텍처
  local os_pretty=""
  if [ -r /etc/os-release ]; then
    # shellcheck disable=SC1091
    os_pretty="$(. /etc/os-release 2>/dev/null; printf %s "${PRETTY_NAME:-}")" || true
  fi
  [ -n "$os_pretty" ] || os_pretty="$(uname -s) $(uname -r)"
  info "시스템: ${os_pretty} · 아키텍처: $(uname -m)"
  # 2) 메모리 및 디스크(임계치는 경고 용도)
  local mem_mb disk_free_gb
  if [ -r /proc/meminfo ]; then
    mem_mb="$(awk '/^MemTotal:/{printf "%d", $2/1024}' /proc/meminfo)" || true
    if [ -n "$mem_mb" ] && [ "$mem_mb" -lt 1500 ] 2>/dev/null; then
      warn "메모리 ${mem_mb}MB는 다소 작습니다: 2G 이상 권장 (swap 포함 시 실행 가능하나 LLM 동시 작업에는 4G+ 권장)"
    else
      info "메모리: ${mem_mb:-?}MB"
    fi
  fi
  local df_path="."
  [ -w /var/tmp ] && df_path=/var/tmp || true
  if command -v df >/dev/null 2>&1; then
    # 이식성 기준: df -k -P(GNU/BSD 모두 지원)로 1K 블록 기준 여유 공간을 GB로 환산
    disk_free_gb="$( { df -k -P "$df_path" 2>/dev/null || true; } | awk 'NR==2{printf "%.0f", $4/1048576}')"
    if [ -n "$disk_free_gb" ] && [ "$disk_free_gb" -lt 8 ] 2>/dev/null; then
      warn "디스크 여유 공간 ${disk_free_gb}G가 부족합니다: 플랫폼 본체 약 400MB; 침투 도구 + 문서 렌더링(LibreOffice) + 작업 데이터에는 10G 이상 권장"
    else
      info "디스크 (${df_path}): 여유 ${disk_free_gb:-?}G"
    fi
  fi
  # 3) 바이너리 모드 필수 전제: systemd (macOS는 launchd 분기 사용)
  if [ "$IS_MAC" != "1" ]; then
    if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
      info "systemd: 사용 가능"
    elif [ "$MODE" = "docker" ]; then
      info "systemd: 사용 불가 (Docker 모드에서는 불필요)"
    elif [ "$MODE" = "binary" ]; then
      die "systemd가 감지되지 않았습니다 (/run/systemd/system 없음): 바이너리 배포는 systemd로 서비스를 관리합니다.
  컨테이너/WSL 환경(systemd 없음)에서는 --mode=docker를 사용하세요. systemd 없는 환경에서 직접 실행하려면 docs/배포 매뉴얼을 참고하세요."
    else
      # MODE가 아직 선택되지 않았으므로 중단하지 않음(이후 docker 선택 시 통과, binary 선택 시 deploy_binary에서 재확인)
      warn "systemd: 사용 불가 — 이어서 바이너리 배포를 선택하면 서비스 설치 단계에서 실패합니다 (Docker 배포에는 영향 없음)"
    fi
  fi
  # 4) 네트워크 연결성 점검 (GitHub API + GitHub 메인; 6초 타임아웃, 보고만 수행)
  local gh_api_ok=0 gh_web_ok=0
  local P=()
  [ -n "$INSTALL_PROXY" ] && P=$(proxy_curl_args "$INSTALL_PROXY") && P=($P)
  if "${CURL[@]:-curl}" -o /dev/null -m 6 -fsI https://api.github.com >/dev/null 2>&1; then gh_api_ok=1; fi
  if "${CURL[@]:-curl}" -o /dev/null -m 6 -fsI https://github.com >/dev/null 2>&1; then gh_web_ok=1; fi
  if [ "$gh_api_ok" = "1" ] && [ "$gh_web_ok" = "1" ]; then
    info "GitHub 직접 연결: 가능"
  elif [ "$gh_api_ok" = "1" ] || [ "$gh_web_ok" = "1" ]; then
    warn "GitHub 일부 연결 가능 (API=$gh_api_ok 웹=$gh_web_ok): 저속/불안정 망에서는 미러 후보 및 이어받기로 폴백됩니다"
  else
    warn "GitHub 직접 연결 불가: 내장 미러 후보 + 이어받기로 다운로드합니다. apt/pip 소스는 미러 사용을 권장합니다"
    warn "프록시가 있다면 지금 Ctrl+C로 종료한 뒤 --install-proxy=<프록시> 옵션으로 다시 실행하는 것이 가장 안정적입니다"
  fi
  # 5) 포트 점유 사전 점검
  # LISTEN_PORT는 choose_mode/normalize_listen 이후 확정되므로(set -u에서 미할당 변수 참조 방지)
  # 포트 점유 점검은 normalize_listen 이후에 별도로 수행합니다.
  :
  ok "사전 점검 완료"
}

# ── 도구 체인 설치 그룹 선택 ────────
# 기본값은 전체 설치이며, 저속 망이거나 빠르게 시작하려는 경우 경량/건너뛰기를 선택할 수 있습니다.
# 건너뛴 항목은 웹「시스템 → 호스트 환경」페이지에서 언제든 개별/일괄 추가 설치할 수 있습니다.
choose_tool_groups(){
  [ "$MODE" = "docker" ] && return 0
  [ "$ASSUME_YES" = "1" ] && return 0
  [ "$CAN_PROMPT" = "0" ] && return 0
  [ "$TOOLS_CHOSEN" = "1" ] && return 0
  [ "$WITH_TOOLS" = "1" ] && return 0   # --with-tools 지정 시 이미 전체 설치로 확정되어 다시 묻지 않음
  printf '\n'
  t tools.title
  t tools.opt1
  t tools.opt1d
  t tools.opt2
  t tools.opt2d
  t tools.opt3
  t tools.opt3d
  local ans=""
  read -r ans </dev/tty || ans=""
  case "$ans" in
    2) TOOLS_BASE=1; TOOLS_PENTEST=1; TOOLS_DOCS=0; TOOLS_GITHUB=0; TOOLS_CATALOG=0; WITH_TOOLS=1;;
    3) TOOLS_BASE=0; TOOLS_PENTEST=0; TOOLS_DOCS=0; TOOLS_GITHUB=0; TOOLS_CATALOG=0; WITH_TOOLS=0;;
    *) TOOLS_BASE=1; TOOLS_PENTEST=1; TOOLS_DOCS=1; TOOLS_GITHUB=1; TOOLS_CATALOG=1; WITH_TOOLS=1;;
  esac
  TOOLS_CHOSEN=1
}

# ── apt 소스 페일오버 (실패 임계치 초과 시 미러 전환 및 1회 재시도 제안) ────
# 핵심 기본 패키지 그룹에서 2개 초과 실패 시 소스가 느리거나 불가한 것으로 판단하고
# 칭화 미러 전환을 제안합니다(기존 sources.list 자동 백업; 비대화형에서는 수동 명령만 출력).
APT_MIRROR_TRIED=0
apt_mirror_failover_offer(){
  [ "$APT_MIRROR_TRIED" = "1" ] && return 1
  [ "$IS_MAC" = "1" ] && return 1
  command -v apt-get >/dev/null 2>&1 || return 1
  APT_MIRROR_TRIED=1
  warn "핵심 apt 패키지 설치가 연속 실패했습니다. 시스템 저장소에 연결할 수 없거나 매우 느린 상태입니다"
  local switched=0
  if [ "$ASSUME_YES" != "1" ] && [ "$CAN_PROMPT" = "1" ]; then
    printf '%s' "$(t apt.switch)"
    local ans=""
    read -r ans </dev/tty || ans=""
    case "$ans" in y|Y|yes) switched=1;; esac
  fi
  [ "$switched" = "1" ] || {
    warn "수동 전환 명령 (참고용):"
    warn "  sudo cp -r /etc/apt/sources.list.d /tmp/apt-backup-d 2>/dev/null; sudo cp /etc/apt/sources.list /etc/apt/sources.list.artex-strike-backup"
    warn "  sudo sed -i -E 's#https?://(archive|security|cn)\.ubuntu\.com#https://mirror.kakao.com#g' /etc/apt/sources.list /etc/apt/sources.list.d/*.list 2>/dev/null"
    warn "  sudo apt-get update && 이 설치 스크립트를 다시 실행"
    return 1
  }
  local ts="https://mirror.kakao.com/ubuntu/"
  if [ -f /etc/apt/sources.list ]; then
    cp /etc/apt/sources.list /etc/apt/sources.list.artex-strike-backup 2>/dev/null || true
    sed -i -E 's#https?://(archive|security|cn)\.ubuntu\.com#'"$ts"'#g' /etc/apt/sources.list 2>/dev/null || true
  fi
  for f in /etc/apt/sources.list.d/*.list /etc/apt/sources.list.d/*.sources; do
    [ -f "$f" ] || continue
    cp "$f" "$f.artex-strike-backup" 2>/dev/null || true
    sed -i -E 's#https?://(archive|security|cn)\.ubuntu\.com#'"$ts"'#g' "$f" 2>/dev/null || true
  done
  local PP=()
  [ -n "$INSTALL_PROXY" ] && PP=(-o "Acquire::http::Proxy=$INSTALL_PROXY" -o "Acquire::https::Proxy=$INSTALL_PROXY")
  apt-get "${PP[@]}" update -qq 2>/dev/null || true
  ok "apt 소스를 카카오 미러로 전환했습니다 (기존 소스는 *.artex-strike-backup으로 백업됨)"
  return 0
}

# ── curl 프록시 인자: 프로토콜별 분기 ───────────────────
#
# curl은 socks5:// URL 형식의 -x를 허용하지 않으므로 --socks5-hostname host:port를 사용합니다.
# --retry-all-errors: 없으면 curl의 --retry는 일시적 오류(타임아웃/429/5xx)만 재시도하고
# SSL 중단(SSL_read: unexpected eof) 같은 전송 오류에서 즉시 실패합니다.
# --retry-delay: 재시도 간 간격을 두어 불안정한 출구에 연속 요청을 피합니다.
CURL=(curl -fsSL --retry 5 --retry-all-errors --retry-delay 3 --retry-max-time 1800)
if [ -n "$INSTALL_PROXY" ]; then
  while IFS= read -r _parg; do
    [ -n "$_parg" ] && CURL+=("$_parg")
  done < <(proxy_curl_args "$INSTALL_PROXY")
  info "설치 중 프록시 사용: $INSTALL_PROXY"

  # 프록시 검증을 통과해야 진행: 이후 설치 단계가 GitHub 자산 다운로드에 의존하므로
  # 프록시가 불통이면 뒤에서 수많은 오류가 발생합니다.
  printf '프록시 검증 중 ... '
  if verify_proxy "$INSTALL_PROXY"; then
    ok "프록시 사용 가능"
  else
    printf '\n'
    warn "프록시 검증 실패 (GitHub API 연결 불가)"
    if [ "$ASSUME_YES" = "1" ] || [ "$CAN_PROMPT" = "0" ]; then
      die "프록시를 사용할 수 없어 설치를 중단합니다 (--install-proxy= 로 수정하거나 옵션 없이 직접 연결하세요)"
    fi
    printf '%s' "$(t proxy.retry)"
    local _ans=""; read -r _ans </dev/tty || _ans=""
    case "$_ans" in
      y|Y|yes|YES) : ;;
      *) die "중단되었습니다" ;;
    esac
  fi
fi

# 통합 프록시 환경 변수: git / npm / go / pip 등은 curl의 -x가 아닌 HTTP_PROXY/HTTPS_PROXY/ALL_PROXY를 참조합니다.
# socks5에는 ALL_PROXY를 export합니다.
if [ -n "$INSTALL_PROXY" ]; then
  case "$INSTALL_PROXY" in
    socks5://*|socks5h://*)
      export ALL_PROXY="$INSTALL_PROXY"
      export all_proxy="$INSTALL_PROXY"
      ;;
    *)
      export HTTP_PROXY="$INSTALL_PROXY"  HTTPS_PROXY="$INSTALL_PROXY"
      export http_proxy="$INSTALL_PROXY"  https_proxy="$INSTALL_PROXY"
      ;;
  esac
  export NO_PROXY="localhost,127.0.0.1,::1"
  export no_proxy="$NO_PROXY"
fi

# systemd 유닛용 프록시 환경 설정 라인. hostd는 독립 프로세스이므로
# 메인 서비스와 hostd 유닛 모두에 이 설정을 포함해야 합니다.
INSTALL_PROXY_ENV=""
if [ -n "$INSTALL_PROXY" ]; then
  case "$INSTALL_PROXY" in
    socks5://*|socks5h://*)
      INSTALL_PROXY_ENV="Environment=ALL_PROXY=${INSTALL_PROXY}"
      ;;
    *)
      INSTALL_PROXY_ENV="Environment=HTTP_PROXY=${INSTALL_PROXY}
Environment=HTTPS_PROXY=${INSTALL_PROXY}"
      ;;
  esac
fi

# ── 리슨 주소 정규화 ─────────────────────────────────
# 3계층 주소 모델을 분리합니다:
#   1. 프로세스 바인딩(단일 기준): systemd ExecStart / launchd plist의 -addr
#   2. 컨테이너 내부 바인딩: 이미지 CMD 고정 :8787(0.0.0.0), 루프백으로 바꾸면 published port 접근 불가
#   3. 호스트 게시: compose의 ports 좌측에서만 외부 노출 범위를 결정
# 본 함수는 사용자 입력을 정규화하여 LISTEN_ADDR / LISTEN_PORT / PROBE_HOST / PUBLISH_HOST를 출력합니다.
# bash 3.2 호환: ${var,,} 및 연관 배열 미사용.
# >>> LISTEN_HELPERS (scripts/install_listen_test.sh가 이 구간을 추출해 회귀 테스트하므로 마커 삭제 금지)
is_ipv4(){
  local ip="$1" o
  case "$ip" in
    *[!0-9.]*|.*|*.) return 1 ;;
  esac
  local IFS='.'
  local parts=($ip)
  [ "${#parts[@]}" -eq 4 ] || return 1
  for o in "${parts[@]}"; do
    [ -n "$o" ] || return 1
    [ "$o" -le 255 ] 2>/dev/null || return 1
  done
  return 0
}

# -addr의 host 부분이 로컬 전용인지 판별. "127.0.0.1:8787", "[::1]:8787",
# "localhost:8787" 지원; ":8787"(빈 host = 모든 인터페이스) 및 특정 NIC IP는 비루프백으로 간주.
addr_is_loopback(){
  local a="$1" h
  case "$a" in
    \[*\]:*) h="${a#\[}"; h="${h%%]*}" ;;
    :*)      return 1 ;;   # 빈 host는 모든 인터페이스
    *:*)     h="${a%:*}" ;;
    *)       return 1 ;;   # 주소 없이 포트만 있는 경우 → 모든 인터페이스
  esac
  case "$h" in
    127.*|localhost|::1) return 0 ;;
  esac
  return 1
}

# systemd unit에서 -addr 값 추출 ("-addr :8787" 및 "-addr=:8787" 모두 호환).
unit_addr_value(){
  sed -nE 's/.*-addr(=|[[:space:]])+([^[:space:]]+).*/\2/p' "$1" 2>/dev/null | head -n1
}

# launchd plist의 ProgramArguments에서 -addr 다음 항목 추출.
plist_addr_value(){
  awk '/<string>-addr<\/string>/{getline; sub(/^.*<string>/,""); sub(/<\/string>.*$/,""); gsub(/^[ \t]+|[ \t]+$/,""); print; exit}' "$1" 2>/dev/null
}

# compose 포트 매핑의 호스트 주소가 외부에 개방되어 있는지 확인(기존 버전의 노출 매핑 식별).
# 입력 예: "8787:8787" / "0.0.0.0:8787:8787" / "[::1]:8787:8787".
compose_host_exposed(){
  local m="$1" h
  case "$m" in
    \[*\]:*:8787) h="${m#\[}"; h="${h%%]*}" ;;
    *:*:8787)     h="${m%%:*}" ;;
    *:8787)       return 0 ;;   # host 접두사 없음 = 모든 인터페이스
    *)            return 0 ;;
  esac
  case "$h" in
    127.*|localhost|::1) return 1 ;;
  esac
  return 0
}

# compose용 호스트 포트 매핑 생성(deploy_docker와 회귀 테스트 공용).
compose_portmap(){
  local port="$1" publish="$2"
  if [ -n "$publish" ]; then
    printf '%s:%s:8787' "$publish" "$port"
  else
    printf '%s:8787' "$port"
  fi
}

normalize_listen(){
  local raw="$LISTEN_ADDR"
  if [ -z "$raw" ]; then
    # --listen=을 명시했는데 값이 비어 있으면 오류; 미설정이면 기본값 사용
    [ "$LISTEN_EXPLICIT" = "1" ] && die "리슨 주소는 비어 있을 수 없습니다"
    raw="127.0.0.1:8787"
  fi

  local host port bracket_v6=0
  case "$raw" in
    \[*\]:*)
      bracket_v6=1
      local rest="${raw#\[}"
      host="${rest%%]*}"
      port="${rest#*]}"
      port="${port#:}"
      ;;
    *:*)
      host="${raw%:*}"
      port="${raw##*:}"
      case "$host" in
        *:*) die "--listen의 IPv6 주소는 [주소]:포트 형식으로 작성해야 합니다 (예: [::1]:8787)" ;;
      esac
      ;;
    *)
      host="127.0.0.1"
      port="$raw"
      ;;
  esac

  case "$port" in
    ''|*[!0-9]*) die "잘못된 리슨 포트: '$port' (1-65535 범위여야 합니다)" ;;
  esac
  [ "${#port}" -le 5 ] || die "리슨 포트 범위 초과: $port (1-65535 범위여야 합니다)"
  local pnum=$((10#$port))
  if [ "$pnum" -lt 1 ] || [ "$pnum" -gt 65535 ]; then
    die "리슨 포트 범위 초과: $port (1-65535 범위여야 합니다)"
  fi
  port="$pnum"

  case "$host" in
    *%*) die "리슨 주소는 IPv6 zone('%')을 지원하지 않습니다: $host" ;;
  esac
  if [ "$bracket_v6" = "1" ] && [ -z "$host" ]; then
    die "잘못된 IPv6 주소: []"
  fi

  if [ "$host" = "localhost" ]; then
    host="127.0.0.1"
  elif [ -n "$host" ] && [ "$bracket_v6" = "1" ]; then
    case "$host" in
      *[!0-9a-fA-F:.]*) die "잘못된 IPv6 주소: $host" ;;
    esac
    case "$host" in
      *:*) : ;;
      *) die "잘못된 IPv6 주소: $host" ;;
    esac
  elif [ -n "$host" ] && ! is_ipv4 "$host"; then
    # 호스트명은 바인딩과 헬스체크 해석 결과가 달라질 수 있으므로 거부합니다.
    # 숫자와 점으로만 구성된 값(예: 1.2.3.400)은 잘못된 IPv4 주소로 구분합니다.
    case "$host" in
      *[!0-9.]*) die "지원하지 않는 호스트명: $host (IP, localhost 또는 빈 host만 허용)" ;;
      *)         die "잘못된 IPv4 주소: $host (각 옥텟은 0-255 범위여야 합니다)" ;;
    esac
  fi

  if [ -z "$host" ]; then
    LISTEN_ADDR=":${port}"
    PROBE_HOST="127.0.0.1"
    PUBLISH_HOST=""
  elif [ "$host" = "0.0.0.0" ]; then
    LISTEN_ADDR="0.0.0.0:${port}"
    PROBE_HOST="127.0.0.1"
    PUBLISH_HOST="0.0.0.0"
  elif [ "$bracket_v6" = "1" ]; then
    LISTEN_ADDR="[${host}]:${port}"
    case "$host" in
      ::|::1) PROBE_HOST="[::1]" ;;
      *)      PROBE_HOST="[${host}]" ;;
    esac
    PUBLISH_HOST="[${host}]"
  else
    LISTEN_ADDR="${host}:${port}"
    PROBE_HOST="${host}"
    PUBLISH_HOST="${host}"
  fi
  LISTEN_PORT="$port"

  if [ "$MODE" = "docker" ] && [ "$bracket_v6" = "1" ]; then
    die "Docker 게시는 IPv6 호스트 주소를 지원하지 않습니다 ($LISTEN_ADDR). IPv4 또는 빈 host를 사용하세요"
  fi

  if [ "$LISTEN_EXPLICIT" = "1" ]; then
    case "$host" in
      ''|0.0.0.0|::) warn "모든 인터페이스에 바인딩됩니다 ($LISTEN_ADDR). 로컬 전용은 127.0.0.1:${port}를 사용하세요" ;;
    esac
  fi
  if [ "$IS_MAC" = "1" ] && [ "$port" -lt 1024 ]; then
    warn "포트 ${port} < 1024: launchd 사용자 에이전트는 특권 포트를 바인딩할 수 없습니다 (root 권한 또는 1024 이상 포트 사용 필요)"
  fi
}
# <<< LISTEN_HELPERS

# ── 리소스 가드레일 인자 정규화 (systemd) ───────────────────
# 앱 자체도 cgroup/물리 용량에 따라 리소스 계획을 산출하지만, systemd 유닛에 시스템 수준
# 안전망을 추가합니다. 허용 형식만 통과시키며 잘못된 값은 unit에 쓰지 않고 즉시 오류를 반환합니다
# (systemd는 잘못된 값을 조용히 무시해 가드레일 미적용을 알기 어렵습니다).
#
#   ARTEX_RESOURCE_LIMITS=0     완전 비활성화 (리소스 지시문 미작성)
#   ARTEX_MEM_HIGH=16G          메모리 소프트 제한 (K/M/G/T, 대소문자 및 B 접미사 허용)
#   ARTEX_MEM_MAX=24G           메모리 하드 제한 (초과 시 OOM이 본 서비스만 종료)
#   ARTEX_CPU_QUOTA=6           6코어 → 600%; 600% 직접 입력도 가능
#   ARTEX_TASKS_MAX=4096        프로세스/스레드 상한; 0/off/infinity = 제한 없음
# >>> RESOURCE_HELPERS
# normalize_mem_limit: systemd가 허용하는 크기(예: 16G)로 정규화; 빈 값=미설정; 1=잘못된 형식.
normalize_mem_limit(){
  local v num suffix
  v=$(printf '%s' "${1:-}" | tr -d '[:space:]' | tr '[:lower:]' '[:upper:]')
  [ -z "$v" ] && { printf ''; return 0; }
  case "$v" in *%*) return 1 ;; esac
  case "$v" in *B) v="${v%B}" ;; esac
  num="${v%%[KMGTP]*}"
  suffix="${v#"$num"}"
  case "$num" in ''|*[!0-9]*) return 1 ;; esac
  [ "$num" -gt 0 ] 2>/dev/null || return 1
  case "$suffix" in ''|K|M|G|T) printf '%s%s' "$num" "$suffix" ;; *) return 1 ;; esac
}

# normalize_cpu_quota: CPUQuota 백분율로 정규화. %가 있으면 그대로, 없으면 <=256은
# 코어 수(6 → 600%), >256은 이미 백분율(600 → 600%)로 해석하여 두 표기법 모두 호환.
normalize_cpu_quota(){
  local v n
  v=$(printf '%s' "${1:-}" | tr -d '[:space:]' | tr '[:lower:]' '[:upper:]')
  [ -z "$v" ] && { printf ''; return 0; }
  case "$v" in
    *%)
      n="${v%\%}"
      case "$n" in ''|*[!0-9]*) return 1 ;; esac
      [ "$n" -gt 0 ] 2>/dev/null || return 1
      printf '%s%%' "$n"
      ;;
    *)
      case "$v" in ''|*[!0-9]*) return 1 ;; esac
      [ "$v" -gt 0 ] 2>/dev/null || return 1
      if [ "$v" -le 256 ]; then
        printf '%s%%' "$((v * 100))"
      else
        printf '%s%%' "$v"
      fi
      ;;
  esac
}

# normalize_tasks_max: 양의 정수; 0/off/no/false/infinity/unlimited = 지시문 미작성.
normalize_tasks_max(){
  local v
  v=$(printf '%s' "${1:-}" | tr -d '[:space:]' | tr '[:lower:]' '[:upper:]')
  [ -z "$v" ] && { printf ''; return 0; }
  case "$v" in
    0|OFF|NO|FALSE|INFINITY|UNLIMITED) printf ''; return 0 ;;
  esac
  case "$v" in ''|*[!0-9]*) return 1 ;; esac
  printf '%s' "$v"
}

# build_resource_limits MEM_TOTAL_MB CPU_CORES
# [Service] 섹션에 삽입할 지시문 블록을 출력합니다. 인자/환경 변수가 잘못되면 1을 반환합니다(호출부에서 die).
build_resource_limits(){
  local mem_total_mb="${1:-}" cpu_cores="${2:-}"
  local enabled
  enabled=$(printf '%s' "${ARTEX_RESOURCE_LIMITS:-1}" | tr '[:lower:]' '[:upper:]')
  case "$enabled" in
    0|OFF|NO|FALSE) printf ''; return 0 ;;
  esac

  local mem_high mem_max cpu_quota tasks_max
  if ! mem_high=$(normalize_mem_limit "${ARTEX_MEM_HIGH:-}"); then
    printf 'ARTEX_MEM_HIGH 형식이 잘못되었습니다 (예: 16G / 16384M)\n' >&2
    return 1
  fi
  if ! mem_max=$(normalize_mem_limit "${ARTEX_MEM_MAX:-}"); then
    printf 'ARTEX_MEM_MAX 형식이 잘못되었습니다 (예: 24G / 24576M)\n' >&2
    return 1
  fi
  if ! cpu_quota=$(normalize_cpu_quota "${ARTEX_CPU_QUOTA:-}"); then
    printf 'ARTEX_CPU_QUOTA 형식이 잘못되었습니다 (예: 6 또는 600%%)\n' >&2
    return 1
  fi
  if ! tasks_max=$(normalize_tasks_max "${ARTEX_TASKS_MAX:-4096}"); then
    printf 'ARTEX_TASKS_MAX 형식이 잘못되었습니다 (양의 정수, 0/off=제한 없음)\n' >&2
    return 1
  fi

  if [ -z "$mem_high" ] && [ -n "$mem_total_mb" ] && [ "$mem_total_mb" -ge 1024 ] 2>/dev/null; then
    mem_high="$((mem_total_mb * 65 / 100))M"
  fi
  if [ -z "$mem_max" ] && [ -n "$mem_total_mb" ] && [ "$mem_total_mb" -ge 1024 ] 2>/dev/null; then
    mem_max="$((mem_total_mb * 80 / 100))M"
  fi
  if [ -z "$cpu_quota" ] && [ -n "$cpu_cores" ] && [ "$cpu_cores" -ge 1 ] 2>/dev/null; then
    cpu_quota="$((cpu_cores * 80))%"
  fi

  printf 'MemoryAccounting=yes\nCPUAccounting=yes\nIOAccounting=yes\nIOWeight=100\n'
  [ -n "$tasks_max" ] && printf 'TasksMax=%s\n' "$tasks_max"
  [ -n "$mem_high" ] && printf 'MemoryHigh=%s\n' "$mem_high"
  [ -n "$mem_max" ] && printf 'MemoryMax=%s\n' "$mem_max"
  [ -n "$cpu_quota" ] && printf 'CPUQuota=%s\n' "$cpu_quota"
  return 0
}
# <<< RESOURCE_HELPERS

# 업그레이드 안전성: 이전 버전의 unit/plist/compose는 기본적으로 모든 인터페이스를 리슨했습니다.
# 덮어쓰기 전에 기존 값을 확인해 노출 변경 여부를 명확히 안내합니다.
warn_legacy_exposure(){
  [ "$LISTEN_EXPLICIT" = "1" ] && return 0
  local legacy=0
  case "$MODE" in
    binary)
      if [ "$IS_MAC" = "1" ]; then
        local plist="$HOME/Library/LaunchAgents/com.artex-strike.plist"
        [ -f "$plist" ] || return 0
        # 이전 plist는 -addr를 전달하지 않아 start.sh가 기본값 :8787을 사용했습니다.
        # -addr가 있더라도 주소 자체가 루프백인지 확인해야 합니다.
        local paddr
        paddr="$(plist_addr_value "$plist")"
        if [ -z "$paddr" ]; then
          legacy=1; LEGACY_LISTEN_ADDR=":8787"  # 이전 plist에 -addr 없음 = 기본값 :8787
        elif ! addr_is_loopback "$paddr"; then
          legacy=1; LEGACY_LISTEN_ADDR="$paddr"
        fi
      else
        local unit="/etc/systemd/system/${SERVICE}.service"
        [ -f "$unit" ] || return 0
        # 기본 포트 8787뿐만 아니라 --listen=:9000 / <NIC IP>:8787 등도 원격 접근 가능하므로 함께 검사합니다.
        local uaddr
        uaddr="$(unit_addr_value "$unit")"
        if [ -z "$uaddr" ]; then
          legacy=1; LEGACY_LISTEN_ADDR=":8787"  # 이전 unit에 -addr 없음 = 기본값 :8787
        elif ! addr_is_loopback "$uaddr"; then
          legacy=1; LEGACY_LISTEN_ADDR="$uaddr"
        fi
      fi
      ;;
    docker)
      local compose="$INSTALL_DIR/docker-compose.yml"
      [ -f "$compose" ] || return 0
      # 단순 "8787:8787"뿐 아니라 "0.0.0.0:8787:8787" / "<NIC IP>:8787:8787" / "<포트>:8787"도 검사합니다.
      local m
      for m in $(grep -oE '"[^"]*:8787"' "$compose" | tr -d '"'); do
        case "$m" in *'${'*) continue ;; esac
        if compose_host_exposed "$m"; then legacy=1; break; fi
      done
      ;;
  esac
  [ "$legacy" = "1" ] || return 0
  # 업그레이드 시 접근 경로를 임의로 변경하지 않습니다(#130 실측 교훈: LAN에서 접근 중이던 콘솔이
  # 업그레이드 후 조용히 loopback으로 바뀌면 연결이 끊김). --listen 미지정 시 기존 비루프백 주소를
  # 그대로 유지하며, 신규 설치는 기존처럼 127.0.0.1 기본값을 유지합니다.
  if [ "${LISTEN_EXPLICIT:-0}" != "1" ] && [ -n "${LEGACY_LISTEN_ADDR:-}" ]; then
    LISTEN_ADDR="$LEGACY_LISTEN_ADDR"
    normalize_listen  # PROBE_HOST/PUBLISH_HOST/정규 형식 재계산
    warn "기존 리슨 주소 ${LISTEN_ADDR}를 유지합니다 (업그레이드 시 접근 경로를 변경하지 않음)."
    warn "로컬 전용으로 제한하려면 --listen=127.0.0.1:${LISTEN_PORT} 옵션으로 재실행하거나 리버스 프록시를 사용하세요 (권장)."
    return 0
  fi
  warn "기존 설치가 모든 인터페이스를 리슨하고 있습니다 (이전 unit/plist/compose)."
  warn "이번 설치에서 설정을 다시 작성하고 서비스를 재시작하면 콘솔이 127.0.0.1:${LISTEN_PORT}(로컬 전용)으로 제한됩니다."
  warn "LAN/외부 직접 연결을 유지하려면 --listen=0.0.0.0:${LISTEN_PORT} 옵션으로 재실행하거나 리버스 프록시를 사용하세요 (권장)."
}

# ── 배포 방식 선택 ─────────────────────────────────
choose_mode(){
  if [ -n "$MODE" ]; then
    case "$MODE" in binary|docker) return ;; *) die "--mode는 binary 또는 docker만 가능합니다"; esac
  fi
  if [ "$ASSUME_YES" = "1" ] || [ "$CAN_PROMPT" = "0" ]; then
    MODE="binary"
    info "$(t noninteractive)"
    return
  fi
  t mode.title
  t mode.opt1
  t mode.opt2
  printf '%s' "$(t mode.prompt)"
  local pick=""
  read -r -t 60 pick </dev/tty || true
  case "${pick:-1}" in
    2|docker|D) MODE="docker" ;;
    *)          MODE="binary" ;;
  esac
  printf '\n'
}

preflight

choose_mode
normalize_listen

# ── 포트 점유 사전 점검 (normalize_listen 이후 LISTEN_PORT 확정) ─────────
if command -v ss >/dev/null 2>&1 && [ -n "${LISTEN_PORT:-}" ]; then
    if ss -ltn 2>/dev/null | awk '{print $4}' | grep -qE "[:.]${LISTEN_PORT}$"; then
      warn "$(printf "$(t port.busy)" "${LISTEN_PORT}")"
    fi
fi
ok "배포 방식: $MODE  설치 디렉터리: $INSTALL_DIR  리슨: $LISTEN_ADDR"

# ── 버전 확인 ─────────────────────────────────────
resolve_version(){
  # 주의: `[ "$VERSION" = latest ] || return` 형태로 쓰면 조건이 거짓일 때
  # 종료 코드 1로 반환되어 set -e에서 즉시 종료됩니다(--version 명시 시).
  if [ "$VERSION" != "latest" ]; then
    return 0
  fi
  VERSION="$("${CURL[@]}" "https://api.github.com/repos/$REPO/releases/latest" \
    | grep -oE '"tag_name": *"[^"]+"' | head -1 | cut -d'"' -f4)" || VERSION=""
  [ -n "$VERSION" ] || die "최신 버전 번호를 가져올 수 없습니다 (네트워크를 확인하거나 --install-proxy로 프록시를 지정하세요)"
}

# ── Release 패키지 다운로드 및 검증 (바이너리는 실행 파일, Docker는 skills에 필요) ──
# 고정 임시 디렉터리 사용(mktemp 랜덤 디렉터리 대신): 스크립트 재실행 시에도 이어받기가
# 동작하도록 합니다. 시작 시 7일 지난 잔여물을 정리하며 설치 완료 후 삭제합니다.
TMP="/var/tmp/artex-strike-install-${PKG_ARCH}"
mkdir -p "$TMP" 2>/dev/null || TMP="$(mktemp -d)"
find /var/tmp -maxdepth 1 -name 'artex-strike-install-*' -mtime +7 -exec rm -rf {} \; 2>/dev/null || true

# mirror_candidates: MIRROR(쉼표/세미콜론 구분) + 내장 후보를 줄바꿈 구분 목록으로 정리합니다.
mirror_candidates(){
  printf '%s' "$MIRROR" | tr ';,,' '\n' | sed 's/^[[:space:]]*//;s/[[:space:]]*$//;/^$/d'
}

# fetch_asset: 정상 미러 우선 + 공식 소스 폴백으로 Release 자산을 $TMP/<name>에 다운로드합니다.
# zip만 미러를 사용하며 SHA256SUMS는 항상 공식 소스에서 받습니다(공급망 신뢰 앵커).
fetch_asset(){
  local name="$1"
  local url="https://github.com/$REPO/releases/download/$VERSION/$name"
  local candidates=""
  local m
  while IFS= read -r m; do
    [ -n "$m" ] || continue
    candidates="$candidates $m/$url"
  done <<MIRRORS
$(mirror_candidates)
MIRRORS
  candidates="$candidates $url" # 공식 소스 폴백
  local base try
  for base in $candidates; do
    if "${CURL[@]}" "$base" -C - -o "$TMP/$name" 2>/dev/null && [ -s "$TMP/$name" ]; then
      [ "$base" = "$url" ] || info "미러 적용됨: ${base%%/https://github.com}"
      return 0
    fi
    try="${base%%/https://github.com}"
    info "다운로드 소스 실패, 다음 후보 시도: $try"
  done
  return 1
}

fetch_release(){
  resolve_version
  ok "대상 버전: $VERSION"
  local zip="artex-strike-${VERSION#v}-${PKG_ARCH}.zip"
  info "$zip 다운로드 중"
  # 원본 파일명으로 저장해야 sha256sum -c가 SHA256SUMS의 파일명과 일치시킬 수 있습니다.
  # -C -는 이어받기 옵션이며, 고정 TMP를 사용해 재실행 시 중단 지점부터 이어받습니다.
  fetch_asset "$zip" \
    || die "$zip 다운로드 실패 (네트워크 연결 불가 또는 프록시 불안정. --install-proxy로 프록시 지정 또는 ARTEX_MIRROR로 미러 지정 가능. 받은 부분은 $TMP에 보존되어 재실행 시 이어받습니다)"

  # SHA256SUMS는 공급망 무결성 검증 근거이므로 가져오지 못하면 미검증 바이너리 설치를 거부합니다.
  # 항상 공식 소스에서 다운로드합니다.
  "${CURL[@]}" "https://github.com/$REPO/releases/download/$VERSION/SHA256SUMS" -o "$TMP/SHA256SUMS" \
    || die "SHA256SUMS를 가져올 수 없어 $zip 검증이 불가능합니다 (미검증 바이너리 설치 거부; 재시도하거나 --install-proxy로 경로를 변경하세요)"
  # tr -d '\r': 프록시/미러가 CRLF로 변환하는 경우를 대비해 개행을 정규화합니다.
  ( cd "$TMP" && grep " $zip\$" SHA256SUMS | tr -d '\r' | sha256sum -c - ) || die "SHA256 검증 실패"
  ok "SHA256 검증 통과"

  unzip -oq "$TMP/$zip" -d "$TMP/unpack" || die "압축 해제 실패 (unzip이 필요합니다)"
}

# ══════════════════════════════════════════════════
# 바이너리 배포
# ══════════════════════════════════════════════════
deploy_binary(){
  if [ "$IS_MAC" = "1" ]; then deploy_binary_darwin; return; fi
  command -v systemctl >/dev/null 2>&1 || die "systemd가 감지되지 않았습니다"
  command -v unzip   >/dev/null 2>&1 || { apt-get install -y unzip >/dev/null 2>&1 || dnf install -y unzip >/dev/null 2>&1 || die "unzip이 필요합니다"; }

  fetch_release
  local src="$TMP/unpack/artex-strike-${VERSION#v}-${PKG_ARCH}"
  [ -d "$src" ] || die "배포 패키지 구조 이상: $src를 찾을 수 없습니다"

  mkdir -p "$INSTALL_DIR"
  # 프로그램/skills 덮어쓰기; config.json / jwt.key / data는 zip에 포함되지 않아 보존됩니다.
  # 실행 중인 바이너리에 직접 cp하면 Linux에서 ETXTBSY("Text file busy")가 발생하므로
  # 같은 디렉터리에 임시 파일로 복사한 뒤 rename으로 교체합니다.
  for b in artex-strike artex-strike-hostd artex-strike-maint; do
    [ -f "$src/$b" ] || continue
    cp "$src/$b" "$INSTALL_DIR/.$b.new"
    chmod +x "$INSTALL_DIR/.$b.new"
    mv -f "$INSTALL_DIR/.$b.new" "$INSTALL_DIR/$b"
  done
  # 나머지 파일(skills / README / start.sh / config.example.json) 덮어쓰기
  for f in "$src"/*; do
    base="$(basename "$f")"
    case "$base" in artex-strike|artex-strike-hostd|artex-strike-maint) continue ;; esac
    cp -r "$f" "$INSTALL_DIR/"
  done
  chmod +x "$INSTALL_DIR/start.sh"
  ok "프로그램 준비 완료: $INSTALL_DIR/artex_strike"

  # 실행 사용자
  if ! id "$RUN_USER" >/dev/null 2>&1; then
    useradd --system --home "$INSTALL_DIR" --shell /usr/sbin/nologin "$RUN_USER"
    ok "시스템 사용자 $RUN_USER 생성 완료"
  fi
  chown -R "$RUN_USER:$RUN_USER" "$INSTALL_DIR"

  # PostgreSQL + config.json (최초 설치 시에만)
  if [ ! -f "$INSTALL_DIR/config.json" ]; then
    info "PostgreSQL 구성 중..."
    if ! command -v psql >/dev/null 2>&1; then
      # PostgreSQL은 필수 의존성이므로 설치 프록시가 있으면 apt/dnf에 반영합니다.
      if command -v apt-get >/dev/null 2>&1; then
        local PP=()
        [ -n "$INSTALL_PROXY" ] && PP=(-o "Acquire::http::Proxy=$INSTALL_PROXY" -o "Acquire::https::Proxy=$INSTALL_PROXY")
        apt-get "${PP[@]}" update -qq && apt-get "${PP[@]}" install -y postgresql
      elif command -v dnf >/dev/null 2>&1; then
        # dnf --setopt=proxy=""는 빈 주소 프록시로 오인되므로 프록시가 있을 때만 전달합니다.
        local DP=()
        [ -n "$INSTALL_PROXY" ] && DP=(--setopt=proxy="$INSTALL_PROXY")
        dnf "${DP[@]}" install -y postgresql-server && postgresql-setup --initdb
      else
        die "알 수 없는 패키지 관리자입니다. PostgreSQL을 수동으로 설치해 주세요"
      fi
      systemctl enable --now postgresql
    fi
    systemctl is-active --quiet postgresql || systemctl start postgresql
    local DB_PASS
    DB_PASS="$(head -c 18 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24)"
    # artex-strike 역할이 이미 존재하면 비밀번호를 새로 생성된 값으로 동기화합니다.
    # (기존 config.json이 없는 최초 설치 분기에서만 실행되므로 기존 설치의 비밀번호는 덮어쓰지 않습니다.)
    if sudo -u "$PG_SUPER" psql -tAc "SELECT 1 FROM pg_roles WHERE rolname='artex-strike'" | grep -q 1; then
      info "데이터베이스 역할 artex-strike이 이미 존재합니다. 비밀번호를 동기화합니다"
      sudo -u "$PG_SUPER" psql -c "ALTER ROLE artex-strike LOGIN PASSWORD '$DB_PASS'" >/dev/null
    else
      sudo -u "$PG_SUPER" psql -c "CREATE ROLE artex-strike LOGIN PASSWORD '$DB_PASS'"
    fi
    sudo -u "$PG_SUPER" psql -tAc "SELECT 1 FROM pg_database WHERE datname='artex-strike'" | grep -q 1 \
      || sudo -u "$PG_SUPER" createdb -O artex-strike artex-strike
    cat > "$INSTALL_DIR/config.json" <<JSON
{
  "database": {
    "host": "127.0.0.1",
    "port": 5432,
    "user": "artex-strike",
    "password": "$DB_PASS",
    "dbname": "artex-strike",
    "sslmode": "disable"
  }$UI_JSON
}
JSON
    chown "$RUN_USER:$RUN_USER" "$INSTALL_DIR/config.json"
    chmod 600 "$INSTALL_DIR/config.json"
    ok "데이터베이스 artex-strike 준비 완료 (비밀번호가 config.json에 기록됨, 권한 600)"
  else
    ok "기존 config.json 유지 (업그레이드 시 덮어쓰지 않음)"
  fi

  # systemd 유닛 (보안 강화판: 보안을 유지하면서도 침투 도구 실행을 방해하지 않도록 조정)
  #
  # - ProtectSystem=strict에는 ReadWritePaths가 필수입니다(없으면 data 디렉터리 쓰기 및 원클릭 업데이트 불가).
  # - MemoryDenyWriteExecute=true는 nuclei(Go sonic 로더의 mprotect(PROT_EXEC))가 즉시 panic하므로 설정하지 않습니다.
  # - masscan / nmap -sS의 raw socket을 위해 CAP_NET_RAW와 AF_PACKET을 허용합니다.
  # - SystemCallErrorNumber=EPERM으로 허용 외 syscall을 SIGSYS 종료 대신 깔끔하게 거부합니다.
  # - Environment=HOME=${INSTALL_DIR}: ProtectHome 환경에서도 nuclei 템플릿/캐시 기록이 가능하도록 합니다.
  # 참고: --dir가 /home 또는 /root 하위라면 ProtectHome=true가 경로를 숨기므로 해당 항목을 제거해야 합니다.
  #
  # 리소스 가드레일: 물리 메모리 65%/80%, CPU 80% 기준으로 MemoryHigh/MemoryMax/CPUQuota/TasksMax를 설정합니다.
  RES_MEM_TOTAL_MB=$(awk '/^MemTotal:/{printf "%d", $2/1024}' /proc/meminfo 2>/dev/null || true)
  RES_CPU_CORES=$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || true)
  if ! RESOURCE_LIMITS=$(build_resource_limits "$RES_MEM_TOTAL_MB" "$RES_CPU_CORES"); then
    die "리소스 가드레일 인자가 잘못되었습니다: ARTEX_MEM_HIGH / ARTEX_MEM_MAX / ARTEX_CPU_QUOTA / ARTEX_TASKS_MAX를 확인하세요"
  fi
  # 덮어쓰기 전에 기존 unit이 모든 인터페이스를 리슨하는지 확인
  warn_legacy_exposure
  cat > "/etc/systemd/system/${SERVICE}.service" <<UNIT
[Unit]
Description=ARTEX - AI Autonomous Penetration Testing System
Documentation=https://github.com/${REPO}
After=network-online.target postgresql.service
Wants=network-online.target postgresql.service
# 반복 실패 시 무한 재시작 대신 systemd가 failed 상태로 판정하도록 제한합니다.
StartLimitIntervalSec=600
StartLimitBurst=4

[Service]
Type=simple
User=${RUN_USER}
WorkingDirectory=${INSTALL_DIR}
Environment=HOME=${INSTALL_DIR}
ExecStart=${INSTALL_DIR}/start.sh -addr ${LISTEN_ADDR} -proxy ${PROXY_ADDR}
# 설치 프록시: 호스트 환경 페이지의 원클릭 설치 및 백그라운드 인텔리전스 동기화용.
# hostd는 독립 프로세스이므로 별도 유닛에도 동일하게 설정합니다.
${INSTALL_PROXY_ENV}
Restart=always
RestartSec=5
# 점진적 재시작 백오프(systemd 254+; 구버전은 알 수 없는 키를 무시하고 고정 RestartSec 사용)
RestartSteps=5
RestartMaxDelaySec=120
# 리소스 가드레일 (MemoryHigh는 회수 유도, MemoryMax 초과 시 OOM이 본 서비스만 종료)
${RESOURCE_LIMITS}
# 보안 강화
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ReadWritePaths=${INSTALL_DIR}
ProtectHome=true
ProtectControlGroups=true
ProtectKernelModules=true
ProtectKernelTunables=true
RestrictNamespaces=true
RestrictRealtime=true
LockPersonality=true
# AF_PACKET/AF_NETLINK: masscan 및 nmap의 raw socket에 필요
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_PACKET AF_NETLINK
SystemCallFilter=@system-service
SystemCallErrorNumber=EPERM
# root는 아니지만 스캔에 필요한 최소 권한(raw socket 및 특권 포트 바인딩)을 부여합니다.
CapabilityBoundingSet=CAP_NET_RAW CAP_NET_ADMIN CAP_NET_BIND_SERVICE
AmbientCapabilities=CAP_NET_RAW CAP_NET_ADMIN CAP_NET_BIND_SERVICE

[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  systemctl enable "$SERVICE" 2>/dev/null || true
  # 업그레이드 시 이미 실행 중인 서비스에 새 바이너리를 적용하려면 명시적 restart가 필요합니다.
  systemctl restart "$SERVICE"
  ok "systemd 서비스 시작 완료 (${SERVICE})"

  # 내장 MCP 서버(Shodan 자산 매핑) 확인 및 uv 준비
  if [ -d "$INSTALL_DIR/mcp-servers/shodan" ]; then
    ok "내장 MCP 서버 설치됨 ($INSTALL_DIR/mcp-servers/shodan)"
  fi
  ensure_uv

  if [ "$WITH_INSTALLER" = "1" ]; then install_hostd; fi
}

# ── 런타임 설정에 프록시 저장 ─────────────────────────
# 설치 시 프록시는 스크립트 자체에만 적용되며, 웹「시스템 → 호스트 환경」의 원클릭 설치와
# 백그라운드 인텔리전스 동기화는 DB의 install_proxy 설정을 사용합니다.
# 관리자 비밀번호는 첫 접속 시 사용자가 설정하므로 HTTP API 대신 DB settings 테이블에 직접 UPSERT합니다.
# ══════════════════════════════════════════════════
# 바이너리 배포 · macOS (launchd + Homebrew PostgreSQL)
# ══════════════════════════════════════════════════
# Linux 버전과의 차이점:
#   - 패키지 관리자: apt/dnf → Homebrew (postgresql@16 formula 사용, 현재 사용자가 슈퍼유저)
#   - 서비스 관리: systemd → launchd (LaunchAgents plist로 start.sh 실행, KeepAlive)
#   - artex-strike-hostd 미설치, 시스템 사용자 미생성, 전 과정 현재 사용자 권한(sudo 불필요)
deploy_binary_darwin(){
  # Homebrew가 없으면 공식 설치 스크립트로 설치
  if ! command -v brew >/dev/null 2>&1; then
    warn "Homebrew가 감지되지 않았습니다. 먼저 설치합니다 (비밀번호 입력 또는 Enter 확인이 필요할 수 있음)..."
    /bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"       || die "Homebrew 설치에 실패했습니다. 수동으로 설치한 뒤 이 스크립트를 다시 실행하세요"
    eval "$(/opt/homebrew/bin/brew shellenv 2>/dev/null || true)"
    eval "$(/usr/local/bin/brew shellenv 2>/dev/null || true)"
  fi
  command -v brew >/dev/null 2>&1 || die "brew를 사용할 수 없습니다 (PATH에 포함되어 있나요?)"
  local BREW_PREFIX
  BREW_PREFIX="$(brew --prefix)"
  export PATH="$BREW_PREFIX/bin:$BREW_PREFIX/opt/postgresql@16/bin:$PATH"

  command -v unzip >/dev/null 2>&1 || brew install unzip >/dev/null 2>&1 || die "unzip이 필요합니다"

  # PostgreSQL 16 (필수 의존성). 다른 psql과 혼동하지 않도록 formula 설치 여부로 판단합니다.
  if ! brew list --formula 2>/dev/null | grep -q "^postgresql@16$"; then
    info "PostgreSQL 16 설치 중 (brew, 최초 설치 시 몇 분 소요)..."
    brew install postgresql@16 || die "postgresql@16 설치 실패"
  fi
  export PATH="$BREW_PREFIX/opt/postgresql@16/bin:$PATH"
  command -v psql >/dev/null 2>&1 || die "PATH에서 psql을 찾을 수 없습니다 (postgresql@16은 keg-only이며 스크립트가 PATH에 추가했으나 확인 실패)"
  if ! brew services list 2>/dev/null | grep -q "postgresql@16.*started"; then
    info "PostgreSQL 서비스 시작 중 (brew services = launchd)..."
    brew services start postgresql@16 || die "PostgreSQL 시작 실패"
  fi
  local i
  for i in $(seq 1 30); do pg_isready -q >/dev/null 2>&1 && break; sleep 2; done
  pg_isready -q >/dev/null 2>&1 || die "PostgreSQL이 60초 내에 준비되지 않았습니다 (brew services list로 상태 확인)"
  ok "PostgreSQL 준비 완료"
  # psql에 -d를 주지 않으면 현재 사용자 이름의 DB에 접속하려 하므로 postgres로 고정합니다.
  export PGDATABASE=postgres

  fetch_release
  local src="$TMP/unpack/artex-strike-${VERSION#v}-${PKG_ARCH}"
  [ -d "$src" ] || die "배포 패키지 구조 이상: $src를 찾을 수 없습니다"

  mkdir -p "$INSTALL_DIR"
  for b in artex-strike artex-strike-hostd artex-strike-maint; do
    [ -f "$src/$b" ] || continue
    cp "$src/$b" "$INSTALL_DIR/.$b.new"
    chmod +x "$INSTALL_DIR/.$b.new"
    mv -f "$INSTALL_DIR/.$b.new" "$INSTALL_DIR/$b"
  done
  local f base
  for f in "$src"/*; do
    base="$(basename "$f")"
    case "$base" in artex-strike|artex-strike-hostd|artex-strike-maint) continue ;; esac
    cp -r "$f" "$INSTALL_DIR/"
  done
  chmod +x "$INSTALL_DIR/start.sh"
  ok "프로그램 준비 완료: $INSTALL_DIR/artex_strike"

  # config.json (최초 설치 시에만; 업그레이드 시 덮어쓰지 않음)
  if [ ! -f "$INSTALL_DIR/config.json" ]; then
    local DB_PASS
    DB_PASS="$(head -c 18 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24)"
    # brew의 PostgreSQL 슈퍼유저는 현재 사용자이므로 sudo -u postgres 불필요
    if psql -tAc "SELECT 1 FROM pg_roles WHERE rolname='artex-strike'" 2>/dev/null | grep -q 1; then
      info "데이터베이스 역할 artex-strike이 이미 존재합니다. 비밀번호를 동기화합니다"
      psql -c "ALTER ROLE artex-strike LOGIN PASSWORD '$DB_PASS'" >/dev/null
    else
      psql -c "CREATE ROLE artex-strike LOGIN PASSWORD '$DB_PASS'" >/dev/null
    fi
    psql -tAc "SELECT 1 FROM pg_database WHERE datname='artex-strike'" 2>/dev/null | grep -q 1       || createdb -O artex-strike artex-strike
    cat > "$INSTALL_DIR/config.json" <<JSON
{
  "database": {
    "host": "127.0.0.1",
    "port": 5432,
    "user": "artex-strike",
    "password": "$DB_PASS",
    "dbname": "artex-strike",
    "sslmode": "disable"
  }$UI_JSON
}
JSON
    chmod 600 "$INSTALL_DIR/config.json"
    ok "데이터베이스 artex-strike 준비 완료 (비밀번호가 config.json에 기록됨, 권한 600)"
  else
    ok "기존 config.json 유지 (업그레이드 시 덮어쓰지 않음)"
  fi

  # launchd 사용자 수준 서비스 (부팅 시 자동 실행 + KeepAlive 크래시 복구)
  # set -u 환경에서 같은 줄 local 참조로 인한 unbound variable을 피하기 위해 분리 선언합니다.
  local PLIST_LABEL="com.artex-strike"
  local PLIST_DIR="$HOME/Library/LaunchAgents"
  local PLIST="$PLIST_DIR/$PLIST_LABEL.plist"
  mkdir -p "$PLIST_DIR"
  # 덮어쓰기 전에 기존 plist 검사 (구버전은 -addr 없음 = 기본 :8787)
  warn_legacy_exposure
  cat > "$PLIST" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>$PLIST_LABEL</string>
  <key>ProgramArguments</key>
  <array>
    <string>/bin/sh</string>
    <string>$INSTALL_DIR/start.sh</string>
    <string>-addr</string>
    <string>$LISTEN_ADDR</string>
    <string>-proxy</string>
    <string>$PROXY_ADDR</string>
  </array>
  <key>WorkingDirectory</key><string>$INSTALL_DIR</string>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>$INSTALL_DIR/artex_strike.launchd.log</string>
  <key>StandardErrorPath</key><string>$INSTALL_DIR/artex_strike.launchd.log</string>
</dict>
</plist>
PLIST
  launchctl bootout "gui/$(id -u)/$PLIST_LABEL" 2>/dev/null || true
  launchctl bootstrap "gui/$(id -u)" "$PLIST" || die "launchd 등록 실패 ($PLIST)"
  ok "launchd 서비스 등록 완료 (부팅 시 자동 실행, 크래시 시 자동 재시작)"

  info "선택 의존성 (필요 시 수동 설치, 핵심 기능에는 영향 없음):"
  info "  brew install libreoffice --cask   # Word/증거 렌더링 (설치 후 ln -sf "/Applications/LibreOffice.app/Contents/MacOS/soffice" "$BREW_PREFIX/bin/soffice")"
  info "  brew install poppler imagemagick  # PDF/이미지 미리보기"
  info "  brew install nmap sqlmap nuclei ffuf ...  # 침투 도구는 필요 시 설치하며 미설치 항목은「호스트 환경」페이지에 표시됩니다"
}

persist_install_proxy(){
  [ -n "$INSTALL_PROXY" ] || return 0
  [ -f "$INSTALL_DIR/config.json" ] || { warn "config.json을 찾을 수 없어 런타임 프록시 기록을 건너뜁니다"; return 0; }
  command -v psql >/dev/null 2>&1 || { warn "psql이 없어 런타임 프록시 기록을 건너뜁니다"; return 0; }

  # 전체 DB 기록 과정을 Python에서 처리해 bash eval/heredoc 및 psql -c 변수 치환 문제를 방지합니다.
  if python3 - "$INSTALL_DIR/config.json" "$INSTALL_PROXY" <<'PYEOF'
import json, os, subprocess, sys

cfg_path, proxy = sys.argv[1], sys.argv[2]
try:
    d = json.load(open(cfg_path)).get("database", {}) or {}
except Exception:
    d = {}
host = str(d.get("host") or "127.0.0.1")
port = str(d.get("port") or 5432)
user = str(d.get("user") or "artex-strike")
dbname = str(d.get("dbname") or "artex-strike")
password = str(d.get("password") or "")

# SQL 문자열 리터럴 이스케이프(작은따옴표 이중화). 프록시 주소는 이미 URL 형식 검증을 통과했습니다.
lit = "'" + proxy.replace("'", "''") + "'"
sql = ("INSERT INTO settings(key, value) VALUES ('install_proxy', %s) "
       "ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()" % lit)

env = dict(os.environ)
if password:
    env["PGPASSWORD"] = password
p = subprocess.run(
    ["psql", "-h", host, "-p", port, "-U", user, "-d", dbname,
     "-v", "ON_ERROR_STOP=1", "-c", sql],
    env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
)
sys.exit(p.returncode)
PYEOF
  then
    ok "런타임 설치 프록시가 저장되었습니다 (호스트 환경 페이지의 원클릭 설치에서 사용됨)"
  else
    warn "런타임 설치 프록시 저장에 실패했습니다. 웹「시스템 → 호스트 환경」페이지에서 수동으로 입력해 주세요"
  fi
}

# ── 권한 설치 보조 데몬 artex-strike-hostd ─────────────────────
# 메인 서비스 유닛은 NoNewPrivileges + ProtectSystem=strict로 권한 상승과 /usr 쓰기가 불가하므로
# 원클릭 설치를 위해 별도 root 보조 데몬을 사용합니다. Unix socket만 리슨하며
# hosttools의 화이트리스트 도구 ID만 허용하고 임의 명령은 받지 않습니다.
install_hostd(){
  if [ ! -f "$INSTALL_DIR/artex-strike-hostd" ]; then
    warn "배포 패키지에 artex-strike-hostd가 없습니다 (구버전 패키지). 건너뜁니다. 환경 점검은 가능하나 원클릭 설치는 사용할 수 없습니다"
    return 0
  fi
  # 실행 중인 바이너리 교체 시 ETXTBSY를 피하기 위해 임시 파일 생성 후 rename
  install -m 0755 "$INSTALL_DIR/artex-strike-hostd" /usr/local/bin/.artex-strike-hostd.new
  mv -f /usr/local/bin/.artex-strike-hostd.new /usr/local/bin/artex-strike-hostd
  cat > "/etc/systemd/system/${SERVICE}-hostd.service" <<UNIT
[Unit]
Description=ARTEX host tool installer (privileged helper)
Documentation=https://github.com/${REPO}
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=root
ExecStart=/usr/local/bin/artex-strike-hostd -socket /run/artex_strike/hostd.sock -socket-group ${RUN_USER}
${INSTALL_PROXY_ENV}
Restart=always
RestartSec=5
# 점진적 재시작 백오프(메인 서비스 유닛과 동일; 구버전 systemd는 알 수 없는 키 무시)
RestartSteps=5
RestartMaxDelaySec=120
# /run/artex_strike은 systemd가 생성/정리하며 소켓 권한은 0660 root:${RUN_USER}로 조정됩니다.
RuntimeDirectory=artex-strike
RuntimeDirectoryMode=0755
# ACME 임시 허용 lease를 hostd 재시작 이후에도 유지하기 위한 상태 디렉터리(hostd/firewall.go 참고)
StateDirectory=artex-strike-hostd
StateDirectoryMode=0700
# apt/dnf 실행 및 /usr/local/bin 쓰기가 필요하므로 루트를 읽기 전용으로 잠그지 않습니다.
# NoNewPrivileges를 의도적으로 설정하지 않음: 설정 시 apt가 _apt 사용자로 권한을 낮출 때
# CAP_SETUID/CAP_SETGID가 제거되어 실패합니다. 실제 보안 경계는 소켓 권한 + 코드 내 화이트리스트입니다.
PrivateTmp=true
ProtectHome=true
ProtectClock=true
ProtectHostname=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictNamespaces=true
RestrictRealtime=true
# AF_NETLINK는 ufw/firewalld/nft 규칙 변경에 필수입니다.
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
LockPersonality=true
# dpkg가 패키지의 임의 maintainer 스크립트를 실행하므로 SystemCallFilter는 의도적으로 미설정합니다.
CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE CAP_DAC_READ_SEARCH CAP_FOWNER CAP_FSETID CAP_KILL CAP_SETGID CAP_SETUID CAP_SETPCAP CAP_NET_BIND_SERVICE CAP_NET_RAW CAP_NET_ADMIN CAP_SYS_CHROOT CAP_MKNOD CAP_AUDIT_WRITE CAP_SETFCAP
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  systemctl enable "${SERVICE}-hostd" 2>/dev/null || true
  # 이미 실행 중일 때도 새 바이너리를 반영하도록 명시적 restart
  systemctl restart "${SERVICE}-hostd"
  ok "설치 보조 데몬 시작 완료 (${SERVICE}-hostd) → socket /run/artex_strike/hostd.sock"
}

# ══════════════════════════════════════════════════
# Docker 배포
# ══════════════════════════════════════════════════
deploy_docker(){
  command -v docker >/dev/null 2>&1 || die "docker가 감지되지 않았습니다 (설치 안내: https://docs.docker.com/engine/install/)"
  docker compose version >/dev/null 2>&1 || die "docker compose 플러그인이 감지되지 않았습니다 (docker-compose-plugin 설치 필요)"
  docker info >/dev/null 2>&1 || die "Docker 데몬이 실행 중이 아닙니다 (systemctl start docker)"
  command -v unzip >/dev/null 2>&1 || { apt-get install -y unzip >/dev/null 2>&1 || dnf install -y unzip >/dev/null 2>&1 || die "unzip이 필요합니다"; }

  # skills를 컨테이너에 마운트: 빈 디렉터리 마운트 시 이미지 내 /app/skills가 가려지므로 배포 패키지에서 먼저 복사합니다.
  fetch_release
  local src="$TMP/unpack/artex-strike-${VERSION#v}-${PKG_ARCH}"
  mkdir -p "$INSTALL_DIR/data" "$INSTALL_DIR/skills"
  if [ ! -f "$INSTALL_DIR/skills/.keep" ] && [ -z "$(ls -A "$INSTALL_DIR/skills" 2>/dev/null)" ]; then
    [ -d "$src/skills" ] && cp -r "$src/skills/." "$INSTALL_DIR/skills/"
  fi
  touch "$INSTALL_DIR/skills/.keep"

  # .env (최초 설치 시 랜덤 PG 비밀번호 생성; 업그레이드 시 덮어쓰지 않음)
  if [ ! -f "$INSTALL_DIR/.env" ]; then
    local PG_PASS
    PG_PASS="$(head -c 18 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24)"
    cat > "$INSTALL_DIR/.env" <<ENV
POSTGRES_USER=artex_strike
POSTGRES_PASSWORD=$PG_PASS
POSTGRES_DB=artex_strike
ARTEX_IMAGE=$IMAGE
ARTEX_TAG=$VERSION
ARTEX_INSTALL_PROXY=$INSTALL_PROXY
ENV
    chmod 600 "$INSTALL_DIR/.env"
    ok "$INSTALL_DIR/.env 생성 완료 (랜덤 DB 비밀번호 포함, 권한 600)"
  else
    ok "기존 .env 유지 (업그레이드 시 덮어쓰지 않음)"
    # 프록시 설정은 업그레이드 시에도 현재 설치 옵션에 맞게 동기화합니다.
    if [ -n "$INSTALL_PROXY" ]; then
      if grep -q '^ARTEX_INSTALL_PROXY=' "$INSTALL_DIR/.env"; then
        sed -i "s|^ARTEX_INSTALL_PROXY=.*|ARTEX_INSTALL_PROXY=$INSTALL_PROXY|" "$INSTALL_DIR/.env"
      else
        printf 'ARTEX_INSTALL_PROXY=%s\n' "$INSTALL_PROXY" >> "$INSTALL_DIR/.env"
      fi
      ok ".env의 설치 프록시를 동기화했습니다"
    fi
  fi

  local PROXY_PORT="${PROXY_ADDR##*:}"
  # 호스트 게시 주소: PUBLISH_HOST가 비어 있으면 모든 인터페이스(--listen=:PORT와 동일)
  local PORTMAP
  PORTMAP="$(compose_portmap "$LISTEN_PORT" "$PUBLISH_HOST")"
  # 덮어쓰기 전에 기존 compose의 전체 인터페이스 노출 여부 확인
  warn_legacy_exposure
  cat > "$INSTALL_DIR/docker-compose.yml" <<COMPOSE
# install.sh에 의해 생성됨. 데이터는 ./data, skills는 ./skills, 데이터베이스는 pgdata 볼륨에 저장됩니다.
services:
  postgres:
    image: postgres:16-alpine
    environment:
      POSTGRES_USER: \${POSTGRES_USER:-artex-strike}
      POSTGRES_PASSWORD: \${POSTGRES_PASSWORD:?.env 파일에 POSTGRES_PASSWORD를 설정하세요}
      POSTGRES_DB: \${POSTGRES_DB:-artex-strike}
    volumes:
      - pgdata:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U \${POSTGRES_USER:-artex-strike} -d \${POSTGRES_DB:-artex-strike}"]
      interval: 5s
      timeout: 3s
      retries: 10
    restart: unless-stopped

  artex-strike:
    image: \${ARTEX_IMAGE}:\${ARTEX_TAG}
    depends_on:
      postgres:
        condition: service_healthy
    environment:
      ARTEX_PG_DSN: postgres://\${POSTGRES_USER:-artex-strike}:\${POSTGRES_PASSWORD}@postgres:5432/\${POSTGRES_DB:-artex-strike}?sslmode=disable
      ANTHROPIC_API_KEY: \${ANTHROPIC_API_KEY:-}
      OPENAI_API_KEY: \${OPENAI_API_KEY:-}
      ARTEX_LLM_PROVIDER: \${ARTEX_LLM_PROVIDER:-}
      ARTEX_LLM_MODEL: \${ARTEX_LLM_MODEL:-}
      ARTEX_LLM_BASE_URL: \${ARTEX_LLM_BASE_URL:-}
      ARTEX_LLM_PROXY: \${ARTEX_LLM_PROXY:-}
      # 업데이트 전용 프록시: 버전 확인/패키지 다운로드/hostd 업그레이드에만 적용됩니다.
      # 비어 있으면 설치 프록시 → 전역 프록시 → 직접 연결 순으로 폴백합니다.
      ARTEX_UPDATE_PROXY: \${ARTEX_UPDATE_PROXY:-}
      # 설치 프록시: 호스트 환경 페이지의 원클릭 설치 및 백그라운드 인텔리전스 동기화용.
      ARTEX_INSTALL_PROXY: \${ARTEX_INSTALL_PROXY:-}
    ports:
      - "${PORTMAP}"
      - "127.0.0.1:${PROXY_PORT}:8788"
      # 콜백 포트 매핑(필요 시 주석 해제): 컨테이너 내 MSF/listener가 리슨하는 포트를 호스트에 매핑해야
      # agent가 reverse shell을 수신할 수 있습니다. 예:
      # - "4444-4450:4444-4450"
    volumes:
      - ./data:/app/data
      - ./skills:/app/skills
    restart: unless-stopped

volumes:
  pgdata:
COMPOSE

  ok "$INSTALL_DIR/docker-compose.yml 생성 완료"
  info "이미지 $IMAGE:$VERSION 풀링 중..."
  ( cd "$INSTALL_DIR" && docker compose pull )
  ( cd "$INSTALL_DIR" && docker compose up -d )
  ok "컨테이너 시작 완료"
}

# ── --with-tools: 호스트 침투 도구 ───────────────────
install_tools(){
  if [ "$MODE" = "docker" ]; then
    warn "Docker 방식에서는 도구가 이미지에 고정되어 있어 런타임에 설치되지 않습니다."
    warn "추가 도구가 필요하면 공식 이미지를 기반으로 커스텀 빌드하거나 --mode=binary를 사용하세요."
    return 0
  fi
  info "주요 침투 도구 설치 중 (시스템 저장소)..."
  local APT_PROXY=() DNF_PROXY=()
  if [ -n "$INSTALL_PROXY" ]; then
    APT_PROXY=(-o "Acquire::http::Proxy=$INSTALL_PROXY" -o "Acquire::https::Proxy=$INSTALL_PROXY")
    DNF_PROXY=(--setopt=proxy="$INSTALL_PROXY")
  fi
  if command -v apt-get >/dev/null 2>&1; then
    export DEBIAN_FRONTEND=noninteractive
    apt-get "${APT_PROXY[@]}" update -qq || warn "apt update 실패, 계속 시도합니다"
    # seclists는 별도 clone(install_wordlists); 나머지는 그룹 단위로 먼저 설치하고 실패 시 개별 재시도합니다.
    # imagemagick: 보고서 증거 이미지/워터마크; libreoffice + poppler-utils: 문서 증거 미리보기 렌더링.
    APT_FAIL_COUNT=0
    apt_install() {
      apt-get "${APT_PROXY[@]}" install -y "$@" >/dev/null 2>&1 && return 0
      local p
      for p in "$@"; do
        apt-get "${APT_PROXY[@]}" install -y "$p" >/dev/null 2>&1 \
          || { warn "  apt 패키지 누락: $p"; APT_FAIL_COUNT=$((APT_FAIL_COUNT+1)); }
      done
    }
    apt_install_failures() { printf %s "$APT_FAIL_COUNT"; }
    # 핵심 기본 패키지 우선 설치; 2개 초과 실패 시 미러 페일오버 제안
    if [ "$TOOLS_BASE" = "1" ]; then
      apt_install git jq perl ruby ca-certificates curl wget unzip openssl openssh-client netcat-openbsd
      local base_fail
      base_fail="$(apt_install_failures)"
      if [ "${base_fail:-0}" -gt 2 ] 2>/dev/null; then
        if apt_mirror_failover_offer; then
          apt_install git jq perl ruby ca-certificates curl wget unzip openssl openssh-client netcat-openbsd
        fi
      fi
    fi
    # 침투 도구 그룹
    if [ "$TOOLS_PENTEST" = "1" ]; then
      apt_install nmap masscan sqlmap hydra whatweb nikto gobuster ffuf john \
        dnsutils whois nodejs npm python3-impacket gitleaks imagemagick \
        hashcat testssl.sh default-jre-headless apktool adb aapt awscli tcpdump sshuttle
    fi
    # 문서 렌더링 그룹 (용량이 커서 별도 그룹으로 분리)
    if [ "$TOOLS_DOCS" = "1" ]; then
      apt_install libreoffice-writer libreoffice-calc libreoffice-impress poppler-utils
    fi
  elif command -v dnf >/dev/null 2>&1; then
    dnf "${DNF_PROXY[@]}" install -y nmap masscan sqlmap hydra whatweb nikto john nmap-ncat bind-utils unzip \
      nodejs python3-impacket ImageMagick hashcat openssl tcpdump \
      libreoffice-writer libreoffice-calc libreoffice-impress poppler-utils \
      || warn "일부 dnf 패키지가 누락되었습니다. 사용 가능한 항목은 설치되었습니다"
  else
    warn "알 수 없는 패키지 관리자입니다. 시스템 저장소 도구 설치를 건너뜁니다"
  fi
  ok "시스템 저장소 도구 설치 완료"

  # 비시스템 저장소 도구(Go 계열 / GitHub Release), 미설치 항목은 웹「시스템 → 호스트 환경」에서 추가 가능
  if [ "$TOOLS_GITHUB" = "1" ]; then
    install_github_tools
    install_wordlists
    install_pip_tools
    install_browser_mcp
    install_fonts
  else
    info "경량 모드: GitHub 계열 도구/사전/pip/브라우저 MCP 건너뜀 (웹「호스트 환경」페이지에서 언제든 추가 설치 가능)"
  fi
  # catalog 사전 설치: hostd가 92개 도구 카탈로그에서 미설치 항목을 보충(웹 원클릭 설치와 동일 목록)
  if [ "$TOOLS_CATALOG" = "1" ]; then
    install_catalog_tools
  else
    info "경량 모드: catalog 사전 설치 건너뜀 (웹「호스트 환경」페이지에서 언제든 원클릭 설치 가능)"
  fi
}

# ── catalog 사전 설치: hostd의 화이트리스트 레시피와 직렬 큐 재사용 ──────────
# 마지막 단계에 배치해 apt 기본 패키지 및 GitHub 도구가 설치되지 않은 항목만 멱등적으로 보충합니다.
install_catalog_tools(){
  local bin="/usr/local/bin/artex-strike-hostd"
  if [ ! -x "$bin" ]; then
    warn "  artex-strike-hostd가 설치되지 않아 catalog 사전 설치를 건너뜁니다 (웹에서는 원클릭 설치 가능)"
    return 0
  fi
  info "catalog 기준으로 누락 도구 사전 설치 중 (최초 실행 시 시간이 걸릴 수 있음)..."
  local was_active=0
  if systemctl is-active --quiet artex-strike-hostd 2>/dev/null; then
    was_active=1
    systemctl stop artex-strike-hostd 2>/dev/null || true
  fi
  # 불안정 네트워크를 고려해 실패 항목을 최대 3회 자동 재시도합니다(이미 설치된 항목은 건너뜀).
  local attempt ok_any=0
  for attempt in 1 2 3; do
    if "$bin" -install-all; then
      ok "catalog 도구 사전 설치 완료"
      ok_any=1
      break
    fi
    if [ "$attempt" -lt 3 ]; then
      warn "catalog 사전 설치 ${attempt}회차에 실패 항목이 있습니다. 30초 후 재시도합니다…"
      sleep 30
    fi
  done
  if [ "$ok_any" != "1" ]; then
    warn "catalog 도구 사전 설치에 일부 실패 항목이 남았습니다. 웹「시스템 → 호스트 환경」에서 개별 재시도할 수 있습니다"
  fi
  [ "$was_active" = "1" ] && systemctl start artex-strike-hostd 2>/dev/null || true
}

# ── 공문서 글꼴: 보고서 PDF 렌더링용 ────────────────────────
# docx에는 글꼴이 내장되어 있으나 LibreOffice로 PDF 변환 시 시스템 글꼴을 참조합니다.
# 다운로드 실패 시 경고만 출력하며 Word 내보내기에는 영향을 주지 않습니다.
install_fonts(){
  local dir="/usr/share/fonts/gongwen"
  mkdir -p "$dir" || { warn "$dir 디렉터리를 생성할 수 없어 글꼴 설치를 건너뜁니다"; return 0; }
  local base="https://raw.githubusercontent.com/${REPO}/main/report/fonts"
  local f
  for f in fangsong_gb2312.ttf kaiti_gb2312.ttf fzxiaobiaosong_gbk.ttf; do
    if [ ! -s "$dir/$f" ]; then
      "${CURL[@]}" -fsSL "$base/$f" -o "$dir/$f" >/dev/null 2>&1         || { rm -f "$dir/$f"; warn "  글꼴 $f 다운로드 실패 (로컬 docx→PDF 변환에만 영향)"; }
    fi
  done
  # 증거 이미지 워터마크(magick)용 한글 글꼴: 이미지 하단 파일명이 한글이면 글꼴이 없을 때 □로 깨진다.
  # best-effort apt 설치(미설치/실패는 워터마크 외 기능에 영향 없음). Debian/Ubuntu 계열만 대상.
  if command -v apt-get >/dev/null 2>&1 && ! fc-list 2>/dev/null | grep -qi nanum; then
    apt-get install -y --no-install-recommends fonts-nanum >/dev/null 2>&1 || true
  fi
  command -v fc-cache >/dev/null 2>&1 && fc-cache -f "$dir" >/dev/null 2>&1 || true
  ok "보고서 글꼴 준비 완료 ($dir)"
}

# ── GitHub Release 단일 파일 도구 ───────────────────
# 테이블 기반: repo|자산명 템플릿|바이너리명.
# 플레이스홀더: {ver}(v 제외) {verv}(v 포함) {arch}(amd64/arm64) {arch2}(x86_64/aarch64) {arch3}(x86/arm) {arch4}(x64/arm64).
install_github_tools(){
  local GOBIN_DIR="/usr/local/bin"
  local arch="amd64" arch2="x86_64" arch3="x86" arch4="x64" lin="x86_64"
  if [ "$ARCH" = "aarch64" ]; then
    arch="arm64"; arch2="aarch64"; arch3="arm"; arch4="arm64"; lin="arm64"
  fi

  # repo|자산 템플릿|바이너리명
  local specs="
projectdiscovery/nuclei|nuclei_{ver}_linux_{arch}.zip|nuclei
projectdiscovery/httpx|httpx_{ver}_linux_{arch}.zip|httpx
projectdiscovery/subfinder|subfinder_{ver}_linux_{arch}.zip|subfinder
projectdiscovery/naabu|naabu_{ver}_linux_{arch}.zip|naabu
projectdiscovery/dnsx|dnsx_{ver}_linux_{arch}.zip|dnsx
projectdiscovery/katana|katana_{ver}_linux_{arch}.zip|katana
projectdiscovery/tlsx|tlsx_{ver}_linux_{arch}.zip|tlsx
projectdiscovery/notify|notify_{ver}_linux_{arch}.zip|notify
projectdiscovery/interactsh|interactsh-client_{ver}_linux_{arch}.zip|interactsh-client
gitleaks/gitleaks|gitleaks_{ver}_linux_{arch4}.tar.gz|gitleaks
jpillora/chisel|chisel_{ver}_linux_{arch}.gz|chisel
OWASP/Amass|amass_linux_{arch}.tar.gz|amass
hahwul/dalfox|dalfox-{verv}-linux-{arch2}.tar.gz|dalfox
epi052/feroxbuster|{arch2}-linux-feroxbuster.tar.gz|feroxbuster
OJ/gobuster|gobuster_Linux_{lin}.tar.gz|gobuster
JaewonB37/Artex-Strike|killwxapkg_linux_{arch}|killwxapkg
"
  local spec repo tmpl bin tag ver url asset file tmpd
  for spec in $specs; do
    repo="$(printf '%s' "$spec" | cut -d'|' -f1)"
    tmpl="$(printf '%s' "$spec" | cut -d'|' -f2)"
    bin="$(printf '%s' "$spec" | cut -d'|' -f3)"
    if command -v "$bin" >/dev/null 2>&1; then
      ok "  $bin 이미 존재함"
      continue
    fi
    tag="$("${CURL[@]}" "https://api.github.com/repos/$repo/releases/latest" \
      | grep -oE '"tag_name": *"[^"]+"' | head -1 | cut -d'"' -f4)" || tag=""
    if [ -z "$tag" ]; then
      warn "  $bin 최신 버전을 확인할 수 없습니다 (GitHub API 제한, --install-proxy 추가 가능)"
      continue
    fi
    ver="${tag#v}"
    asset="$tmpl"
    asset="${asset//\{ver\}/$ver}"
    asset="${asset//\{verv\}/$tag}"
    asset="${asset//\{arch\}/$arch}"
    asset="${asset//\{arch2\}/$arch2}"
    asset="${asset//\{arch3\}/$arch3}"
    asset="${asset//\{arch4\}/$arch4}"
    asset="${asset//\{lin\}/$lin}"
    url="https://github.com/$repo/releases/download/${tag}/${asset}"
    file="$TMP/$(basename "$asset")"
    tmpd="$TMP/ghtool"
    rm -rf "$tmpd"; mkdir -p "$tmpd"
    if ! "${CURL[@]}" "$url" -o "$file"; then
      warn "  $bin 다운로드 실패 ($url, --install-proxy로 프록시 지정 가능)"
      rm -rf "$file" "$tmpd"
      continue
    fi
    # 아카이브 형식: .zip / .tar.gz / 단일 .gz; 그 외는 단일 바이너리로 간주
    local extracted=""
    case "$asset" in
      *.zip)  unzip -oq "$file" -d "$tmpd" 2>/dev/null || true ;;
      *.tar.gz|*.tgz) tar -xzf "$file" -C "$tmpd" 2>/dev/null || true ;;
      *.gz)   gzip -dc "$file" > "$tmpd/$bin" 2>/dev/null || true ;;
      *)      cp "$file" "$tmpd/$bin" 2>/dev/null || true ;;
    esac
    if [ -f "$tmpd/$bin" ]; then
      extracted="$tmpd/$bin"
    else
      # 아카이브 내부에 하위 디렉터리가 있는 경우 find로 탐색
      local found
      found="$(find "$tmpd" -type f -name "$bin" 2>/dev/null | head -1)"
      [ -n "$found" ] && extracted="$found"
    fi
    if [ -n "$extracted" ] && [ -s "$extracted" ]; then
      mv "$extracted" "$GOBIN_DIR/$bin" && chmod +x "$GOBIN_DIR/$bin"
      ok "  $bin $tag → $GOBIN_DIR/$bin"
    else
      warn "  $bin 압축 해제 후 바이너리를 찾을 수 없습니다 (자산 이름이 변경되었을 수 있음: $url)"
    fi
    rm -rf "$file" "$tmpd"
  done
}

# SecLists: 범용 사전 모음(디렉터리/파라미터/사용자명 브루트포스용).
# 용량이 약 2.5G이므로 --depth 1 얕은 클론을 사용합니다.
install_wordlists(){
  local dir="/opt/SecLists"
  if [ -d "$dir" ] && [ -d "$dir/Discovery" ]; then
    ok "  SecLists 이미 존재함 → $dir"
    return 0
  fi
  info "SecLists 사전 모음 클론 중 (얕은 클론, 약 2.5G)..."
  if command -v git >/dev/null 2>&1; then
    if git clone --depth 1 https://github.com/danielmiessler/SecLists.git "$dir" >/dev/null 2>&1; then
      ok "  SecLists → $dir"
    else
      warn "  SecLists 클론 실패 (--install-proxy로 프록시 지정 가능)"
    fi
  else
    warn "  git이 설치되지 않아 SecLists를 건너뜁니다"
  fi
}

# uv: 내장 MCP(Shodan 자산 매핑)의 stdio 서버 실행에 사용합니다.
# systemd 서비스 사용자가 접근할 수 있도록 바이너리를 /usr/local/bin/uv에 배치합니다.
ensure_uv(){
  local cand=""
  for c in /usr/local/bin/uv /usr/bin/uv /root/.local/bin/uv "$HOME/.local/bin/uv"; do
    if [ -x "$c" ]; then cand="$c"; break; fi
  done
  if [ -z "$cand" ]; then
    if command -v pipx >/dev/null 2>&1; then
      pipx install --global uv >/dev/null 2>&1 || pipx install uv >/dev/null 2>&1 || true
    fi
    if [ -z "$cand" ] && command -v python3 >/dev/null 2>&1; then
      python3 -m pip install --break-system-packages -q uv >/dev/null 2>&1 || true
    fi
    for c in /usr/local/bin/uv /root/.local/bin/uv "$HOME/.local/bin/uv"; do
      if [ -x "$c" ]; then cand="$c"; break; fi
    done
  fi
  if [ -n "$cand" ] && [ "$cand" != "/usr/local/bin/uv" ]; then
    cp -f "$cand" /usr/local/bin/uv 2>/dev/null || true
    chmod 755 /usr/local/bin/uv 2>/dev/null || true
  fi
  if [ -x /usr/local/bin/uv ] && /usr/local/bin/uv --version >/dev/null 2>&1; then
    ok "uv 준비 완료 (/usr/local/bin/uv, Shodan MCP 사용 가능)"
  else
    warn "uv가 준비되지 않았습니다: Shodan MCP 프리셋에 필요합니다 (pip install uv 후 /usr/local/bin으로 복사)"
  fi
  return 0
}

# pip 도구: wafw00f(WAF 식별) 등.
# pipx 우선 사용(PEP 668 externally-managed 회피), 없으면 python3 -m pip --break-system-packages 사용.
install_pip_tools(){
  command -v python3 >/dev/null 2>&1 || { warn "  python3가 없어 pip 도구 설치를 건너뜁니다"; return 0; }
  local PIPX=()
  if command -v pipx >/dev/null 2>&1; then
    PIPX=(pipx install)
  else
    PIPX=(python3 -m pip install --break-system-packages)
  fi
  local proxy_args=()
  [ -n "$INSTALL_PROXY" ] && proxy_args=(--proxy "$INSTALL_PROXY")
  # 패키지명|실행 파일명(비어 있으면 CLI 없음). 이미 설치되어 있으면 건너뜁니다.
  local specs="wafw00f|wafw00f
semgrep|semgrep
pwntools|pwntools
uv|uv"
  # netexec 제외: PyPI 배포 파일이 내려가 설치가 실패하므로 필요 시 GitHub 소스에서 설치합니다.
  local spec pkg bin
  for spec in $specs; do
    pkg="$(printf '%s' "$spec" | cut -d'|' -f1)"
    bin="$(printf '%s' "$spec" | cut -d'|' -f2)"
    if [ -n "$bin" ] && command -v "$bin" >/dev/null 2>&1; then
      ok "  $bin 이미 존재함"
      continue
    fi
    if "${PIPX[@]}" "${proxy_args[@]}" "$pkg" >/dev/null 2>&1; then
      ok "  $pkg ✓"
    else
      warn "  $pkg 설치 실패"
    fi
  done
}

# Playwright MCP: browser MCP는 `npx @playwright/mcp`로 실행되므로 node+npx 및 chromium 사전 배치가 필요합니다.
# artex-strike 서비스 사용자가 접근할 수 있도록 /opt/ms-playwright에 설치합니다.
install_browser_mcp(){
  command -v node >/dev/null 2>&1 || { warn "  node가 없어 browser MCP 설치를 건너뜁니다"; return 0; }
  command -v npm >/dev/null 2>&1 || { warn "  npm이 없어 browser MCP 설치를 건너뜁니다"; return 0; }

  # set -u 환경에서 미정의 변수 오류를 피하기 위해 두 분기 외부에서 정의
  local NPMENV=()
  [ -n "$INSTALL_PROXY" ] && NPMENV=(HTTP_PROXY="$INSTALL_PROXY" HTTPS_PROXY="$INSTALL_PROXY")

  if ! npm ls -g @playwright/mcp >/dev/null 2>&1; then
    info "  Playwright MCP 설치 중 (전역 npm)..."
    if env "${NPMENV[@]}" npm install -g @playwright/mcp@latest >/dev/null 2>&1; then
      ok "  @playwright/mcp ✓"
    else
      warn "  @playwright/mcp 설치 실패"
    fi
  fi

  local BROWSER_DIR="/opt/ms-playwright"
  if [ -d "$BROWSER_DIR" ]; then
    ok "  chromium 이미 배치됨 → $BROWSER_DIR"
    return 0
  fi
  info "  chromium 브라우저 사전 설치 중 (최초 약 150MB)..."
  if env "${NPMENV[@]}" PLAYWRIGHT_BROWSERS_PATH="$BROWSER_DIR" \
       npx --yes playwright@latest install --with-deps chromium >/dev/null 2>&1; then
    ok "  chromium → $BROWSER_DIR"
  else
    warn "  chromium 사전 설치 실패 (MCP 최초 실행 시 자동 다운로드 가능)"
  fi
}

# ── 배포 실행 ─────────────────────────────────────
case "$MODE" in
  binary) deploy_binary ;;
  docker) deploy_docker ;;
  *) die "알 수 없는 배포 방식: $MODE" ;;
esac

# 도구 체인 설치 방식: 대화형 모드에서는 질문(1 전체 / 2 경량 / 3 건너뜀), --with-tools는 전체 선택,
# -y / TTY 없음에서는 건너뜀(웹「호스트 환경」페이지에서 언제든 추가 가능).
if [ "$IS_MAC" != "1" ]; then
  choose_tool_groups
fi
if [ "$WITH_TOOLS" = "1" ]; then
  if [ "$IS_MAC" = "1" ]; then
    # macOS: Homebrew로 핵심 패키지를 best-effort로 개별 설치합니다.
    if ! command -v brew >/dev/null 2>&1; then
      warn "Homebrew가 감지되지 않았습니다. 먼저 설치합니다 (비밀번호 입력 또는 Enter 확인이 필요할 수 있음)..."
      /bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)" \
        || die "Homebrew 설치 실패"
      eval "$(/opt/homebrew/bin/brew shellenv 2>/dev/null || true)"
      eval "$(/usr/local/bin/brew shellenv 2>/dev/null || true)"
    fi
    BREW_PREFIX="$(brew --prefix)"
    export PATH="$BREW_PREFIX/bin:$BREW_PREFIX/opt/postgresql@16/bin:$PATH"
    info "Homebrew로 핵심 의존성 설치 중 (PostgreSQL/문서 렌더링/침투 도구 그룹, 개별 오류 허용)..."
    for pkg in postgresql@16 poppler imagemagick nmap masscan sqlmap hydra whatweb nikto \
               gobuster ffuf john gitleaks dnsutils; do
      brew list --formula 2>/dev/null | grep -q "^${pkg}@\|^${pkg}$" \
        || brew install "$pkg" >/dev/null 2>&1 \
        || warn "  brew 패키지 누락: $pkg"
    done
    # LibreOffice cask 설치 후 보고서 docx→PDF 변환을 위해 soffice 심볼릭 링크 생성
    if [ ! -x "$BREW_PREFIX/bin/soffice" ] && [ -x "/Applications/LibreOffice.app/Contents/MacOS/soffice" ]; then
      ln -sf "/Applications/LibreOffice.app/Contents/MacOS/soffice" "$BREW_PREFIX/bin/soffice"
      ok "soffice 심볼릭 링크 생성 → $BREW_PREFIX/bin/soffice"
    fi
    ok "macOS 핵심 패키지 설치 완료 (나머지 도구는 필요 시 brew install로 추가)"
  else
    install_tools
  fi
fi

# 런타임 설정에 프록시 저장 (서비스 기동 및 스키마 생성 완료 후 실행)
persist_install_proxy

# ── 헬스 체크 ─────────────────────────────────────
PORT="$LISTEN_PORT"
for _n in $(seq 1 30); do
  # 매 시도마다 curl 종료 코드를 명시적으로 캡처하여 진행 상황을 출력합니다.
  # PROBE_HOST(와일드카드 바인딩 시 루프백, 특정 IP 지정 시 해당 IP)로 헬스 체크합니다.
  health_rc=0
  curl -fsS -o /dev/null "http://${PROBE_HOST}:${PORT}/api/health" 2>/dev/null || health_rc=$?
  echo "[*] health check #${_n}: rc=${health_rc}"
  if [ "$health_rc" = "0" ]; then
    ok "$(printf "$(t ready)" "${PROBE_HOST}" "${PORT}")"
    # 사용자가 지정한 바인딩 주소 기준으로 노출 안내를 출력합니다.
    ACCESS_WILDCARD=0
    case "$LISTEN_ADDR" in
      :*|0.0.0.0:*|\[::\]:*) ACCESS_WILDCARD=1 ;;
    esac
    if [ "$ACCESS_WILDCARD" = "1" ]; then
      warn "모든 인터페이스에서 리슨 중 (${LISTEN_ADDR}): 다른 호스트에서 이 머신의 IP로 콘솔에 접속할 수 있습니다. 기본값은 로컬 전용이며 외부 접속 시 바인딩 주소를 명시하거나 리버스 프록시를 사용하세요"
      # 방화벽 안내 (안내만 출력하며 방화벽 설정을 자동으로 변경하지 않음)
      if command -v ufw >/dev/null 2>&1 && sudo -n ufw status 2>/dev/null | grep -q "active"; then
        warn "ufw가 활성화되어 있습니다: 다른 호스트에서 접속되지 않으면 포트 ${PORT}를 허용하세요 → sudo ufw allow ${PORT}/tcp"
      elif command -v firewall-cmd >/dev/null 2>&1 && firewall-cmd --state >/dev/null 2>&1; then
        warn "firewalld가 활성화되어 있습니다: 다른 호스트에서 접속되지 않으면 포트를 허용하세요 → sudo firewall-cmd --add-port=${PORT}/tcp --permanent && sudo firewall-cmd --reload"
      fi
    elif [ "$PROBE_HOST" = "127.0.0.1" ] || [ "$PROBE_HOST" = "[::1]" ]; then
      info "기본값 로컬 전용; 원격 접속이 필요하면 --listen=0.0.0.0:${PORT}를 명시하거나 리버스 프록시를 사용하세요"
    else
      warn "콘솔이 ${PROBE_HOST}:${PORT}에 바인딩되어 다른 호스트에서 직접 접속할 수 있습니다. 노출 범위를 확인하거나 리버스 프록시 사용을 권장합니다"
    fi
    t next.steps
    if [ "$MODE" = "binary" ]; then
      if [ "$IS_MAC" = "1" ]; then
        tail -5 "$INSTALL_DIR/artex_strike.launchd.log" 2>/dev/null || true
        info "서비스 관리: launchctl kickstart -k gui/$(id -u)/com.artex-strike (재시작) | launchctl bootout gui/$(id -u)/com.artex-strike (중지) | tail -f $INSTALL_DIR/artex_strike.launchd.log (로그)"
      else
        systemctl --no-pager status "$SERVICE" | head -5
      fi
    else
      ( cd "$INSTALL_DIR" && docker compose ps )
    fi
    rm -rf "$TMP" 2>/dev/null || true # 설치 성공 시 임시 파일 정리; 실패 시 이어받기를 위해 보존
    exit 0
  fi
  info "서비스 준비 대기 중 (${_n}/30)..."
  sleep 2
done
if [ "$MODE" = "binary" ]; then
  if [ "$IS_MAC" = "1" ]; then
    warn "60초 내에 준비되지 않았습니다. 로그 확인: tail -n 50 $INSTALL_DIR/artex_strike.launchd.log"
  else
    warn "60초 내에 준비되지 않았습니다. 로그 확인: journalctl -u $SERVICE -n 50"
  fi
else
  warn "60초 내에 준비되지 않았습니다. 로그 확인: cd $INSTALL_DIR && docker compose logs --tail 50"
fi
# 특정 NIC IP로 헬스 체크가 실패하는 가장 흔한 원인은 해당 IP가 이 머신에 구성되어 있지 않은 경우입니다.
case "$PROBE_HOST" in
  127.0.0.1|\[::1\]) : ;;
  *)
    case "$LISTEN_ADDR" in
      :*|0.0.0.0:*|\[::\]:*) : ;;
      *) warn "헬스 체크 주소 ${PROBE_HOST}가 이 머신에 구성된 NIC IP가 아니라면 실제 주소 또는 0.0.0.0:${LISTEN_PORT}로 변경하세요" ;;
    esac
    ;;
esac
exit 1
