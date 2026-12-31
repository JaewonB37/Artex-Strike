#!/usr/bin/env bash
# install.sh 리슨 주소 정규화에 대한 순수 shell 회귀 테스트.
#
# 배경: CI에는 `bash -n install.sh`(문법 검사)만 있어 normalize_listen의 IPv6/zone/
# 포트 경계/빈 host 분기 및 기존 노출 주소 판별은 수동 회귀에 의존해 왔음. 이 스크립트는
# install.sh의 LISTEN_HELPERS 마커 사이 함수를 추출하여 입력 매트릭스 단언 테스트를 수행함.
#
# bash + coreutils만 의존하며, 네트워크 접속이나 시스템 경로 쓰기를 하지 않음.
set -u

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SRC="$ROOT/install.sh"
TMP="$(mktemp)"
trap 'rm -f "$TMP"' EXIT

sed -n '/^# >>> LISTEN_HELPERS/,/^# <<< LISTEN_HELPERS/p' "$SRC" >"$TMP"
if [ ! -s "$TMP" ]; then
  echo "FAIL: install.sh에서 LISTEN_HELPERS 마커를 찾을 수 없습니다" >&2
  exit 1
fi

fail=0
# 테스트 대상 함수가 의존하는 최소 스텁: 실제 실행 시 die/warn을 호출하나 테스트에서는 기록만 함.
die(){ printf 'DIE: %s\n' "$*" >&2; exit 1; }
warn(){ :; }
info(){ :; }
MODE="binary"
IS_MAC=0
LISTEN_EXPLICIT=0
LISTEN_ADDR="127.0.0.1:8787"

# shellcheck disable=SC1090
. "$TMP"

ok_case(){ printf 'ok   %s\n' "$1"; }
fail_case(){ printf 'FAIL %s\n  기대값: %s\n  실제값: %s\n' "$1" "$2" "$3" >&2; fail=1; }

check(){ # desc expected actual
  if [ "$2" = "$3" ]; then ok_case "$1"; else fail_case "$1" "$2" "$3"; fi
}

# 단일 케이스 정규화 실행, "LISTEN|PORT|PROBE|PUBLISH" 형식으로 출력.
run(){
  local raw="$1" explicit="${2:-0}" mode="${3:-binary}"
  (
    LISTEN_ADDR="$raw"
    LISTEN_EXPLICIT="$explicit"
    MODE="$mode"
    IS_MAC=0
    normalize_listen
    printf '%s|%s|%s|%s\n' "$LISTEN_ADDR" "$LISTEN_PORT" "$PROBE_HOST" "$PUBLISH_HOST"
  )
}

expect_die(){ # desc raw pattern [mode]
  local desc="$1" raw="$2" pat="$3" mode="${4:-binary}" out rc
  out="$(
    LISTEN_ADDR="$raw"; LISTEN_EXPLICIT=1; MODE="$mode"; IS_MAC=0
    normalize_listen 2>&1
  )"
  rc=$?
  if [ "$rc" -ne 0 ] && printf '%s' "$out" | grep -q -- "$pat"; then
    ok_case "$desc"
  else
    fail_case "$desc" "rc!=0 및 '$pat' 포함" "rc=$rc out=$out"
  fi
}

echo "== normalize_listen 입력 매트릭스 =="
check "기본값: 루프백 8787" \
  "127.0.0.1:8787|8787|127.0.0.1|127.0.0.1" "$(run "" 0)"
check "포트만 지정: 기본 host 루프백" \
  "127.0.0.1:9000|9000|127.0.0.1|127.0.0.1" "$(run "9000" 1)"
check "빈 host: 모든 인터페이스" \
  ":8787|8787|127.0.0.1|" "$(run ":8787" 1)"
check "0.0.0.0: 모든 인터페이스" \
  "0.0.0.0:8787|8787|127.0.0.1|0.0.0.0" "$(run "0.0.0.0:8787" 1)"
check "localhost를 루프백으로 정규화" \
  "127.0.0.1:9000|9000|127.0.0.1|127.0.0.1" "$(run "localhost:9000" 1)"
check "특정 IPv4: 해당 인터페이스 바인딩" \
  "1.2.3.4:9000|9000|1.2.3.4|1.2.3.4" "$(run "1.2.3.4:9000" 1)"
check "IPv6 루프백" \
  "[::1]:9000|9000|[::1]|[::1]" "$(run "[::1]:9000" 1)"
check "IPv6 와일드카드" \
  "[::]:8787|8787|[::1]|[::]" "$(run "[::]:8787" 1)"
