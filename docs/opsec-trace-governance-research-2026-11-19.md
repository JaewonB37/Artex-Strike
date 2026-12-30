# OPSEC 흔적 관리 조사 및 적용 방안 (2026-11-19)

> 목표: 플랫폼이 **대상 측**(타겟 WAF/로그/IDS/블루팀)에 남기는 아군 식별 흔적을 최소화한다.
> 범위: 인가된 침투 테스트 / SRC 시나리오. 3갈래 공개 자료 조사 + 플랫폼 코드 전체 흔적 소스 감사 교차 검증.
> 관련: v0.4.88 PR #37(브랜드 제거 가드), PR #43(`js_audit` UA)에서 1차 정리를 완료했으며, 본 문서는 다음 단계의 체계적 방안이다.

---

## 1. 플랫폼 흔적 소스 목록 (코드 감사 확인 ×14)

### 전송 계층 (조사 결론: WAF 3계층 핑거프린트 중첩 = TLS + HTTP/2 + 행위, 시그니처 계층은 가장 얕은 수준)

| # | 흔적 | 코드 위치 | 심각도 |
|---|---|---|---|
| T1 | 네이티브 실행기의 Go 표준 `crypto/tls`: GREASE 없음, cipher/extension 순서 고정 → **공개적으로 알려진 Go JA3/JA4 핑거프린트**, Cloudflare Bot Management가 `ja4` 필드를 노출해 원클릭 차단 가능 | `agent/tools_http.go:314` `buildHTTPClient` | 높음 |
| T2 | **UA와 TLS 핑거프린트 불일치**: UA는 Chrome/131을 보고하지만 TLS 핸드셰이크는 Go — 블루팀의 전형적인 탐지 포인트로, 단순 도구 UA보다 더 눈에 띔 | 상동 | 높음 |
| T3 | 캡처 모드에서 go-mitmproxy가 **자체 Go TLS 스택**으로 요청을 재전송 (`attacker.go`의 `ServerConn.client`는 비공개 필드로 외부 주입 불가) → 캡처 활성화 시 대상은 mitm의 Go 핑거프린트를 보고, 캡처 비활성화(순수 CONNECT 터널) 시 실행기의 Go 핑거프린트를 봄. **두 경로 모두 Go 핑거프린트** | `traffic/traffic.go` + go-mitmproxy@v1.9.2 | 높음 |
| T4 | HTTP/2 계층: 의사 헤더(pseudo-header) 순서(Go `:method,:scheme,:authority,:path` vs Chrome `:method,:authority,:scheme,:path`), 고정 SETTINGS 값, WINDOW_UPDATE 상시 1048576, PRIORITY 없음 | Go 표준 스택 | 중간 |
| T5 | DNS: 프록시 경유 시 CONNECT가 로컬 해석을 하지 않음(안전). **직접 연결 폴백 경로에서 로컬 해석**하여, 대상 권한 NS가 리졸버 IP ≠ 출구 IP를 관측 | `buildHTTPClient` 직접 연결 분기 | 중간 |

### 애플리케이션 계층

| # | 흔적 | 코드 위치 | 심각도 |
|---|---|---|---|
| H1 | 빈약한 헤더 집합: 기본값이 `User-Agent` + `Accept: */*` 두 항목뿐 — 실제 브라우저는 accept/accept-language/accept-encoding/sec-ch-ua/sec-fetch-* 전체 세트를 전송. 「Chrome UA + curl 스타일 헤더」는 모순된 핑거프린트 | `agent/tools_http.go:442-452` | 높음 |
| H2 | UA 버전 드리프트: Chrome/131은 2024-11 버전으로, 2026년에 131을 보내는 클라이언트는 매우 드뭄 — 고정된 구버전 UA 자체가 약한 핑거프린트가 됨 | 플랫폼 전체 통합 하드코딩(`poc_scaffold`/`js_audit`/`http_request` 세 곳 바이트 단위 일치) | 중간 |
| H3 | 브라우저 MCP 안티-자동화 미적용: seed 인자가 `["@playwright/mcp","--headless"]`뿐 — HeadlessChrome UA + `navigator.webdriver=true` + Chrome/131 채널과 **동일 작업 내 채널 간 핑거프린트 분열** | `db/db.go:275` | 높음 |
| H4 | 타이밍 휴머나이제이션(humanization) 부재: 고정 리듬, 브라우징 궤적 부재(메인 페이지 GET 미수행 / 정적 리소스 미요청) | 실행기 계층에 jitter 없음 | 중간 |

### 도구 계층 (CRS 룰셋 실증)

