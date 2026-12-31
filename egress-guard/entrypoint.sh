#!/usr/bin/env bash
# egress-guard entrypoint(Artex Strike 포팅판, 원본: BaaRai-ARTEX egress-guard).
#   EGRESS_MODE           monitor (default: log only) | enforce (log + reject) | off (DNS only)
#   ARTEX_SUBNET          the guarded docker network subnet (must match docker-compose.egress-guard.yml)
#   ARTEX_GATEWAY         bridge gateway IP; dnsmasq listens here (artex-strike의 DNS도 여기를 가리킨다)
#   ARTEX_SUBNET6         optional IPv6 subnet; when set, enforce also drops its egress
#   EGRESS_FILTER_GATEWAY 1 = in enforce, also drop non-DNS traffic from the subnet to the
#                         host/gateway (closes the host-proxy bypass). Off by default because
#                         it edits the host INPUT chain. See README "Known gaps".
#   UPSTREAM_DNS          comma-separated upstream resolvers; empty = host /etc/resolv.conf
#   IPSET_TIMEOUT         seconds a resolved IP stays allowed after its last lookup (default 21600)
#
# 원본 저장소와의 차이(본 포팅판):
#   1. SIGUSR1 핫 리로드 추가: dnsmasq 설정을 재생성하고 artex_allow/artex_scope를 비운 뒤
#      다시 채워 dnsmasq만 재시작하므로 컨테이너 전체 재시작이 필요 없다. 작업 범위가 바뀌면
#      scripts/egress_guard_sync.sh가 `kill -USR1 $(cat /run/egress-guard/dnsmasq.pid)`를
#      보내 이 경로를 트리거한다.
#   2. 시작 성공 후 dnsmasq PID를 /run/egress-guard/dnsmasq.pid에 기록한다(동기화 스크립트 및
#      docker-compose.egress-guard.yml의 healthcheck에서 사용).
#   3. 변수명은 업스트림 ARTEX_* 네이밍을 유지한다(업스트림 자체 점검 스크립트/test shim 호환).
#      compose 파일에 각 변수의 의미를 주석으로 설명했다.
#
# Fail-closed (enforce): a blanket deny for the subnet's egress is installed BEFORE the allowlist
# is built and removed only after setup completes. If any setup step fails, the ERR trap leaves
# that deny in place and exits non-zero, so Docker restarts the guard while traffic stays blocked.
# The operator then sees the ARTEX container lose outbound connectivity (except DNS) until the
# guard comes up cleanly. In monitor/off mode a setup failure is non-fatal by design (log only).
set -Eeuo pipefail   # -E so the ERR trap fires for failures inside functions (apply_rules)

MODE="${EGRESS_MODE:-monitor}"
SUBNET="${ARTEX_SUBNET:?ARTEX_SUBNET required}"
GW="${ARTEX_GATEWAY:?ARTEX_GATEWAY required}"
SUBNET6="${ARTEX_SUBNET6:-}"
FILTER_GW="${EGRESS_FILTER_GATEWAY:-0}"
TIMEOUT="${IPSET_TIMEOUT:-21600}"
LISTS=/etc/egress-guard
LOGDIR=/var/log/egress
CONF=/run/egress-guard/dnsmasq.conf
PIDFILE=/run/egress-guard/dnsmasq.pid
IPT=iptables
command -v iptables-nft >/dev/null 2>&1 && IPT=iptables-nft
[ -n "${IPTABLES_BIN:-}" ] && IPT="$IPTABLES_BIN"
IP6T=ip6tables
command -v ip6tables-nft >/dev/null 2>&1 && IP6T=ip6tables-nft
[ -n "${IP6TABLES_BIN:-}" ] && IP6T="$IP6TABLES_BIN"

BOOT_CMT="artex-egress-bootstrap-deny"
V6_CMT="artex-egress-v6-deny"

log() { echo "[egress-guard] $*"; }

case "$MODE" in monitor|enforce|off) ;; *) log "invalid EGRESS_MODE=$MODE"; exit 1;; esac

# Read a list file: strip comments/blank lines, lowercase, drop leading dots/wildcards.
read_list() { [ -f "$1" ] || return 0; sed -e 's/#.*//' -e 's/[[:space:]]//g' "$1" | tr 'A-Z' 'a-z' | sed -e 's/^\*\.//' -e 's/^\.//' | grep -v '^$' || true; }

