#!/usr/bin/env bash
# restore.sh — Artex Strike 복원: 먼저 sha256을 검증한 뒤 데이터베이스/데이터 디렉터리/설정 키를 순차적으로 복원한다.
#
# backup.sh와 쌍으로 사용한다(엔지니어링 감사 PJ-002/PJ-003 시정). 어느 단계든 실패하면 0이 아닌 코드로 종료한다.
# 데이터베이스 복원은 기존 DB를 DROP하므로 **반드시 --yes를 명시**해야 하며, 먼저 서비스를 중지할 것을 권장한다:
#   systemctl stop artex-strike artex-strike-hostd   (바이너리 설치)
#   docker compose ... stop artex-strike      (Docker 설치, 애플리케이션만 중지하고 postgres는 유지)
#
# 사용법(매개변수는 backup.sh와 동일 기준):
#   systemctl stop artex-strike artex-strike-hostd
#   scripts/restore.sh --backup /var/backups/artex_strike/backup-20261225-030000 \
#       --dsn 'postgres://artex_strike:PW@127.0.0.1:5432/artex_strike?sslmode=disable' --yes
#   scripts/restore.sh --backup ... --as-postgres artex-strike --yes
#
# 매개변수:
#   --backup DIR     백업 디렉터리(SHA256SUMS 필수 포함)
#   --data-dir DIR   애플리케이션 데이터 디렉터리(기본값 /opt/artex_strike/data)
#   --config-dir DIR 설정 디렉터리(기본값 /opt/artex_strike)
#   --dsn DSN        libpq 연결 문자열(또는 --as-postgres DB)
#   --as-postgres DB peer 인증 환경의 DB명(해당 DB로 복원)
#   --docker-exec NAME 컨테이너 경로: `docker exec -i NAME`으로 psql 실행(Docker 배포 환경에서
#                      호스트에 psql 클라이언트가 없을 때; --db/--db-user와 함께 사용)
#   --db NAME / --db-user NAME  컨테이너 경로의 DB명/사용자(기본값 artex-strike/artex_strike)
#   --yes            실행 확인(DB를 DROP하고 재생성함)
set -euo pipefail

BACKUP=""
DATA_DIR=/opt/artex_strike/data
CONFIG_DIR=/opt/artex_strike
DSN="${ARTEX_PG_DSN:-}"
AS_POSTGRES_DB=""
DOCKER_EXEC=""
DOCKER_DB="artex-strike"
DOCKER_DB_USER="artex-strike"
ASSUME_YES=0

die() { echo "[restore] 오류: $*" >&2; exit 1; }
log() { echo "[restore] $*"; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --backup) BACKUP="$2"; shift 2 ;;
    --data-dir) DATA_DIR="$2"; shift 2 ;;
    --config-dir) CONFIG_DIR="$2"; shift 2 ;;
    --dsn) DSN="$2"; shift 2 ;;
    --as-postgres) AS_POSTGRES_DB="$2"; shift 2 ;;
    --docker-exec) DOCKER_EXEC="$2"; shift 2 ;;
    --db) DOCKER_DB="$2"; shift 2 ;;
    --db-user) DOCKER_DB_USER="$2"; shift 2 ;;
    --yes) ASSUME_YES=1; shift ;;
    *) die "알 수 없는 매개변수: $1" ;;
  esac
done

[[ -n "$BACKUP" ]] || die "--backup <디렉터리>를 지정해야 합니다"
[[ -d "$BACKUP" ]] || die "백업 디렉터리가 없습니다: $BACKUP"
[[ -f "$BACKUP/SHA256SUMS" ]] || die "SHA256SUMS가 없습니다(불완전한 백업이므로 복원 거부)"
[[ -n "$DSN" || -n "$AS_POSTGRES_DB" || -n "$DOCKER_EXEC" ]] || die "DB 연결 정보가 없습니다: --dsn / ARTEX_PG_DSN / --as-postgres / --docker-exec"
[[ "$ASSUME_YES" -eq 1 ]] || die "복원은 DB를 DROP 후 재생성하고 데이터 디렉터리를 덮어씁니다. 확인하려면 --yes를 추가하세요"

# ---- 1) 무결성 검증 우선: 검증 실패 시 단 1바이트도 변경하지 않음 --------------
log "백업 무결성 검증 중..."
( cd "$BACKUP" && sha256sum -c SHA256SUMS --quiet ) || die "SHA256 검증 실패 — 백업이 손상되어 복원을 중단합니다"

# ---- 2) 데이터베이스 ---------------------------------------------------------
DB_NAME=""
if [[ -n "$DOCKER_EXEC" ]]; then
  DB_NAME="$DOCKER_DB"
