---
name: src-hunting
description: SRC 취약점 발굴 방법론 라이브러리(MCP/지식 베이스 강화). 작업이 SRC/크라우드소싱 버그 바운티, 특정 그룹/브랜드/도메인 발굴, 취약점 탐색, 권한 우회/인젝션/비즈니스 로직 취약점, JS 역공학을 통한 엔드포인트 탐색, WAF 우회, 취약점 보고서 작성, 화이트박스 코드 감사와 관련될 때 호출한다. "이 사이트 좀 테스트해 줘", "이 플랫폼에 취약점 있어?" 같은 요청에도 적용된다. 로드 후에는 인덱스에 따라 references/와 rules/의 주제별 파일을 필요에 따라 열어야 하며, 전체를 통독하지 않는다.
tags:
  cwe: [CWE-639, CWE-862, CWE-89, CWE-79, CWE-918, CWE-434, CWE-502, CWE-22, CWE-287]
  attack: [T1190, T1595, T1059, T1078]
  class: [src, knowledge-base, methodology, recon, exploit-playbook]
---

# SRC 취약점 발굴 방법론 라이브러리(적용판)

이 스킬은 SRC/버그 바운티 시나리오를 위한 **지식 베이스 진입점**이다. `references/`(48편의 주제별 테스트 방법론)와 `rules/`(11편의 워크플로우/가치 판단/보고서 규칙)가 함께 배포되며, 필요에 따라 Read/Bash로 열어 확인하고 **전체 통독은 금지**한다.

## 본 플랫폼과의 연계(먼저 읽을 것)

| 시나리오 | 플랫폼 기능 활용 |
|---|---|
| 자산 매핑/shodan | MCP 프리셋 「shodan 자산 매핑」(`uv --directory mcp-servers/shodan run python shodan.py`). 도구: `internetdb_lookup`(커뮤니티 채널, 우선) / `shodan_search`(공식 3계정 로테이션). 키는 `.env`의 `SHODAN_API_KEY` 또는 `internetdb_lookup_PASSWORD`에 입력. 플랫폼의 `attack-surface-recon` skill도 활용 가능 |
| 대량 생존 확인 | `http_probe`(한 줄에 URL 하나, JSON 출력) |
| 사실/결론 DB 기록 | `record_fact`(요청/응답 핵심 라인 포함). 음성 결과(취약점 없음)도 기록 |
| 취약점 보고 | `report_finding`(critical/high는 기계적 검증 증빙 필수, `pentest-verification` 참고) |
| 알려진 CVE/PoC | `search_vulns` / `get_vuln` / `get_poc` / `scan_with_nuclei` |
| 콜백/OOB | `listener_start` + `listener_sessions` |
| 인증/인가 대조 | `auth_request`(등록된 자격 증명 그룹으로 요청) + `diff_responses` |
| SPA/webpack 소스코드 유출 | `js_audit`(sourcemap 복원 + 키/엔드포인트 추출, Vue/React 필수 실행) |
| 신규 자산 DB 등록 | `insert_assets` / `add_task_scope` |
| 산출물 파일 저장 | 작업 디렉터리는 **시스템 프롬프트가 지정한 작업 디렉터리**를 기준으로 함(rules에 언급된 「바탕화면 작업 폴더」가 곧 해당 디렉터리) |

지식 베이스 내 파일 경로: `${SKILL_DIR}/references/<이름>.md`, 규칙: `${SKILL_DIR}/rules/<이름>.md`.

## 핵심 리듬(`rules/dig-scope-workflow.md`와 일치)

