#!/usr/bin/env bash
# egress-guard 작업 범위 연동: Artex Strike의 작업 범위(PostgreSQL task_scope 테이블)를
# egress-guard 화이트리스트 목록으로 동기화하고 실행 중인 guard에 SIGUSR1 핫 리로드를 수행합니다.
#
# 데이터 출처 (Artex Strike 단일 저장소 = PostgreSQL, compose로 postgres 컨테이너에 접속해 조회):
#   task_scope (kind ∈ root_domain/subdomain → scope-domains.txt;
#               kind ∈ ip/cidr            → scope-cidrs.txt)
#   + kind=company 작업 범위 → 해당 회사 소속 자산(assets.root_domain/domain/ip)을 두 목록에 반영
#   삭제/아카이브되지 않은 작업만 포함: tasks.deleted_at IS NULL AND archived_at IS NULL
#   상태 ∈ created/running/paused/timeout (timeout은 재개 가능하므로 유지;
#   done/failed의 이전 범위는 화이트리스트에서 제외하여 허용 범위를 최소화).
# 리로드: egress-guard 컨테이너 PID 1(tini, entrypoint로 전달)에 SIGUSR1 전송,
#   entrypoint.sh가 수신 후 dnsmasq 설정 재생성 + ipset 재주입 및 dnsmasq 재시작 수행(상단 주석 참조);
#   실패 시 `docker compose restart egress-guard`로 폴백.
#
# 사용법 (저장소 루트, Linux 호스트에서 실행):
#   ./scripts/egress_guard_sync.sh                 # 동기화 및 핫 리로드 (변경 시에만 리로드)
#   ./scripts/egress_guard_sync.sh --no-reload     # 목록만 작성하고 리로드 안 함 (디버깅)
#   ./scripts/egress_guard_sync.sh --help
# 자동 연동: crontab/systemd timer로 주기 실행(예: 5분마다)하면 새 작업 범위가 다음 주기에
# 자동 반영됨 — docs/egress-guard-deployment-and-ops.md '화이트리스트 업데이트 절차' 참조.
# Linux/Docker 전용: Windows/macOS Docker Desktop은 egress-guard(host 네트워크 모드)를 지원하지 않음.
#
# 환경 변수 (선택):
#   ARTEX_DB_NAME  데이터베이스 이름 (기본: .env의 POSTGRES_DB, 없으면 artex-strike)
#   COMPOSE_FILE   추가 compose 파일 (기본: docker-compose.yml + docker-compose.egress-guard.yml)
set -euo pipefail

SCRIPT_NAME="$(basename "$0")"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

LISTS_DIR="$ROOT/egress-guard/lists"
DOMAINS_FILE="$LISTS_DIR/scope-domains.txt"
CIDRS_FILE="$LISTS_DIR/scope-cidrs.txt"
NO_RELOAD=0
COMPOSE_FILES=(-f docker-compose.yml -f docker-compose.egress-guard.yml)

info() { printf '\033[36m[정보]\033[0m %s\n' "$*"; }
ok()   { printf '\033[32m[완료]\033[0m %s\n' "$*"; }
warn() { printf '\033[33m[주의]\033[0m %s\n' "$*"; }
die()  { printf '\033[31m[실패]\033[0m %s\n' "$*" >&2; exit 1; }

usage() { sed -n '2,30p' "$0" | sed 's/^# \{0,1\}//'; exit 0; }

while [ $# -gt 0 ]; do
  case "$1" in
    --no-reload) NO_RELOAD=1; shift ;;
    --lists-dir) LISTS_DIR="${2:-}"; DOMAINS_FILE="$LISTS_DIR/scope-domains.txt"; CIDRS_FILE="$LISTS_DIR/scope-cidrs.txt"; shift 2 ;;
    -h|--help) usage ;;
    *) die "알 수 없는 인자: $1 (--help로 사용법 확인)" ;;
  esac
done

command -v docker >/dev/null 2>&1 || die "PATH에 docker가 없습니다"

# 데이터베이스 이름: 환경 변수 > .env의 POSTGRES_DB > artex-strike
DB_NAME="${ARTEX_DB_NAME:-}"
if [ -z "$DB_NAME" ] && [ -f .env ]; then
  DB_NAME="$(sed -n 's/^POSTGRES_DB=//p' .env | head -1 | tr -d '"' | tr -d "'")"
fi
DB_NAME="${DB_NAME:-artex-strike}"

COMPOSE=(docker compose "${COMPOSE_FILES[@]}")
[ -n "${COMPOSE_FILE:-}" ] && COMPOSE=(docker compose "${COMPOSE_FILES[@]}" -f "$COMPOSE_FILE")

PSQL=("${COMPOSE[@]}" exec -T -u postgres postgres psql -U postgres -d "$DB_NAME" -tA -F $'\t' -X)
# -X: .psqlrc 미사용; -t: 헤더 없음; -A: 정렬 없음; -F: 탭 구분자.

# ---------- 1. 작업 범위 조회 (도메인 유형) ----------
SQL_DOMAINS="
SELECT DISTINCT lower(btrim(ts.domain))
FROM task_scope ts
JOIN tasks t ON t.id = ts.task_id
WHERE t.deleted_at IS NULL
  AND t.archived_at IS NULL
  AND t.status IN ('created','running','paused','timeout')
  AND ts.kind IN ('root_domain','subdomain')
  AND ts.domain IS NOT NULL AND btrim(ts.domain) <> ''
