#!/usr/bin/env bash
# artex-strike — PostgreSQL 원클릭 설정
#
# 딱 세 가지만 수행합니다: 역할 생성/동기화, 데이터베이스 생성 및 소유자 지정, config.json에 비밀번호 기록.
# pg_hba.conf, postgresql.conf 및 기타 시스템 설정은 건드리지 않습니다.
#
# 멱등성: 반복 실행해도 결과가 동일합니다. 역할이 이미 존재하면 건너뛰지 않고 **비밀번호를 동기화**하여,
# config.json의 비밀번호를 기준으로 맞춰 "DB의 구 비밀번호 / 설정의 새 비밀번호"로 인한 SASL 인증 실패를 방지합니다.
#
# 사용법:
#   sudo ./scripts/setup-postgres.sh                       # ./config.json 읽기
#   sudo ./scripts/setup-postgres.sh --config /opt/artex_strike/config.json
#   sudo ./scripts/setup-postgres.sh --password 'MyPass123' --no-write-config
#   ./scripts/setup-postgres.sh --dry-run                  # 실행 계획만 출력
#
# 옵션:
#   --config PATH       설정 파일 경로 (기본: ./config.json, 실행 파일 상위 config.json 순으로 탐색)
#   --user NAME         DB 역할명 (기본: 설정의 database.user, 없으면 artex-strike)
#   --dbname NAME       DB 이름 (기본: 설정의 database.dbname, 없으면 artex-strike)
#   --password PASS     비밀번호 지정 (기본: 설정값 사용, 비어 있으면 무작위 생성)
#   --host HOST         설정에 기록할 접속 주소 (기본: database.host, 없으면 127.0.0.1)
#   --port PORT         설정에 기록할 포트 (기본: database.port, 없으면 5432)
#   --superuser NAME    DB 및 역할 생성에 사용할 PostgreSQL 슈퍼유저 (기본: postgres)
#   --no-write-config   config.json을 수정하지 않고 비밀번호만 출력
#   --dry-run           계획만 출력하고 실제 쓰기 작업은 수행하지 않음
#   -h, --help          도움말 표시

set -euo pipefail

SCRIPT_NAME="$(basename "$0")"
CONFIG=""
DB_USER=""
DB_NAME=""
DB_PASS=""
DB_HOST=""
DB_PORT=""
PG_SUPER="${PG_SUPER:-postgres}"
WRITE_CONFIG=1
DRY_RUN=0

info() { printf '\033[36m[정보]\033[0m %s\n' "$*"; }
ok()   { printf '\033[32m[완료]\033[0m %s\n' "$*"; }
warn() { printf '\033[33m[주의]\033[0m %s\n' "$*"; }
die()  { printf '\033[31m[실패]\033[0m %s\n' "$*" >&2; exit 1; }

usage() { sed -n '2,30p' "$0" | sed 's/^# \{0,1\}//'; exit 0; }

while [ $# -gt 0 ]; do
  case "$1" in
    --config)        CONFIG="${2:-}"; shift 2 ;;
    --user)          DB_USER="${2:-}"; shift 2 ;;
    --dbname)        DB_NAME="${2:-}"; shift 2 ;;
    --password)      DB_PASS="${2:-}"; shift 2 ;;
    --host)          DB_HOST="${2:-}"; shift 2 ;;
    --port)          DB_PORT="${2:-}"; shift 2 ;;
    --superuser)     PG_SUPER="${2:-}"; shift 2 ;;
    --no-write-config) WRITE_CONFIG=0; shift ;;
    --dry-run)       DRY_RUN=1; shift ;;
    -h|--help)       usage ;;
    *) die "알 수 없는 인자: $1 (--help로 사용법 확인)" ;;
  esac
done

# ---------- 설정 파일 위치 확인 ----------
if [ -z "$CONFIG" ]; then
  if [ -n "${ARTEX_CONFIG:-}" ]; then
    CONFIG="$ARTEX_CONFIG"
  elif [ -f "./config.json" ]; then
    CONFIG="./config.json"
  elif [ -f "$(dirname "$0")/../config.json" ]; then
    CONFIG="$(dirname "$0")/../config.json"
  else
    CONFIG="./config.json"
  fi
