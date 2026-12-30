#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""ARTEX 페이지 점검 보조 스크립트.

chrome-devtools MCP와 함께 사용합니다: 이 목록은 방문할 페이지, 각 페이지에서 확인할
DOM 앵커(페이지가 loading이나 오류 화면에 멈추지 않고 실제로 렌더링되었는지 판단하는 기준),
그리고 스크린샷 저장 경로를 정의합니다.

사용법(Claude가 chrome-devtools 도구를 호출하여 실행):
    1. 각 url로 browser_navigate 수행
    2. browser_take_snapshot으로 a11y 트리 확보 → anchors와 대조해 핵심 요소 존재 여부 확인
    3. browser_take_screenshot으로 screenshots/<name>.png에 저장
    4. browser_console_messages로 console error 수집

이 페이지 목록은 「어떤 페이지가 존재하고 각 페이지에 무엇이 있어야 하는지」에 대한 기준선 역할도 합니다.
"""

import json
import os
import sys

# (이름, 경로, 반드시 표시되어야 하는 핵심 텍스트/역할 앵커)
# anchors는 셀렉터보다 프론트엔드 리팩터링에 강한 「화면에 실제로 보여야 하는 텍스트」로 판단합니다.
PAGES = [
    ("login",           "/login",                      ["ARTEX", "密码"]),
    ("dashboard",       "/dashboard",                  []),
    ("tasks",           "/function/tasks",             ["任务"]),
    ("task-detail",     "/function/tasks/detail?id=1",  []),
    ("assets",          "/function/assets",            []),
    ("findings",        "/function/findings",          []),
    ("finding-detail",  "/function/findings/detail?id=1", []),
    ("traffic",         "/function/traffic",           []),
    ("commands",        "/function/commands",          []),
    ("llm-records",     "/function/llm-records",       []),
    ("sync",            "/function/sync",              []),
    ("workspace",       "/function/workspace",         []),
    ("chat",            "/chat",                       []),
    ("agents",          "/system/agents",              []),
    ("agent-detail",    "/system/agents/detail?key=worker", []),
    ("hostenv",         "/system/hostenv",             []),
    ("intercept",       "/system/intercept",           []),
    ("intercept-approvals", "/system/intercept/approvals", []),
    ("intercept-assets",    "/system/intercept/assets",    []),
    ("llm",             "/system/llm",                 []),
    ("logs",            "/system/logs",                []),
    ("mcp",             "/system/mcp",                 []),
    ("notify",          "/system/notify",              []),
    ("proxypool",       "/system/proxypool",           []),
    ("settings",        "/system/settings",            []),
    ("skills",          "/system/skills",              []),
    ("tools",           "/system/tools",               []),
    ("vulnintel",       "/system/vulnintel",           []),
]


def main():
    out = sys.argv[1] if len(sys.argv) > 1 else "pages.json"
    # 콘솔은 기본적으로 루프백에만 바인딩됨; 원격 호스트 점검 시 ARTEX_BASE=http://<host>:8787 명시 필요
    base = os.environ.get("ARTEX_BASE", "http://127.0.0.1:8787")
    doc = {
        "base": base,
        "count": len(PAGES),
        "pages": [
            {"name": n, "url": base + p, "path": p, "anchors": a}
            for (n, p, a) in PAGES
        ],
    }
    with open(out, "w", encoding="utf-8") as fh:
        json.dump(doc, fh, ensure_ascii=False, indent=1)
    print(f"페이지 {len(PAGES)}개 -> {out}")
    for n, p, _ in PAGES:
        print(" ", n, p)


if __name__ == "__main__":
    main()
