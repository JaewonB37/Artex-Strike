#!/usr/bin/env bash
# miniapp_unpack.sh — 위챗 미니프로그램 패키지 오케스트레이션 언패킹 (보안 베이스라인 + 품질 단계 + 품질 게이트).
#
# 사용법:
#   bash miniapp_unpack.sh --in <wxapkg|dir|zip> [--out <root>] [--appid wx...] [--quality auto|wedecode|unveilr|fast]
#
# 산출물 (기본 <out>/<appid>/):
#   raw/            안전하게 추출된 원본 파일 (자체 parser, 경로 탐색 방지)
#   decrypted/      V1MMWX 복호화된 패키지
#   src_wedecode/   wedecode 고품질 언패킹 (설치된 경우)
#   src_unveilr/    unveilr 고품질 언패킹 (설치된 경우 + UNVEILR_DIR)
#   src_killwxapkg/ KillWxapkg 폴백 (샌드박스/전용 디렉터리)
#   source ->       품질 점수가 가장 높은 산출물 (심볼릭 링크)
#   manifest.json   패키지 해시/도구/품질 점수/경고
#
# 설계: 외부 도구의 종료 코드를 신뢰하지 않으며, 모든 산출물은 quality_gate.py를 통과합니다.
set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PY="${PYTHON:-python3}"
IN=""
OUT=""
APPID=""
QUALITY="auto"

while [ $# -gt 0 ]; do
  case "$1" in
    --in) IN="${2:-}"; shift 2 ;;
    --out) OUT="${2:-}"; shift 2 ;;
    --appid) APPID="${2:-}"; shift 2 ;;
    --quality) QUALITY="${2:-}"; shift 2 ;;
    -h|--help) sed -n '2,20p' "$0"; exit 0 ;;
    *) echo "알 수 없는 파라미터: $1" >&2; exit 2 ;;
  esac
done

[ -n "$IN" ] || { echo "--in 누락" >&2; exit 2; }
[ -e "$IN" ] || { echo "입력이 존재하지 않음: $IN" >&2; exit 2; }
command -v "$PY" >/dev/null 2>&1 || { echo "python3 누락" >&2; exit 2; }

OUT="${OUT:-$PWD/miniapp}"
mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"
WORK_ROOT="$OUT/_work"
mkdir -p "$WORK_ROOT"

log() { printf '[miniapp] %s\n' "$*"; }
warn() { printf '[miniapp][warn] %s\n' "$*" >&2; }
run_with_timeout() {
  # macOS에는 기본적으로 timeout이 없으므로 coreutils의 gtimeout이 있으면 사용하고, 없으면 직접 실행.
  local secs="$1"; shift
  if command -v timeout >/dev/null 2>&1; then timeout "$secs" "$@"
  elif command -v gtimeout >/dev/null 2>&1; then gtimeout "$secs" "$@"
  else "$@"; fi
}
gate_score() {
  # 품질 점수 출력; 실패 시 0 출력
  "$PY" "$SCRIPT_DIR/quality_gate.py" --dir "$1" 2>/dev/null \
    | "$PY" -c 'import sys,json;d=json.load(sys.stdin);print(d.get("score",0))' 2>/dev/null \
    || echo 0
}
gate_json() {
  "$PY" "$SCRIPT_DIR/quality_gate.py" --dir "$1" 2>/dev/null || true
}

# ── 1. 입력 정규화 (zip 안전 압축 해제) ───────────────────────
SRC="$IN"
if [ -f "$IN" ]; then
  case "$IN" in
    *.zip|*.ZIP)
      ZIPDIR="$WORK_ROOT/unzipped"
      rm -rf "$ZIPDIR"; mkdir -p "$ZIPDIR"
      "$PY" - "$IN" "$ZIPDIR" <<'PY'
import os, sys, zipfile
src, dst = sys.argv[1], sys.argv[2]
count = 0
total = 0
with zipfile.ZipFile(src) as z:
    for info in z.infolist():
        name = info.filename.replace("\\", "/")
        if name.startswith("/") or ".." in name.split("/"):
            raise SystemExit("unsafe zip entry: " + name)
        if info.is_dir():
            continue
        count += 1
        total += info.file_size
        if count > 20000 or total > 512 * 1024 * 1024:
            raise SystemExit("zip too many/large entries")
        out = os.path.join(dst, name)
        os.makedirs(os.path.dirname(out), exist_ok=True)
        with z.open(info) as r, open(out, "wb") as w:
            w.write(r.read())