| # | 흔적 | 사실 | 심각도 |
|---|---|---|---|
| W1 | **sqlmap 기본 UA `sqlmap/1.x` → OWASP CRS 913100 즉시 탐지** (`scanners-user-agents.data`에 sqlmap/nikto/Nuclei/gobuster/ffuf/dirbuster/nmap NSE/masscan 등 수록). 기존 sqlmap 명령 템플릿에서 UA를 전혀 제어하지 않음 | `agent/ops_tails.go:25` 템플릿, skills references | 높음 |
| W2 | ffuf `Fuzz Faster U Fool`, gobuster/feroxbuster `<tool>/<ver>` UA 모두 CRS 룰셋에 등록됨 | 상동 | 높음 |
| W3 | nmap NSE UA(`Nmap Scripting Engine` 문자열) + SYN 스캔 TCP window=1024는 p0f로 핑거프린팅 가능 | skills recon 계열 | 중간 |
| W4 | nuclei 최신 버전은 랜덤 UA를 사용하지만 **interactsh 공개 OOB 도메인(oast.pro/interact.sh)은 하드 핑거프린트** — GreyNoise 주간 리포트에서 단일 주간 3,707개 interactsh 도메인 추적 | vulnintel/worker 프롬프트 | 중간 |
| W5 | 워드리스트 순서 핑거프린트: SecLists 고정 순서 + 대량 404가 행위 식별의 주요 차원. WAF가 404 비율 + 탐색 경로로 클러스터링 | 기본 워드리스트 | 중간 |
| W6 | 동시성 상시 40-50 고정 (ffuf/feroxbuster 기본값) | 프롬프트에서 수렴 제어 미적용 | 중간 |

### 페이로드 계층

| # | 흔적 | 코드 위치 | 심각도 |
|---|---|---|---|
| P1 | SSRF 페이로드 `CANARY` 플레이스홀더를 모델이 임의로 채움 → webhook.site/interact.sh 등 공개 도메인 사용, Sigma/DNS 차단 목록에 규칙화됨 | `agent/poc_scaffold.go` ssrf 템플릿 | 중간 |
| P2 | 에러 출력으로 운영자 환경 노출: 페이로드 에러의 `/home/<user>/...`, `C:\Users\<user>\...` 경로가 대상 측 응답/로그에 직접 유입 | 페이로드 생성 시 경로 템플릿화 부재 | 중간 |
| P3 | **LLM 코드 스타일 귀속(attribution)**: CodeT5-Authorship 연구(arXiv 2506.17323)에서 LLM 생성 코드 판별 97.56%, 50개 모델 간 쌍별 귀속 95.40% — PoC의 함수명/관용구/주석 스타일이 작업 간 일관됨(`fetch/inject/show/finish/hits`) = 플랫폼 시그니처 | `poc_scaffold` 전체 템플릿 | 중간 |
| P4 | 파일명 패턴 `<class>-<타임스탬프>.py`가 작업 간 연관 분석 가능 | `agent/poc_scaffold.go:280` | 낮음 |

---

## 2. 적용 방안 (효과/침투도 순 정렬)

### P0 —— 다음 버전에 즉시 반영 가능 (fork 불필요)

**P0-1 작업 단위 통합 신원 Profile (플랫폼 수준 메커니즘, 코드 강제)**
- 신규 패키지 `opsec/`: 작업마다 하나의 **일관된 가상 신원**을 생성 — 최신 안정판 Chrome UA(버전 하드코딩 금지, profile 라이브러리와 함께 갱신) + 정렬된 Accept/Accept-Language/Accept-Encoding/sec-ch-ua/sec-fetch 헤더 집합 및 순서 + 출구 IP 지역과 대략 일치하는 언어 선호. **작업 내 모든 채널에 동일 profile 바인딩**(`http_request`/`session_login`/`customtool`/`authcheck`/PoC 스크립트 UA/외부 도구 UA/브라우저 MCP), 작업 간 로테이션.
- 조사에서 확인된 명확한 레드라인: **요청마다 랜덤 UA 금지** — 랜덤 UA가 고정 TLS 핑거프린트·리듬과 불일치하면 오히려 더 눈에 띔 (Malleable C2의 핵심 사상: 전체 작업에 하나의 트래픽 템플릿).
- 반영 지점: `opsec/profile.go`(생성+검증기, c2lint처럼 헤더 모순 방지) → `tools_http.go` 기본 헤더를 profile에서 가져오도록 변경 → `poc_scaffold`/`js_audit` 템플릿 UA 파라미터화 → worker 프롬프트에 「도구 UA는 일괄 작업 profile 사용」 명시.

