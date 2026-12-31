#!/usr/bin/env bash
# sync-rea-skills.sh — morluto/rea 업스트림에서 pin 버전에 따라 '스킬 레이어 통합' 원문 미러를 동기화합니다.
#
# 설계 (docs/rea-skill-integration.md 참조):
#   - 업스트림 .agents/skills/reverse-engineer-anything/references/에서 선택된 파일만 동기화하여
#     로컬 skills/rea-*/references/upstream/에 출처 헤더와 함께 '업스트림 원문 미러'로 복사합니다.
#   - 수동 작성된 SKILL.md와 references/*.zh.md(번역본)는 절대 건드리지 않습니다.
#   - 멱등성: pin과 업스트림 내용이 모두 변경되지 않으면 반복 실행해도 파일 변경이나 버전 파일 재작성이 없습니다.
#   - 버전 기록: skills/rea-version.json은 내용이 실제로 변경될 때만 갱신됩니다 (fetched_at은 변경 시점).
#   - 재시도 지원: fetch/checkout 실패 시 REA_RETRIES 횟수만큼 백오프 재시도하며, 일부 파일 실패가 나머지에 영향을 주지 않습니다.
#
# 사용법:
#   scripts/sync-rea-skills.sh                 # 현재 pin(버전 파일 또는 내장 기본값) 기준으로 동기화
#   scripts/sync-rea-skills.sh --pin <commit>  # 지정한 commit/tag로 업데이트
#   scripts/sync-rea-skills.sh --check         # 업데이트 여부만 확인, 있으면 종료 코드 2
#
# 환경 변수:
#   REA_REPO      업스트림 저장소 (기본값: https://github.com/morluto/rea.git)
#   REA_PIN       업스트림 pin (commit/tag; 기본: skills/rea-version.json 읽기, 없으면 내장 기본값)
#   REA_CACHE_DIR 캐시 디렉터리 (기본값: $ARTEX_CACHE_DIR/rea-upstream 또는 ~/.cache/artex_strike/rea-upstream)
#   REA_RETRIES   fetch 재시도 횟수 (기본값: 3)
#   REA_GIT_PROXY git 프록시 (예: http://127.0.0.1:7897): 기본 설정과 직접 연결이 모두 실패할 때 사용
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SKILLS_DIR="$REPO_ROOT/skills"
VERSION_FILE="$SKILLS_DIR/rea-version.json"

REA_REPO_DEFAULT="https://github.com/morluto/rea.git"
REA_PIN_DEFAULT="eac728f39d5daa45654ba29363b13fe45a383973"
REA_SKILL_PATH=".agents/skills/reverse-engineer-anything"

REA_REPO="${REA_REPO:-$REA_REPO_DEFAULT}"
REA_RETRIES="${REA_RETRIES:-3}"
ARTEX_CACHE_DIR="${ARTEX_CACHE_DIR:-${HOME:-/tmp}/.cache/artex_strike}"
REA_CACHE_DIR="${REA_CACHE_DIR:-$ARTEX_CACHE_DIR/rea-upstream}"

# 네트워크가 멈출 때 빠르게 실패 처리(10초간 속도 <1KB/s 시 중단)하여 프록시 폴백 단계로 신속히 전환.
export GIT_HTTP_LOW_SPEED_LIMIT="${GIT_HTTP_LOW_SPEED_LIMIT:-1000}"
export GIT_HTTP_LOW_SPEED_TIME="${GIT_HTTP_LOW_SPEED_TIME:-10}"

# git blob sha1 계산 (순수 bash, git 저장소 탐색에 의존하지 않음 —
# Windows git worktree의 .git 파일에 C:/ 형식 gitdir이 들어 있어 MSYS git이 bash에서 읽지 못함).
git_blob_sha1() {
  local file="$1" size
  size="$(wc -c < "$file" | tr -d ' ')"
  if command -v sha1sum >/dev/null 2>&1; then
    { printf 'blob %s\0' "$size"; cat "$file"; } | sha1sum | cut -d' ' -f1
  else
    { printf 'blob %s\0' "$size"; cat "$file"; } | shasum -a 1 | cut -d' ' -f1
  fi
}

# 선택된 매핑: 업스트림 references 파일 → 로컬 미러 경로 (저장소 루트 기준, / 구분).
# 3개 스킬 라인과 밀접한 파일만 가져오며, environments/desktop-build/connection-and-recovery는
# rea MCP/AgentEnv 전용 형태이므로 제외함 (사유는 docs/rea-skill-integration.md 참조).
read -r -d '' MAPPINGS <<'EOF' || true
native-and-artifacts.md|skills/rea-binary-reversing/references/upstream/native-and-artifacts.md
runtime-observation.md|skills/rea-app-behavior-analysis/references/upstream/runtime-observation.md
android-applications.md|skills/rea-app-behavior-analysis/references/upstream/android-applications.md
javascript-applications.md|skills/rea-app-behavior-analysis/references/upstream/javascript-applications.md
evidence-workflows.md|skills/rea-vuln-verification/references/upstream/evidence-workflows.md
EOF