print("unzipped %d files" % count)
PY
      [ $? -eq 0 ] || { echo "zip 압축 해제 실패 또는 안전하지 않은 항목 포함" >&2; exit 3; }
      SRC="$ZIPDIR"
      ;;
    *)
      SRC="$(cd "$(dirname "$IN")" && pwd)"
      ;;
  esac
fi

# ── 2. 패키지 수집 ────────────────────────────────────────────
# mapfile 대신 while + 인덱스 배열 사용 (macOS bash 3.2 미지원).
PKGS=()
while IFS= read -r p; do
  [ -n "$p" ] && PKGS+=("$p")
done < <(find "$SRC" -type f -name '*.wxapkg' -not -path "$OUT/*" | sort)
if [ "${#PKGS[@]}" -eq 0 ]; then
  echo ".wxapkg 파일을 찾지 못함 (입력: $SRC)" >&2
  exit 3
fi
log "${#PKGS[@]}개의 wxapkg 발견"

# 버전 디렉터리: 패키지 수가 가장 많은 디렉터리 (동일 버전의 메인 패키지+서브 패키지가 보통 함께 위치).
# 연관 배열 대신 임시 파일로 집계 (bash 3.2 미지원); 경로에 공백 포함 가능.
DIRS_TMP="$(mktemp)"
for p in "${PKGS[@]}"; do dirname "$p"; done | sort | uniq -c | sort -rn > "$DIRS_TMP"
VERSION_DIR="$(sed -n '1s/^ *[0-9][0-9]* *//p' "$DIRS_TMP")"
rm -f "$DIRS_TMP"
[ -n "$VERSION_DIR" ] || VERSION_DIR="$(dirname "${PKGS[0]}")"

# ── 3. AppID ─────────────────────────────────────────────────
if [ -z "$APPID" ]; then
  for cand in "$VERSION_DIR" "${PKGS[0]}"; do
    if [[ "$cand" =~ (wx[0-9a-f]{16}) ]]; then APPID="${BASH_REMATCH[1]}"; break; fi
  done
fi
[ -n "$APPID" ] || APPID="unknown"
if [ "$APPID" != "unknown" ] && ! [[ "$APPID" =~ ^wx[0-9a-f]{16}$ ]]; then
  echo "AppID 형식이 올바르지 않음 (wx + 16자리 소문자 16진수여야 함): $APPID" >&2
  exit 2
fi
log "AppID=$APPID 버전 디렉터리=$VERSION_DIR"

WORK="$OUT/$APPID"
rm -rf "$WORK"
mkdir -p "$WORK"/{raw,decrypted,src_wedecode,src_unveilr,src_killwxapkg}