**P0-2 TLS 핑거프린트 위장: bogdanfinn/tls-client**
- 선정 결론 (5개 방안 비교 조사): **tls-client**(BSD-3, 2026-11 기준 활발히 유지보수 중, profiles에 chrome_131+ 포함, 자체 fhttp fork로 헤더 순서 + h2 SETTINGS/WINDOW_UPDATE/pseudo-header 순서 처리)를 `http.RoundTripper`로 래핑(juzeon/spoofed-round-tripper의 얇은 래퍼 참고)하여 `buildHTTPClient`의 transport를 교체. **효과: T1/T2/T4 세 항목을 한 번에 해결.**
- 핵심 검증 결론: CONNECT 터널은 바이트만 전달하므로 내부 ClientHello/h2 프레임은 클라이언트가 대상에 직접 전송 → mihomo/프록시 풀 출구를 경유해도 **핑거프린트가 유지**되며, 터널 내에서 위장이 유효함.
- 미채택: 순수 utls(h2 계층을 직접 유지보수해야 해 비용 높음), CycleTLS(GPL-3.0 전염), curl-impersonate(핑거프린트는 가장 완벽하나 프로세스 오버헤드가 커 고방어 대상 전용 채널로 보류, P2).
- ⚠️ UA와 TLS profile은 반드시 동일 버전 계열이어야 함(`chrome_131` profile ↔ Chrome/131 UA). 그렇지 않으면 JA4H/행위 계층에서 발각됨 — P0-1과 연동.

**P0-3 외부 도구 인자 기본 주입 (프롬프트 템플릿 + 가드 규칙 이중 안전장치)**
- 통합 UA를 템플릿에 일괄 덮어쓰기: sqlmap `--user-agent="$UA"`(기본 호출 금지), ffuf `-H "User-Agent: $UA"`, gobuster `-a`, httpx `-http-user-agent`, dalfox `--user-agent`, nmap `--script-args http.useragent=...`.
- 타이밍/동시성 수렴 기본값: sqlmap `--delay` + `--threads=1`, nuclei `-rl`, ffuf `-rate`+`-t 5`, feroxbuster `-rate-limit`+`-s`, gobuster `--delay/--random-delay`, nmap `-T3 --max-rate`.
- 워드리스트 셔플(gobuster `--randomized` 등) + 기술 스택별 축소.
- 반영 지점: `ops_tails.go` 도구 템플릿, `skills/src-hunting/references/*`, 가드 테스트 추가(템플릿에 bare sqlmap/ffuf 호출이 없음을 단언).
- **기본 비활성화** (조사 결론): sqlmap tamper 체인(WAF 우회용이지 시그니처 제거용이 아니므로 현장 필요시 사용), nmap `-D/-f/-T4`, 요청별 UA 변경, nikto 전체 스캔(`-Tuning`으로 타겟팅만 허용).

