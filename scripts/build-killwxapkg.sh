#!/usr/bin/env bash
# build-killwxapkg.sh — KillWxapkg Linux 바이너리 빌드 (MIT).
#
# 공식 Release에는 darwin/windows만 제공되므로, 이 스크립트는 로컬 검증이나
# release 에셋 보완을 위해 linux/amd64+arm64를 필요에 따라 크로스 컴파일합니다.
#
# 사용법: bash scripts/build-killwxapkg.sh [--out dist]
set -euo pipefail

VER="${KILLWXAPKG_VERSION:-v2.4.1}"
OUT="dist"
while [ $# -gt 0 ]; do
  case "$1" in
    --out) OUT="${2:-dist}"; shift 2 ;;
    -h|--help) sed -n '2,10p' "$0"; exit 0 ;;
    *) echo "알 수 없는 인수: $1" >&2; exit 2 ;;
  esac
done

mkdir -p "$OUT"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

git clone --depth 1 --branch "$VER" https://github.com/Ackites/KillWxapkg "$TMP/src"
cd "$TMP/src"

for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" \
    go build -trimpath -ldflags="-s -w" -o "$OUT/killwxapkg_linux_$arch" .
  echo "built $OUT/killwxapkg_linux_$arch"
done

cp LICENSE "$OUT/KillWxapkg-LICENSE"
cd "$OUT"
sha256sum killwxapkg_linux_* KillWxapkg-LICENSE > KillWxapkg-SHA256SUMS
echo "OK: $OUT"
