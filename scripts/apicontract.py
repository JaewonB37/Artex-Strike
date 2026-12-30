#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""ARTEX API 계약 점검.

백엔드 전체 라우트에 대해 3단계 점검을 수행합니다:

  A. 미인증      —— Authorization 헤더 없이 요청, 401 기대 (/api/auth/* 및 /api/health 제외)
  B. 빈 파라미터  —— 유효한 토큰을 포함하되 필수 파라미터 미전달, 500이 아닌 4xx 기대
  C. 정상 읽기    —— GET 전용: 유효한 토큰으로 정상 요청, 2xx/4xx 기대, 모든 5xx는 버그

쓰기 작업(POST/PUT/PATCH/DELETE)은 A와 B 단계만 고려(실제로는 A 단계만 수행)하며 데이터를 변경하지 않습니다.

사용법:
    # 1) 먼저 소스 코드에서 라우트 추출
    python scripts/extract_routes.py server /tmp/routes.json

    # 2) 점검 실행 (토큰은 환경 변수에서 읽거나 사용자명/비밀번호로 자동 로그인하여 발급)
    ARTEX_USERNAME=ARTEX ARTEX_PASSWORD=*** python scripts/apicontract.py \
        --routes /tmp/routes.json --base-url http://127.0.0.1:8787

    # 3) 미인증 단계만 실행 (자격 증명이 없을 때)
    python scripts/apicontract.py --routes /tmp/routes.json --anon-only

비밀번호는 환경 변수에서만 읽으며, 코드나 보고서에 절대 기록하지 않습니다.
"""

import argparse
import json
import os
import re
import ssl
import sys
import time
import urllib.error
import urllib.request
from collections import Counter
from concurrent.futures import ThreadPoolExecutor

# 인증이 필요 없는 라우트 접두사
AUTH_EXEMPT_PREFIXES = ("/api/auth/",)
AUTH_EXEMPT_EXACT = ("/api/health",)

# 읽기 전용 메서드: 전체 C 단계 점검 수행
READ_METHODS = ("GET",)

# 「외부 의존성 미준비」는 본 시스템의 결함이 아닙니다. reNgine-ng 같은 연동은
# 사용자가 데이터 소스를 설정하지 않았을 때 필연적으로 실패하며, 프론트엔드에는
# 「미설정」을 표시하는 전용 status API가 있습니다. 이를 5xx 버그로 집계하면
# 실제 문제가 묻히게 됩니다. 식별 방식: 5xx + 오류 메시지에 아래 설정 관련 문구 포함.
UNCONFIGURED_MARKERS = (
    "未配置", "请先配置", "不存在，请先创建", "未初始化",
    "미설정", "설정되지 않았", "연결되지 않았", "초기화되지 않았", "먼저 설정", "먼저 생성",
)

# 경로 파라미터 치환용 정규식. {key} 등을 실제 존재하는 값으로 치환.
PATH_PARAM_RE = re.compile(r"\{([^}]+)\}")


def log(msg):
    print(msg, flush=True)


def fetch(url, method="GET", token=None, body=None, timeout=15, headers=None, retries=2):
    """HTTP 요청을 보내고 (status, body_text, error)를 반환합니다. 예외를 발생시키지 않습니다.

    502 / 연결 실패는 동시 부하 테스트 중 서버 측 거부이지 라우트 결함이 아니므로
    몇 차례 재시도 후 판정합니다. 그렇지 않으면 「서버 속도 제한」을
    「미인증 허용」 같은 실제 버그로 오탐할 수 있습니다.
    """
    data = None
    hdrs = {"Accept": "application/json"}
    if headers:
        hdrs.update(headers)
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        hdrs["Content-Type"] = "application/json"
    if token:
        hdrs["Authorization"] = "Bearer " + token

    last = (0, "", "not attempted")
    for attempt in range(retries + 1):
        req = urllib.request.Request(url, data=data, headers=hdrs, method=method)
        try:
            ctx = ssl.create_default_context()
            ctx.check_hostname = False
            ctx.verify_mode = ssl.CERT_NONE
            with urllib.request.urlopen(req, timeout=timeout, context=ctx) as resp:
                raw = resp.read()
                return resp.status, raw.decode("utf-8", "replace"), None
        except urllib.error.HTTPError as e:
            raw = e.read() if hasattr(e, "read") else b""
            status, text = e.code, raw.decode("utf-8", "replace")
            if status == 502 and attempt < retries:
                time.sleep(0.4 * (attempt + 1))
                continue
            return status, text, None
        except urllib.error.URLError as e:
            last = (0, "", str(e.reason))
            if attempt < retries:
                time.sleep(0.4 * (attempt + 1))
                continue
            return last
        except Exception as e:  # 타임아웃 등
            last = (0, "", type(e).__name__ + ": " + str(e))
            if attempt < retries:
                time.sleep(0.4 * (attempt + 1))
                continue
            return last
    return last


def login(base_url, username, password):
    """사용자명과 비밀번호로 JWT를 발급받습니다. 실패 시 None을 반환합니다."""
    status, text, err = fetch(
        base_url + "/api/auth/login",
        method="POST",
        body={"username": username, "password": password},
    )
    if status != 200:
        log(f"  로그인 실패: HTTP {status} {err or ''} {text[:200]}")
        return None
    try:
        return json.loads(text).get("token")
    except Exception:
        log(f"  로그인 응답을 파싱할 수 없음: {text[:200]}")
        return None


def discover_ids(base_url, token):
    """실행 중인 인스턴스에서 경로 파라미터 치환에 사용할 실제 ID 목록을 조회합니다.

    경로 파라미터가 정확히 치환되지 않은 요청은 404를 반환합니다. 이는
    「파라미터 미치환」이지 「라우트 고장」이 아니므로 보고서에서 둘을 구분해야 합니다.
    """
    ids = {}
    probes = {
        "task": ("/api/tasks", lambda d: (d.get("tasks") or d.get("data") or [{}])[0].get("id")),
        "id": ("/api/exploration/findings", lambda d: (d.get("findings") or d.get("data") or [{}])[0].get("id")),
        "key": ("/api/agents", lambda d: (d.get("agents") or d.get("data") or [{}])[0].get("key")),
        "name": ("/api/skills", lambda d: (d.get("skills") or d.get("data") or [{}])[0].get("name")),
    }
    for key, (path, pick) in probes.items():
        status, text, _ = fetch(base_url + path, token=token)
        if status != 200:
            continue
        try:
            data = json.loads(text)
        except Exception:
            continue
        try:
            val = pick(data)
        except Exception:
            val = None
        if val is not None:
            ids[key] = val
    # 기본값: 실제 데이터가 없을 때 흔히 쓰이는 고정값 사용
    ids.setdefault("id", 1)
    ids.setdefault("task", "1")
    ids.setdefault("taskId", "1")
    ids.setdefault("key", "worker")
    ids.setdefault("name", "default")
    ids.setdefault("skill", "default")
    ids.setdefault("cid", "1")
    ids.setdefault("rid", "1")
    ids.setdefault("gid", "1")
    ids.setdefault("sid", "1")
    ids.setdefault("iid", "1")
    ids.setdefault("assetID", "1")
    ids.setdefault("asset_id", "1")
    ids.setdefault("seq", "1")
    ids.setdefault("binding_id", "1")
    ids.setdefault("bindingId", "1")
    ids.setdefault("requestID", "1")
    ids.setdefault("conversation", "1")
    ids.setdefault("conversation_id", "1")
    ids.setdefault("jobId", "1")
    ids.setdefault("model", "gpt-4")
    return ids


def is_stream_path(path):
    """SSE 장기 연결 라우트: 클라이언트가 연결을 끊을 때까지 요청이 유지됩니다.

    이러한 라우트는 일반적인 「요청 완료」 기준으로 테스트할 수 없으며 원래 유지되는 것이
    정상입니다. 따라서 타임아웃은 오히려 스트림이 정상적으로 수립되었음을 의미합니다.
    """
    return path.endswith("/stream")


def route_timeout(path):
    return 4 if is_stream_path(path) else 15


def fill_path(path, ids):
    """{param}을 실제 값으로 치환합니다. (filled_path, unresolved_params)를 반환합니다."""
    missing = []

    def sub(m):
        name = m.group(1)
        if name in ids:
            return str(ids[name])
        missing.append(name)
        return "1"

    filled = PATH_PARAM_RE.sub(sub, path)
    return filled, missing


def is_unconfigured(body):
    """오류 메시지가 실제 버그가 아닌 「외부 의존성 미설정」에 해당하는지 판별합니다."""
    if not body:
        return False
    return any(m in body for m in UNCONFIGURED_MARKERS)


def check_route(route, base_url, token, ids, do_read):
    """단일 라우트에 대해 점검을 수행하고 결과 레코드를 반환합니다.

    ★ 쓰기 작업(POST/PUT/PATCH/DELETE)은 **토큰을 포함해 실제 요청을 절대 보내지 않습니다**.

    이유(실측 사고 2026-10-21): 해당 API들은 멱등하지 않으며 부작용이 있습니다——
      POST /api/llm      빈 body로 호출하면 「전역 활성 LLM 설정」이 변경되어
                          (provider가 기본 anthropic으로 덮이고 base_url이 비워지며
                          api_key가 메모리상 구 키로 롤백됨) 이후 모든 LLM 호출이 403 발생;
      POST /api/tasks    빈 body로 호출해도 실제로 작업이 생성됨.
    점검 스크립트의 역할은 「라우트 계약 검증」이지 「운영 설정 변경」이 아닙니다.
    쓰기 API는 미인증 단계(단계 A)만 수행하며, 토큰이 없으므로 서버가 부작용을 실행하지 않습니다.
    """
    method = route["method"]
    path = route["path"]
    filled, missing = fill_path(path, ids)
    url = base_url + filled
    rec = {
        "method": method,
        "path": path,
        "filled": filled,
        "handler": route["handler"],
        "unfilled_params": missing,
        "anon_status": None,
        "empty_status": None,
        "read_status": None,
        "unconfigured": False,
        "skipped_write": False,
        "issues": [],
    }

    # A. 미인증 (모든 라우트에 대해 수행; 토큰이 없으면 서버에서 부작용이 실행되지 않음)
    st, body, err = fetch(url, method=method, body={} if method != "GET" else None, timeout=route_timeout(path))
    rec["anon_status"] = st
    exempt = path.startswith(AUTH_EXEMPT_PREFIXES) or path in AUTH_EXEMPT_EXACT
    if st == 0:
        # 연결 불가: 라우트 문제가 아니므로 별도 표시
        rec["issues"].append(f"미인증 단계 요청 실패: {err}")
    elif exempt:
        if st not in (200, 400, 401, 403):
            rec["issues"].append(f"예외 라우트 미인증 응답 {st}")
    else:
        if st != 401:
            rec["issues"].append(f"미인증 시 401이어야 하나 실제 {st}")

    if token is None:
        return rec

    if method not in READ_METHODS:
        # 쓰기 API: 여기서 중단. 토큰 포함 요청은 실제 운영 상태를 변경함.
        rec["skipped_write"] = True
        return rec

    # B. 빈 파라미터 (읽기 전용 라우트: 토큰 포함, 의도적으로 필수 파라미터 미전달)
    st, body, err = fetch(url, method=method, token=token, body={} if method != "GET" else None, timeout=route_timeout(path))
    rec["empty_status"] = st
    if st >= 500 and is_unconfigured(body):
        rec["unconfigured"] = True
    elif st >= 500:
        rec["issues"].append(f"빈 파라미터 5xx 반환: {st} {body[:300]}")
    if st == 0:
        if is_stream_path(path):
            # SSE는 장기 연결이므로 종료를 기다리다 타임아웃되는 것이 정상이며 문제가 아님.
            rec["empty_status"] = 200
            rec["empty_stream"] = True
            rec["issues"] = [i for i in rec["issues"] if "빈 파라미터 요청 실패" not in i]
        else:
            rec["issues"].append(f"빈 파라미터 요청 실패: {err}")

    # C. 정상 읽기
    st, body, err = fetch(url, method=method, token=token, timeout=route_timeout(path))
    rec["read_status"] = st
    if st >= 500 and is_unconfigured(body):
        rec["unconfigured"] = True
    elif st >= 500:
        rec["issues"].append(f"정상 GET 5xx 반환: {st} {body[:300]}")
    if st == 0:
        if is_stream_path(path):
            rec["read_status"] = 200
            rec["read_stream"] = True
            rec["issues"] = [i for i in rec["issues"] if "정상 GET 요청 실패" not in i]
        else:
            rec["issues"].append(f"정상 GET 요청 실패: {err}")

    return rec


def summarize(results):
    anon = Counter(str(r["anon_status"]) for r in results)
    empty = Counter(str(r["empty_status"]) for r in results if r.get("empty_status") is not None)
    read = Counter(str(r["read_status"]) for r in results if r.get("read_status") is not None)
    with_issues = [r for r in results if r["issues"]]
    unconfigured = [r for r in results if r.get("unconfigured")]
    skipped_write = [r for r in results if r.get("skipped_write")]
    # 외부 의존성 미준비 라우트는 server_errors에서 제외하되 별도로 보고함.
    unconfigured_paths = {r["path"] for r in unconfigured}
    server_errors = [
        r for r in results
        if ((r.get("empty_status") or 0) >= 500 or (r.get("read_status") or 0) >= 500)
        and r["path"] not in unconfigured_paths
    ]
    return {
        "total": len(results),
        "anon_status_dist": dict(anon),
        "empty_status_dist": dict(empty),
        "read_status_dist": dict(read),
        "issue_count": len(with_issues),
        "server_errors": server_errors,
        "unconfigured": unconfigured,
        "skipped_write_count": len(skipped_write),
        "auth_leaks": [r for r in results if r["anon_status"] not in (401, 0) and not (
            r["path"].startswith(AUTH_EXEMPT_PREFIXES) or r["path"] in AUTH_EXEMPT_EXACT)],
        "issues": with_issues,
    }


def main():
    ap = argparse.ArgumentParser(description="ARTEX API 계약 점검")
    ap.add_argument("--routes", required=True, help="extract_routes.py가 생성한 JSON")
    ap.add_argument("--base-url", default="http://127.0.0.1:8787")
    ap.add_argument("--token", default=os.environ.get("ARTEX_TOKEN"), help="JWT; 미지정 시 사용자명/비밀번호로 자동 로그인")
    ap.add_argument("--username", default=os.environ.get("ARTEX_USERNAME"))
    ap.add_argument("--password", default=os.environ.get("ARTEX_PASSWORD"))
    ap.add_argument("--anon-only", action="store_true", help="미인증 단계만 실행 (자격 증명이 없을 때 사용)")
    ap.add_argument("--workers", type=int, default=4)
    ap.add_argument("--json", dest="json_out", help="전체 보고서를 지정한 파일에 저장")
    args = ap.parse_args()

    with open(args.routes, "r", encoding="utf-8") as fh:
        doc = json.load(fh)
    routes = doc["routes"]
    log(f"라우트 {len(routes)}개, 대상 {args.base_url}")

    token = args.token
    if not token and not args.anon_only and args.username and args.password:
        log("사용자명/비밀번호로 로그인하여 토큰 발급 중...")
        token = login(args.base_url, args.username, args.password)
        if token:
            log("  로그인 성공")
    if not token:
        log("토큰 없음 —— 미인증 단계만 실행")
        args.anon_only = True

    ids = discover_ids(args.base_url, token) if token else {}

    do_read = not args.anon_only
    log(f"점검 시작 (읽기 전용 단계: GET만 토큰을 포함해 요청; 쓰기 작업은 미인증 점검만 수행하며 "
        f"운영 상태를 변경하지 않음), 동시성 {args.workers}...")
    t0 = time.time()
    with ThreadPoolExecutor(max_workers=args.workers) as pool:
        results = list(pool.map(
            lambda r: check_route(r, args.base_url, token, ids, do_read),
            routes,
        ))
    elapsed = time.time() - t0

    s = summarize(results)
    log("")
    log(f"=== 점검 완료 ({elapsed:.1f}s) ===")
    log(f"전체 라우트: {s['total']}")
    log(f"미인증 상태 분포: {s['anon_status_dist']}")
    if do_read:
        log(f"빈 파라미터 상태 분포 (GET 전용): {s['empty_status_dist']}")
        log(f"정상 GET 상태 분포: {s['read_status_dist']}")
    log(f"쓰기 작업 (미인증 점검만 수행, 실제 요청 미전송): {s['skipped_write_count']}개")
    log(f"문제 라우트 수: {s['issue_count']}")

    if s["server_errors"]:
        log("")
        log(f"⚠ 5xx 오류 {len(s['server_errors'])}건 (버그):")
        for r in s["server_errors"]:
            log(f"  {r['method']} {r['path']}  empty={r['empty_status']} read={r['read_status']}")
            for i in r["issues"]:
                log(f"      {i}")

    if s["unconfigured"]:
        log("")
        log(f"외부 의존성 미준비 (결함 아님) {len(s['unconfigured'])}건:")
        for r in s["unconfigured"][:10]:
            log(f"  {r['method']} {r['path']}  empty={r['empty_status']} read={r['read_status']}")

    if s["auth_leaks"]:
        log("")
        log(f"⚠ 미인증 허용 {len(s['auth_leaks'])}건:")
        for r in s["auth_leaks"][:30]:
            log(f"  {r['method']} {r['path']} -> {r['anon_status']}")

    other = [r for r in s["issues"] if r not in s["server_errors"] and r not in s["auth_leaks"]]
    if other:
        log("")
        log(f"기타 문제 {len(other)}건:")
        for r in other[:30]:
            log(f"  {r['method']} {r['path']}")
            for i in r["issues"]:
                log(f"      {i}")

    if args.json_out:
        out = {
            "base_url": args.base_url,
            "elapsed_sec": round(elapsed, 1),
            "summary": {k: v for k, v in s.items() if not isinstance(v, list)},
            "server_errors": s["server_errors"],
            "auth_leaks": s["auth_leaks"],
            "results": results,
        }
        with open(args.json_out, "w", encoding="utf-8") as fh:
            json.dump(out, fh, ensure_ascii=False, indent=1)
        log(f"\n보고서 저장 완료: {args.json_out}")

    # 5xx 또는 인증 누출이 있으면 CI 게이트용으로 비정상 종료 코드 반환
    if s["server_errors"] or s["auth_leaks"]:
        sys.exit(1)


if __name__ == "__main__":
    main()
