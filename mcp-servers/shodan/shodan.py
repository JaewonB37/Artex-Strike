"""Shodan & InternetDB asset search MCP server (stdio).

API 키 없이 완전 무료로 동작하는 InternetDB(https://internetdb.shodan.io) IP 조회와
SHODAN_API_KEY 기반 Shodan API(호스트 상세, 검색 DSL, DNS 조회)를 함께 제공한다.
- `internetdb_lookup(ip)`: API 키 불필요 (완전 무료)
- `shodan_host(ip)`: 키가 없거나 401/402/403/429 발생 시 자동으로 InternetDB 폴백
- `shodan_search(query, page, facets)`: Shodan 검색 API (유료 Membership 이상 권장)
- `shodan_dns_domain(domain)`: 서브도메인/DNS 레코드 조회
- `shodan_dns_resolve(hostnames)`: 키가 없거나 실패 시 로컬 DNS(socket.getaddrinfo) 폴백
"""

from __future__ import annotations

import ipaddress
import os
import re
import socket
import sys
from typing import Any

import httpx
from dotenv import load_dotenv
from mcp.server.fastmcp import FastMCP

load_dotenv()

mcp = FastMCP("shodan")


def _normalize_base(raw: str, default: str) -> str:
    base = (raw or "").strip() or default
    if "://" not in base:
        base = "https://" + base
    return base.rstrip("/")


def _parse_keys(raw: str) -> list[str]:
    """SHODAN_API_KEYS: 줄바꿈/쉼표/세미콜론/공백 구분으로 파싱하며 중복을 제거하고 순서를 유지한다."""
    out: list[str] = []
    for key in re.split(r"[\s,;]+", (raw or "").strip()):
        if key and key not in out:
            out.append(key)
    return out


SHODAN_API_BASE = _normalize_base(os.getenv("SHODAN_BASE_URL", ""), "https://api.shodan.io")
INTERNETDB_BASE = _normalize_base(os.getenv("INTERNETDB_BASE_URL", ""), "https://internetdb.shodan.io")
USER_AGENT = "shodan-mcp/1.0"

_exhausted: set[str] = set()


def _key_list() -> list[tuple[str, str]]:
    """[(label, key), ...] 목록을 기본 키 → 추가 키 순으로 반환하며 제한된 키는 뒤로 배치한다."""
    items: list[tuple[str, str]] = []
    seen: set[str] = set()
    primary = os.getenv("SHODAN_API_KEY", "").strip()
    if primary:
        items.append(("primary", primary))
        seen.add(primary)
    idx = 0
    for key in _parse_keys(os.getenv("SHODAN_API_KEYS", "")):
        if key in seen:
            continue
        seen.add(key)
        idx += 1
        items.append((f"key{idx}", key))
    live = [it for it in items if it[0] not in _exhausted]
    dead = [it for it in items if it[0] in _exhausted]
    return live + dead


def _is_fallback_status(status_code: int | None) -> bool:
    return status_code in (401, 402, 403, 429)


def _validate_ip(raw: str) -> tuple[str | None, str | None]:
    ip_str = (raw or "").strip()
    if not ip_str:
        return None, "IP 주소를 입력하세요"
    try:
        ip_obj = ipaddress.ip_address(ip_str)
    except ValueError:
        return None, f"유효하지 않은 IP 주소입니다: {ip_str}"
    return str(ip_obj), None


async def _http_get_json(url: str, params: dict[str, Any] | None = None, timeout: float = 30.0) -> tuple[int | None, Any, str | None]:
    headers = {
        "User-Agent": USER_AGENT,
        "Accept": "application/json",
    }
    async with httpx.AsyncClient() as client:
        try:
            resp = await client.get(url, params=params, headers=headers, timeout=timeout)
        except Exception as e:
            return None, None, f"연결 실패: {e}"
        try:
            data = resp.json()
        except Exception:
            text = resp.text[:500].strip()
            return resp.status_code, None, text or f"HTTP {resp.status_code}"
        if resp.status_code >= 400:
            err_msg = ""
            if isinstance(data, dict):
                err_msg = str(data.get("error") or data.get("detail") or data.get("message") or "")
            return resp.status_code, data, err_msg or f"HTTP {resp.status_code}"
        return resp.status_code, data, None