# ── 4. 보안 베이스라인: 패키지별 info/decrypt/extract ──────────
UNSAFE=0
HAS_ENC=0
: > "$WORK/packages.tsv"
for pkg in "${PKGS[@]}"; do
  base="$(basename "$pkg")"
  info="$("$PY" "$SCRIPT_DIR/wxapkg_safe.py" info --in "$pkg" 2>/dev/null || true)"
  if ! printf '%s' "$info" | "$PY" -c 'import sys,json;d=json.load(sys.stdin);raise SystemExit(0 if d.get("ok") else 1)' 2>/dev/null; then
    UNSAFE=1
    warn "패키지 검증 실패, 외부 언패커 건너뜀: $base :: $info"
    printf '%s\t%s\n' "$base" "UNSAFE" >> "$WORK/packages.tsv"
    continue
  fi
  sha="$(printf '%s' "$info" | "$PY" -c 'import sys,json;print(json.load(sys.stdin).get("sha256",""))' 2>/dev/null)"
  kind="$(printf '%s' "$info" | "$PY" -c 'import sys,json;print(json.load(sys.stdin).get("kind",""))' 2>/dev/null)"
  [ "$kind" = "v1mmwx" ] && HAS_ENC=1
  printf '%s\t%s\t%s\n' "$base" "$kind" "$sha" >> "$WORK/packages.tsv"

  plain="$WORK/decrypted/$base"
  if [ "$kind" = "v1mmwx" ] && [ "$APPID" = "unknown" ]; then
    warn "V1MMWX 패키지이나 AppID를 알 수 없어 복호화 불가: $base"
    continue
  fi
  dec="$("$PY" "$SCRIPT_DIR/wxapkg_safe.py" decrypt --in "$pkg" --appid "$APPID" --out "$plain" 2>/dev/null || true)"
  if ! printf '%s' "$dec" | "$PY" -c 'import sys,json;d=json.load(sys.stdin);raise SystemExit(0 if d.get("ok") else 1)' 2>/dev/null; then
    warn "복호화 실패: $base :: $dec"
    continue
  fi
  ext="$("$PY" "$SCRIPT_DIR/wxapkg_safe.py" extract --in "$plain" --out "$WORK/raw" 2>/dev/null || true)"
  printf '%s' "$ext" | "$PY" -c 'import sys,json;d=json.load(sys.stdin);raise SystemExit(0 if d.get("ok") else 1)' 2>/dev/null \
    || warn "안전 추출 실패: $base :: $ext"
done

# ── 5. 고품질 언패킹 단계 ─────────────────────────────────────
run_quality_tool() {
  local name="$1" outdir="$2"; shift 2
  [ "$QUALITY" = "auto" ] || [ "$QUALITY" = "$name" ] || return 1
  rm -rf "$outdir"
  mkdir -p "$(dirname "$outdir")"
  if run_with_timeout 900 "$@" >"$WORK/${name}.log" 2>&1; then
    local score; score="$(gate_score "$outdir")"
    log "$name: score=$score log=$WORK/${name}.log"
    return 0
  else
    warn "$name 실행 실패 (exit != 0), 산출물 확인 필요; log=$WORK/${name}.log"
    local score; score="$(gate_score "$outdir")"
    [ "$score" != "0" ] && return 0
    return 1
  fi
}

# 평문 패키지는 실제 AppID가 불필요; KillWxapkg의 -id는 복호화용 파라미터이므로 플레이스홀더 사용 가능.
# 암호화된 패키지가 하나라도 있고 AppID가 미상인 경우 플레이스홀더 사용 불가 (암호화 패키지가 깨짐).
KILLWX_ID="$APPID"
if [ "$APPID" = "unknown" ] && [ "$HAS_ENC" -eq 0 ]; then
  KILLWX_ID="wx0000000000000000"
  log "평문 패키지이며 AppID 미상: KillWxapkg에 플레이스홀더 -id 사용 (평문 언패킹에 영향 없음)"
fi

if [ "$UNSAFE" -eq 0 ]; then
  if command -v wedecode >/dev/null 2>&1 && [ "$QUALITY" != "fast" ]; then
    run_quality_tool wedecode "$WORK/src_wedecode" wedecode "$VERSION_DIR" --out "$WORK/src_wedecode" --clear || true
  else
    log "wedecode 미설치 (선택 사항, 설치 시 품질 향상)"
  fi
  if [ -n "${UNVEILR_DIR:-}" ] && command -v node >/dev/null 2>&1 && [ "$QUALITY" != "fast" ]; then
    run_quality_tool unveilr "$WORK/src_unveilr" node "$UNVEILR_DIR/dist/index.js" wx "$VERSION_DIR" -o "$WORK/src_unveilr" --no-clear-save --no-clear-parsed || true
  fi
  if command -v killwxapkg >/dev/null 2>&1 && [ "$KILLWX_ID" != "unknown" ] && [ "$QUALITY" != "wedecode" ] && [ "$QUALITY" != "unveilr" ]; then
    # 핵심: -id 필수; 버전 디렉터리 전달 필수 (비재귀); 사전 검증은 wxapkg_safe에서 완료됨.
    # KillWxapkg가 CWD에 config/rule.yaml을 생성하므로 $WORK로 이동해 작업/저장소 디렉터리 오염 방지.
    ( cd "$WORK" && run_quality_tool killwxapkg "$WORK/src_killwxapkg" killwxapkg -id "$KILLWX_ID" -in "$VERSION_DIR" -out "$WORK/src_killwxapkg" -restore -pretty -noClean ) || true
  fi
