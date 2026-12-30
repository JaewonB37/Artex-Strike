#!/usr/bin/env bash
# POJUN cross-platform release builder.
#
# The default mode builds one target and embeds the already-exported frontend.
# `./build.sh --release` builds and packages all supported desktop/server targets.
#
# Environment variables:
#   POJUN_TARGET_OS=linux             One target OS in single-target mode.
#   POJUN_TARGET_ARCH=amd64           One target arch in single-target mode.
#   POJUN_TARGETS=linux/amd64,...     Comma-separated targets for multi-target mode.
#   POJUN_BUILD_VERSION=v0.3.3        Version embedded in the binary and archive name.
#   POJUN_OUTPUT=/path/to/pojun       Explicit binary path in single-target mode.
#   POJUN_OUTPUT_DIR=dist             Directory for default binary paths.
#   POJUN_PACKAGE=1                   Create a zip archive for each target.
#   POJUN_PACKAGE_DIR=dist            Directory for release archives.
#   POJUN_COMPRESS=off                UPX mode: off, auto, or required.
#   POJUN_UPX_ARGS="--best --lzma"    Arguments passed to UPX.
#   POJUN_SKIP_FRONTEND=1             Reuse server/webui/dist (for CI artifact builds).
#   POJUN_SKIP_NPM_CI=1               Skip npm ci while rebuilding the frontend.
#   POJUN_GOSUMDB=sum.golang.org      Go checksum database.
set -euo pipefail

cd "$(cd "$(dirname "$0")" && pwd)"

info() { printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok() { printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn() { printf '\033[33m[!]\033[0m %s\n' "$*" >&2; }
die() { printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
사용법:
  ./build.sh                         현재 OS 및 아키텍처로 빌드
  ./build.sh --target linux/amd64   지정한 단일 타깃 빌드
  ./build.sh --release               지원하는 모든 타깃 빌드 및 패키징

옵션:
  --release              Linux 및 macOS의 amd64/arm64 릴리스 패키지를 빌드하고 zip 생성
  --target OS/ARCH       단일 타깃 지정 (예: linux/arm64, 기타 플랫폼은 로컬 디버깅 전용)
  --upx                  UPX 바이너리 압축 강제 적용 (일부 Linux 환경 호환성에 영향 가능)
  --no-compress          UPX를 사용하지 않고 Go 링커 스트립 및 zip 압축만 사용
  --help                 도움말 표시

다중 타깃 목록은 POJUN_TARGETS로 재정의할 수 있습니다. 예:
  POJUN_TARGETS=linux/amd64 ./build.sh --release
EOF
}

RELEASE_TARGETS_DEFAULT="linux/amd64,linux/arm64,darwin/amd64,darwin/arm64"
POJUN_RELEASE="${POJUN_RELEASE:-0}"
POJUN_COMPRESS="${POJUN_COMPRESS:-off}"
POJUN_PACKAGE="${POJUN_PACKAGE:-0}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --release)
      POJUN_RELEASE=1
      POJUN_PACKAGE=1
      shift
      ;;
    --target)
      [ "$#" -ge 2 ] || die "--target 옵션에는 OS/ARCH 인자가 필요합니다"
      target_arg="$2"
      case "$target_arg" in
        */*)
          POJUN_TARGET_OS="${target_arg%%/*}"
          POJUN_TARGET_ARCH="${target_arg##*/}"
          POJUN_TARGETS="$target_arg"
          ;;
        *) die "타깃은 OS/ARCH 형식이어야 합니다 (예: linux/amd64)" ;;
      esac
      shift 2
      ;;
    --no-compress)
      POJUN_COMPRESS=0
      shift
      ;;
    --upx)
      POJUN_COMPRESS=required
      shift
      ;;
    --help|-h)
      usage
      exit 0
      ;;
    *) die "알 수 없는 인자: $1 (--help로 사용법 확인)" ;;
  esac
done

command -v go >/dev/null 2>&1 || die "Go가 감지되지 않았습니다 (Go 1.26 이상 필요)"

POJUN_GOSUMDB="${POJUN_GOSUMDB:-sum.golang.org}"
if [ -z "${POJUN_BUILD_VERSION:-}" ]; then
  if command -v git >/dev/null 2>&1 && git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    POJUN_BUILD_VERSION="$(git describe --tags --always --dirty)"
  else
    POJUN_BUILD_VERSION="dev"
  fi
fi
# Release tags are commonly passed as v0.3.3; keep the binary version consistent.
POJUN_BUILD_VERSION="${POJUN_BUILD_VERSION#v}"
POJUN_OUTPUT_DIR="${POJUN_OUTPUT_DIR:-dist}"
POJUN_PACKAGE_DIR="${POJUN_PACKAGE_DIR:-$POJUN_OUTPUT_DIR}"
POJUN_UPX_ARGS="${POJUN_UPX_ARGS:---best --lzma}"

if [ "${POJUN_RELEASE}" = "1" ]; then
  POJUN_TARGETS="${POJUN_TARGETS:-$RELEASE_TARGETS_DEFAULT}"
