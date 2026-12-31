#!/usr/bin/env bash
# devtest.sh — 전체 테스트(실제 PostgreSQL) 원클릭 실행: Docker PG 기동 → 새 artex_strike_ci DB 생성 →
# ARTEX_PG_DSN=... go test -p 1 ./... -count=1.
#
# 새 DB가 필수인 이유: 테스트에 고정 이름 fixture(고유 키)가 있어 공유 DB에서 반복 실행 시 키 충돌로 거짓 실패가 발생함.
# -p 1이 필수인 이유: 패키지 간 병렬 실행 시 교착 상태 발생 (AGENTS.md §1).
#
# 사용법:
#   ./scripts/devtest.sh                                # 전체 실행 (기본값: artex_strike_ci 새로 생성)
#   ./scripts/devtest.sh ./agent/ -run TestGraphOverview
#   SKIP_FRESH=1 ./scripts/devtest.sh ./server/         # 기존 DB 재사용 (빠른 반복용, 거짓 실패 가능)
set -euo pipefail
cd "$(dirname "$0")/.."

CONTAINER=artex-strike-devtest-pg
PORT=15432
DSN="postgres://artex_strike:artex_striketest@127.0.0.1:${PORT}/artex_strike_ci?sslmode=disable"

fail() { echo "[devtest] $*" >&2; exit 1; }

# 1) Docker 가용성 확인
docker version --format '{{.Server.Version}}' >/dev/null 2>&1 \
  || fail "Docker를 사용할 수 없습니다 (로컬 Docker Desktop/daemon 실행 필요). 수동으로 DB를 띄운 뒤 ARTEX_PG_DSN을 지정해 go test를 실행할 수도 있습니다."

# 2) 컨테이너: 미존재→생성; 존재하지만 중지됨→시작; 실행 중→재사용
if ! docker inspect "$CONTAINER" >/dev/null 2>&1; then
  echo "[devtest] 컨테이너 생성 중: $CONTAINER (postgres:16-alpine :$PORT)"
  docker run -d --name "$CONTAINER" -e POSTGRES_PASSWORD=artex_striketest -e POSTGRES_USER=artex_strike \
    -e POSTGRES_DB=artex_strike -p "${PORT}:5432" postgres:16-alpine >/dev/null \
    || fail "docker run 실패"
elif [ "$(docker inspect -f '{{.State.Running}}' "$CONTAINER")" != "true" ]; then
  echo "[devtest] 기존 컨테이너 시작 중: $CONTAINER"
  docker start "$CONTAINER" >/dev/null || fail "docker start 실패"
fi

# 3) PG 준비 대기 (제한된 폴링, sleep으로 추측하지 않음)
ready=0
for _ in $(seq 1 30); do
  if docker exec "$CONTAINER" pg_isready -U artex_strike -d artex_strike >/dev/null 2>&1; then ready=1; break; fi
  sleep 2
done
[ "$ready" = 1 ] || fail "30회 폴링 후에도 PG가 준비되지 않았습니다 (docker logs $CONTAINER로 원인 확인)"

# 4) 새 DB 생성 (기본값) — 잔여 연결을 먼저 끊은 뒤 DROP해야 점유로 인한 차단을 방지할 수 있음
if [ "${SKIP_FRESH:-0}" != "1" ]; then
  echo "[devtest] artex_strike_ci 재생성 (새 DB)"
  docker exec "$CONTAINER" psql -U artex_strike -d postgres -q \
    -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname='artex_strike_ci'" >/dev/null
  docker exec "$CONTAINER" psql -U artex_strike -d postgres -q -c "DROP DATABASE IF EXISTS artex_strike_ci" >/dev/null
  docker exec "$CONTAINER" psql -U artex_strike -d postgres -q -c "CREATE DATABASE artex_strike_ci OWNER artex_strike" >/dev/null \
    || fail "artex_strike_ci 재생성 실패"
fi

# 5) 테스트 실행 (패키지/인수 그대로 전달; 기본값은 전체)
PKGS=("$@")
if [ ${#PKGS[@]} -eq 0 ]; then PKGS=(./...); fi
echo "[devtest] go test -p 1 ${PKGS[*]} -count=1  (DSN=artex_strike_ci@127.0.0.1:$PORT)"
ARTEX_PG_DSN="$DSN" go test -p 1 "${PKGS[@]}" -count=1