else
  warn "안전하지 않은 패키지 존재, 모든 외부 언패커 건너뜀 (안전 추출만 사용)"
fi

# ── 6. 최적 산출물 선택 ───────────────────────────────────────
BEST=""; BEST_SCORE=-1; BEST_GATE="{}"
for cand in "$WORK/src_wedecode" "$WORK/src_unveilr" "$WORK/src_killwxapkg" "$WORK/raw"; do
  [ -d "$cand" ] || continue
  score="$(gate_score "$cand")"
  score="${score:-0}"
  if "$PY" -c "import sys;raise SystemExit(0 if float('$score')>float('$BEST_SCORE') else 1)" 2>/dev/null; then
    BEST="$cand"; BEST_SCORE="$score"; BEST_GATE="$(gate_json "$cand")"
  fi
done
[ -n "$BEST" ] || { echo "사용 가능한 산출물 없음" >&2; exit 4; }
if [ "$BEST_SCORE" = "0" ] && [ -z "$(ls -A "$WORK/raw" 2>/dev/null)" ]; then
  echo "언패킹 실패: AppID 미상 또는 지원하지 않는 패키지 형식 (raw 비어 있음, 품질 점수 0)" >&2
  exit 4
fi
ln -sfn "$BEST" "$WORK/source"
log "최적 산출물: $BEST (score=$BEST_SCORE)"

# ── 7. manifest 작성 ──────────────────────────────────────────
APPID="$APPID" BEST="$BEST" SCORE="$BEST_SCORE" GATE="$BEST_GATE" WORK="$WORK" \
  "$PY" - <<'PY'
import datetime, json, os
work = os.environ["WORK"]
gate = {}
try:
    gate = json.loads(os.environ.get("GATE") or "{}")
except Exception:
    pass
packages = []
try:
    with open(os.path.join(work, "packages.tsv"), encoding="utf-8") as f:
        for line in f:
            parts = line.rstrip("\n").split("\t")
            if len(parts) >= 3:
                packages.append({"name": parts[0], "kind": parts[1], "sha256": parts[2]})
except FileNotFoundError:
    pass
tools = {}
for name in ("wedecode", "unveilr", "killwxapkg"):
    p = os.path.join(work, name + ".log")
    if os.path.exists(p):
        tools[name] = {"log": p, "ok": True}
manifest = {
    "appid": os.environ.get("APPID", "unknown"),
    "best_source": os.environ.get("BEST", ""),
    "quality": gate,
    "packages": packages,
    "tools": tools,
    "generated_at": datetime.datetime.now(datetime.timezone.utc).isoformat(),
}
with open(os.path.join(work, "manifest.json"), "w", encoding="utf-8") as f:
    json.dump(manifest, f, ensure_ascii=False, indent=2)
print(json.dumps({"appid": manifest["appid"], "best_source": manifest["best_source"],
                  "score": gate.get("score"), "status": gate.get("status"),
                  "packages": len(packages)}, ensure_ascii=False))
PY

# 콘솔 요약 (에이전트 직접 참조용)
ROUTES="$("$PY" - "$WORK/source" <<'PY'
import json, os, sys
root = sys.argv[1]
for dp, _, fs in os.walk(root):
    for fn in fs:
        if fn in ("app.json", "app-config.json"):
            try:
                cfg = json.load(open(os.path.join(dp, fn), encoding="utf-8", errors="replace"))
                n = len(cfg.get("pages") or [])
                for s in (cfg.get("subPackages") or cfg.get("subpackages") or []):
                    if isinstance(s, dict):
                        n += len(s.get("pages") or [])
                print(n); raise SystemExit
            except Exception:
                pass
print(0)
PY
)"
echo "APPID=$APPID WORK=$WORK SOURCE=$WORK/source SCORE=$BEST_SCORE ROUTES=$ROUTES"