else
  POJUN_TARGET_OS="${POJUN_TARGET_OS:-$(GOSUMDB="$POJUN_GOSUMDB" go env GOOS)}"
  POJUN_TARGET_ARCH="${POJUN_TARGET_ARCH:-$(GOSUMDB="$POJUN_GOSUMDB" go env GOARCH)}"
  POJUN_TARGETS="${POJUN_TARGETS:-${POJUN_TARGET_OS}/${POJUN_TARGET_ARCH}}"
fi

if [ "${POJUN_SKIP_FRONTEND:-0}" = "1" ]; then
  [ -d server/webui/dist ] || die "POJUN_SKIP_FRONTEND=1이 설정되었으나 server/webui/dist가 존재하지 않습니다"
else
  command -v npm >/dev/null 2>&1 || die "npm이 감지되지 않았습니다 (프론트엔드 정적 빌드에 Node.js/npm 필요)"
  command -v rsync >/dev/null 2>&1 || die "rsync가 감지되지 않았습니다"
  info "프론트엔드 정적 리소스 빌드 중"
  if [ "${POJUN_SKIP_NPM_CI:-0}" != "1" ]; then
    (cd web && npm ci)
  fi
  (cd web && npm run build:static)
  info "프론트엔드 리소스를 server/webui/dist로 동기화 중"
  mkdir -p server/webui/dist
  rsync -a --delete web/out/ server/webui/dist/
fi

compress_binary() {
  binary="$1"
  goos="$2"
  case "$POJUN_COMPRESS" in
    0|off|false|none)
      info "UPX 건너뜀: $binary"
      return 0
      ;;
    auto|required|true|1) ;;
    *) die "POJUN_COMPRESS는 off, auto 또는 required 중 하나여야 합니다" ;;
  esac

  if ! command -v upx >/dev/null 2>&1; then
    if [ "$POJUN_COMPRESS" = "required" ]; then
      die "POJUN_COMPRESS=required가 설정되었으나 upx가 감지되지 않았습니다"
    fi
    warn "upx가 감지되지 않아 링커 스트립 결과만 유지합니다: $binary"
    return 0
  fi

  before=$(wc -c < "$binary" | tr -d ' ')
  upx_args="$POJUN_UPX_ARGS"
  [ "$goos" = "darwin" ] && upx_args="$upx_args --force-macos"
  # shellcheck disable=SC2086
  if ! upx $upx_args -- "$binary"; then
    if [ "$POJUN_COMPRESS" = "required" ]; then
      die "UPX 압축 실패: $binary"
    fi
    warn "UPX가 해당 타깃 형식을 지원하지 않아 비압축 바이너리를 유지합니다: $binary"
    return 0
  fi
  after=$(wc -c < "$binary" | tr -d ' ')
  ok "UPX 압축 완료: $binary (${before} -> ${after} bytes)"
}

package_binary() {
  binary="$1"
  goos="$2"
  goarch="$3"
  package_name="pojun-${POJUN_BUILD_VERSION}-${goos}-${goarch}"
  package_root="${POJUN_PACKAGE_DIR}/${package_name}"
  archive="${POJUN_PACKAGE_DIR}/${package_name}.zip"

  command -v zip >/dev/null 2>&1 || die "패키징에 zip이 필요합니다"
  rm -rf "$package_root" "$archive"
  mkdir -p "$package_root"
  cp "$binary" "$package_root/"
  # 설치 도우미는 Linux 패키지에 함께 포함됨 ('원클릭 설치' 실행 주체로, install.sh가 root 상주 서비스로 설치)
  if [ -f "$(dirname "$binary")/pojun-hostd" ]; then
    cp "$(dirname "$binary")/pojun-hostd" "$package_root/"
  fi
  if [ -f "$(dirname "$binary")/pojun-maint" ]; then
    cp "$(dirname "$binary")/pojun-maint" "$package_root/"
  fi
  # 데몬 실행 스크립트가 공식 진입점: 웹 UI의 원클릭 업데이트 후 프로세스 종료 시 재기동을 담당함.
  # pojun 본체를 직접 실행하면 업데이트 후 재시작되지 않으므로 타깃 OS에 맞는 스크립트만 포함.
  if [ "$goos" = "windows" ]; then
    cp start.bat "$package_root/"
  else
    cp start.sh "$package_root/"
    chmod +x "$package_root/start.sh"
  fi
  cp -R skills "$package_root/"
  # 플랫폼 내장 MCP 서버 (Shodan 자산 매핑): 상대 경로는 start.sh의 cwd 기준으로 해석
  [ -d mcp-servers ] && cp -R mcp-servers "$package_root/"
  cp config.example.json "$package_root/"
  if [ -f README.md ]; then cp README.md "$package_root/"; fi
  (cd "$POJUN_PACKAGE_DIR" && zip -q -r -9 "$(basename "$archive")" "$(basename "$package_root")")
  rm -rf "$package_root"
  ok "Release 아카이브 생성: $archive"
}

