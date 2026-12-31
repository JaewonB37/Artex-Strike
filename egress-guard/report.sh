#!/usr/bin/env bash
# egress-guard 교정 보고서(Artex Strike 포팅판).
#   1) 방화벽이 표시한(차단 예정/차단됨) 목적지의 DNS 이름 역조회
#   2) ARTEX 컨테이너가 해석했지만 허용 목록에 없는 도메인
# 사용법: egress-guard/report.sh [since]   (기본 since: "24 hours ago"; journalctl 문법)
# 커널 로그를 읽으려면 adm/systemd-journal 그룹 권한 또는 sudo가 필요하다.
# 참고: 컨테이너 내부 dnsmasq 로그는 호스트 egress-guard/logs/dnsmasq.log에 저장되며(compose 마운트),
#       본 스크립트는 호스트에서 저장소 루트를 작업 디렉터리로 실행하면 읽을 수 있다.
set -euo pipefail
cd "$(dirname "$0")"
SINCE="${1:-24 hours ago}"
LOG=logs/dnsmasq.log

suffixes() { sed -e 's/#.*//' -e 's/[[:space:]]//g' lists/base-domains.txt lists/scope-domains.txt | tr 'A-Z' 'a-z' | sed -e 's/^\*\.//' -e 's/^\.//' | grep -v '^$' || true; }

declare -A ip2name
if [ -f "$LOG" ]; then
  while read -r name ip; do ip2name[$ip]="$name"; done < <(awk '/ reply / && / is [0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$/ {for(i=1;i<=NF;i++) if($i=="reply"){print $(i+1), $NF}}' "$LOG")
fi

echo "=== 1) Connections flagged by the firewall (since: $SINCE) ==="
if journalctl -k --since "$SINCE" -q --no-pager -g 'ARTEX-EGRESS-' >/dev/null 2>&1; then
  journalctl -k --since "$SINCE" -q --no-pager -g 'ARTEX-EGRESS-' \
    | grep -oE 'ARTEX-EGRESS-[a-z]+ .*DST=[0-9.]+.*PROTO=[A-Z]+( .*DPT=[0-9]+)?' \
    | sed -E 's/^ARTEX-EGRESS-([a-z]+) .*DST=([0-9.]+).*PROTO=([A-Z]+)( .*DPT=([0-9]+))?.*/\1 \2 \3 \5/' \
    | sort | uniq -c | sort -rn \
    | while read -r cnt mode ip proto port; do printf '%6s  %-8s %-16s %-5s %-6s %s\n' "$cnt" "$mode" "$ip" "$proto" "${port:--}" "${ip2name[$ip]:-(no DNS: direct IP)}"; done
else
  echo "(cannot read kernel log: run with sudo or add your user to the adm group)"
fi

echo
echo "=== 2) Resolved names outside the allowlist (candidates to allow or investigate) ==="
if [ -f "$LOG" ]; then
  mapfile -t sfx < <(suffixes)
  awk '/ query\[(A|AAAA)\] / {for(i=1;i<=NF;i++) if($i ~ /^query\[/){print tolower($(i+1))}}' "$LOG" | sort | uniq -c | sort -rn \
    | while read -r cnt name; do
        ok=0; for s in "${sfx[@]}"; do [[ "$name" == "$s" || "$name" == *".$s" ]] && { ok=1; break; }; done
        [ $ok -eq 0 ] && printf '%6s  %s\n' "$cnt" "$name"
      done
else
  echo "(no $LOG yet)"
fi
