#!/usr/bin/env bash
# 이미 설치된 artex-strike systemd 서비스에 리소스 제한 drop-in을 추가합니다.
#
# 신규 설치 시에는 install.sh가 유닛에 직접 기록하므로 이 스크립트가 필요 없으며, 기존 배포 환경에 보완 적용할 때 사용합니다:
#   sudo ./scripts/apply-systemd-limits.sh                      # 물리 메모리 65%/80%, CPU 80% 기준으로 생성
#   sudo ./scripts/apply-systemd-limits.sh --dry-run            # 출력만 하고 파일에 기록하지 않음
#   sudo ./scripts/apply-systemd-limits.sh --mem-high 16G --mem-max 24G --cpu-quota 600% --tasks-max 4096
#   sudo ./scripts/apply-systemd-limits.sh --unit artex-strike-internal
#   sudo ./scripts/apply-systemd-limits.sh --disable            # 이 스크립트가 생성한 drop-in 삭제
#
# 이 스크립트는 drop-in만 작성하고 후속 명령을 안내하며 서비스를 자동 재시작하지 않습니다(재시작 시점은 운영자가 결정).
# 수치 형식이 잘못된 경우 systemd가 조용히 무시할 잘못된 값을 기록하지 않도록 즉시 종료합니다.
set -euo pipefail

UNIT="artex-strike"
DRY_RUN=0
DISABLE=0
MEM_HIGH_OPT=""
MEM_MAX_OPT=""
CPU_QUOTA_OPT=""
TASKS_MAX_OPT=""

usage() {
  sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'
}

# >>> RESOURCE_HELPERS
# normalize_mem_limit: systemd가 허용하는 크기(예: 16G)로 정규화; 빈 값=미설정; 반환 1=잘못된 값.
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

# normalize_cpu_quota: % 포함 시 그대로 사용; % 미포함 시 <=256은 코어 수, >256은 백분율로 간주.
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

# normalize_tasks_max: 양의 정수; 0/off/no/false/infinity/unlimited = 해당 지시어 미기록.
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
build_resource_limits(){
  local mem_total_mb="${1:-}" cpu_cores="${2:-}"
  local enabled
  enabled=$(printf '%s' "${ARTEX_RESOURCE_LIMITS:-1}" | tr '[:lower:]' '[:upper:]')
  case "$enabled" in
    0|OFF|NO|FALSE) printf ''; return 0 ;;
  esac
  local mem_high mem_max cpu_quota tasks_max
  if ! mem_high=$(normalize_mem_limit "${ARTEX_MEM_HIGH:-}"); then
    printf 'ARTEX_MEM_HIGH/--mem-high 형식이 잘못되었습니다 (예: 16G / 16384M)\n' >&2
    return 1
  fi
  if ! mem_max=$(normalize_mem_limit "${ARTEX_MEM_MAX:-}"); then
    printf 'ARTEX_MEM_MAX/--mem-max 형식이 잘못되었습니다 (예: 24G / 24576M)\n' >&2
    return 1
  fi
  if ! cpu_quota=$(normalize_cpu_quota "${ARTEX_CPU_QUOTA:-}"); then
    printf 'ARTEX_CPU_QUOTA/--cpu-quota 형식이 잘못되었습니다 (예: 6 또는 600%%)\n' >&2
    return 1
  fi
  if ! tasks_max=$(normalize_tasks_max "${ARTEX_TASKS_MAX:-4096}"); then
    printf 'ARTEX_TASKS_MAX/--tasks-max 형식이 잘못되었습니다 (양의 정수, 0/off=제한 없음)\n' >&2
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

while [ $# -gt 0 ]; do
  case "$1" in
    --unit) UNIT="${2:?--unit에 인수가 필요합니다}"; shift 2 ;;
    --mem-high) MEM_HIGH_OPT="${2:?--mem-high에 인수가 필요합니다}"; shift 2 ;;
    --mem-max) MEM_MAX_OPT="${2:?--mem-max에 인수가 필요합니다}"; shift 2 ;;
    --cpu-quota) CPU_QUOTA_OPT="${2:?--cpu-quota에 인수가 필요합니다}"; shift 2 ;;
    --tasks-max) TASKS_MAX_OPT="${2:?--tasks-max에 인수가 필요합니다}"; shift 2 ;;
    --dry-run) DRY_RUN=1; shift ;;
    --disable) DISABLE=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "알 수 없는 인수: $1 (--help로 사용법 확인)" >&2; exit 2 ;;
  esac