build_target() {
  target="$1"
  case "$target" in
    */*) ;;
    *) die "유효하지 않은 타깃: $target (OS/ARCH 형식이어야 함)" ;;
  esac
  goos="${target%%/*}"
  goarch="${target##*/}"
  case "$goos" in
    linux|darwin|windows) ;;
    *) die "지원하지 않는 OS: $goos (지원: linux, darwin, windows)" ;;
  esac

  binary_name="pojun"
  [ "$goos" = "windows" ] && binary_name="pojun.exe"
  if [ -n "${POJUN_OUTPUT:-}" ] && [ "$POJUN_RELEASE" != "1" ]; then
    output="$POJUN_OUTPUT"
  else
    output="${POJUN_OUTPUT_DIR}/pojun-${goos}-${goarch}/${binary_name}"
  fi
  mkdir -p "$(dirname "$output")"

  info "${goos}/${goarch} 빌드 중 (버전 ${POJUN_BUILD_VERSION})"
  GOSUMDB="$POJUN_GOSUMDB" \
  CGO_ENABLED=0 \
  GOOS="$goos" \
  GOARCH="$goarch" \
  go build \
    -tags embedui \
    -trimpath \
    -ldflags "-s -w -buildid= -X main.version=${POJUN_BUILD_VERSION}" \
    -o "$output" \
    ./cmd/pojun

  compress_binary "$output" "$goos"
  if command -v file >/dev/null 2>&1; then file "$output"; fi
  # 권한 설치 도우미 (Linux 전용: Unix socket + apt/dnf 기반, 기타 플랫폼에서는 불필요).
  # 메인 서비스는 NoNewPrivileges/ProtectSystem=strict로 권한 상승이 차단되어 있으므로,
  # '원클릭 설치'는 이 root 상주 도우미가 수행하며 배포 패키지에 함께 포함되어야 함.
  if [ "$goos" = "linux" ]; then
    hostd_output="$(dirname "$output")/pojun-hostd"
    info "${goos}/${goarch} 설치 도우미 빌드 중"
    GOSUMDB="$POJUN_GOSUMDB" \
    CGO_ENABLED=0 \
    GOOS="$goos" \
    GOARCH="$goarch" \
    go build \
      -trimpath \
      -ldflags "-s -w -buildid= -X main.version=${POJUN_BUILD_VERSION}" \
      -o "$hostd_output" \
      ./cmd/pojun-hostd
    compress_binary "$hostd_output" "$goos"
    # 오프라인 유지보수 도구 (이전 데이터 복구: 첨부 파일 재등록 / 내장 프롬프트 업데이트).
    # Linux 패키지에만 포함되며 install.sh가 /opt/pojun/pojun-maint에 설치함.
    maint_output="$(dirname "$output")/pojun-maint"
    info "${goos}/${goarch} 유지보수 도구 빌드 중"
    GOSUMDB="$POJUN_GOSUMDB" \
    CGO_ENABLED=0 \
    GOOS="$goos" \
    GOARCH="$goarch" \
    go build \
      -trimpath \
      -ldflags "-s -w -buildid= -X main.version=${POJUN_BUILD_VERSION}" \
      -o "$maint_output" \
      ./cmd/pojun-maint
    compress_binary "$maint_output" "$goos"
  fi
  if [ "$POJUN_PACKAGE" = "1" ]; then package_binary "$output" "$goos" "$goarch"; fi
  ok "빌드 완료: $output"
}

write_checksums() {
  [ "$POJUN_PACKAGE" = "1" ] || return 0
  checksum_file="$POJUN_PACKAGE_DIR/SHA256SUMS"
  if command -v sha256sum >/dev/null 2>&1; then
    (cd "$POJUN_PACKAGE_DIR" && for archive in *.zip; do sha256sum "$archive"; done > "$(basename "$checksum_file")")
  elif command -v shasum >/dev/null 2>&1; then
    (cd "$POJUN_PACKAGE_DIR" && for archive in *.zip; do shasum -a 256 "$archive"; done > "$(basename "$checksum_file")")
  else
    warn "sha256sum 또는 shasum이 감지되지 않아 SHA256SUMS 생성을 건너뜁니다"
    return 0
  fi
  ok "체크섬 파일: $checksum_file"
}

mkdir -p "$POJUN_OUTPUT_DIR"
if [ "$POJUN_PACKAGE" = "1" ]; then mkdir -p "$POJUN_PACKAGE_DIR"; fi

old_ifs="$IFS"
IFS=','
read -r -a targets <<< "$POJUN_TARGETS"
IFS="$old_ifs"
[ "${#targets[@]}" -gt 0 ] || die "POJUN_TARGETS는 비어 있을 수 없습니다"
for target in "${targets[@]}"; do
  target="${target//[[:space:]]/}"
  [ -n "$target" ] || continue
  build_target "$target"
done

if [ "$POJUN_PACKAGE" = "1" ]; then
  write_checksums
  info "Release 패키지가 생성되었습니다: $POJUN_PACKAGE_DIR"
fi
