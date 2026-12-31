#!/usr/bin/env bash
# Docker 이미지 내장 도구 설치 (빌드 단계 실행, docker/install-tools.sh).
#
# 바이너리 배포의 install.sh --with-tools 도구 세트와 일치시킵니다.
# Docker 환경에는 artex-strike-hostd 원클릭 설치가 없으므로(권한 도우미는 systemd 배포 전용),
# 호스트 환경 '점검' 페이지에 표시되는 도구를 이미지에 미리 포함해야 누락으로 표시되지 않습니다.
#
# 차이점 (--with-tools 대비):
#   - nuclei는 여기서 설치하지 않음: Dockerfile에서 별도 설치 (버전 검증 포함)
#   - SecLists는 /opt/SecLists에 설치 (hosttools.go 디렉터리 참조와 일치)
#   - 문서용 글꼴은 Dockerfile이 저장소의 report/fonts를 직접 COPY (빌드 시 다운로드 안 함)
set -euo pipefail

# git 보안 처리 (허니팟 대응, issue #118): 빌드 시 clone하는 대상은 모두 고정된 공식 저장소이며,
# 공급망 오염 방지를 위해 저장소 config의 외부 프로그램 실행 기능(filter/ext/fsmonitor/hooks)을 차단함.
export GIT_CONFIG_NOSYSTEM=1 GIT_PROTOCOL_FROM_USER=0 GIT_TERMINAL_PROMPT=0

info(){ printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok(){   printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn(){ printf '\033[33m[!]\033[0m %s\n' "$*"; }

# fetch: 다운로드 재시도 — GitHub release blob의 일시적 불안정은 흔한 현상이며
# (2026-11-05 CI 실측: 동일 URL이 한 번은 전체 성공, 다음엔 전체 실패), 8초 간격 3회 재시도로 대부분 극복 가능.
fetch(){
  local url="$1" out="$2" i
  for i in 1 2 3; do
    curl -fsSL --retry 2 --connect-timeout 15 --max-time 300 "$url" -o "$out" && return 0
    sleep 8
  done
  return 1
}

arch="$(dpkg --print-architecture)"
case "$arch" in
  amd64) pa="amd64"  p2="x86_64"  p3="x86" p4="x64" lin="x86_64" ;;
  arm64) pa="arm64"  p2="aarch64" p3="arm" p4="arm64" lin="arm64" ;;
  *) echo "unsupported arch: $arch"; exit 1 ;;
esac

# ── apt 침투 테스트 도구 그룹은 Dockerfile 베이스 레이어에서 패키지별 오류 허용으로 이미 설치됨 ──
# (masscan/sqlmap/hydra/whatweb/nikto/ffuf/john/impacket/socat/proxychains4;
#  bookworm 저장소에 없는 패키지(예: nikto)는 빌드 로그에 [warn]이 기록되며 점검 페이지에 누락으로 표시됨)

# ── GitHub Release 단일 파일 ────────────────────────────
# 표 형식: repo|에셋 템플릿|바이너리명. 플레이스홀더: {ver}(v 제외) {verv}(v 포함)
# {arch}(amd64/arm64) {arch2}(x86_64/aarch64) {arch3}(x86/arm) {arch4}(x64/arm64).
# install.sh와 동일한 표 사용 (Dockerfile/apt로 이미 처리된 nuclei/gitleaks 제외).
specs="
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
"

