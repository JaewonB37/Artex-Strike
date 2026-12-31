#!/usr/bin/env bash
# install.sh / apply-systemd-limits.sh 리소스 가드레일 파라미터의 순수 셸 회귀 테스트.
#
# 배경: CI에서는 `bash -n` 구문 검사만 수행하므로, 리소스 파라미터 정규화(16g→16G, 6→600%,
# off→TasksMax 미기록, 잘못된 값은 반드시 실패)와 기본 65%/80%/80% 계산은 수동 회귀에 의존했음.
# 본 스크립트는 두 파일에서 RESOURCE_HELPERS 마커 사이의 함수를 추출해 입력 매트릭스 검증을 수행함.
#
# bash + coreutils에만 의존; 네트워크 미사용, 시스템 경로 미기록, 호스트 제한 미변경.
set -u

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
fail=0
ok_case(){ printf 'ok   %s\n' "$1"; }
fail_case(){ printf 'FAIL %s\n  기대값: %s\n  실제값: %s\n' "$1" "$2" "$3" >&2; fail=1; }
check(){ # desc expected actual
  if [ "$2" = "$3" ]; then ok_case "$1"; else fail_case "$1" "$2" "$3"; fi
}

# clear_resource_env: 호출자 환경에서 상속될 수 있는 값을 제거해 테스트 케이스 간 간섭 방지.
clear_resource_env(){
  unset ARTEX_RESOURCE_LIMITS ARTEX_MEM_HIGH ARTEX_MEM_MAX ARTEX_CPU_QUOTA ARTEX_TASKS_MAX
}

# run_build MEM CPU [K=V ...]
run_build(){
  local mem="$1" cpu="$2"; shift 2
  (
    clear_resource_env
    for kv in "$@"; do export "$kv"; done
    build_resource_limits "$mem" "$cpu"
  )
}

# run_fail MEM CPU [K=V ...] → build의 종료 코드 반환, stderr는 호출 측에서 수집.
run_fail(){
  local mem="$1" cpu="$2"; shift 2
  (
    clear_resource_env
    for kv in "$@"; do export "$kv"; done
    build_resource_limits "$mem" "$cpu" >/dev/null
  )
}

run_matrix(){
  local src="$1" tmp="$2"
  echo "== $src =="
  sed -n '/^# >>> RESOURCE_HELPERS/,/^# <<< RESOURCE_HELPERS/p' "$src" >"$tmp"
  if [ ! -s "$tmp" ]; then
    fail_case "RESOURCE_HELPERS 추출" "비어 있지 않음" "비어 있음"
    return
  fi
  # shellcheck disable=SC1090
  . "$tmp"

  local expected
  expected='MemoryAccounting=yes
CPUAccounting=yes
IOAccounting=yes
IOWeight=100
TasksMax=4096
MemoryHigh=5324M
MemoryMax=6553M
CPUQuota=320%'
  check "기본 8G/4코어: 65%/80%/80%" "$expected" "$(run_build 8192 4)"

  expected='MemoryAccounting=yes
CPUAccounting=yes
IOAccounting=yes
IOWeight=100
TasksMax=4096
MemoryHigh=2662M
MemoryMax=3276M
CPUQuota=160%'
  check "4G/2코어: 기본 비율" "$expected" "$(run_build 4096 2)"

  expected='MemoryAccounting=yes
CPUAccounting=yes
IOAccounting=yes
IOWeight=100
TasksMax=4096
MemoryHigh=16G
MemoryMax=24G
CPUQuota=320%'
  check "대소문자 및 B 접미사 정규화 (16g/24GB)" "$expected" \
    "$(run_build 8192 4 ARTEX_MEM_HIGH=16g ARTEX_MEM_MAX=24GB)"

  expected='MemoryAccounting=yes
CPUAccounting=yes
IOAccounting=yes
IOWeight=100
TasksMax=4096
MemoryHigh=5324M
MemoryMax=6553M
CPUQuota=600%'
  check "CPU 코어 수 표기 6 → 600%" "$expected" "$(run_build 8192 4 ARTEX_CPU_QUOTA=6)"

  check "CPU 백분율 표기 그대로 유지" "CPUQuota=600%" "$(
    clear_resource_env; export ARTEX_CPU_QUOTA=600%; build_resource_limits 8192 4 | tail -n1
  )"
  check "단위 없는 600은 백분율로 간주" "CPUQuota=600%" "$(
    clear_resource_env; export ARTEX_CPU_QUOTA=600; build_resource_limits 8192 4 | tail -n1
  )"

  expected='MemoryAccounting=yes
