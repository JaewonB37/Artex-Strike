# Shodan & InternetDB 자산 검색 MCP 서버

API 키 없이 **완전 무료**로 동작하는 Shodan InternetDB IP 조회와, API 키 기반 Shodan 검색·호스트·DNS 정찰 도구를 제공하는 내장 stdio MCP 서버입니다.

## 제공 도구

| 도구 | API 키 필요 여부 | 설명 |
| --- | --- | --- |
| `internetdb_lookup(ip)` | **불필요 (무료)** | IP 기준 열린 포트, 호스트명, CPE(서비스/버전), CVE, 태그 조회 (`internetdb.shodan.io`) |
| `shodan_host(ip)` | 선택 (없으면 InternetDB 자동 폴백) | IP 상세 배너·서비스·취약점 조회 (`api.shodan.io/shodan/host/{ip}`) |
| `shodan_search(query, page, facets)` | 필요 (유료 Membership 이상 권장) | Shodan DSL 쿼리 자산 검색 (`/shodan/host/search`) |
| `shodan_dns_domain(domain)` | 필요 | 도메인의 서브도메인 및 DNS 레코드 조회 (`/dns/domain/{domain}`) |
| `shodan_dns_resolve(hostnames)` | 선택 (없으면 로컬 DNS 자동 폴백) | 쉼표 구분 호스트명을 IP로 해석 |

## 환경 변수

- `SHODAN_API_KEY` (선택): 기본 Shodan API 키. 비워 두면 `internetdb_lookup` 및 자동 폴백 모드로 동작합니다.
- `SHODAN_API_KEYS` (선택): 줄바꿈/쉼표/세미콜론/공백 구분 추가 API 키(호출 제한/429 시 자동 로테이션).
- `SHODAN_BASE_URL` (선택): 기본값 `https://api.shodan.io`.
- `INTERNETDB_BASE_URL` (선택): 기본값 `https://internetdb.shodan.io`.

## 실행

```bash
uv --directory mcp-servers/shodan run python shodan.py
```

---

# Shodan & InternetDB Asset Search MCP Server

Built-in stdio MCP server combining **free, keyless** Shodan InternetDB IP lookups with API-key-powered Shodan host, search, and DNS reconnaissance tools.

- Leave `SHODAN_API_KEY` empty to use `internetdb_lookup` (completely free) and automatic fallbacks in `shodan_host` / `shodan_dns_resolve`.
- Configure `SHODAN_API_KEY` (and optional `SHODAN_API_KEYS` for rotation) to unlock `shodan_search`, full `shodan_host` banners, and `shodan_dns_domain`.
