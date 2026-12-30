#!/usr/bin/env sh
# 정적 게이트 (issue #34): web/src에서 URL을 조합할 때 반드시 withBase() / sseUrl()을
# 거쳐야 합니다. 그렇지 않으면 경로 접두사를 활성화했을 때 해당 요청이 접두사 외부로
# 빠져나갑니다(404 또는 리버스 프록시 우회).
# 예외: 일치하는 줄에 base-path-allow 주석이 포함된 경우; 새 예외 추가 시 사유 명시 필수.
set -eu
cd "$(dirname "$0")/.."

status=0

report() {
  printf '%s\n' "$1"
  status=1
}

check() {
  pattern=$1
  desc=$2
  hits=$(grep -rnE "$pattern" web/src --include='*.ts' --include='*.tsx' || true)
  [ -z "$hits" ] && return 0
  old_ifs=$IFS
  IFS='
'
  for line in $hits; do
    case $line in
      *withBase* | *sseUrl* | *base-path-allow*) continue ;;
    esac
    report "$desc: $line"
  done
  IFS=$old_ifs
}

check 'fetch\(["'"'"'`]/api' 'fetch 루트 절대 경로는 반드시 withBase()를 사용해야 함'
check 'new EventSource\(["'"'"'`]/' 'EventSource 루트 절대 경로는 반드시 sseUrl()을 사용해야 함'
check 'window\.location\.(href|assign|replace)[[:space:]]*=[[:space:]]*["'"'"'`]/' 'window.location 이동은 반드시 withBase()를 사용해야 함'
check 'window\.location\.(assign|replace)\(["'"'"'`]/' 'window.location 이동은 반드시 withBase()를 사용해야 함'
check '<(a|img|form)[^>]+(href|src|action)=["'"'"']/' '링크/리소스/폼 루트 절대 경로는 반드시 withBase()를 사용해야 함'

if [ "$status" -eq 0 ]; then
  echo "base-path static gate: ok"
fi
exit "$status"