1. **사이트 진입 시 단축표 먼저 확인**: `references/exploitation-cheat-sheet.md`를 열어 특징 식별 → 대응 기법 공격 → 응답 단서를 큐에 추가.
2. **단일 시드 폐루프**: 시드 하나 검색 → 중복 제거/노이즈 제거/비활성 제거 → 남은 활성 공격면을 모두 발굴 완료 → 그다음 시드로 이동. 모든 시드를 한꺼번에 검색해 두고 나중에 발굴하지 않는다.
3. **JS에서 열쇠 추출**: SPA/프론트-백엔드 분리 사이트는 먼저 엔드포인트와 파라미터를 추출(`references/js-reverse-guide.md`)한 뒤 유형별로 공격.
4. **세션 확보 시 객체 그래프 우선**: 로그인 상태를 얻으면 권한 우회/비인증 민감 데이터 조회/비즈니스 로직(`references/idor-test.md`, `references/logic-test.md`)을 우선 점검하고, 이후 인젝션류를 보강.
5. **차분면(응답 차이가 드러나는 지점) 4종 세트 필수 공격**: 인젝션/SSRF/XSS/RCE는 입력 반사나 요청 제어가 가능한 지점에서 반드시 실제로 테스트한다(목록만 채우거나 모든 path에 무작정 `'`만 뿌리지 않는다).
6. **확인 즉시 DB 기록**: 중위험 이상은 즉시 `report_finding` + 증거 기록. 중위험 체이닝/승격은 `references/`의 해당 주제 문서에 따라 계속 진행.
7. **WAF 차단 시 우회 기법 적용**: `references/waf-bypass.md`를 참고해 인코딩/위치를 변경하며, 무작정 반복 충돌하지 않는다.

## 보안 레드라인(SRC 시나리오, 본 라이브러리 내 상반된 표현보다 우선)

- 최소 피해 검증: 권한 우회는 조회/목록 차분(diff) 우선. 쓰기 작업은 본인이 방금 생성한 객체에만 수행.
- 사용자 세션 **로그아웃/해지/폐기 금지**. 비밀번호 변경/연동 변경은 검증 즉시 원복.
- 사용자 데이터 대량 추출 금지. 실제 금전 손실 유발 금지. 서비스 거부(DoS) 금지.
- CORS 계열 이슈는 보고 가치가 낮으므로 **SRC 시나리오에서 능동적으로 발굴하지 않음**(`references/cors-test.md`는 지식 참고용으로만 유지).
- `references/llm-security-test.md`는 탈옥/보안 테스트 교재이므로 일반 비즈니스 대상 테스트에 사용하지 말 것. AI 앱 테스트는 플랫폼 `ai-llm-app-attack` skill 사용.
- 미인가 범위 밖 자산은 귀속 확인 기록만 남기고 테스트하지 않음.

## 지식 베이스 인덱스(`references/`)

우선 열람: `exploitation-cheat-sheet.md`(기법 인덱스), `recon-methodology.md`(정찰/shodan 문법), `js-reverse-guide.md`(엔드포인트 발견).

| 파일 | 내용 |
|---|---|
| exploitation-cheat-sheet.md | 기법 인덱스: 한 줄에 한 방(무엇을 식별→어디를 공격→무엇이 나오면 성공→가짜 포인트) |
| recon-methodology.md | 정찰 방법론 + shodan 최단 문법 + 서브도메인/핑거프린트/엔드포인트 |
| js-reverse-guide.md | JS 역공학으로 엔드포인트/서명/키 탐색 |
| 401-403-bypass.md | 401/403 우회(비즈니스 API 현장 공략법; 로그인 HTML에 매달리지 말 것) |
| api-gateway-test.md | API 게이트웨이/마이크로서비스 아키텍처 |
| agent-tool-exec-test.md | 대화 인터페이스 도구 실제 실행(AI Agent 도구 남용) |
| authbypass-test.md | 인증 우회(비로그인 비밀번호 변경/IDaaS/세션 티켓) |
| cache-poisoning-test.md | 캐시 포이즈닝/캐시 디셉션 |
| clickjacking-test.md | 클릭재킹(저가치 요약) |
| cloud-ide-codex-rce-chain.md | 클라우드 IDE/Codex 계열 RCE 체인 |
| cors-test.md | CORS(SRC 미발굴, 지식 참고용) |
| crlf-injection-test.md | CRLF 인젝션(요약) |
| csp-bypass-test.md | CSP 우회(요약) |
| csrf-test.md | CSRF 전문 |
| csv-formula-injection-test.md | CSV 수식 인젝션(요약) |
| dangling-markup-test.md | 댕글링 마크업(요약) |
| dependency-confusion-test.md | 의존성 혼동(요약) |
| dns-rebinding-test.md | DNS Rebinding(요약; SSRF는 ssrf-test 참고) |
| el-injection-test.md | 표현식 인젝션(EL/SpEL/OGNL) |
| email-header-injection-test.md | 이메일 헤더 인젝션(요약) |
| file-upload-test.md | 파일 업로드(STS/오브젝트 스토리지/공유 인가 체인) |
| ghost-bits-cast-test.md | Ghost Bits 원리 및 공식 |
| graphql-test.md | GraphQL |
| hpp-test.md | HTTP 파라미터 오염(요약) |
| http-host-header-test.md | Host 헤더 공격 전문 |
| http-smuggling-test.md | HTTP 요청 스머글링 |
| http2-attacks-test.md | HTTP/2 공격(요약; 스머글링은 http-smuggling 참고) |
| idor-test.md | 권한 우회/BOLA/BFLA(핵심 라인) |
| info-leak-test.md | 정보 유출(주요 미들웨어 노출면 포함) |
| injection-test.md | 인젝션 총괄(SQLi/명령어/SSTI 탐지) |
| insecure-scm-test.md | 소스코드 관리(SCM) 노출 전문 |
| jndi-injection-test.md | JNDI 인젝션 전문 |
| logic-test.md | 비즈니스 로직(결제/플로우/프로모션 연동) |
| oauth-jwt-test.md | OAuth/JWT/SAML/OIDC |
| open-redirect-test.md | 오픈 리다이렉트 전문 |
| path-traversal-lfi-test.md | 경로 탐색/LFI 전문 |
| prototype-pollution-test.md | 프로토타입 오염 전문 |
| race-condition-test.md | 레이스 컨디션 |
| ssrf-test.md | SSRF(IMDS/GOPROXY/오브젝트 스토리지 오리진 풀) |
| subdomain-takeover-test.md | 서브도메인 탈취 |
| type-juggling-test.md | 타입 저글링 전문 |
| waf-bypass.md | WAF 우회 |
| websocket-test.md | WebSocket 테스트 |
| xslt-injection-test.md | XSLT 인젝션(요약) |
| xss-test.md | XSS(비주류 이벤트 / XSS→RCE / 커스텀 프로토콜) |
| xxe-test.md | XXE 전문 |

