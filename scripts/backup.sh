#!/usr/bin/env bash
# backup.sh — Artex Strike 백업: PostgreSQL + 애플리케이션 데이터 디렉터리 + 설정/키, sha256 자체 검증 포함.
#
# 포함 범위(엔지니어링 감사 PJ-002/PJ-003 시정):
#   1. PostgreSQL 전체 DB 덤프(gzip; 파이프라인 실패는 pipefail로 전파, DB명은 매개변수/DSN에서 추출하며 하드코딩하지 않음)
#   2. 데이터 디렉터리의 모든 1단계 하위 디렉터리(traffic/tasks/sessions/uploads/...)를 개별 아카이브
#   3. 설정 및 키: config.json, jwt.key(jwt.key 유실 시 모든 세션 토큰 무효화)
#   4. 산출물 목록 SHA256SUMS 생성 및 즉시 재검증; 어느 단계든 실패하면 0이 아닌 코드로 종료하며 호출자(업그레이드 절차)는 중단해야 함
#
# 사용법:
#   scripts/backup.sh --dsn 'postgres://artex_strike:PW@127.0.0.1:5432/artex_strike?sslmode=disable'
#   ARTEX_PG_DSN=... scripts/backup.sh
#   sudo -n -u postgres pg_dump 환경: scripts/backup.sh --as-postgres artex_strike --data-dir /opt/artex_strike/data
#
# 주요 매개변수:
#   --out DIR        백업 루트 디렉터리(기본값 /var/backups/artex_strike)
#   --data-dir DIR   애플리케이션 데이터 디렉터리(기본값 /opt/artex_strike/data)
#   --config-dir DIR 설정 디렉터리, config.json/jwt.key 포함(기본값 /opt/artex_strike)
#   --dsn DSN        libpq 연결 문자열(우선순위: --dsn > $ARTEX_PG_DSN > --as-postgres)
#   --as-postgres DB `sudo -n -u postgres pg_dump DB` 사용(peer 인증 환경), DB=DB명
#   --docker-exec NAME 컨테이너 경로: `docker exec NAME`으로 pg_dump 실행(Docker 배포 환경에서
#                      호스트에 pg_dump 클라이언트가 없을 때; --db/--db-user와 함께 사용)
#   --db NAME          컨테이너 경로의 DB명(기본값 artex-strike)
#   --db-user NAME     컨테이너 경로의 DB 사용자(기본값 artex-strike)
#   --keep N         최근 N개 백업만 유지하고 초과분 삭제(기본값 0=모두 유지)
set -euo pipefail

OUT=/var/backups/artex_strike
DATA_DIR=/opt/artex_strike/data
CONFIG_DIR=/opt/artex_strike
DSN="${ARTEX_PG_DSN:-}"
AS_POSTGRES_DB=""
DOCKER_EXEC=""
DOCKER_DB="artex-strike"
DOCKER_DB_USER="artex-strike"
KEEP=0

die() { echo "[backup] 오류: $*" >&2; exit 1; }
log() { echo "[backup] $*"; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out) OUT="$2"; shift 2 ;;
    --data-dir) DATA_DIR="$2"; shift 2 ;;
    --config-dir) CONFIG_DIR="$2"; shift 2 ;;
    --dsn) DSN="$2"; shift 2 ;;
    --as-postgres) AS_POSTGRES_DB="$2"; shift 2 ;;
    --docker-exec) DOCKER_EXEC="$2"; shift 2 ;;
    --db) DOCKER_DB="$2"; shift 2 ;;
    --db-user) DOCKER_DB_USER="$2"; shift 2 ;;
    --keep) KEEP="$2"; shift 2 ;;
    *) die "알 수 없는 매개변수: $1" ;;
  esac
done

if [[ -z "$DSN" && -z "$AS_POSTGRES_DB" && -z "$DOCKER_EXEC" ]]; then
  die "데이터베이스 연결 정보가 없습니다: --dsn/ARTEX_PG_DSN, --as-postgres <DB명>(peer 인증) 또는 --docker-exec <컨테이너>(Docker)를 지정하세요"
fi

TS=$(date +%Y%m%d-%H%M%S)
BK="$OUT/backup-$TS"
mkdir -p "$BK"
trap 'echo "[backup] ${LINENO}행에서 실패, 백업 디렉터리(불완전): $BK" >&2' ERR