fi

# ---------- 설정 필드 읽기 ----------
# python3 우선(정확한 파싱), 없으면 grep/sed로 폴백(기본 용도엔 충분하나 복잡한 이스케이프 미지원).
read_cfg() {
  local key="$1"
  [ -f "$CONFIG" ] || return 0
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$CONFIG" "$key" <<'PY' 2>/dev/null || true
import json,sys
try:
    d=json.load(open(sys.argv[1]))
except Exception:
    sys.exit(0)
db=d.get("database") or {}
if "dsn" in db and db.get("dsn"):
    sys.exit(0)
v=db.get(sys.argv[2])
if v is None:
    sys.exit(0)
print(v)
PY
  else
    sed -n "s/.*\"$key\"[[:space:]]*:[[:space:]]*\"\{0,1\}\([^\",]*\)\"\{0,1\}.*/\1/p" "$CONFIG" | head -1
  fi
}

CONFIG_EXISTS=0
[ -f "$CONFIG" ] && CONFIG_EXISTS=1

if [ "$CONFIG_EXISTS" = "1" ]; then
  [ -z "$DB_USER" ] && DB_USER="$(read_cfg user)"
  [ -z "$DB_NAME" ] && DB_NAME="$(read_cfg dbname)"
  [ -z "$DB_PASS" ] && DB_PASS="$(read_cfg password)"
  [ -z "$DB_HOST" ] && DB_HOST="$(read_cfg host)"
  [ -z "$DB_PORT" ] && DB_PORT="$(read_cfg port)"
  # 설정이 전체 DSN 형식을 사용하면 개별 필드는 무시되므로 추측하지 않고 안내 후 중단함.
  # 반드시 database.dsn 자체만 확인해야 함: 설정 파일에 "_example_database_dsn" 예시가 포함될 수 있어
  # 단순 grep으로 "dsn"을 찾으면 예시를 실제 설정으로 오판할 수 있음.
  cfg_has_dsn() {
    command -v python3 >/dev/null 2>&1 || return 1
    python3 - "$CONFIG" <<'PY'
import json,sys
try:
    d=json.load(open(sys.argv[1]))
except Exception:
    sys.exit(1)
db=d.get("database") or {}
sys.exit(0 if (isinstance(db,dict) and db.get("dsn")) else 1)
PY
  }
  if cfg_has_dsn; then
    die "config.json이 database.dsn(전체 연결 문자열)을 사용 중입니다. 이 스크립트의 개별 필드 DB 생성/비밀번호 기록은 서비스의 실제 연결에 반영되지 않아 '설정 완료 후 접속 불가' 상태가 될 수 있습니다. 수동으로 처리하거나 config.json을 개별 필드 형식으로 변경한 뒤 다시 실행하세요."
  fi
else
  info "$CONFIG을 찾을 수 없어 기본값으로 새로 생성합니다: user/db=artex-strike, host=127.0.0.1:5432"
fi

DB_USER="${DB_USER:-artex-strike}"
DB_NAME="${DB_NAME:-artex-strike}"
DB_HOST="${DB_HOST:-127.0.0.1}"
DB_PORT="${DB_PORT:-5432}"

# ---------- 비밀번호 ----------
PASS_GENERATED=0
if [ -z "$DB_PASS" ]; then
  DB_PASS="$(head -c 32 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24)"
  PASS_GENERATED=1
  info "설정에 비밀번호가 없어 새로 생성했습니다: $DB_PASS"
fi

# ---------- 사전 검사 ----------
# SQL 식별자/리터럴을 작은따옴표로 조합하므로 값에 작은따옴표가 들어가면 구문이 깨짐 — 명시적으로 거부.
for _v in "$DB_USER" "$DB_NAME"; do
  case "$_v" in *"'"*) die "식별자에 작은따옴표를 포함할 수 없습니다: $_v";; esac