elif [[ -n "$AS_POSTGRES_DB" ]]; then
  DB_NAME="$AS_POSTGRES_DB"
else
  # DSN에서 DB명 추출(URL path 또는 keyword=value 두 형식 모두 지원).
  DB_NAME=$(sed -n 's#^.*/\([^/?]*\)(\?.*)?$#\1#p' <<<"$DSN")
  [[ -n "$DB_NAME" ]] || DB_NAME=$(awk '{for(i=1;i<=NF;i++) if($i=="dbname") print $(i+1)}' <<<"$DSN")
fi
[[ -n "$DB_NAME" ]] || die "연결 정보에서 DB 이름을 파싱할 수 없습니다"

log "데이터베이스 $DB_NAME 복원 중(DROP 후 재생성)..."
if [[ -n "$DOCKER_EXEC" ]]; then
  # Docker 환경: DROP/CREATE는 postgres 유지보수 DB에 접속해 실행하고, 데이터 적재는 대상 DB에 접속한다.
  docker exec "$DOCKER_EXEC" psql -U "$DOCKER_DB_USER" -d postgres -q -c \
    "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname='$DB_NAME' AND pid<>pg_backend_pid()"
  docker exec "$DOCKER_EXEC" psql -U "$DOCKER_DB_USER" -d postgres -q -c "DROP DATABASE IF EXISTS \"$DB_NAME\""
  docker exec "$DOCKER_EXEC" psql -U "$DOCKER_DB_USER" -d postgres -q -c "CREATE DATABASE \"$DB_NAME\""
  zcat "$BACKUP/db.sql.gz" | docker exec -i "$DOCKER_EXEC" psql -v ON_ERROR_STOP=1 -U "$DOCKER_DB_USER" -d "$DB_NAME" -q
elif [[ -n "$AS_POSTGRES_DB" ]]; then
  sudo -n -u postgres psql -d postgres -q -c \
    "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname='$DB_NAME' AND pid<>pg_backend_pid()"
  sudo -n -u postgres psql -d postgres -q -c "DROP DATABASE IF EXISTS \"$DB_NAME\""
  sudo -n -u postgres psql -d postgres -q -c "CREATE DATABASE \"$DB_NAME\""
  zcat "$BACKUP/db.sql.gz" | sudo -n -u postgres psql -v ON_ERROR_STOP=1 -d "$DB_NAME" -q
else
  psql "$DSN" -q -c "SELECT 1" >/dev/null 2>&1 || die "DSN에 연결할 수 없습니다"
  # DROP은 반드시 postgres 유지보수 DB에 접속해 실행해야 한다(PG는 현재 접속 중인 DB의 DROP을 금지함).
  # 리허설 실측: 대상 DB 연결에서 직접 DROP하면 cannot drop the currently open database 오류 발생.
  adminDSN="${DSN%%\?*}"
  adminDSN="${adminDSN%/*}/postgres"
  psql "$adminDSN" -q -c \
    "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname='$DB_NAME' AND pid<>pg_backend_pid()"
  psql "$adminDSN" -q -c "DROP DATABASE IF EXISTS \"$DB_NAME\""
  psql "$adminDSN" -q -c "CREATE DATABASE \"$DB_NAME\""
  zcat "$BACKUP/db.sql.gz" | psql -v ON_ERROR_STOP=1 "$DSN" -q
fi
N=$( (zcat "$BACKUP/db.sql.gz" | grep -c '^CREATE TABLE') || true )
log "데이터베이스 복원 OK(${N}개 테이블)"

# ---- 3) 데이터 디렉터리 ------------------------------------------------------
shopt -s nullglob
tars=( "$BACKUP"/data-*.tar.gz )
if [[ ${#tars[@]} -eq 0 ]]; then
  log "백업에 데이터 디렉터리 아카이브가 없어 건너뜁니다"
else
  mkdir -p "$DATA_DIR"
  for t in "${tars[@]}"; do
    log "$(basename "$t") 복원 → $DATA_DIR"
    tar -xzf "$t" -C "$DATA_DIR"
  done
fi

# ---- 4) 설정 및 키 -----------------------------------------------------------
for f in config.json jwt.key; do
  if [[ -f "$BACKUP/$f" ]]; then
    cp -p "$BACKUP/$f" "$CONFIG_DIR/$f"
    chmod 600 "$CONFIG_DIR/$f" 2>/dev/null || true
    log "$f 복원 완료"
  fi
done

log "복원 완료. 서비스 시작: systemctl start artex-strike artex-strike-hostd (또는 docker compose start artex-strike)"