check "IPv6 특정 주소" \
  "[2001:db8::1]:8787|8787|[2001:db8::1]|[2001:db8::1]" "$(run "[2001:db8::1]:8787" 1)"

expect_die "명시적 빈 값 오류" "" "리슨 주소는 비어 있을 수 없습니다"
expect_die "유효하지 않은 포트 (비숫자)" "abc" "잘못된 리슨 포트"
expect_die "유효하지 않은 포트 (0)" "0" "리슨 포트 범위 초과"
expect_die "유효하지 않은 포트 (범위 초과)" "70000" "리슨 포트 범위 초과"
expect_die "유효하지 않은 IPv4 주소 오류" "1.2.3.400:8787" "잘못된 IPv4 주소"
expect_die "호스트명 거부" "example.com:8787" "지원하지 않는 호스트명"
expect_die "IPv6 대괄호 누락" "::1:8787" "IPv6 주소는 \[주소\]:포트 형식으로"
expect_die "IPv6 zone 거부" "[fe80::1%eth0]:8787" "IPv6 zone"
expect_die "빈 IPv6 거부" "[]:8787" "잘못된 IPv6 주소"
expect_die "Docker는 IPv6 퍼블리시 미지원" "[::1]:8787" "Docker 게시는 IPv6 호스트 주소를 지원하지 않습니다" docker

echo "== 루프백 판별 =="
for a in "127.0.0.1:8787" "127.1.2.3:1" "localhost:8787" "[::1]:8787"; do
  if addr_is_loopback "$a"; then ok_case "루프백 $a"; else fail_case "루프백 $a" "true" "false"; fi
done
for a in ":8787" "0.0.0.0:8787" "[::]:8787" "192.168.1.5:8787" "8787"; do
  if addr_is_loopback "$a"; then fail_case "비루프백 $a" "false" "true"; else ok_case "비루프백 $a"; fi
done

echo "== compose 호스트 매핑 판별 =="
for m in "127.0.0.1:8787:8787" "[::1]:8787:8787"; do
  if compose_host_exposed "$m"; then fail_case "미노출 $m" "false" "true"; else ok_case "미노출 $m"; fi
done
for m in "8787:8787" "9000:8787" "0.0.0.0:8787:8787" "192.168.1.5:8787:8787" "[::]:8787:8787"; do
  if compose_host_exposed "$m"; then ok_case "노출됨 $m"; else fail_case "노출됨 $m" "true" "false"; fi
done

echo "== PORTMAP 생성 =="
check "host 없음 → 단순 포트 매핑" "8787:8787" "$(compose_portmap 8787 "")"
check "0.0.0.0 host" "0.0.0.0:8787:8787" "$(compose_portmap 8787 "0.0.0.0")"
check "특정 IP + 사용자 지정 포트" "127.0.0.1:9000:8787" "$(compose_portmap 9000 "127.0.0.1")"
check "IPv6 host" "[::1]:8787:8787" "$(compose_portmap 8787 "[::1]")"

echo "== 기존 설치 주소 추출 =="
FIX="$(mktemp -d)"
trap 'rm -f "$TMP"; rm -rf "$FIX"' EXIT
printf '%s\n' 'ExecStart=/opt/artex_strike/start.sh -addr :9000' >"$FIX/unit-port"
printf '%s\n' 'ExecStart=/opt/artex_strike/start.sh -addr 127.0.0.1:8787' >"$FIX/unit-loop"
printf '%s\n' 'ExecStart=/opt/artex_strike/start.sh -addr=0.0.0.0:8787' >"$FIX/unit-eq"
printf '%s\n%s\n' '<string>-addr</string>' '<string>[::1]:8787</string>' >"$FIX/plist"
check "unit: --listen=:9000" ":9000" "$(unit_addr_value "$FIX/unit-port")"
check "unit: 루프백" "127.0.0.1:8787" "$(unit_addr_value "$FIX/unit-loop")"
check "unit: -addr= 형식" "0.0.0.0:8787" "$(unit_addr_value "$FIX/unit-eq")"
check "plist: -addr 다음 항목" "[::1]:8787" "$(plist_addr_value "$FIX/plist")"
if addr_is_loopback "$(unit_addr_value "$FIX/unit-port")"; then
  fail_case "unit --listen=:9000 노출로 판별" "false" "true"
else
  ok_case "unit --listen=:9000 노출로 판별"
fi

if [ "$fail" -ne 0 ]; then
  echo "FAILED" >&2
  exit 1
fi
echo "all passed"