UNION
SELECT DISTINCT lower(btrim(COALESCE(a.root_domain, a.domain)))
FROM task_scope ts
JOIN tasks t ON t.id = ts.task_id AND t.deleted_at IS NULL AND t.archived_at IS NULL
  AND t.status IN ('created','running','paused','timeout')
JOIN assets a ON ts.kind = 'company' AND ts.company_id = a.company_id
WHERE COALESCE(a.root_domain, a.domain) IS NOT NULL AND btrim(COALESCE(a.root_domain, a.domain)) <> ''
ORDER BY 1;"

# ---------- 2. 작업 범위 조회 (IP/CIDR 유형) ----------
SQL_CIDRS="
SELECT DISTINCT host(ts.net) || '/' || masklen(ts.net)
FROM task_scope ts
JOIN tasks t ON t.id = ts.task_id
WHERE t.deleted_at IS NULL
  AND t.archived_at IS NULL
  AND t.status IN ('created','running','paused','timeout')
  AND ts.kind IN ('ip','cidr')
  AND family(ts.net) = 4
UNION
SELECT DISTINCT a.ip || '/32'
FROM task_scope ts
JOIN tasks t ON t.id = ts.task_id AND t.deleted_at IS NULL AND t.archived_at IS NULL
  AND t.status IN ('created','running','paused','timeout')
JOIN assets a ON ts.kind = 'company' AND ts.company_id = a.company_id
WHERE a.ip IS NOT NULL AND btrim(a.ip) <> '' AND a.ip !~ ':'
ORDER BY 1;"

mkdir -p "$LISTS_DIR"

run_query() {
  local sql="$1"
  "${PSQL[@]}" -c "$sql" 2>/tmp/egress_sync_psql.err || {
    warn "psql 쿼리 실패 ($DB_NAME):"; sed 's/^/    /' /tmp/egress_sync_psql.err >&2 || true
    die "작업 범위 조회 실패: compose 서비스 postgres가 실행 중이고 데이터베이스 이름(ARTEX_DB_NAME=$DB_NAME)이 올바른지 확인하세요"
  }
}

DOMAINS_TMP="$(mktemp)"
CIDRS_TMP="$(mktemp)"
trap 'rm -f "$DOMAINS_TMP" "$CIDRS_TMP" /tmp/egress_sync_psql.err' EXIT

# 목록 생성 (헤더 주석 포함; read_list가 주석 행을 제거함)
{
  echo "# 평가 범위: 대상 도메인 접미사 (scripts/egress_guard_sync.sh 자동 생성, 수동 편집 금지)"
  echo "# 출처: PostgreSQL task_scope (kind=root_domain/subdomain) + company 범위 연관 자산"
  echo "# 생성 시각: $(date '+%F %T %Z')"
  run_query "$SQL_DOMAINS" | grep -E '^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$' || true
} > "$DOMAINS_TMP"

{
  echo "# 평가 범위: 대상 IP/CIDR (scripts/egress_guard_sync.sh 자동 생성, 수동 편집 금지)"
  echo "# 출처: PostgreSQL task_scope (kind=ip/cidr) + company 범위 연관 자산 IP (IPv4-only)"
  echo "# 생성 시각: $(date '+%F %T %Z')"
  run_query "$SQL_CIDRS" | grep -E '^[0-9]{1,3}(\.[0-9]{1,3}){3}/[0-9]{1,2}$' || true
} > "$CIDRS_TMP"

changed=0
for pair in "$DOMAINS_TMP:$DOMAINS_FILE" "$CIDRS_TMP:$CIDRS_FILE"; do
  tmp="${pair%%:*}"; dst="${pair#*:}"
  if [ ! -f "$dst" ] || ! cmp -s "$tmp" "$dst"; then
    mv -f "$tmp" "$dst"
    ok "$(basename "$dst") 업데이트 완료 ($(grep -cv '^#' "$dst" || true)건)"
    changed=1
  else
    info "변경 없음: $(basename "$dst")"
  fi
done

if [ "$changed" -eq 0 ]; then
  ok "작업 범위와 화이트리스트 목록이 일치하여 리로드가 필요하지 않습니다"
  exit 0
fi

if [ "$NO_RELOAD" -eq 1 ]; then
  warn "--no-reload: 목록은 저장되었으나 guard 리로드를 실행하지 않았습니다"
  exit 0
fi

# ---------- 3. SIGUSR1 핫 리로드 (실패 시 컨테이너 전체 재시작으로 폴백) ----------
if "${COMPOSE[@]}" exec -T egress-guard kill -USR1 1 >/dev/null 2>&1; then
  ok "egress-guard에 SIGUSR1 전송 완료 (화이트리스트 핫 리로드)"
else
  warn "핫 리로드 시그널 전송 실패, 컨테이너 전체 재시작으로 폴백합니다"
  "${COMPOSE[@]}" restart egress-guard >/dev/null
  ok "egress-guard 재시작 완료 (화이트리스트 리로드)"
fi