done

DROPIN_DIR="/etc/systemd/system/${UNIT}.service.d"
DROPIN="${DROPIN_DIR}/limits.conf"

if [ "$DISABLE" = "1" ]; then
  if [ "$DRY_RUN" = "1" ]; then
    echo "# 삭제 예정: ${DROPIN} (기존 파일이 있으면 .bak.<타임스탬프>로 먼저 백업)"
    exit 0
  fi
  if [ "$(id -u)" != "0" ]; then
    echo "root 권한이 필요합니다: sudo $0 --disable --unit ${UNIT}" >&2
    exit 1
  fi
  if [ -f "$DROPIN" ]; then
    BACKUP="${DROPIN}.bak.$(date +%Y%m%d%H%M%S)"
    cp -a "$DROPIN" "$BACKUP"
    rm -f "$DROPIN"
    echo "drop-in 삭제 완료: ${DROPIN} (백업: ${BACKUP})"
  else
    echo "drop-in이 존재하지 않아 삭제할 필요가 없습니다: ${DROPIN}"
  fi
  echo
  echo "다음 단계 (자동 실행되지 않음):"
  echo "  systemctl daemon-reload"
  echo "  systemctl restart ${UNIT}.service"
  exit 0
fi

MEM_TOTAL_MB=$(awk '/^MemTotal:/{printf "%d", $2/1024}' /proc/meminfo 2>/dev/null || true)
CPU_CORES=$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || true)

ARTEX_MEM_HIGH="${MEM_HIGH_OPT:-${ARTEX_MEM_HIGH:-}}"
ARTEX_MEM_MAX="${MEM_MAX_OPT:-${ARTEX_MEM_MAX:-}}"
ARTEX_CPU_QUOTA="${CPU_QUOTA_OPT:-${ARTEX_CPU_QUOTA:-}}"
ARTEX_TASKS_MAX="${TASKS_MAX_OPT:-${ARTEX_TASKS_MAX:-4096}}"

if ! LIMITS=$(build_resource_limits "$MEM_TOTAL_MB" "$CPU_CORES"); then
  echo "리소스 제한 파라미터가 잘못되어 파일을 기록하지 않았습니다. --help로 예시를 확인하세요." >&2
  exit 1
fi

if [ -z "$LIMITS" ]; then
  echo "ARTEX_RESOURCE_LIMITS=0: 이번에는 리소스 제한 drop-in을 작성하지 않습니다."
  echo "기존 drop-in을 제거하려면: sudo $0 --disable --unit ${UNIT}"
  exit 0
fi

CONTENT="# scripts/apply-systemd-limits.sh에 의해 생성됨.
# 프로그램 자체적으로 용량에 따라 자동 튜닝하며(설정 페이지 스위치), 이는 시스템 수준의
# 안전장치입니다. MemoryMax에 도달하면 OOM이 전체 호스트 대신 본 서비스만 종료합니다.
[Service]
${LIMITS}"
CONTENT="${CONTENT%$'\n'}"

if [ "$DRY_RUN" = "1" ]; then
  echo "# 대상: ${DROPIN}"
  printf '%s\n' "$CONTENT"
  exit 0
fi

if [ "$(id -u)" != "0" ]; then
  echo "root 권한이 필요합니다: sudo $0 --unit ${UNIT}" >&2
  exit 1
fi

mkdir -p "$DROPIN_DIR"
if [ -f "$DROPIN" ]; then
  BACKUP="${DROPIN}.bak.$(date +%Y%m%d%H%M%S)"
  cp -a "$DROPIN" "$BACKUP"
  echo "기존 drop-in 백업 완료: ${BACKUP}"
fi
printf '%s\n' "$CONTENT" > "$DROPIN"
chmod 644 "$DROPIN"

echo "작성 완료: ${DROPIN}"
echo
echo "다음 단계 (자동 실행되지 않음):"
echo "  systemctl daemon-reload"
echo "  systemctl restart ${UNIT}.service"
echo
echo "적용 후 확인:"
echo "  systemctl show ${UNIT}.service -p MemoryHigh -p MemoryMax -p CPUQuotaPerSecUSec"
echo
echo "참고: 프로그램 시작 로그의 [resource] 줄에서 감지된 용량과 계획을 출력하므로 여기 설정과 대조할 수 있습니다."