ensure_docker_user() {
  # DOCKER-USER exists whenever dockerd runs; create it only for standalone tests.
  $IPT -L DOCKER-USER -n >/dev/null 2>&1 || { $IPT -N DOCKER-USER; $IPT -I FORWARD -j DOCKER-USER; }
  if [ -n "$SUBNET6" ] && command -v "$IP6T" >/dev/null 2>&1; then
    $IP6T -L DOCKER-USER -n >/dev/null 2>&1 || { $IP6T -N DOCKER-USER; $IP6T -I FORWARD -j DOCKER-USER; }
  fi
}

bootstrap_deny() {
  # enforce only: block the subnet's egress up-front so a partial setup fails closed.
  [ "$MODE" = enforce ] || return 0
  $IPT -I DOCKER-USER 1 -s "$SUBNET" ! -d "$SUBNET" -m comment --comment "$BOOT_CMT" -j DROP
  if [ -n "$SUBNET6" ] && command -v "$IP6T" >/dev/null 2>&1; then
    $IP6T -I DOCKER-USER 1 -s "$SUBNET6" -m comment --comment "$BOOT_CMT" -j DROP 2>/dev/null \
      || log "WARN: ip6tables unavailable; IPv6 egress NOT filtered"
  elif command -v "$IP6T" >/dev/null 2>&1; then
    log "WARN: ARTEX_SUBNET6 unset; IPv6 egress is NOT filtered (keep the guarded network IPv4-only)"
  fi
}

remove_bootstrap_deny() {
  [ "$MODE" = enforce ] || return 0
  while $IPT -C DOCKER-USER -s "$SUBNET" ! -d "$SUBNET" -m comment --comment "$BOOT_CMT" -j DROP 2>/dev/null; do
    $IPT -D DOCKER-USER -s "$SUBNET" ! -d "$SUBNET" -m comment --comment "$BOOT_CMT" -j DROP
  done
  [ -n "$SUBNET6" ] && command -v "$IP6T" >/dev/null 2>&1 && \
    while $IP6T -C DOCKER-USER -s "$SUBNET6" -m comment --comment "$BOOT_CMT" -j DROP 2>/dev/null; do
      $IP6T -D DOCKER-USER -s "$SUBNET6" -m comment --comment "$BOOT_CMT" -j DROP
    done
  return 0
}

cleanup_rules() {
  # Leave any bootstrap deny untouched here: cleanup runs on stop (on_term), where removing it
  # is correct, and on startup before setup, where re-adding happens in bootstrap_deny.
  remove_bootstrap_deny
  # filter table: detach and delete our chain
  while $IPT -C DOCKER-USER -s "$SUBNET" ! -d "$SUBNET" -j ARTEX-EGRESS 2>/dev/null; do
    $IPT -D DOCKER-USER -s "$SUBNET" ! -d "$SUBNET" -j ARTEX-EGRESS
  done
  $IPT -F ARTEX-EGRESS 2>/dev/null || true
  $IPT -X ARTEX-EGRESS 2>/dev/null || true
  # optional host INPUT filter for the gateway
  while $IPT -C INPUT -s "$SUBNET" -d "$GW" -j ARTEX-EGRESS-HOST 2>/dev/null; do
    $IPT -D INPUT -s "$SUBNET" -d "$GW" -j ARTEX-EGRESS-HOST
  done
  $IPT -F ARTEX-EGRESS-HOST 2>/dev/null || true
  $IPT -X ARTEX-EGRESS-HOST 2>/dev/null || true
  # nat table: DNS redirect
  while $IPT -t nat -C PREROUTING -s "$SUBNET" -j ARTEX-DNS 2>/dev/null; do
    $IPT -t nat -D PREROUTING -s "$SUBNET" -j ARTEX-DNS
  done
  $IPT -t nat -F ARTEX-DNS 2>/dev/null || true
  $IPT -t nat -X ARTEX-DNS 2>/dev/null || true
  # persistent IPv6 deny rule installed in apply_rules
  if [ -n "$SUBNET6" ] && command -v "$IP6T" >/dev/null 2>&1; then
    while $IP6T -C DOCKER-USER -s "$SUBNET6" -m comment --comment "$V6_CMT" -j DROP 2>/dev/null; do
      $IP6T -D DOCKER-USER -s "$SUBNET6" -m comment --comment "$V6_CMT" -j DROP
    done
  fi
}