CHECK_ONLY=0
PIN_OVERRIDE=""

while [ $# -gt 0 ]; do
  case "$1" in
    --pin)  PIN_OVERRIDE="$2"; shift 2 ;;
    --check) CHECK_ONLY=1; shift ;;
    -h|--help)
      sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'
      exit 0 ;;
    *) echo "알 수 없는 인자: $1 (사용법은 스크립트 상단 주석 참조)" >&2; exit 1 ;;
  esac
done

# ---------- pin 결정 ----------
resolve_pin() {
  if [ -n "$PIN_OVERRIDE" ]; then
    echo "$PIN_OVERRIDE"; return 0
  fi
  if [ -n "${REA_PIN:-}" ]; then
    echo "$REA_PIN"; return 0
  fi
  if [ -f "$VERSION_FILE" ]; then
    # 버전 파일은 단순 JSON이므로 pin 필드의 따옴표 내 첫 번째 16진수 값만 추출 (python/jq 미사용).
    local pin
    pin="$(sed -n 's/.*"pin": *"\([0-9a-fA-F]\{7,\}\)".*/\1/p' "$VERSION_FILE" | head -1)"
    if [ -n "$pin" ]; then echo "$pin"; return 0; fi
  fi
  echo "$REA_PIN_DEFAULT"
}

REA_PIN="$(resolve_pin)"
CACHE_REPO="$REA_CACHE_DIR/checkouts/$REA_PIN"

echo "[sync-rea-skills] 저장소: $REA_REPO"
echo "[sync-rea-skills] pin:    $REA_PIN"
echo "[sync-rea-skills] 캐시:   $CACHE_REPO"

# ---------- 업스트림 가져오기 (재시도 및 백오프, 프록시 단계: 기본 설정 → 직접 연결 → REA_GIT_PROXY) ----------
# 단계적 폴백이 필요한 이유: 호스트 환경 차이가 큼 — Linux 서버는 보통 기본 설정을 사용하고,
# 로컬 프록시 불안정 시 직접 연결(git -c http.proxy=)이 필요하며, Windows git bash에서
# HOME이 사용자 전역 프록시를 읽지 못할 때는 명시적 프록시가 필요함.
git_proxy_ladder() {
  local action="$1"
  if [ "$action" = clone ]; then
    rm -rf "$CACHE_REPO"
    mkdir -p "$CACHE_REPO"
    git clone -q --filter=blob:none --no-checkout "$REA_REPO" "$CACHE_REPO" 2>/dev/null && return 0
    rm -rf "$CACHE_REPO"
    mkdir -p "$CACHE_REPO"
    http_proxy= https_proxy= git clone -q --filter=blob:none --no-checkout "$REA_REPO" "$CACHE_REPO" 2>/dev/null && return 0
    if [ -n "${REA_GIT_PROXY:-}" ]; then
      rm -rf "$CACHE_REPO"
      mkdir -p "$CACHE_REPO"
      http_proxy="$REA_GIT_PROXY" https_proxy="$REA_GIT_PROXY" \
        git clone -q --filter=blob:none --no-checkout "$REA_REPO" "$CACHE_REPO" 2>/dev/null && return 0
    fi
  else
    git -C "$CACHE_REPO" fetch -q --depth 1 origin "$REA_PIN" 2>/dev/null && return 0
    http_proxy= https_proxy= git -C "$CACHE_REPO" fetch -q --depth 1 origin "$REA_PIN" 2>/dev/null && return 0
    if [ -n "${REA_GIT_PROXY:-}" ]; then
      http_proxy="$REA_GIT_PROXY" https_proxy="$REA_GIT_PROXY" \
        git -C "$CACHE_REPO" fetch -q --depth 1 origin "$REA_PIN" 2>/dev/null && return 0
    fi
  fi
  return 1
}

# 지정 경로 체크아웃 (blobless 저장소는 필요 시 blob을 가져오므로 동일하게 프록시 단계 적용).
git_checkout_ladder() {
  local ref="$1"
  git -C "$CACHE_REPO" checkout -q "$ref" -- "$REA_SKILL_PATH" 2>/dev/null && return 0
  http_proxy= https_proxy= git -C "$CACHE_REPO" checkout -q "$ref" -- "$REA_SKILL_PATH" 2>/dev/null && return 0
  if [ -n "${REA_GIT_PROXY:-}" ]; then
    http_proxy="$REA_GIT_PROXY" https_proxy="$REA_GIT_PROXY" \
      git -C "$CACHE_REPO" checkout -q "$ref" -- "$REA_SKILL_PATH" 2>/dev/null && return 0
  fi
  return 1
}