CPUAccounting=yes
IOAccounting=yes
IOWeight=100
MemoryHigh=5324M
MemoryMax=6553M
CPUQuota=320%'
  check "TasksMax=off 시 해당 지시어 미기록" "$expected" "$(run_build 8192 4 ARTEX_TASKS_MAX=off)"

  check "전체 비활성화 시 출력 비어 있음" "" "$(run_build 8192 4 ARTEX_RESOURCE_LIMITS=0)"
  check "전체 비활성화 (소문자 off) 시 출력 비어 있음" "" "$(run_build 8192 4 ARTEX_RESOURCE_LIMITS=off)"

  expected='MemoryAccounting=yes
CPUAccounting=yes
IOAccounting=yes
IOWeight=100
TasksMax=4096'
  check "메모리/CPU 감지 불가 시 accounting만 기록" "$expected" "$(run_build "" "")"

  if run_fail 8192 4 ARTEX_MEM_HIGH=12X 2>/tmp/artex-strike-res-test-err.$$; then
    fail_case "잘못된 메모리 값은 반드시 실패" "rc!=0" "rc=0"
  else
    if grep -q 'ARTEX_MEM_HIGH' /tmp/artex-strike-res-test-err.$$; then
      ok_case "잘못된 메모리 값 실패 및 변수명 안내"
    else
      fail_case "잘못된 메모리 값 안내" "ARTEX_MEM_HIGH 포함" "$(cat /tmp/artex-strike-res-test-err.$$)"
    fi
  fi
  rm -f /tmp/artex-strike-res-test-err.$$

  if run_fail 8192 4 ARTEX_CPU_QUOTA=abc >/dev/null 2>&1; then
    fail_case "잘못된 CPU 값은 반드시 실패" "rc!=0" "rc=0"
  else
    ok_case "잘못된 CPU 값은 반드시 실패"
  fi
  if run_fail 8192 4 ARTEX_TASKS_MAX=12.5 >/dev/null 2>&1; then
    fail_case "잘못된 TasksMax 값은 반드시 실패" "rc!=0" "rc=0"
  else
    ok_case "잘못된 TasksMax 값은 반드시 실패"
  fi

  check "normalize_mem_limit: 16384M" "16384M" "$(normalize_mem_limit 16384M)"
  check "normalize_mem_limit: 빈 값" "" "$(normalize_mem_limit '')"
  if normalize_mem_limit 1.5G >/dev/null 2>&1; then
    fail_case "normalize_mem_limit 소수 거부" "rc!=0" "rc=0"
  else
    ok_case "normalize_mem_limit 소수 거부"
  fi
  check "normalize_cpu_quota: 25%" "25%" "$(normalize_cpu_quota 25%)"
  if normalize_cpu_quota 0 >/dev/null 2>&1; then
    fail_case "normalize_cpu_quota 0 거부" "rc!=0" "rc=0"
  else
    ok_case "normalize_cpu_quota 0 거부"
  fi
  check "normalize_tasks_max: Infinity" "" "$(normalize_tasks_max Infinity)"
  check "normalize_tasks_max: 1024" "1024" "$(normalize_tasks_max 1024)"
}

TMP="$(mktemp)"
trap 'rm -f "$TMP"' EXIT

run_matrix "$ROOT/install.sh" "$TMP"
run_matrix "$ROOT/scripts/apply-systemd-limits.sh" "$TMP"

if [ "$fail" -ne 0 ]; then
  echo "리소스 가드레일 파라미터 회귀 테스트 실패" >&2
  exit 1
fi
echo "리소스 가드레일 파라미터 회귀 테스트 모두 통과"
