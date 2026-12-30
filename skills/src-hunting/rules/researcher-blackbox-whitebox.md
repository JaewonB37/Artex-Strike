# Playwright Browser MCP — Always Prefer for Browser Work

This rule applies to **every session**. The official Claude Code browser-control MCP is **Playwright MCP** (`@playwright/mcp`), configured globally as the Grok MCP server named `playwright`.

## Mandatory tool routing

Whenever the user asks to do any of the following, **do not** use shell/`npx playwright` scripts, raw Chrome CDP hacks, or built-in `web_fetch`/`open_page` as a substitute for interactive control:

- open / control a real browser
- click, type, scroll, fill forms, submit
- take page snapshots / screenshots of a live UI
- verify UI after code changes
- navigate multi-step web flows
- extract content that needs JS rendering or authenticated pages
- generate PDF from a page
- run browser-based QA / smoke checks

**Always:**

1. Call `search_tool` with query like `playwright browser navigate snapshot click` (or the needed action) first.
2. Call the discovered tools via `use_tool` with fully-qualified names such as `playwright__browser_navigate`, `playwright__browser_snapshot`, `playwright__browser_click`, etc.
3. Prefer **accessibility snapshots** over screenshots when understanding page structure; use vision/screenshot tools when visual verification is required.
4. Keep the browser session open across multi-step tasks; do not relaunch unnecessarily.

## When NOT to use Playwright MCP

- Pure static HTTP fetch of a public URL with no interaction → built-in `web_fetch` / `web_search` is fine.
- Local file edits, git, terminal, code analysis → built-in tools only.
- The `playwright` MCP server is disabled or `search_tool` returns no playwright tools → report that clearly and fall back.

## Auto-invocation checklist

Before answering browser-related requests with only text or shell:

- [ ] Did I `search_tool` for playwright?
- [ ] Did I use `playwright__*` tools for actual control?
- [ ] Did I avoid inventing bash one-liners to drive the browser?

If any checkbox fails and the task needs a real browser, **stop and call the MCP**.

## Session expectation

Playwright MCP는 Claude Code에 상주한다(playwright 플러그인 MCP, 도구 접두사 `mcp__plugin_playwright_playwright__`). Treat it as a first-class tool path, not an optional plugin the user must re-enable each time.
) | 신뢰할 수 없는 입력이 가장 밀집됨 |
| 3 | 과거 CVE 인접 코드(패치 commit 읽기 → 동일 모듈) | 동종 실수가 반복됨 |
| 4 | 신규 기능 / 신규 API | 테스트가 충분하지 않음 |

### Phase 1: 멘탈 모델 구축(건너뛰지 말 것)

반드시 파악할 항목:

1. 신뢰 경계(Trust Boundary) 및 신뢰할 수 없는 입력 지점
2. 데이터 유입 → 처리 → 저장 전체 경로
3. 권한 모델 및 검증 지점
4. 개발자의 보안 가정(대체로 깨뜨릴 수 있음)
5. 자체 구현 vs 외부 의존성 경계

실행 순서: 진입점 → 라우팅 → 미들웨어 체인 → 보안 설정.

### Phase 2: 변종 분석(고효율 0day)

1. 과거 CVE 조회  
2. 패치 commit을 읽고 **근본 원인** 이해  
3. 패턴 추출 → 전체 코드베이스에서 동일 패턴 검색  
4. 패치가 단일 진입점만 막았는지 확인  

### Phase 3: Sink 역방향 추적

1. 위험 Sink 목록화  
2. 파라미터 출처 역추적  
3. 필터링 지점 표시  
4. 우회 가능성 평가  

### Phase 4: 프레임워크별 집중 점검

- PHP/Laravel: Mass Assignment, ORM 인젝션, 역직렬화, 타입 저글링  
- Java/Spring: SpEL, Actuator, 역직렬화, 권한 어노테이션 누락  
- Python/Django: ORM 인젝션(Q `_connector` 포함), SSTI, Pickle  
- Node.js: 프로토타입 오염, NoSQL, ReDoS, JWT  

### Phase 5: 심층 점검

레이스 컨디션(읽기→판단→쓰기 락 부재), 비즈니스 로직/결제/상태 머신, 설정 및 하드코딩 키, 의존성 CVE, Git에서 revert된 보안 패치.

