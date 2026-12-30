#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""Go 소스 코드에서 ARTEX의 전체 API 라우트를 추출합니다.

ARTEX는 net/http의 ServeMux를 사용합니다(Go 1.22+는 "METHOD /path/{wildcard}" 패턴 지원).
라우트 등록은 server/ 하위 여러 파일에 분산되어 있으며 대부분 리터럴 형식입니다:

    mux.HandleFunc("GET /api/tasks", s.listTasks)

일부는 변수 결합 방식을 사용합니다(finding_traffic.go의 base):

    base := "/api/exploration/findings/{id}/traffic"
    mux.HandleFunc("PATCH "+base+"/{binding_id}", s.editFindingTraffic)

이 스크립트는 두 가지 형식을 모두 처리하여 계약 테스트용 JSON 라우트 테이블을 출력합니다.
"""

import json
import os
import re
import sys

# mux.HandleFunc("METHOD <path expr>", handler)
HANDLE_RE = re.compile(
    r'mux\.HandleFunc\(\s*"(?P<method>[A-Z]+)\s+(?P<path>[^"]*)"\s*(?:\+\s*(?P<plus>[^,]+?))?\s*,\s*(?P<handler>[A-Za-z0-9_.]+)\s*\)'
)

# base := "/api/..."
BASE_RE = re.compile(r'\bbase\s*:?=\s*"(?P<value>/api[^"]*)"')

# var 형식 등록 (현재는 미처리이나 누락 방지를 위해 보고함)
VAR_RE = re.compile(r'mux\.HandleFunc\(\s*(?P<expr>[^,]+?)\s*,\s*(?P<handler>[A-Za-z0-9_.]+)\s*\)')


def extract_from_file(path):
    """단일 Go 파일에서 라우트를 추출합니다. (routes, unresolved)를 반환합니다."""
    with open(path, "r", encoding="utf-8") as fh:
        src = fh.read()

    # 먼저 이 파일 내의 base 변수를 수집
    bases = {m.group("value") for m in BASE_RE.finditer(src)}

    routes = []
    unresolved = []

    for m in HANDLE_RE.finditer(src):
        method = m.group("method")
        path = m.group("path")
        plus = m.group("plus")
        handler = m.group("handler")
        if plus:
            # 예: "PATCH " + base + "/{binding_id}" 형태
            expr = f'"{method} {path}" + {plus}'
            resolved = None
            for b in bases:
                # base 변수를 치환; plus 내부에 리터럴 결합이 섞여 있을 수 있음
                candidate = plus.replace("base", f'"{b}"')
                # candidate는 이제 ""/api/.../traffic" + "/{binding_id}" 형태
                parts = re.findall(r'"([^"]*)"', candidate)
                if parts:
                    resolved = "".join(parts)
            if resolved is None:
                unresolved.append({"expr": expr, "handler": handler, "file": os.path.basename(path)})
                continue
            path = resolved
        routes.append({"method": method, "path": path, "handler": handler, "file": os.path.basename(path)})

    # 파싱하지 못한 등록 형식을 조용히 누락하지 않고 찾아서 보고
    for m in VAR_RE.finditer(src):
        expr = m.group("expr").strip()
        if expr.startswith('"') and " " in expr:
            continue  # HANDLE_RE에서 이미 처리됨
        # base 결합을 한 번 더 시도
        parts = re.findall(r'"([^"]*)"', expr)
        if parts:
            joined = "".join(parts)
            if joined.startswith("/api") or " " in joined:
                mm = re.match(r'([A-Z]+)\s+(/api.*)$', joined)
                if mm:
                    routes.append({
                        "method": mm.group(1),
                        "path": mm.group(2),
                        "handler": m.group("handler"),
                        "file": os.path.basename(path),
                    })
                    continue
        unresolved.append({"expr": expr, "handler": m.group("handler"), "file": os.path.basename(path)})

    return routes, unresolved


def main():
    server_dir = sys.argv[1] if len(sys.argv) > 1 else "server"
    out_path = sys.argv[2] if len(sys.argv) > 2 else "routes.json"

    all_routes = []
    all_unresolved = []
    for name in sorted(os.listdir(server_dir)):
        if not name.endswith(".go") or name.endswith("_test.go"):
            continue
        r, u = extract_from_file(os.path.join(server_dir, name))
        all_routes.extend(r)
        all_unresolved.extend(u)

    # 중복 제거 (동일한 method+path가 여러 번 등록된 경우 첫 번째 항목 유지)
    seen = set()
    deduped = []
    for r in all_routes:
        key = (r["method"], r["path"])
        if key in seen:
            continue
        seen.add(key)
        deduped.append(r)

    deduped.sort(key=lambda r: (r["path"], r["method"]))

    doc = {
        "count": len(deduped),
        "routes": deduped,
        "unresolved": all_unresolved,
    }
    with open(out_path, "w", encoding="utf-8") as fh:
        json.dump(doc, fh, ensure_ascii=False, indent=1)

    print(f"라우트 {len(deduped)}개 추출 완료 -> {out_path}")
    if all_unresolved:
        print(f"⚠ 미해결 항목 {len(all_unresolved)}건 (수동 확인 필요):")
        for u in all_unresolved:
            print(f"  {u['file']}: {u['expr']} -> {u['handler']}")


if __name__ == "__main__":
    main()