tmpd="$(mktemp -d)"
trap 'rm -rf "$tmpd"' EXIT
for spec in $specs; do
  repo="$(printf '%s' "$spec" | cut -d'|' -f1)"
  tmpl="$(printf '%s' "$spec" | cut -d'|' -f2)"
  bin="$(printf '%s' "$spec" | cut -d'|' -f3)"
  if command -v "$bin" >/dev/null 2>&1; then ok "  $bin 이미 존재함"; continue; fi
  # 버전 조회 이중 경로: API 속도 제한 시 releases/latest 302 리다이렉트 사용 (API 할당량 미소모)
  tag="$(curl -fsSL --retry 3 --connect-timeout 15 --max-time 60 "https://api.github.com/repos/$repo/releases/latest" \
    | grep -oE '"tag_name": *"[^"]+"' | head -1 | cut -d'"' -f4)" || tag=""
  if [ -z "$tag" ]; then
    tag="$(curl -fsSL --retry 3 --connect-timeout 15 --max-time 60 -o /dev/null -w '%{url_effective}' \
      "https://github.com/$repo/releases/latest" | sed 's|.*/tag/||')" || tag=""
  fi
  if [ -z "$tag" ]; then warn "  $bin 버전을 확인할 수 없어 건너뜁니다"; continue; fi
  ver="${tag#v}"
  asset="$tmpl"
  asset="${asset//\{ver\}/$ver}"; asset="${asset//\{verv\}/$tag}"
  asset="${asset//\{arch\}/$pa}";  asset="${asset//\{arch2\}/$p2}"
  asset="${asset//\{arch3\}/$p3}"; asset="${asset//\{arch4\}/$p4}"; asset="${asset//\{lin\}/$lin}"
  url="https://github.com/$repo/releases/download/${tag}/${asset}"
  file="$tmpd/$(basename "$asset")"
  if ! fetch "$url" "$file"; then warn "  $bin 다운로드 실패, 건너뜁니다"; continue; fi
  xdir="$tmpd/x"; rm -rf "$xdir"; mkdir -p "$xdir"
  case "$asset" in
    *.zip) unzip -oq "$file" -d "$xdir" 2>/dev/null || true ;;
    *.tar.gz|*.tgz) tar -xzf "$file" -C "$xdir" 2>/dev/null || true ;;
    *.gz)  gzip -dc "$file" > "$xdir/$bin" 2>/dev/null || true ;;
  esac
  found="$(find "$xdir" -type f -name "$bin" 2>/dev/null | head -1)"
  if [ -n "$found" ] && [ -s "$found" ]; then
    install -m 0755 "$found" "/usr/local/bin/$bin"
    ok "  $bin $tag"
  else
    warn "  $bin 압축 해제 후 바이너리를 찾을 수 없음 ($url)"
  fi
done

# ── pip 그룹 (python 베이스 이미지에 pip 내장, PEP668 제한 없음) ──
# 패키지명|실행파일명. 개별 || true: 단일 패키지 설치 실패가 전체 빌드를 중단시키지 않으며,
# 빌드 로그에 warn이 남고 호스트 환경 점검 페이지에도 누락으로 정확히 표시됨.
info "pip로 wafw00f / semgrep / pwntools 설치 중..."
# impacket은 반드시 pip로 설치해야 함: Debian의 python3-impacket deb는 라이브러리만 포함하고
# impacket-smbexec 등의 명령 스크립트가 없음. pip 버전은 /usr/local/bin/impacket-* 전체를 설치함.
# netexec(nxc)는 설치하지 않음: NetExec가 2026년부터 상용화되면서 PyPI 배포 파일이 전부 삭제됨
# (/simple/netexec 404). 필요 시 GitHub 소스에서 설치하며(hosttools 카탈로그 netexec 항목 안내 참조),
# 런타임 점검에서는 누락으로 표시됨.
for pkg in wafw00f semgrep pwntools; do
  if python3 -m pip install --no-cache-dir --root-user-action=ignore "$pkg" >/dev/null 2>&1; then
    ok "  $pkg"
  else
    warn "  $pkg pip 설치 실패"
  fi
done

# ── impacket 전용 설치 ─────────────────────────────
# PyPI 배포판은 모두 명령어를 등록하지 않음 (wheel/sdist 0.11 및 0.12+ 모두 impacket-* 스크립트 누락 확인).
# 반면 침투 테스트 작업은 impacket-smbexec/wmiexec/getST 등의 명령명으로 호출함.
# 전략: ① codeload master 소스(전체 examples 포함)로 설치; ② ①의 성패와 무관하게
# examples 디렉터리에서 이중 이름 래퍼(impacket-<이름> 및 <이름>)를 생성하여 명령 존재를 보장.
imp_ok=0
rm -rf /tmp/impacket-src; mkdir -p /tmp/impacket-src
for i in 1 2 3; do
  # pip git+ 미사용: 빌드 호스트에 git이 필요함. codeload tarball은 CDN을 사용하며 fetch에 재시도 내장.
  if fetch "https://github.com/fortra/impacket/archive/refs/heads/master.tar.gz" /tmp/impacket-src/imp.tar.gz; then
    tar -xzf /tmp/impacket-src/imp.tar.gz -C /tmp/impacket-src 2>/dev/null || true
    d="$(find /tmp/impacket-src -maxdepth 1 -type d -name 'impacket-*' | head -1)"
    [ -n "$d" ] || break
    python3 -m pip install --no-cache-dir --root-user-action=ignore "$d" >/dev/null 2>&1 \
      && command -v impacket-smbexec >/dev/null 2>&1 && { imp_ok=1; break; }
  fi
  sleep 8