apply_rules() {
  ipset create artex_allow hash:ip timeout "$TIMEOUT" -exist
  ipset flush artex_allow   # drop IPs allowed in a previous run: a host removed from the
                            # lists must not stay reachable until the ipset timeout expires.
  ipset create artex_scope hash:net -exist
  ipset flush artex_scope
  local n=0
  while read -r cidr; do ipset add artex_scope "$cidr" -exist && n=$((n+1)); done < <(read_list "$LISTS/scope-cidrs.txt")
  log "scope CIDRs loaded: $n"

  [ "$MODE" = off ] && { log "mode off: no firewall rules"; return; }

  # Redirect every DNS query leaving the guarded network to dnsmasq, so tools with
  # hard-coded resolvers (dnsx, bbot, dig @8.8.8.8) still populate the allowlist.
  $IPT -t nat -N ARTEX-DNS
  $IPT -t nat -A ARTEX-DNS -d "$GW" -j RETURN
  $IPT -t nat -A ARTEX-DNS -p udp --dport 53 -j DNAT --to-destination "$GW:53"
  $IPT -t nat -A ARTEX-DNS -p tcp --dport 53 -j DNAT --to-destination "$GW:53"
  $IPT -t nat -I PREROUTING 1 -s "$SUBNET" -j ARTEX-DNS

  $IPT -N ARTEX-EGRESS
  $IPT -A ARTEX-EGRESS -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN
  $IPT -A ARTEX-EGRESS -m set --match-set artex_allow dst -j RETURN
  $IPT -A ARTEX-EGRESS -m set --match-set artex_scope dst -j RETURN
  $IPT -A ARTEX-EGRESS -m limit --limit 30/min --limit-burst 60 -j LOG --log-prefix "ARTEX-EGRESS-$MODE " --log-level 4
  if [ "$MODE" = enforce ]; then
    $IPT -A ARTEX-EGRESS -p tcp -j REJECT --reject-with tcp-reset
    $IPT -A ARTEX-EGRESS -j REJECT --reject-with icmp-port-unreachable
  else
    $IPT -A ARTEX-EGRESS -j RETURN
  fi
  $IPT -I DOCKER-USER 1 -s "$SUBNET" ! -d "$SUBNET" -j ARTEX-EGRESS

  # Optional: close the host-proxy bypass. Traffic from the container to the host/gateway goes
  # through the host INPUT chain, not DOCKER-USER (FORWARD), so a proxy bound on the gateway is
  # otherwise reachable. Off by default because it edits the host INPUT chain.
  if [ "$MODE" = enforce ] && [ "$FILTER_GW" = 1 ]; then
    $IPT -N ARTEX-EGRESS-HOST 2>/dev/null || $IPT -F ARTEX-EGRESS-HOST
    $IPT -A ARTEX-EGRESS-HOST -p udp --dport 53 -j RETURN
    $IPT -A ARTEX-EGRESS-HOST -p tcp --dport 53 -j RETURN
    $IPT -A ARTEX-EGRESS-HOST -j REJECT --reject-with icmp-port-unreachable
    $IPT -I INPUT 1 -s "$SUBNET" -d "$GW" -j ARTEX-EGRESS-HOST
    log "gateway filter on: only DNS to $GW allowed from the subnet"
  fi

  if [ "$MODE" = enforce ] && [ -n "$SUBNET6" ] && command -v "$IP6T" >/dev/null 2>&1; then
    $IP6T -I DOCKER-USER 1 -s "$SUBNET6" -m comment --comment "$V6_CMT" -j DROP
    log "IPv6 egress deny installed (subnet6=$SUBNET6)"
  fi

  log "firewall rules applied (mode=$MODE, subnet=$SUBNET)"
}