async def _internetdb_fetch(ip: str) -> dict[str, Any]:
    norm_ip, err = _validate_ip(ip)
    if err or not norm_ip:
        return {"error": err or "유효하지 않은 IP 주소입니다"}
    url = f"{INTERNETDB_BASE}/{norm_ip}"
    status, data, req_err = await _http_get_json(url, timeout=20.0)
    if status == 404:
        return {
            "source": "internetdb",
            "ip": norm_ip,
            "no_data": True,
            "ports": [],
            "hostnames": [],
            "cpes": [],
            "vulns": [],
            "tags": [],
            "note": "InternetDB에 해당 IP의 관측 데이터가 없습니다.",
        }
    if req_err or not isinstance(data, dict):
        return {
            "source": "internetdb",
            "ip": norm_ip,
            "http_status": status,
            "error": req_err or "InternetDB 응답 형식이 올바르지 않습니다.",
        }
    return {
        "source": "internetdb",
        "ip": data.get("ip", norm_ip),
        "ports": data.get("ports") or [],
        "hostnames": data.get("hostnames") or [],
        "cpes": data.get("cpes") or [],
        "vulns": data.get("vulns") or [],
        "tags": data.get("tags") or [],
    }


def _resolve_local_dns(hosts: list[str]) -> dict[str, str | None]:
    resolved: dict[str, str | None] = {}
    for host in hosts:
        try:
            infos = socket.getaddrinfo(host, None, type=socket.SOCK_STREAM)
            ips = [info[4][0] for info in infos if info and info[4]]
            resolved[host] = ips[0] if ips else None
        except Exception:
            resolved[host] = None
    return resolved


@mcp.tool()
async def internetdb_lookup(ip: str) -> dict[str, Any]:
    """무료 Shodan InternetDB로 단일 IP의 노출 정보를 조회한다 (API 키 불필요).

    Args:
        ip: 조회할 IPv4 또는 IPv6 주소 (예: 1.1.1.1)
    """
    return await _internetdb_fetch(ip)


@mcp.tool()
async def shodan_host(ip: str) -> dict[str, Any]:
    """Shodan으로 단일 IP의 상세 호스트 정보를 조회한다.

    SHODAN_API_KEY가 없거나 401/402/403/429 오류 발생 시 무료 InternetDB로 자동 폴백한다.

    Args:
        ip: 조회할 IPv4 또는 IPv6 주소
    """
    norm_ip, err = _validate_ip(ip)
    if err or not norm_ip:
        return {"error": err or "유효하지 않은 IP 주소입니다"}

    keys = _key_list()
    if not keys:
        res = await _internetdb_fetch(norm_ip)
        res["source"] = "internetdb_fallback"
        res["note"] = "SHODAN_API_KEY가 설정되지 않아 무료 InternetDB로 조회했습니다."
        return res

    last_err = ""
    last_status: int | None = None
    tried: list[str] = []
    for label, key in keys:
        tried.append(label)
        url = f"{SHODAN_API_BASE}/shodan/host/{norm_ip}"
        status, data, req_err = await _http_get_json(url, params={"key": key})
        if not req_err and isinstance(data, dict):
            return {
                "source": "shodan_api",
                "account_used": label,
                "ip": data.get("ip_str", norm_ip),
                "org": data.get("org"),
                "isp": data.get("isp"),
                "asn": data.get("asn"),
                "country_name": data.get("country_name"),
                "hostnames": data.get("hostnames") or [],
                "domains": data.get("domains") or [],
                "ports": data.get("ports") or [],
                "vulns": data.get("vulns") or [],
                "tags": data.get("tags") or [],
                "data": data.get("data") or [],
            }
        last_status = status
        last_err = req_err or "알 수 없는 오류"
        if _is_fallback_status(status):
            _exhausted.add(label)
            continue

    fallback = await _internetdb_fetch(norm_ip)
    fallback["source"] = "internetdb_fallback"
    fallback["accounts_tried"] = tried
    fallback["shodan_http_status"] = last_status
    fallback["note"] = f"Shodan API 조회 실패({last_err})로 인해 무료 InternetDB로 폴백했습니다."
    return fallback