done
[ "$imp_ok" = "1" ] && ok "  impacket (소스 설치, 전체 예제 명령 포함)"

# 래퍼 폴백: 이미 설치된 패키지의 examples 디렉터리를 우선 사용하고(소스/wheel 모두 포함),
# examples조차 없으면(PyPI 차단/네트워크 단절) pip download로 sdist를 받아 examples를 추출해 생성.
gen_wrappers(){
  local ex="$1" f base
  for f in "$ex"/*.py; do
    [ -e "$f" ] || continue
    base="$(basename "$f" .py)"
    case "$base" in __init__|logger|utils|*_help) continue ;; esac
    printf '#!/bin/sh\nexec python3 "%s/%s.py" "$@"\n' "$ex" "$base" > "/usr/local/bin/impacket-$base"
    chmod +x "/usr/local/bin/impacket-$base"
    command -v "$base" >/dev/null 2>&1 || cp "/usr/local/bin/impacket-$base" "/usr/local/bin/$base"
  done
}
exdir="$(python3 -c 'import impacket, os; print(os.path.join(os.path.dirname(impacket.__file__), "examples"))')" 2>/dev/null || exdir=""
if [ -z "$exdir" ] || [ -z "$(find "$exdir" -maxdepth 1 -name 'smbexec.py' 2>/dev/null)" ]; then
  rm -rf /tmp/impsd; mkdir -p /tmp/impsd
  if python3 -m pip download impacket --no-deps --no-binary :all: -d /tmp/impsd >/dev/null 2>&1; then
    sd="$(find /tmp/impsd -name 'impacket-*.tar.gz' | head -1)"
    [ -n "$sd" ] && tar -xzf "$sd" -C /tmp/impsd 2>/dev/null
    exdir="$(find /tmp/impsd -type d -name examples | head -1)"
  fi
fi
if [ -n "$exdir" ] && [ -f "$exdir/smbexec.py" ]; then
  gen_wrappers "$exdir"
  ok "  impacket 예제 명령 래퍼 (impacket-smbexec / wmiexec / secretsdump …)"
elif [ "$imp_ok" != "1" ]; then
  warn "  impacket 명령을 사용할 수 없음 (PyPI 및 GitHub 모두 접근 불가; 점검 페이지에 누락으로 표시됨)"
fi

# ── SecLists 워드리스트: 빌드 단계에서는 설치하지 않음 (v0.4.69) ─────────────────
# SecLists 얕은 클론은 약 2.5GB로 이미지 용량의 가장 큰 단일 항목임. 컨테이너 최초 기동 시
# '카탈로그 백그라운드 사전 설치'(hosttools의 seclists 항목, KindScript + Detect dir:/opt/SecLists)로
# 전환하여 메인 이미지를 약 2.5GB 경량화함. 사용자는 '호스트 환경' 페이지에서 개별 설치/재설치도 가능.
# 바이너리 배포는 기존과 동일하게 install_wordlists(install.sh)를 사용.
info "SecLists 워드리스트는 최초 기동 시 백그라운드 사전 설치로 전환됨 (이미지 빌드 시 클론 안 함)"

# ── 최종 점검 요약 ─────────────────────────────────────────
info "내장 도구 목록:"
for b in nmap masscan sqlmap hydra whatweb nikto ffuf john impacket-smbexec socat proxychains4 \
         nuclei httpx subfinder naabu dnsx katana tlsx notify interactsh-client gitleaks \
         chisel amass dalfox feroxbuster gobuster wafw00f semgrep pwn; do
  if command -v "$b" >/dev/null 2>&1; then ok "  $b"; else warn "  $b 누락"; fi
done