**P0-4 페이로드 계층 위생 (프롬프트/템플릿 계층 + #21.2 심사 계층 연동)**
- P1: CANARY 가이드를 플랫폼 OOB 채널로 변경 (P1-2 이전에는 우선 제약 적용: webhook.site 등 공개 도메인 아웃바운드 금지, 차단 규칙으로 선반영 가능).
- P2: 페이로드 에러 경로 템플릿화 — PoC 템플릿에 일괄 try/except를 넣어 로컬 경로를 `<sandbox>`로 치환 후 출력. `ReviewInput.Scripts`(v0.4.89)에 규칙 추가: 실제 홈 디렉터리 경로가 포함된 페이로드는 ASK 처리.
- P3/P4: 파일명 및 네이밍 스타일 — `poc_scaffold` 파일명을 「업무 용어+랜덤 세그먼트」로 변경. 프롬프트에 「생성 스크립트는 중립적 함수명 사용, 주석 작성 금지」 가이드 추가 (sanitizer 메커니즘화는 P1 배치).

### P1 —— fork/자체 구축 필요, 2차 배치

**P1-1 go-mitmproxy fork**: `attacker.go`의 client를 주입 가능한 RoundTripper(tls-client 연결)로 교체 → 캡처 경로(T3) 핑거프린트도 위장. 운영 방식은 Norma fork(`go.mod replace`)와 동일. 캡처 활성화 시나리오의 필수 항목이며, fork하지 않으면 「캡처 활성화 = Go 핑거프린트」 문제가 해결 불가.
**P1-2 자체 OOB 채널 구축**: interactsh 셀프 호스팅(`-domain 비즈니스 스타일 도메인 -wildcards`, NS 서브도메인 위임) + worker `oast` 도구 연동. 공개 OOB 도메인 아웃바운드 금지(가드 규칙 강제).
**P1-3 브라우저 MCP 안티-자동화**: launch 인자에 `--user-agent`(작업 profile과 일치) 추가 + UA-CH 헤더 정렬. `navigator.webdriver` 제거를 위한 stealth 주입 평가.
**P1-4 타이밍 휴머나이저**: `http_request` 작업 단위 jitter(±30-50%), 세션 내 메인 페이지 GET 후 탐색하는 궤적 시뮬레이션(프롬프트 가이드 + 실행기 속도 제한).
**P1-5 아웃바운드 페이로드 sanitizer**: 디스크 저장/실행 전 일괄 정제 — 변수/함수명을 비즈니스 어휘집에서 리네이밍, 주석 제거, multipart boundary/filename 랜덤화, 경로 마스킹. 97% 코드 귀속 연구에 직접 대응.

### P2 —— 낮은 우선순위

- curl-impersonate 외장 채널 (고방어 대상 전용, bash 채널 경유로 무침투 적용)
- DNS 강제 원격 해석 (감사 T5: 직접 연결 폴백 경로 로컬 해석 — mihomo fake-ip 사용 또는 직접 연결 폴백 금지로 이미 엄격한 출구 스위치가 있어 실제 노출면 작음)

### 명확히 하지 않는 항목 (레드라인, 플랫폼 규율과 일치)

- `-D` decoy / 제3자 주소 스푸핑 (무고한 호스트로 귀속되어 인가 경계 위반)
- 요청별 랜덤 UA (불일치 핑거프린트 유발)
- 미인가 대상을 향한 일체의 회피 행위

---

## 3. 주요 출처

- TLS/HTTP2 핑거프린트: FoxIO JA4, [Cloudflare bot management](https://developers.cloudflare.com/waf/managed-rules), [Akamai h2 논문](https://blackhat.com/docs/eu-17/materials/eu-17-Shuster-Passive-Fingerprinting-Of-HTTP2-Clients-wp.pdf), [browserleaks/http2](https://browserleaks.com/http2)
- Go 생태계 방안: [refraction-networking/utls](https://github.com/refraction-networking/utls), [bogdanfinn/tls-client](https://github.com/bogdanfinn/tls-client)([profiles](https://bogdanfinn.gitbook.io/open-source-oasis/readme/supported-and-tested-client-profiles)), [bogdanfinn/fhttp](https://github.com/bogdanfinn/fhttp), [juzeon/spoofed-round-tripper](https://github.com/juzeon/spoofed-round-tripper), [lexiforest/curl-impersonate](https://github.com/lexiforest/curl-impersonate), [프록시 내 핑거프린트 동작](https://proxora.io/blog/tls-fingerprint-proxies-ja3-ja4-testing)
- 도구 흔적 및 WAF 규칙: [CRS REQUEST-913](https://github.com/coreruleset/coreruleset) + [scanners-user-agents.data](https://raw.githubusercontent.com/coreruleset/coreruleset/v3.3.6/rules/scanners-user-agents.data), [Azure WAF CRS 룰 그룹](https://learn.microsoft.com/en-us/azure/web-application-firewall/ag/application-gateway-crs-rulegroups-rules), [sqlmap wiki](https://github.com/sqlmapproject/sqlmap/wiki/usage), [interactsh 셀프 호스팅](https://docs.projectdiscovery.io/opensource/interactsh/server), [Qianxin A-TEAM 튜토리얼](https://mdr.skyeye.qianxin.com/forum/share/1055), [nmap NSE](https://nmap.org/nsedoc/lib/http.html)
- OPSEC 실무: Malleable C2([Unit42](https://unit42.paloaltonetworks.com/cobalt-strike-malleable-c2-profile), [threatexpress 템플릿 저장소](https://github.com/threatexpress/malleable-c2)), [bluescreenofjeff 인프라 wiki](https://github.com/bluscreenofjeff/red-team-infrastructure-wiki), LLM 코드 귀속([arXiv 2506.17323](https://arxiv.org/html/2506.17323v1)), MITRE T1071.001/T1036

## 4. 버전 로드맵 제안

| 버전 | 내용 | 대응 흔적 항목 |
|---|---|---|
| v0.4.90 | P0-1 신원 Profile + P0-2 tls-client + P0-3 도구 인자 주입+가드 + P0-4 페이로드 위생 | T1/T2/T4, H1/H2, W1-W3/W5/W6, P2/P4 |
| v0.4.91 | P1-3 브라우저 MCP + P1-4 humanizer (프롬프트+실행기) | H3/H4 |
| v0.4.92+ | P1-1 fork mitmproxy + P1-2 자체 OOB + P1-5 sanitizer | T3, W4/P1, P3 |

> 실질적 효과가 가장 큰 것부터 우선 착수: CRS 913 계열은 도구 UA에 대해 **기본 활성화 규칙**(PL1 기준선에서 즉시 차단)이므로, P0를 모두 완료하면 플랫폼 트래픽의 시그니처 계층/핑거프린트 계층 식별 요소가 0이 된다. 행위 계층(H4/P1-4)은 심화 대응 영역이다.
