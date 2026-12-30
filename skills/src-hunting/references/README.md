# 지식 베이스 인덱스

실전 방법론 / 테스트 체크리스트 / 시나리오 매트릭스. `SKILL.md` 워크플로와 함께 사용합니다.

## 사용 규약

- 대상 사이트 진입 시 먼저 `exploitation-cheat-sheet.md`를 읽고, 해당 사항이 있으면 대응하는 모듈을 열어 세부 내용을 확인합니다. 파일이 길지 않으면 전체를 열고, 매우 긴 문서는 지정된 섹션부터 연 뒤 부족하면 이어서 엽니다. 매 사이트마다 이 디렉터리 전체를 통독하는 것은 금지합니다.
- 디스크에 `*srcexperience.md`가 있을 때만 전용 문서를 열며, 없더라도 누락으로 보지 않습니다. `SKILL.md`를 열 때 그룹 일지는 더 이상 포함되지 않습니다.
- 단축표와 "Injection/SSRF/XSS/RCE"는 상한선이 아닙니다. 본 사이트에서는 전 유형 매트릭스를 점검합니다. 4대 핵심 항목은 차분이 발생하는 접점에 적용하며(사각지대 방지), 이 4가지 유형만 테스트하거나 모든 path에 `'`를 무작정 주입하지 않습니다. 세션이 있을 때는 권한 상승/비즈니스 로직 점검도 4대 항목과 동등하게 중요합니다(`dig-scope` §4.2.3).
- 편의성과 역량이 최우선이며, 토큰 절약은 부수적인 요소이므로 모듈 열람을 막지 않습니다.
- 단축표에서 지목한 기법은 제목으로 검색합니다. 포인터가 있는 대용량 문서는 실전 핵심 내용과 포인터 섹션만 유지하며, 열람 금지/거의 제출하지 않는 문서는 한 줄로 축약했습니다. 기법 항목은 삭제하지 않으며 성공 기준은 낮추지 않습니다.
- 문서 내 내부 링크는 본 디렉터리의 실제 파일(`idor-test.md` 등)로 변경되었으므로 `../xxx/SKILL.md` 경로를 더 이상 따르지 마세요.
- `~/.grok/rules`와 충돌할 경우 **rules를 우선합니다**(무엇을 찾을지 `src-value`, CORS 미점검 `cors-vuln-report-priority`, 보고서 작성 여부 `vuln-report-format`).
- **`cors-test.md` / `llm-security-test.md`: 미점검 / 탈옥(jailbreak) 관련 열람 금지.** `401-403-bypass.md`는 로그인 HTML에 시간 낭비 금지.
- 정식 SRC 보고서: `~/.grok/rules/vuln-report-format.md`

## 파일 목록