fetch_upstream() {
  local attempts=0 delay
  while :; do
    if [ -d "$CACHE_REPO/.git" ] && git -C "$CACHE_REPO" cat-file -e "$REA_PIN^{commit}" 2>/dev/null; then
      if git_checkout_ladder "$REA_PIN"; then
        return 0
      fi
      echo "[sync-rea-skills] 체크아웃 실패, 다시 가져오는 중…" >&2
    fi
    if git_proxy_ladder clone && git_proxy_ladder fetch && git_checkout_ladder FETCH_HEAD; then
      return 0
    fi
    attempts=$((attempts + 1))
    if [ "$attempts" -ge "$REA_RETRIES" ]; then
      echo "[sync-rea-skills] 가져오기 실패 (${attempts}회 재시도 완료): $REA_REPO @ $REA_PIN" >&2
      echo "[sync-rea-skills] 안내: 네트워크가 제한된 경우 REA_GIT_PROXY(예: http://127.0.0.1:7897)를 설정하고 재시도하세요" >&2
      return 1
    fi
    delay=$((attempts * attempts * 5))
    echo "[sync-rea-skills] ${attempts}번째 시도 실패, ${delay}초 후 재시도…" >&2
    sleep "$delay"
  done
}

fetch_upstream || {
  echo "[sync-rea-skills] 업스트림 가져오기 실패로 종료합니다 (재실행 시 캐시에 성공한 부분이 재사용됩니다)" >&2
  exit 1
}

# ---------- 변환 + diff + 업데이트 ----------
changed=0
updated_files=""
files_json=""

upstream_file() { echo "$CACHE_REPO/$REA_SKILL_PATH/references/$1"; }

for entry in $MAPPINGS; do
  name="${entry%%|*}"
  local_path="${entry#*|}"
  src="$(upstream_file "$name")"
  if [ ! -f "$src" ]; then
    echo "[sync-rea-skills] 업스트림에 $REA_SKILL_PATH/references/$name 파일이 없어 건너뜁니다" >&2
    continue
  fi
  blob_sha="$(git_blob_sha1 "$src")"
  dst="$REPO_ROOT/$local_path"
  tmp="$dst.tmp-sync"

  mkdir -p "$(dirname "$dst")"
  {
    cat <<EOF
<!--
  scripts/sync-rea-skills.sh가 생성한 업스트림 원문 미러입니다 (수동 편집 금지, 다음 동기화 시 덮어씌워집니다).
  출처: https://github.com/morluto/rea (MIT License)
  업스트림 스킬: ${REA_SKILL_PATH}/references/${name}
  업스트림 커밋: ${REA_PIN}
  업스트림 blob sha1: ${blob_sha}
-->

EOF
    cat "$src"
  } > "$tmp"

  if [ -f "$dst" ] && cmp -s "$tmp" "$dst"; then
    rm -f "$tmp"
    echo "[sync-rea-skills] 변경 없음  $local_path"
  else
    if [ "$CHECK_ONLY" -eq 1 ]; then
      rm -f "$tmp"
      echo "[sync-rea-skills] 업데이트 필요  $local_path"
    else
      mv -f "$tmp" "$dst"
      echo "[sync-rea-skills] 업데이트 완료  $local_path (blob $blob_sha)"
    fi
    changed=$((changed + 1))
    updated_files="$updated_files $local_path"
  fi
  files_json="${files_json}    { \"local\": \"$local_path\", \"upstream\": \"${REA_SKILL_PATH}/references/${name}\", \"blob_sha1\": \"$blob_sha\" },"
done

if [ "$CHECK_ONLY" -eq 1 ]; then
  if [ "$changed" -gt 0 ]; then
    echo "[sync-rea-skills] --check: 업데이트가 필요한 파일 ${changed}개 발견"
    exit 2
  fi
  echo "[sync-rea-skills] --check: 모두 최신 상태입니다"
  exit 0
fi

# ---------- 버전 기록 (실제 변경이 있거나 파일이 없을 때만 재작성하여 멱등성 보장) ----------
write_version_file() {
  local fetched_at
  fetched_at="$(date -u +"%Y-%m-%dT%H:%M:%S+00:00")"
  files_json="${files_json%,}"
  cat > "$VERSION_FILE" <<EOF
{
  "source": "https://github.com/morluto/rea",
  "license": "MIT",
  "upstream_skill": "${REA_SKILL_PATH}",
  "pin": "${REA_PIN}",
  "fetched_at": "${fetched_at}",
  "note": "scripts/sync-rea-skills.sh가 관리합니다: pin과 업스트림이 변하지 않으면 내용이 유지됩니다(멱등성). pin 업데이트 후 스크립트를 재실행하면 미러와 이 파일이 갱신됩니다.",
  "files": [
${files_json}
  ]
}
EOF
  echo "[sync-rea-skills] 버전 기록 업데이트 완료: skills/rea-version.json"
}

if [ "$changed" -gt 0 ]; then
  write_version_file
else
  if [ ! -f "$VERSION_FILE" ]; then
    write_version_file
  else
    echo "[sync-rea-skills] 변경 없음, 버전 기록을 유지합니다 (멱등)"
  fi
fi

echo "[sync-rea-skills] 완료: ${changed}개 파일 업데이트됨. 수동 작성된 SKILL.md와 *.zh.md는 변경되지 않았습니다."