@mcp.tool()
async def shodan_search(query: str, page: int = 1, facets: str = "") -> dict[str, Any]:
    """Shodan 검색 DSL로 자산을 검색한다 (유료 API 키 필요).

    Args:
        query: Shodan 검색 쿼리 (예: org:"Example" port:443)
        page: 페이지 번호 (기본 1)
        facets: 집계 패싯 (예: port,org)
    """
    q = (query or "").strip()
    if not q:
        return {"error": "검색 쿼리(query)를 입력하세요."}

    keys = _key_list()
    if not keys:
        return {
            "error": "shodan_search는 유료 Shodan API 키(SHODAN_API_KEY)가 필요합니다.",
            "free_alternative": "무료 IP 정찰을 원하면 shodan_dns_resolve로 IP를 구한 뒤 internetdb_lookup(ip)을 사용하세요.",
        }

    last_err = ""
    last_status: int | None = None
    tried: list[str] = []
    for label, key in keys:
        tried.append(label)
        params: dict[str, Any] = {"key": key, "query": q, "page": max(1, int(page))}
        if facets.strip():
            params["facets"] = facets.strip()
        url = f"{SHODAN_API_BASE}/shodan/host/search"
        status, data, req_err = await _http_get_json(url, params=params)
        if not req_err and isinstance(data, dict):
            matches = data.get("matches") or []
            return {
                "source": "shodan_api",
                "account_used": label,
                "query": q,
                "page": max(1, int(page)),
                "total": data.get("total", len(matches)),
                "facets": data.get("facets"),
                "count": len(matches),
                "matches": matches,
            }
        last_status = status
        last_err = req_err or "알 수 없는 오류"
        if _is_fallback_status(status):
            _exhausted.add(label)
            continue

    return {
        "error": f"Shodan 검색 실패: {last_err}",
        "http_status": last_status,
        "accounts_tried": tried,
        "free_alternative": "무료 IP 정찰을 원하면 shodan_dns_resolve로 IP를 구한 뒤 internetdb_lookup(ip)을 사용하세요.",
    }


@mcp.tool()
async def shodan_dns_domain(domain: str) -> dict[str, Any]:
    """Shodan DNS API로 도메인의 서브도메인 및 DNS 레코드를 조회한다 (API 키 필요).

    Args:
        domain: 조회할 도메인 (예: example.com)
    """
    d = (domain or "").strip()
    if not d:
        return {"error": "도메인(domain)을 입력하세요."}

    keys = _key_list()
    if not keys:
        return {
            "error": "shodan_dns_domain은 SHODAN_API_KEY가 필요합니다.",
            "free_alternative": "알고 있는 호스트명이 있다면 shodan_dns_resolve(hostnames)를 무료로 사용할 수 있습니다.",
        }

    last_err = ""
    last_status: int | None = None
    tried: list[str] = []
    for label, key in keys:
        tried.append(label)
        url = f"{SHODAN_API_BASE}/dns/domain/{d}"
        status, data, req_err = await _http_get_json(url, params={"key": key})
        if not req_err and isinstance(data, dict):
            return {
                "source": "shodan_api",
                "account_used": label,
                "domain": data.get("domain", d),
                "tags": data.get("tags") or [],
                "subdomains": data.get("subdomains") or [],
                "data": data.get("data") or [],
            }
        last_status = status
        last_err = req_err or "알 수 없는 오류"
        if _is_fallback_status(status):
            _exhausted.add(label)
            continue

    return {
        "error": f"Shodan DNS 조회 실패: {last_err}",
        "http_status": last_status,
        "accounts_tried": tried,
    }


@mcp.tool()
async def shodan_dns_resolve(hostnames: str) -> dict[str, Any]:
    """쉼표로 구분된 호스트명을 IP로 해석한다.

    SHODAN_API_KEY가 없거나 API 호출이 실패하면 표준 라이브러리 socket.getaddrinfo(로컬 DNS)로 무료 폴백한다.

    Args:
        hostnames: 쉼표로 구분된 호스트명 목록 (예: example.com,www.example.com)
    """
    hosts = [h.strip() for h in (hostnames or "").split(",") if h.strip()]
    if not hosts:
        return {"error": "해석할 호스트명(hostnames)을 하나 이상 입력하세요."}

    keys = _key_list()
    if keys:
        for label, key in keys:
            url = f"{SHODAN_API_BASE}/dns/resolve"
            status, data, req_err = await _http_get_json(
                url,
                params={"key": key, "hostnames": ",".join(hosts)},
            )
            if not req_err and isinstance(data, dict):
                return {
                    "source": "shodan_api",
                    "account_used": label,
                    "results": data,
                }
            if _is_fallback_status(status):
                _exhausted.add(label)
                continue

    return {
        "source": "local_dns",
        "results": _resolve_local_dns(hosts),
        "note": "SHODAN_API_KEY가 없거나 API 호출에 실패해 무료 로컬 DNS로 해석했습니다.",
    }


def main() -> None:
    # stdout은 MCP 프로토콜 채널이므로 엔드포인트는 stderr로만 출력해 설정 오류를 즉시 확인할 수 있게 한다.
    print(f"Shodan API base: {SHODAN_API_BASE}", file=sys.stderr)
    mcp.run(transport="stdio")


if __name__ == "__main__":
    main()