done
if [ -n "$DB_PASS" ]; then
  case "$DB_PASS" in *"'"*) die "비밀번호에 작은따옴표를 포함할 수 없습니다 ('가 없는 비밀번호를 사용하세요)";; esac
fi

command -v psql >/dev/null 2>&1 || die "PATH에 psql이 없습니다. 먼저 PostgreSQL 클라이언트를 설치하세요"
if command -v pg_isready >/dev/null 2>&1; then
  pg_isready -h "$DB_HOST" -p "$DB_PORT" >/dev/null 2>&1 \
    || warn "pg_isready 확인 결과 $DB_HOST:$DB_PORT가 아직 준비되지 않았습니다. 계속 시도합니다 (socket과 TCP 차이일 수 있음)"
fi

# 슈퍼유저 명령 실행: root에서는 su 우선, 일반 사용자는 sudo 사용
as_super() {
  if [ "$(id -u)" = "0" ]; then
    su "$PG_SUPER" -c "$1"
  else
    sudo -n -u "$PG_SUPER" bash -c "$1" 2>/dev/null || sudo -u "$PG_SUPER" bash -c "$1"
  fi
}

sql_super() { as_super "psql -X -tA -c \"$1\" postgres" | tr -d '[:space:]'; }

info "대상: 역할=$DB_USER DB=$DB_NAME 연결=$DB_HOST:$DB_PORT 설정파일=$CONFIG"

if [ "$DRY_RUN" = "1" ]; then
  echo
  info "[dry-run] 실행 예정 단계:"
  cat <<EOF
  1. 역할 $DB_USER 존재 여부 확인 (없으면 CREATE ROLE, 있으면 ALTER ROLE로 비밀번호 동기화)
  2. DB $DB_NAME 존재 여부 확인 (없으면 CREATE DATABASE ... OWNER $DB_USER ENCODING 'UTF8')
  3. $([ "$WRITE_CONFIG" = "1" ] && echo "$CONFIG에 비밀번호 기록 (.bak 백업 유지)" || echo "설정에 기록하지 않고 비밀번호만 출력")
  4. 생성된 자격 증명으로 TCP 로그인 검증
  pg_hba.conf / postgresql.conf / 기타 시스템 설정은 수정하지 않습니다.
EOF
  echo
  exit 0
fi

# ---------- 1. 역할 ----------
role_exists="$(sql_super "SELECT 1 FROM pg_roles WHERE rolname='$DB_USER'")"
if [ "$role_exists" = "1" ]; then
  info "역할 $DB_USER가 이미 존재합니다. 비밀번호를 동기화합니다"
  as_super "psql -X -q -v ON_ERROR_STOP=1 -c \"ALTER ROLE \\\"$DB_USER\\\" LOGIN PASSWORD '$DB_PASS'\"" >/dev/null
else
  info "역할 $DB_USER 생성 중"
  as_super "psql -X -q -v ON_ERROR_STOP=1 -c \"CREATE ROLE \\\"$DB_USER\\\" LOGIN PASSWORD '$DB_PASS'\"" >/dev/null
fi
ok "역할 $DB_USER 준비 완료 (LOGIN, 비슈퍼유저)"

# ---------- 2. 데이터베이스 ----------
db_row="$(sql_super "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname='$DB_NAME'")"
if [ -n "$db_row" ]; then
  info "DB $DB_NAME이(가) 이미 존재합니다 (소유자: $db_row)"
  if [ "$db_row" != "$DB_USER" ]; then
    warn "DB 소유자가 $DB_USER가 아닙니다. 기존 데이터 보호를 위해 소유자를 자동 변경하지 않습니다. 변경이 필요하면 수동으로 ALTER DATABASE를 실행하세요."
  fi
else
  info "DB $DB_NAME 생성 중 (소유자 $DB_USER, UTF8)"
  as_super "psql -X -q -v ON_ERROR_STOP=1 -c \"CREATE DATABASE \\\"$DB_NAME\\\" OWNER \\\"$DB_USER\\\" ENCODING 'UTF8'\"" >/dev/null
  ok "DB $DB_NAME 생성 완료"
fi