# ---- 1) PostgreSQL dump ------------------------------------------------------
# pipefail로 "pg_dump가 도중에 실패했는데 gzip이 정상 종료해 성공으로 위장되는" 문제를 방지한다(PJ-003).
dump_db() {
  if [[ -n "$DOCKER_EXEC" ]]; then
    # Docker 환경: 컨테이너 내부에서 pg_dump를 실행하고 stdout을 호스트로 받아 압축한다(산출물은 호스트에 저장).
    docker exec "$DOCKER_EXEC" pg_dump -U "$DOCKER_DB_USER" -d "$DOCKER_DB" | gzip -1 > "$BK/db.sql.gz"
  elif [[ -n "$DSN" ]]; then
    pg_dump "$DSN" | gzip -1 > "$BK/db.sql.gz"
  else
    sudo -n -u postgres pg_dump "$AS_POSTGRES_DB" | gzip -1 > "$BK/db.sql.gz"
  fi
}
log "데이터베이스 내보내는 중..."
dump_db
# 무결성: 덤프는 비어 있지 않고 스키마를 포함해야 한다(단순 바이트 수 검사만으로도 빈 DB/연결 실패로 0바이트 출력되는 경우를 차단).
[[ -s "$BK/db.sql.gz" ]] || die "db.sql.gz가 비어 있습니다(pg_dump 실패?)"
TABLES=$(zcat "$BK/db.sql.gz" | grep -c '^CREATE TABLE' || true)
[[ "${TABLES:-0}" -ge 1 ]] || die "dump에 CREATE TABLE이 없습니다(빈 DB가 내보내졌나요?)"
log "데이터베이스 내보내기 OK(${TABLES}개 테이블)"

# ---- 2) 데이터 디렉터리(모든 1단계 하위 디렉터리 개별 압축) --------------------
if [[ -d "$DATA_DIR" ]]; then
  log "데이터 디렉터리 $DATA_DIR 압축 중..."
  # pigz -p2 -1: 멀티스레드이면서 메모리 제한(기존 실측에서 3.3G 단일 아카이브 -p8은 OOM 킬 발생); pigz가 없으면 gzip으로 폴백.
  TAR_COMP=(gzip -1)
  command -v pigz >/dev/null 2>&1 && TAR_COMP=(pigz -p 2 -1)
  shopt -s nullglob
  for sub in "$DATA_DIR"/*/; do
    name=$(basename "$sub")
    tar --use-compress-program="$(echo "${TAR_COMP[@]}")" -cf "$BK/data-${name}.tar.gz" -C "$DATA_DIR" "$name"
    log "  data-${name}.tar.gz: $(tar -tzf "$BK/data-${name}.tar.gz" | wc -l)개 항목"
  done
  shopt -u nullglob
else
  log "경고: 데이터 디렉터리 $DATA_DIR가 없어 건너뜁니다(DB만 백업됨)"
fi

# ---- 3) 설정 및 키 -----------------------------------------------------------
for f in config.json jwt.key; do
  [[ -f "$CONFIG_DIR/$f" ]] && cp -p "$CONFIG_DIR/$f" "$BK/$f" && log "$f 백업 완료"
done
# 안내: 백업에는 config.json(DB 비밀번호 포함 가능)과 jwt.key(세션 서명 키)가 포함되므로
# 디렉터리 권한을 제한한다. 백업을 외부로 전달하려면 두 파일을 제거하거나 백업 디렉터리 전체를 암호화한다.
chmod 700 "$BK" 2>/dev/null || true

# ---- 4) 체크섬 목록 + 즉시 자체 검증 ------------------------------------------
( cd "$BK" && sha256sum ./* > SHA256SUMS )
( cd "$BK" && sha256sum -c SHA256SUMS --quiet ) || die "sha256 자체 검증 실패(디스크/쓰기 오류)"
log "SHA256SUMS 생성 및 재검증 통과"

# ---- 5) 보관 정책 ------------------------------------------------------------
if [[ "$KEEP" -gt 0 ]]; then
  # 가장 오래된 백업부터 삭제해 최근 KEEP개만 유지한다(디렉터리명 정렬이 곧 시간순).
  ls -1d "$OUT"/backup-* 2>/dev/null | sort | head -n "-$KEEP" | while read -r old; do
    rm -rf "$old" && log "오래된 백업 정리: $old"
  done
fi

log "백업 완료: $BK"
exit 0