| 파일 | 설명 |
|------|------|
| `exploitation-cheat-sheet.md` | 취약점 점검 기법 인덱스(한 줄 요약/포인터, 본문은 각 모듈에 유지) |
| `401-403-bypass.md` | **로그인 HTML 반복 시도 금지**(한 줄로 축약됨); 비즈니스 API 401은 현장에서 직접 점검 |
| `api-gateway-test.md` | API 게이트웨이 |
| `agent-tool-exec-test.md` | 대화 인터페이스 도구 실제 실행(탈옥 아님, 클라우드 IDE RPC 아님) |
| `authbypass-test.md` | 인증 우회(비로그인 비밀번호 재설정/IDaaS + 단축표 포인터, 영문 사전 제거됨) |
| `cache-poisoning-test.md` | 캐시 포이즈닝/기만(기존+보강) |
| `clickjacking-test.md` | 헤더 누락 단독 미보고(한 줄로 축약됨) |
| `cloud-ide-codex-rce-chain.md` | 클라우드 IDE/Codex 계열: 취약한 비밀번호→RPC RCE→클러스터/API Key 체인(단축표 포인터 있음) |
| `cors-test.md` | **점검 금지·열람 금지**(한 줄로 축약됨) |
| `crlf-injection-test.md` | 거의 제출하지 않음(한 줄로 축약됨) |
| `csp-bypass-test.md` | 거의 제출하지 않음(한 줄로 축약됨); XSS는 `xss-test.md` 참고 |
| `csrf-test.md` | 주제별 지식(hack-skills 도입 또는 통합) |
| `csv-formula-injection-test.md` | 거의 제출하지 않음(한 줄로 축약됨) |
| `dangling-markup-test.md` | 거의 제출하지 않음(한 줄로 축약됨) |
| `dependency-confusion-test.md` | 거의 제출하지 않음(한 줄로 축약됨) |
| `deserialization-test.md` | 주제별 지식(hack-skills 도입 또는 통합) |
| `dns-rebinding-test.md` | 거의 제출하지 않음(한 줄로 축약됨); SSRF는 `ssrf-test.md` 참고 |
| `el-injection-test.md` | 주제별 지식(hack-skills 도입 또는 통합) |
| `email-header-injection-test.md` | 거의 제출하지 않음(한 줄로 축약됨) |
| `file-upload-test.md` | 파일 업로드(STS/버킷 목록 조회/공유 권한 검증 등 포인터) |
| `ghost-bits-cast-test.md` | Ghost Bits 원리+주요 문자+공식; 바이트별 두 세트 표 제거됨 |
| `graphql-test.md` | GraphQL(기존+보강) |
| `hpp-test.md` | 거의 제출하지 않음(한 줄로 축약됨) |
| `http-host-header-test.md` | 주제별 지식(hack-skills 도입 또는 통합) |
| `http-smuggling-test.md` | 요청 스머글링(기존+보강) |
| `http2-attacks-test.md` | 거의 제출하지 않음(한 줄로 축약됨); 스머글링은 `http-smuggling-test.md` 참고 |
| `idor-test.md` | 권한 우회/IDOR(핵심 가이드 + 단축표 포인터) |
| `info-leak-test.md` | 정보 노출 |
| `injection-test.md` | 인젝션(OR+total / 이메일 구독 iframe / SSTI 탐지; 영문 백과 제거됨) |
| `insecure-scm-test.md` | 주제별 지식(hack-skills 도입 또는 통합) |
| `jndi-injection-test.md` | 주제별 지식(hack-skills 도입 또는 통합) |
| `js-reverse-guide.md` | JS 역공학 |
| `llm-security-test.md` | **탈옥 교재 열람 금지**(한 줄로 축약됨); 대화 도구는 `agent-tool-exec-test.md` 참고 |
| `logic-test.md` | 비즈니스 로직(결제/프로세스 + 가맹점 프로모션 바인딩) |
| `oauth-jwt-test.md` | OAuth/JWT/SAML/OIDC(기존+다중 소스 보강) |
| `open-redirect-test.md` | 주제별 지식(hack-skills 도입 또는 통합) |
| `path-traversal-lfi-test.md` | 주제별 지식(hack-skills 도입 또는 통합) |
| `prototype-pollution-test.md` | 주제별 지식(hack-skills 도입 또는 통합) |
| `race-condition-test.md` | 레이스 컨디션(기존+보강) |
| `recon-methodology.md` | 정찰 방법론 |
| `ssrf-test.md` | SSRF(IMDS 경로 차이 / GOPROXY / 오브젝트 스토리지 오리진 풀) |
| `subdomain-takeover-test.md` | 주제별 지식(hack-skills 도입 또는 통합) |
| `type-juggling-test.md` | 주제별 지식(hack-skills 도입 또는 통합) |
| `waf-bypass.md` | WAF 우회 |
| `websocket-test.md` | WebSocket(기존+보강) |
| `xslt-injection-test.md` | 거의 제출하지 않음(한 줄로 축약됨) |
| `xss-test.md` | XSS(도입 가이드 + 비주류 이벤트 + XSS→RCE / 커스텀 프로토콜) |
| `xxe-test.md` | 주제별 지식(hack-skills 도입 또는 통합) |

**합계: 48개 지식 파일**(본 README 제외). SRC 보고서 양식은 본 지식 베이스에 포함되지 않으며 `~/.grok/rules/vuln-report-format.md`를 참고합니다. 심각도 등급 산정은 format 문서만 따르며, 본 지식 베이스에서는 등급을 산정하지 않습니다.
