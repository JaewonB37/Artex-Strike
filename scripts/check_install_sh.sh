#!/usr/bin/env bash
# install.sh의 정적 속성 검사.
#
# 2026-10-22 실제 서버(Kali 2026.3)에서 신규 설치를 진행할 때 이 네 가지가 모두
# 문제로 드러났으며, 「로컬에서 한 번 돌려봐서는 알 수 없고 실제 설치해야 터지는」 유형입니다:
#
#  1. curl의 --retry는 기본적으로 **SSL 중단을 재시도하지 않습니다**(--retry는
#     타임아웃/429/5xx 같은 일시적 오류만 처리). 프록시를 통해 17MB 릴리스 패키지를
#     다운로드하다 연결이 끊기면(SSL_read: unexpected eof) curl이 바로 포기하여
#     재시도 옵션이 무용지물이 됩니다.
#  2. 다운로드 실패 시 **die 하지 않아** 스크립트가 계속 진행되고, 마지막에
#     「압축 해제 실패(unzip 필요)」를 출력해 네트워크 문제를 패키지 손상으로 오인시킵니다.
#  3. SHA256SUMS를 가져오지 못할 때 warn만 찍고 **검증을 건너뜁니다**——체크섬 파일을
#     가져오지 못하면 검증하지 않은 것과 같아 공급망 보안의 치명적 결함입니다.
#  4. 이어받기 미지원: 17MB를 90%까지 받다 끊기면 처음부터 다시 받아야 합니다.
#
# 이 항목들은 실제 설치 없이 grep만으로 정적 검증이 가능합니다.
set -uo pipefail

# MSYS(Git Bash)에서는 pwd가 /d/... 형식을 반환해 bash -n과 grep이 읽지 못하므로
# Windows 절대 경로로 변환한 뒤 하위 프로세스에 전달합니다.
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -W 2>/dev/null || cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TARGET="${1:-$SCRIPT_DIR/install.sh}"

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

printf '=== 검사 대상: %s ===\n' "$TARGET"

# 1) curl은 반드시 --retry-all-errors를 포함해야 함 (그렇지 않으면 SSL 중단 시 재시도 안 함).
#    판정 시 주석 줄을 제외해야 함——이 파일 상단 설명에도 '--retry-all-errors'가 적혀 있어
#    제외하지 않으면 grep이 주석에 매칭되어 항상 ok(거짓 양성)가 됨.
check "curl에 --retry-all-errors 포함 (SSL 중단도 재시도)" \
  bash -c '
    grep -v "^[[:space:]]*#" "'"$TARGET"'" | grep -q -- "--retry-all-errors"
  '

# 2) 릴리스 패키지 다운로드 실패 시 즉시 die해야 하며, 압축 해제 단계까지 미루면 안 됨.
#    엄격한 판정: 릴리스 패키지를 받는 curl 호출 **전체 구문**(\ 줄바꿈 포함)에
#    || die가 반드시 있어야 함.
#    (이전에 「아래 3줄 안에 die 존재」로 작성했다가 마침 다른 if 분기의 die가 걸려
#    거짓 양성으로 통과한 적이 있음. 잘못 작성된 테스트는 없는 것보다 못함.)
check "릴리스 패키지 다운로드 실패 시 즉시 die (압축 해제까지 오류 미루지 않음)" \
  bash -c '
    awk "
      /releases\/download\/\\\$VERSION\/\\\$zip/ && !/SHA256SUMS/ { hit=1 }
      hit { printf \"%s\\n\", \$0 }
      hit && !/\\\\$/ { exit }
    " "'"$TARGET"'" | grep -q "|| die"
  '

# 3) SHA256SUMS를 가져오지 못하면 즉시 die해야 하며, warn만 남기고 우회 통과하면 안 됨.
#    판정: SHA256SUMS를 받는 curl 호출 **전체 구문**(\ 줄바꿈 포함)에 || die가 있어야 함.
#    특정 안내 문구가 아닌 curl 호출 자체를 검사함——문구는 수정 시 바뀔 수 있어
#    문구에 묶으면 오탐이 발생함.
check "SHA256SUMS 조회 실패 시 즉시 die (검증 생략 금지)" \
  bash -c '
    awk "
      /^[[:space:]]*#/ { next }
      /SHA256SUMS/ && !/grep / { hit=1 }
      hit { printf \"%s\\n\", \$0 }
      hit && !/\\\\$/ { exit }
    " "'"$TARGET"'" | grep -q "|| die"
  '

# 4) 대용량 파일 다운로드는 이어받기(-C -)를 지원해야 함. 마찬가지로 주석 줄 제외.
check "릴리스 패키지 다운로드 이어받기 지원 (-C -)" \
  bash -c '
    grep -v "^[[:space:]]*#" "'"$TARGET"'" | grep -q -- "-C -"
  '

# 5) 스크립트 자체 구문 정상 여부 (bash -n).
check "install.sh 구문 정상 (bash -n)" bash -n "$TARGET"

# 6) 스크립트가 set -euo pipefail로 시작하는지 확인 (오류 시 즉시 중단).
check "install.sh에 set -euo pipefail 활성화" \
  grep -q 'set -euo pipefail' "$TARGET"

# 7) 데이터베이스 역할(role)이 이미 존재할 때 비밀번호를 반드시 동기화해야 함.
#
# 실제 겪은 함정(2026-10-22 실제 설치): 서버에 기존 artex-strike 역할이 남아 있을 때 스크립트가
# 「이미 존재 → 생성 건너뜀」 분기로 빠지지만 config.json에는 **새로 생성된** 비밀번호가
# 기록되어 서비스 기동 시 SASL 인증 실패로 반복 종료되며 원인을 찾기 어려웠음.
check "역할 이미 존재 시 비밀번호 동기화 (ALTER ROLE)" \
  bash -c '
    grep -v "^[[:space:]]*#" "'"$TARGET"'" | grep -q "ALTER ROLE artex-strike LOGIN PASSWORD"
  '

if [ "$fail" -gt 0 ]; then
  printf '\n=== %d개 항목 검사 실패 ===\n' "$fail"
  exit 1
fi
printf '\n=== 모든 검사 통과 ===\n'