write_dnsmasq_conf() {
  mkdir -p "$(dirname "$CONF")" "$LOGDIR"
  {
    echo "listen-address=$GW"
    echo "bind-dynamic"
    echo "except-interface=lo"
    echo "no-hosts"
    echo "cache-size=10000"
    echo "log-queries=extra"
    echo "log-facility=$LOGDIR/dnsmasq.log"
    if [ -n "${UPSTREAM_DNS:-}" ]; then
      echo "no-resolv"
      IFS=',' read -ra ups <<< "$UPSTREAM_DNS"
      for u in "${ups[@]}"; do echo "server=$u"; done
    fi
  } > "$CONF"
  local n=0
  while read -r d; do echo "ipset=/$d/artex_allow" >> "$CONF"; n=$((n+1)); done < <(read_list "$LISTS/base-domains.txt"; read_list "$LISTS/scope-domains.txt")
  log "allowed domain suffixes: $n"
}

start_dnsmasq() {
  # (Re)start dnsmasq from the (re)generated config; keep the pidfile fresh for
  # scripts/egress_guard_sync.sh (USR1 reload) and the compose healthcheck.
  mkdir -p "$(dirname "$PIDFILE")"
  dnsmasq -k -C "$CONF" &
  DNSMASQ_PID=$!
  echo "$DNSMASQ_PID" > "$PIDFILE"
  log "dnsmasq listening on $GW:53 (pid $DNSMASQ_PID)"
}

# Artex Strike 포팅 추가: SIGUSR1 핫 리로드(작업 범위 연동).
#   1) dnsmasq 설정 재생성(동기화 스크립트가 scope-domains.txt / scope-cidrs.txt를 방금 갱신했을 수 있다)
#   2) artex_allow/artex_scope를 비우고 새 목록으로 다시 채운다(제거된 대상이 허용 집합에 남지 않도록 방지)
#   3) 새 설정으로 dnsmasq를 재시작하며 방화벽 체인 자체는 건드리지 않는다
# 설정 생성에 실패하면(set -e로 인해 write_dnsmasq_conf가 오류 발생) 기존 dnsmasq와 기존 규칙을 유지한다.
reload_guard() {
  log "SIGUSR1 received: reloading allowlist"
  write_dnsmasq_conf
  dnsmasq --test -C "$CONF" >/dev/null 2>&1 || { log "reload aborted: dnsmasq config test failed, keeping old config"; exit 1; }
  # ipset 재적재: dnsmasq가 도메인을 다시 해석하기 전에 기존 허용 IP가 계속 유효하지 않도록 비운다.
  ipset flush artex_allow 2>/dev/null || true
  ipset flush artex_scope 2>/dev/null || true
  while read -r cidr; do ipset add artex_scope "$cidr" -exist || true; done < <(read_list "$LISTS/scope-cidrs.txt")
  kill "$DNSMASQ_PID" 2>/dev/null || true
  wait "$DNSMASQ_PID" 2>/dev/null || true
  start_dnsmasq
  log "reload complete"
}

on_term() { log "stopping"; [ -n "${DNSMASQ_PID:-}" ] && kill "$DNSMASQ_PID" 2>/dev/null || true; cleanup_rules; exit 0; }
trap on_term TERM INT
trap reload_guard USR1

# Setup is fail-closed in enforce: install the blanket deny first, and keep it if anything below
# throws. The ERR trap fires under `set -e` before the shell exits.
on_setup_err() { local rc=$?; log "FATAL: setup failed (rc=$rc); fail-closed deny left in place, exiting for restart"; exit "$rc"; }
trap on_setup_err ERR

cleanup_rules
ensure_docker_user
bootstrap_deny
apply_rules
write_dnsmasq_conf
dnsmasq --test -C "$CONF"
remove_bootstrap_deny
trap - ERR   # setup done; a later dnsmasq exit is handled below, not as a fatal setup error.
start_dnsmasq

while :; do
  wait "$DNSMASQ_PID"
  code=$?
  # SIGUSR1 interrupts wait (code > 128) and reload_guard has already restarted
  # dnsmasq with a new PID; continue the wait loop.
  if [ "$code" -gt 128 ]; then
    log "signal received (rc=$code), continuing"
    continue
  fi
  break
done
# dnsmasq died unexpectedly: leave rules in place (fail closed) and let docker restart us.
log "dnsmasq exited; rules left in place"
exit 1