# public 스키마 테이블 생성 권한: PG15+에서는 DB 소유자가 pg_database_owner를 통해 자동 보유하지만,
# PG14 이하에서는 명시적 GRANT가 필요함. 일괄 보완하며 멱등적이고 기존 객체에 영향 없음.
as_super "psql -X -q -d \"$DB_NAME\" -v ON_ERROR_STOP=1 -c \"GRANT CREATE, USAGE ON SCHEMA public TO \\\"$DB_USER\\\"\"" >/dev/null 2>&1 || true

# ---------- 3. 설정 기록 ----------
if [ "$WRITE_CONFIG" = "1" ]; then
  if [ "$CONFIG_EXISTS" = "1" ] && command -v python3 >/dev/null 2>&1; then
    # 기존 설정은 반드시 **필드 병합**으로 처리하여 database 하위 키만 수정하고 나머지(skill_dir, 주석 필드,
    # 향후 추가될 설정 등)는 그대로 유지함. 과거 전체 덮어쓰기로 skill_dir가 지워진 문제가 있었음.
    cp -a "$CONFIG" "$CONFIG.bak"
    python3 - "$CONFIG" "$DB_PASS" "$DB_USER" "$DB_NAME" "$DB_HOST" "$DB_PORT" <<'PY'
import json,sys
p,pw,u,db,h,po=sys.argv[1:7]
with open(p,encoding="utf-8") as f:
    d=json.load(f)
d.setdefault("database",{})
d["database"]["password"]=pw
d["database"]["user"]=u
d["database"]["dbname"]=db
d["database"]["host"]=h
d["database"]["port"]=int(po)
with open(p,"w",encoding="utf-8") as f:
    json.dump(d,f,ensure_ascii=False,indent=2)
    f.write("\n")
PY
    chmod 600 "$CONFIG"
    ok "$CONFIG에 병합 기록 완료 (백업: $CONFIG.bak, 권한 600)"
  elif [ "$CONFIG_EXISTS" = "1" ]; then
    warn "python3가 없어 JSON을 덮어쓰면 기존 필드가 손상될 수 있으므로 $CONFIG을 자동 수정하지 않았습니다. database.password를 수동으로 입력하세요: $DB_PASS"
  else
    cat > "$CONFIG" <<JSON
{
  "database": {
    "host": "$DB_HOST",
    "port": $DB_PORT,
    "user": "$DB_USER",
    "password": "$DB_PASS",
    "dbname": "$DB_NAME",
    "sslmode": "disable"
  }
}
JSON
    chmod 600 "$CONFIG"
    ok "$CONFIG 새로 생성 완료 (권한 600)"
  fi
else
  warn "--no-write-config 옵션에 따라 설정을 수정하지 않았습니다. 비밀번호: $DB_PASS"
fi

# ---------- 4. 로그인 검증 ----------
info "TCP 로그인 검증 중..."
if PGPASSWORD="$DB_PASS" psql -X -h "$DB_HOST" -p "$DB_PORT" -U "$DB_USER" -d "$DB_NAME" \
     -tAc "SELECT current_user || '@' || current_database()" >/dev/null 2>&1; then
  ok "연결 검증 통과: $DB_USER@$DB_NAME ($DB_HOST:$DB_PORT)"
else
  echo
  die "연결 검증 실패. 주요 원인:
  · pg_hba.conf의 $DB_HOST 인증 방식이 scram-sha-256/md5/trust가 아님 — 이 스크립트는 해당 파일을 수정하지 않으므로 직접 확인하세요.
  · 설정의 host가 IP가 아닌 unix socket 경로인 경우 local peer 인증이 필요합니다.
  · 데이터베이스가 아직 연결을 수락하지 않음 (서비스 미재시작).
  확인 명령: sudo -u $PG_SUPER psql -c \"select rolname from pg_roles where rolname='$DB_USER'\""
fi

if [ "$PASS_GENERATED" = "1" ]; then
  echo
  ok "설정 완료. 새로 생성된 비밀번호: $DB_PASS ($CONFIG에 기록됨)"
else
  echo
  ok "설정 완료."
fi