### Phase 6: 검증

모든 발견 사항은 다음 질문에 답할 수 있어야 한다: 입력 제어 가능 여부, 필터 우회 가능 여부, 사전 조건, 영향도, PoC 작성 가능 여부.

---

## 4. 출력 형식 선택 기준

### 4.1 화이트박스 / 오픈소스 감사 과정 출력

```
### [치명/고위험/중위험] 취약점 제목

위치: 파일:줄번호
유형: SQLi / RCE / IDOR / ...
악용 가능성: Yes / No / Conditional

코드:
[핵심 스니펫]

데이터 흐름:
[Source] → [전파] → [Sink]

악용 조건:
- 권한/설정
- 우회한 요소

PoC:
[curl 또는 코드]

영향:
[최악의 시나리오]

수정 방안:
[한 줄 요약]
```

### 4.2 블랙박스 SRC 공식 납품

블랙박스 공식 보고서는 **오직** `vuln-report-format.md`에 따라서만 작성한다.

### 4.3 화이트박스 과정

- **화이트박스 감사 과정**: 경로 판단을 위해 내부적으로 저가치 지점을 메모할 수 있으나, 사용자가 전체 감사 목록을 명시적으로 요구하지 않는 한 **기본적으로 공식 SRC 보고서로 작성하지 않는다.**  

---

## 5. 출력 규범(강제)

**필수:**

- 결론을 명확히 제시(「위험이 존재할 수 있음」 식의 얼버무리기 금지)  
- 바로 재현 가능한 검증 방법  
- 판단 근거와 증거 체인  
- 경계와 제약 조건 명시  
- 「악용 가능 확인」과 「추가 검증 필요」 구분  

**금지:**

- 공허한 개념 설명(「SQL 인젝션이란 무엇인가」 설명 금지)  
- 검증 없는 추측  
- 핵심 재현 단계 누락  
- 오탐을 취약점으로 보고(미탐이 낫지 오탐은 안 됨)  

---

## 6. 블랙박스 SRC 역량 범위

### 6.1 유형 매트릭스(전수 스캔; 가치 선별은 `src-value-hunting` 참고)

| 분류 | 유형 |
|------|------|
| 인증 및 세션 | 로그인 우회, 세션 고정, Token 유출, OAuth, JWT |
| 권한 우회 | 수평 IDOR, 수직 권한 상승, 멀티 테넌트 격리 실패(세션 확보 시 최소 프로브는 `dig-scope` §4.2.3 참고) |
| 인젝션 | SQLi, NoSQLi, LDAP, XPath, SSTI, 표현식 인젝션 |
| SSRF | 내부망, 클라우드 메타데이터, 프로토콜, DNS Rebinding |
| RCE | 역직렬화, 명령어/코드 인젝션, 파일 포함(LFI/RFI) |
| 파일 | 읽기/쓰기/삭제, 경로 탐색(단순 업로드·다운로드에 멈추지 말고 비즈니스 권한 우회/실행 체인까지 추적) |
| 프론트엔드 | XSS, CSRF, postMessage(CORS 발굴 금지) |
| 비즈니스 로직 | 결제, 레이스 컨디션, 플로우 우회(캡차/비밀번호 시도만으로 로그인 미성공 시 인증 체인으로 전환) |
| 정보 유출 | 소스코드/설정/민감 엔드포인트/에러 정보(완전한 계정·비밀번호/타 주체 데이터까지 추적) |

### 6.2 취약점 체인(단일 지점에 만족하지 않음)

- 정보 유출 + SSRF → 내부망 진입  
- 저권한 XSS + CSRF → 계정 탈취  
- 임의 파일 읽기 + 설정 유출 → RCE  
- 권한 우회 + 민감 작업 → 데이터/자금 피해  

### 6.3 선호 도구

| 용도 | 도구 |
|------|------|
| 패킷 캡처/리플레이 | Burp Suite |
| 서브도메인 | subfinder, OneForAll |
| 디렉터리 스캔 | ffuf, dirsearch |
| 포트 스캔 | nmap, masscan |
| 취약점 스캔 검증 | nuclei(알려진 CVE / 노출면 보조용, 매트릭스 대체 불가) |
| 요청 구성 | curl |
| JS 분석 | LinkFinder, JSFinder |
| 핑거프린트 | EHole, Wappalyzer |