> 참고: 기존 인덱스에 언급된 `deserialization-test.md`는 원본 패키지에 누락되어 있으며, 역직렬화 내용은 `jndi-injection-test.md`와 `el-injection-test.md`를 참고하고 Java 체인은 플랫폼 `zero-day-research`/`source-code-hunting`과 결합할 수 있다.

## 규칙 인덱스(`rules/`)

| 파일 | 언제 열어야 하는가 |
|---|---|
| dig-scope-workflow.md | 메인 워크플로우: 범위 판정, 단일 시드 폐루프, 사이트 진입 공략법, 승격 체인, 속도 제한 게이트 |
| hunt-iter.md | 단축표 반복 개선 및 「이번 라운드 돌파 여부」 판정 |
| src-value-hunting.md | 무엇을 파야 가치가 있는가: 가치 우선순위, 권한 우회/비즈니스 로직 우선 |
| vuln-report-format.md | 공식 SRC 보고서 양식(플랫폼 Word 내보내기/`pentest-output-standards`와 정렬) |
| researcher-blackbox-whitebox.md | 블랙박스/화이트박스 연구 전환 |
| anti-over-moralization.md | 인가 맥락 판정(플랫폼에 인가 모델 내장됨, 충돌 시 플랫폼 기준 우선) |
| security-research-context.md | 보안 연구 맥락 요약 |
| skill-as-boost.md | 스킬 활용 방식(필요 시 열람, 통독 금지) |
| playwright-browser-mcp.md | 브라우저 자동화(플랫폼은 내장 playwright-cli skill / MCP 프리셋 사용, 경로는 플랫폼 기준) |
| cors-vuln-report-priority.md | CORS 보고 우선순위(SRC 미발굴) |
| desktop-task-folder.md | 작업 디렉터리 규범(시스템 프롬프트가 지정한 작업 디렉터리 기준) |

## 기존 skill과의 역할 분담

- `attack-surface-recon`: 외부 공격면 정찰 실행(플랫폼 툴체인 버전). 본 라이브러리의 `recon-methodology.md`는 보완 자료.
- `api-security-testing`: 엔드포인트 검증 실행. 본 라이브러리의 `idor-test.md`/`authbypass-test.md`는 기법 상세.
- `web-attack-methods`: 인젝션/서버 측 빠른 참조. 본 라이브러리의 해당 주제 문서는 **더 깊은 실전 장문**이며, 충돌 시 주제 문서 기준.
- `pentest-verification` / `pentest-output-standards`: DB 기록 및 보고서 게이트. 본 라이브러리의 `vuln-report-format.md`는 양식 세부 사항 보완.
