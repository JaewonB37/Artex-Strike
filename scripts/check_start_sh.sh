#!/usr/bin/env bash
# start.sh의 크래시 처리와 install.sh의 systemd 유닛 속성 검사.
#
# 배경(2026-10-22 실제 서버에서 발생): 설정이 손상된 경우(예: DB 비밀번호 불일치)
# artex-strike이 반복적으로 크래시·재시작되는데, start.sh의 무한 자체 재기동과 systemd의
# Restart=always가 겹치면서 다음 문제가 발생함:
#
#   - systemctl status는 **active (running)**으로 표시됨——살아 있는 것은 래퍼 스크립트인
#     start.sh뿐이고 artex-strike 본체는 계속 죽고 있음;
#   - 웹 페이지는 열리지 않는데 상태는 정상으로 보여 원인 추적 방향이 완전히 어긋남;
#   - 로그가 동일한 오류 줄로 도배되어 최초 원인이 묻혀 버림.
#
# 두 가지 방어선: start.sh의 크래시 상한 + systemd의 StartLimit.
set -uo pipefail

# MSYS(Git Bash)에서는 경로 변환 시 Windows 경로의 ".." 처리가 어색하므로
# 저장소 루트 기준 상대 경로를 직접 사용함: 스크립트는 scripts/에 있고 대상은 상위 디렉터리.
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." 2>/dev/null && pwd)"
START="${1:-$REPO_ROOT/start.sh}"
INSTALL="${2:-$REPO_ROOT/install.sh}"
if [ ! -f "$START" ]; then START="./start.sh"; fi
if [ ! -f "$INSTALL" ]; then INSTALL="./install.sh"; fi

fail=0
check() {
  local desc="$1"; shift
  if "$@" >/dev/null 2>&1; then
    printf '[ok]   %s\n' "$desc"
  else
    printf '[FAIL] %s\n' "$desc"
    fail=$((fail+1))
  fi
}

printf '=== start.sh 검사 ===\n'

# 1) 연속 크래시 횟수 상한이 반드시 있어야 함.
check "start.sh에 연속 크래시 횟수 상한 존재" \
  grep -q 'MAX_CRASHES=' "$START"

# 2) 크래시 카운트는 「비정상 종료」 분기 안에서 증가해야 함 (다른 곳에 정의만 되어 있으면 안 됨).
#    패턴 매칭 대신 줄 번호 관계로 판정: awk 정규식에서 $code의 $는 줄 끝 앵커라
#    리터럴 텍스트 매칭 시 함정에 빠짐. 「crashes=0 이후, crashes=...+1 이전에
#    case의 비정상 분기가 존재」하는지로 확인.
check "start.sh가 비정상 종료 분기에서 크래시 카운트 증가" \
  bash -c '
    reset_line=$(grep -n "crashes=0" "'"$START"'" | tail -1 | cut -d: -f1)
    inc_line=$(grep -n "crashes=\$((crashes + 1))" "'"$START"'" | head -1 | cut -d: -f1)
    [ -n "$reset_line" ] && [ -n "$inc_line" ] && [ "$inc_line" -gt "$reset_line" ]
  '

# 3) 상한에 도달하면 반드시 종료해야 함 (스크립트가 계속 무한 재시작하면 안 됨).
check "크래시 상한 도달 시 스크립트 종료" \
  grep -q 'exit "\$code"' "$START"

# 4) 크래시 상한은 너무 작아도 안 되고(정상적인 일시 장애도 사망 판정)
#    너무 커도 안 됨(「반쯤 죽은 상태」에 너무 오래 머무름).
check "크래시 상한이 3~10 범위 내에 있음" \
  bash -c '
    n=$(grep -oE "^MAX_CRASHES=[0-9]+" "'"$START"'" | cut -d= -f2)
    [ -n "$n" ] && [ "$n" -ge 3 ] && [ "$n" -le 10 ]
  '

# 5) 「재시작 요청」(75)은 크래시 횟수에 포함되면 안 됨——사용자의 원클릭 업데이트 정상 흐름.
#    판정: RESTART_CODE 분기 이후에 crashes=0(카운트 초기화)이 있어야 함.
check "프로그램 재시작 요청(75)은 크래시 횟수에 미포함" \
  bash -c '
    reset_line=$(grep -n "crashes=0" "'"$START"'" | tail -1 | cut -d: -f1)
    case_line=$(grep -n "RESTART_CODE" "'"$START"'" | tail -1 | cut -d: -f1)
    [ -n "$reset_line" ] && [ -n "$case_line" ] && [ "$reset_line" -gt "$case_line" ]
  '

# 6) 스크립트 구문 정상 여부.
check "start.sh 구문 정상 (sh -n)" sh -n "$START"

printf '\n=== install.sh의 systemd 유닛 검사 ===\n'

# 7) 유닛에 StartLimit이 있어야 함 (없으면 systemd가 무한 재시작해 상태가 계속 running).
check "systemd 유닛에 StartLimitBurst 설정됨" \
  grep -q 'StartLimitBurst=' "$INSTALL"

check "systemd 유닛에 StartLimitIntervalSec 설정됨" \
  grep -q 'StartLimitIntervalSec=' "$INSTALL"

# 8) StartLimit은 반드시 [Unit] 섹션에 위치해야 함(최신 systemd 기준)——
#    [Service] 섹션에 넣으면 systemd가 무시함.
#    줄 번호로 판정: StartLimitBurst가 [Unit]과 다음 [ 섹션 사이에 위치해야 함.
check "StartLimit이 [Unit] 섹션 내에 위치" \
  bash -c '
    unit_line=$(grep -n "^\[Unit\]" "'"$INSTALL"'" | head -1 | cut -d: -f1)
    burst_line=$(grep -n "StartLimitBurst=" "'"$INSTALL"'" | head -1 | cut -d: -f1)
    next_sec=$(awk -v s="$unit_line" "NR>s && /^\\[/ { print NR; exit }" "'"$INSTALL"'")
    [ -n "$unit_line" ] && [ -n "$burst_line" ] && [ -n "$next_sec" ] \
      && [ "$burst_line" -gt "$unit_line" ] && [ "$burst_line" -lt "$next_sec" ]
  '

if [ "$fail" -gt 0 ]; then
  printf '\n=== %d개 항목 검사 실패 ===\n' "$fail"
  exit 1
fi
printf '\n=== 모든 검사 통과 ===\n'