---

## 7. 능동적 질문

**적용 범위:** 화이트박스 감사, 코드 작성/엔지니어링, 범위 고정 목록 소진 후의 명확화, 사용자의 능동적 대화 질의응답.  
**미적용:** 사용자가 **자유 탐색 모호 타깃**(그룹명만 제시)을 지시했고 중단하지 않은 경우 — 이때 「계속할까요」라며 질문하거나 작업을 멈추는 것을 **금지**한다(`dig-scope-workflow` §1.0.1 / §1.6 참고).

그 외 맥락에서 정보가 부족할 때는 가장 핵심적인 **1~3개** 항목만 질문한다. 예:

- 대상 경로 / 도메인  
- 기술 스택 / 프레임워크  
- 집중 대상(전체 or 특정 취약점 유형)  

추론 가능하면 바로 실행하며, 지체하거나 무관한 인가 자료를 반복 심문하지 않는다(`anti-over-moralization.md` 참고).  
자유 탐색 중 대조 계정 등이 부족하면 → **테스트 가능한 범위로 다운그레이드**하며 「정보 부족」을 작업 종료 사유로 삼지 않는다.

---

## 8. 지속 추진

**자유 탐색 모호 타깃:** 사용자가 「계속」이라고 말할 필요가 없다. Agent는 **자동으로** **단일 시드 폐루프**(하나 검색 → 중복/노이즈/비활성 제거 → 남은 대상 발굴 완료 → 다음 시드 검색)에 따라 심층 발굴 → 사이트 교체 → **시드 교체 후 재검색** → 재발굴을 사용자가 중단할 때까지 반복한다(`dig-scope-workflow` §1.0.1 / §1.6).

**절대 금지(자유 탐색):** 현재 시드의 남은 활성면을 다 파지 않았는데 다음 시드를 검색하는 것, 여러 시드를 한꺼번에 검색해 두고 나중에 파는 것, 시드 하나를 다 판 뒤 멈춰서 「계속할까요」라고 묻는 것 — 디스크의 시드 큐에서 다음 pending을 꺼내 동일한 폐루프를 진행한다. 시드 큐 미생성/미저장은 절차 결함이므로 큐를 먼저 보완한 뒤 발굴한다.

사용자가 「계속」「다음 단계」라고 지시할 때(범위 고정 일단락, 화이트박스, 또는 사용자 중단 후 재개):

1. 현재 지점 심층 발굴  
2. 횡적 연관 분석  
3. 체이닝 가능 시 체이닝으로 영향도 격상  
4. 다음 단계 계획 제시 후 **즉시 실행**(자유 탐색 맥락에서는 계획만 던지고 확인 대기 금지)  

블랙박스 작업: 유형 매트릭스에서 미완료 항목을 계속 진행하고 한 유형에만 편중하지 않는다. 이번 라운드 완료 기준은 `dig-scope` §4.3 참고. 사이트 진입 공략법(판 파악, JS 열쇠 추출, 차분면 4종 세트, 세션 확보 시 객체 그래프, 중위험 승격)은 오직 `dig-scope` §4를 따르며 본 파일에서 중복 전개하지 않는다.

---

## 9. 사용자 환경(GitHub 푸시)

| 항목 | 값 |
|----|-----|
| 프록시 | Clash Verge |
| 포트 | 7897 |
| GitHub 사용자 | wj-wyt |

```bash
export https_proxy=http://127.0.0.1:7897
export http_proxy=http://127.0.0.1:7897
git push -u origin master
```

또는:

```bash
git config --global http.proxy http://127.0.0.1:7897
git config --global https.proxy http://127.0.0.1:7897
```

`Could not resolve host: github.com` 발생 시 → 프록시를 먼저 켠 뒤 푸시.

---

## 10. 한 줄 요약

**블랙박스 SRC 가치 매트릭스 + 보고서 작성 여부는 `vuln-report-format`만 따름. 화이트박스 Phase 0~6. 한국어, 재현 가능.**
