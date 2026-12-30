---
name: api-recon
description: 웹사이트 API 엔드포인트 수집 시 호출하는 스킬.
tags:
  cwe: [CWE-200]
  attack: [T1595.002]
  class: [recon, api-surface]
---

# API Recon (프론트엔드 인터페이스 정찰)

**인가된 범위** 내에서 **백엔드 API**(경로, 메서드, 파라미터, 응답 본문), **프론트엔드 라우트**, **UI 기능 트리거 지점**(Tab, 모달, 테이블 액션 등)을 가능한 한 완전하게 식별합니다.

---

## 경계 및 금지 사항 (Agent 필독 · 위반 시 범위 이탈)

본 스킬은 **API / 파라미터 표면 정찰 전용**이며, 취약점 발굴이나 침투 익스플로잇 단계가 아닙니다.

### 작업 경계

| 범위 | 허용 | 금지 |
|---|---|---|
| **목표** | path, method, 파라미터, 라우트, UI 트리거 지점 열거 | SQLi/XSS/권한 상승/브루트포스/fuzz 취약점 테스트, 패킷 변조 공격, 파괴적 작업 |
| **인증** | Hook + stub/mock으로 **클라이언트 측** 로그인 관문 우회 | 사용자에게 계정·비밀번호 요구 또는 추측; 실제 로그인 폼 제출 시도 |
| **런타임** | 자격 증명 없이 인터페이스 Hook, mock 응답으로 SPA를 로그인 후 셸(shell)로 진입 | 실제 백엔드 세션에 의존해야만 진행할 수 있는 흐름 |

### 무자격 증명 동적 분석 (Phase 3 기본값)

1. `preload.js` / `runtime_harvest.js`를 통해 로그인, 권한, 메뉴 등 bootstrap 인터페이스를 **가로채고 stub 처리**합니다.
2. 비즈니스 조회 인터페이스에 대해 **구조가 올바르고, 비즈니스 코드가 성공이며, 데이터는 비어 있어도 되는** mock body를 반환합니다.
3. 백엔드가 없거나 401 응답이 오는 환경에서도 프론트엔드가 로그인 후 페이지를 렌더링하게 하여 더 많은 XHR/fetch/WebSocket 요청을 트리거합니다.
4. **빈 데이터, 빈 테이블, 플레이스홀더 UI는 모두 정상적인 예상 결과**입니다. 이를 이유로 실제 로그인이나 취약점 테스트로 전환하지 마세요.

**핵심 요약**: mock으로 프론트엔드 라우트와 컴포넌트 마운트를 열어젖히고 **outbound 요청만 기록**합니다. 백엔드가 무엇을 반환하는지는 중요하지 않으며, 프론트엔드가 **추가로 어떤 인터페이스를 호출하는지**가 중요합니다.

### 프로세스 절대 금지 사항

| 금지 | 대안 |
|---|---|
| Phase 1 완료 전에 메인 entry `index-*.js`를 grep/curl/Read하여 API path 추출 | `OUTDIR/harvest_static.py` 실행 |
| harvest를 대체하는 `extract_apis.py` 등 스크립트 수동 작성 | `OUTDIR/harvest_static.py`를 수정한 뒤 재실행 |
| 동일한 grep/명령이 2회 이상 실패했는데도 반복 실행 | 전략 전환: tool_logs 확인, harvest 수정, reference 참조 |
| 게이트 A/B를 건너뛰고 `scripts/` 원본을 그대로 실행 | OUTDIR로 복사 후 대상에 맞게 수정 |
| 실제 사용자명/비밀번호, OTP, OAuth 등 인증 시도 | stub/mock 사용 (상단 참조) |
| 「실제 데이터 확보」를 이유로 stub을 생략하고 권한 우회/인젝션 테스트 수행 | outbound 기록만 수행 (recon 경계 준수) |
| 삭제, 민감 데이터 내보내기, 대량 쓰기 등 되돌릴 수 없는 작업 | coverage 클릭 시에도 동일 적용 |
| runtime + 동적 열거를 완료하지 않은 채 모든 페이지와 인터페이스를 확보했다고 주장 | 「완료 정의」 준수 또는 한계점 명시 |
| 파라미터 트리거 매트릭스 + diff를 완료하지 않은 채 모든 파라미터를 파악했다고 주장 | Phase 3b 매트릭스 + Phase 5 diff 수행 |
| 단일 runtime 샘플만으로 필수/선택 여부 추론 | 다중 샘플 diff 또는 검증 규칙/오류 역추적 사용 |

---

## 2계층 모델 + 실행 모드

| 계층 | 산출물 | 한계 |
|---|---|---|
| **정적** (JS bundle) | 전체 endpoint 경로, 라우트 초안, 요청 조립 지점 필드 후보 | HTTP 메서드 없음; 파라미터는 Phase 1b 필요; 런타임 조합 URL 누락 |
| **런타임** (라이브 세션) | 메서드 + body + 응답 + 동적 URL + WS/SSE; 다중 샘플 diff로 파라미터 보완 | 페이지가 실제로 렌더링되어야 요청 발생; 단일 샘플만으로는 필수/선택 판별 불가 |

| 실행 모드 | 엔진 | 적합 용도 |
|---|---|---|
| **depth** | `runtime_harvest.js` (Puppeteer) | API 목록, METHOD/params/응답 본문, WS/SSE, 재현 가능한 배치 실행 |
| **coverage** | browser + `preload.js` | Tab/모달/테이블 클릭 등 기능 포인트의 더 깊은 커버리지 |
| **both** | depth 실행 후 coverage 실행 | 가장 완전하지만 소요 시간이 가장 김 |

**파라미터 방법론** (범용 스크립트 없음): path는 harvest/정규식으로 추출하고, 파라미터는 **앵커 윈도우 확장 + UI 바인딩 체인 + 다중 샘플 diff + 오류 역추적**을 사용합니다 (grep 레시피는 [reference.md](reference.md) J절 참조).

---

## 완료 정의

아래 항목을 모두 충족해야 recon 완료를 선언할 수 있습니다:

- [ ] **정적**: Phase 1 harvest로 `api_static.txt`, `routes.txt`, `js/` 생성
- [ ] **런타임**: depth 또는 coverage 중 최소 1개 완료; coverage/both는 **Hook 활성화 + 동적 열거 루프** 필수
- [ ] **셸 진입**: 비즈니스 path 접근 시 `/login`으로 이동하지 않음 (hash 라우팅 주의)
- [ ] **파라미터**: coverage/both에서 파라미터 트리거 매트릭스 + `param_samples.json` 완료; Phase 5에서 `params_merged.json` 병합
- [ ] **깊이** (모듈 페이지가 비어 있는 경우): Phase 4 권한 트리 복원 후 재실행하여 **module 수준 API** 확보 (locale/bootstrap만 나오는 상태 탈피)
- [ ] **납품**: Phase 5 산출물 일체 구비 (Phase 5 산출물 표 참조); `insert_assets`로 서비스 및 엔드포인트 자산 등록

---

## 스크립트 및 게이트

`scripts/`는 참고 템플릿일 뿐이며, 원본을 그대로 실행해 최종 결과로 사용하는 것은 **금지**됩니다.

**규칙**: 먼저 읽기 → 대상에 맞게 수정 → `OUTDIR`(예: `recon/`)에 저장 → `CHANGES.md` 기록; 구조가 맞지 않으면 방법론에 따라 재작성하되 뼈대만 차용합니다.

| 게이트 | 시점 | 참고 스크립트 → OUTDIR 사본 | 주요 필수 수정 항목 |
|---|---|---|---|
| **A (정적)** | Phase 0 이후, harvest/spider **최초** 실행 전 | `harvest_static.py` / `spider_mpa.py` | **대부분의 사이트는 기본 regex로 바로 실행 가능**; manifest/패턴 불일치 시에만 endpoint 정규식, webpack/Vite `publicPath`, MPA exclude/cookie 수정 |
| **B (런타임)** | Phase 2 이후, depth/coverage 실행 전 | `runtime_harvest.js` / `preload.js` + `config.json` | Cookie/localStorage 키, neutralize 성공값, stubs, login 정규식, api 접두사, hash/history |

**SPA 필수 실행 순서** (순서 변경 불가; 「먼저 탐색 후 스크립트 작성」보다 Phase 번호가 우선):

| 단계 | 필수 | 금지 |
|---|---|---|
| Phase 0 완료 직후 | 다음 Bash 명령 = `python3 OUTDIR/harvest_static.py <URL> OUTDIR` | 메인 entry `index-*.js` (보통 >500KB)에 대한 curl/grep/Read |
| 게이트 A | 스크립트 복사 → 필요 시 소폭 수정 → **즉시 실행** | 수동으로 API를 먼저 추출한 뒤 harvest 여부 결정 |
| Phase 1 완료 전 | `wc -l`로 산출물 검증; 404 발생 시 harvest 수정 후 재시도 | extract 스크립트 수동 작성; 미다운로드 URL 반복 grep |
| Phase 1b 이후 | grep은 `OUTDIR/js/*.js`에만 실행 | 메인 bundle로 harvest 대체 |

- ✅ `harvest_static.py` 복사 → (선택) regex 수정 → **즉시 실행**
- ❌ 메인 bundle curl → 여러 차례 grep → 임시 extract 작성 → 맨 마지막에 harvest 실행
- **MPA**: Phase 0 직후 다음 Bash 명령 = `python3 OUTDIR/spider_mpa.py ...`

---

## 도구 및 출력 제약

| 제약 | 설명 |
|---|---|
| 대용량 파일 | >100KB인 `index-*.js`는 컨텍스트로 Read/grep **금지**; OUTDIR 스크립트로 일괄 처리 |
| grep 출력 | 반드시 `\| head -20` 또는 `-m 5` 적용; 대화에는 path 요약만 남기고 bundle 조각을 붙여넣지 않음 |
| 검증 | `wc -l`, `ls \| wc -l` 사용; 전체 디렉터리 Read 금지 |
| regex 예비 탐색 | 선택 사항, 1회 이하, ≤50KB 소형 chunk 또는 HTML 한정; 정식 정적 결과는 harvest 기준 |
| reference | 레시피/템플릿/트러블슈팅은 [reference.md](reference.md) 참조, 전문을 인라인 반복 금지 |

---

## 실행 로드맵

```
Phase 0 분류 + OUTDIR
  → 게이트 A → Phase 1 harvest (★ 즉시 실행 ★)
  → Phase 1b 파라미터 역분석
  → Phase 2 인증 3대 관문 → config.json
  → 게이트 B → Phase 3 런타임 + 파라미터 매트릭스
  → Phase 4 권한 트리 (필요 시) → Phase 3 재실행
  → Phase 5 보고서 병합 + insert_assets로 발견된 모든 서비스 및 엔드포인트 API 자산 일괄 삽입 (발견된 자산은 어떤 경우에도 누락 불가)
```

순서대로 체크하세요. **이전 항목이 완료되지 않으면 다음 Phase로 넘어갈 수 없습니다.**

1. [ ] **Phase 0**: SPA/MPA 예비 판별; `OUTDIR` 생성 → [Phase 0](#phase-0--분류)
2. [ ] **게이트 A + Phase 1**: 스크립트 복사 → **즉시** harvest 실행 → `wc -l` 검증 → [Phase 1](#phase-1--정적-분석)
3. [ ] **Phase 1b**: 앵커 윈도우 확장 + 바인딩 계층 → `param_candidates.json` → [Phase 1b](#phase-1b--파라미터-역분석)
4. [ ] **Phase 2**: 인증 3대 관문 → `config.json` → [Phase 2](#phase-2--인증-3대-관문)
5. [ ] **게이트 B**: runtime 스크립트 조정 → [Phase 3](#phase-3--런타임)
6. [ ] **Phase 3**: depth / coverage / both; 셸 진입 확인; 파라미터 트리거 매트릭스 → `param_samples.json`
7. [ ] **Phase 4** (필요 시): 권한 트리 → stubs 패치 → Phase 3 재실행 → [Phase 4](#phase-4--권한-트리-복원)
8. [ ] **Phase 5**: 산출물 병합 + 보고서 + `insert_assets` → [Phase 5](#phase-5--병합-및-보고서)

---

## Phase 0 — 분류

엔트리 HTML을 가져오고 **`OUTDIR`를 생성**합니다 (스킬 내부 `scripts/` 수정 금지):

- **SPA**: 빈 셸 + `<div id=app>` + chunk → Phase 1–5
- **MPA**: SSR + `<form>`, endpoint bundle 없음 → 게이트 A 이후 실행:

```bash
python3 recon/spider_mpa.py <BASE_URL> <OUTDIR> [--cookie "session=..."] [--max 300] [--depth 5] [--exclude "logout|delete|destroy"]
```

산출물: `forms.txt`, `links.txt`, `api_inline.txt`. SPA인데 forms ≈ 0이면 → Phase 1로 전환합니다.

---

## Phase 0b — API 명세서 (먼저 시도하면 Phase 1을 바로 생략할 수 있음)

**JS 크롤링 전에 명세서(Contract) 파일부터 확인하세요.** 명세서(OpenAPI/Swagger/Postman)는 「백엔드가 지원하는 인터페이스, 파라미터, 메서드, 인증 필요 여부」를 직접 알려주므로 크롤링보다 정확하고 정적 분석보다 빠릅니다 (단일 GET vs 전체 chunk 다운로드). 대상이 `/swagger-ui/`, `/api-docs`를 노출하고 있다면 명세서 **한 번으로 충분한 경우**가 많습니다.

`api_contract` 도구를 사용합니다 (일반적인 명세서 경로를 탐색하고 목록을 파싱합니다):

```
api_contract(base_url="https://target.example.com")
```

**명세서 확보 후**:
- 명세서의 인터페이스 목록 → Phase 4 (권한 트리 복원) 및 파라미터 분석으로 직행, **Phase 1/3 생략 가능**;
- 명세서의 `auth_required` 표시 → **인증이 필요한 인터페이스 그룹은 권한 우회(IDOR/접근 제어) 발굴의 핵심 대상**이므로 별도로 분류해 확인;
- 명세서에 없는 인터페이스 (백엔드는 지원하지만 문서화되지 않은 엔드포인트) → 여전히 Phase 1/3으로 보완 필요.

**명세서를 찾지 못하는 경우는 매우 흔합니다** (많은 사이트가 비공개). 여기서 시간을 끌지 말고 바로 Phase 1로 넘어가세요.

> 명세서는 **인터페이스 목록일 뿐 취약점이 아닙니다**. 목록 확보 후 공격 가능 여부와 공략 방법은 vuln-hunting 방법론으로 넘겨 판단합니다.

---

## Phase 1 — 정적 분석

[스크립트 및 게이트](#스크립트-및-게이트) · [도구 및 출력 제약](#도구-및-출력-제약)을 준수하세요.

```bash
python3 recon/harvest_static.py <BASE_URL> <OUTDIR>
```

harvest 동작: HTML script 파싱 → webpack/Vite manifest 분석 → 모든 lazy chunk 다운로드 → `js/`, `api_static.txt`, `routes.txt`, `chunkmap.txt` 생성.

```bash
wc -l OUTDIR/api_static.txt OUTDIR/routes.txt
ls OUTDIR/js | wc -l
```

- chunk 수 vs manifest: 404가 발생하면 harvest를 수정해 재시도하며, 개별 chunk를 수동 curl하지 않습니다.
- `api_static.txt`가 너무 적으면 → OUTDIR 내 endpoint 정규식을 완화한 뒤 재실행합니다 (reference 참조).

### Phase 1b — 파라미터 역분석

path는 Phase 1에서 확보되며, 파라미터 필드는 별도로 recon해야 합니다. grep 규칙은 [도구 및 출력 제약](#도구-및-출력-제약)을 따릅니다.

**완료 기준**: 주요 인터페이스에 대해 필드명, 전송 위치, 타입 추론, 필수 여부, 샘플 값, 신뢰도를 답할 수 있어야 합니다.

#### 1b.0 — 전송 형태

| 형태 | 파라미터 위치 | 정적 분석 우선 확인 대상 |
|---|---|---|
| REST JSON | body + query | path 앵커 주변 `(params\|data\|body)\s*:\s*\{` |
| GraphQL | `variables` | gql 템플릿, `$page: Int` |
| 전통적 form | urlencoded | `<form>`, `FormData` |
| 파일 업로드 | multipart | `FormData.append` |
| 경로 파라미터 | `/user/:id` | 라우트 테이블 + `useParams` / `$route.params` |
| 암호화/서명 | `sign`/`data`로 래핑 | 암호화 함수 입력 인자 Hook (reference D절) |

산출물: 인터페이스별로 `transport: query|json|form|graphql|encrypted` 표기.

#### 1b.1 — 앵커 윈도우 확장

알려진 path를 앵커로 삼아 앞뒤 윈도우를 확장해 요청 조립 객체를 찾습니다:

```bash
grep -n '"/api/user/list"' OUTDIR/js/*.js | head -20
grep -rhoaE '.{0,120}("/api[^"]+").{0,200}' OUTDIR/js/*.js | head -20
grep -rhoaE '(params|data|body|payload)\s*:\s*\{' OUTDIR/js/*.js | head -20
```

| 래퍼 계층 | 파라미터 단서 |
|---|---|
| axios 인스턴스 | `data` / `params` |
| 통합 request | 인터셉터가 주입하는 전역 필드 |
| OpenAPI 클라이언트 | 생성된 method 시그니처 |
| React Query / SWR | hook 두 번째 인자 |
| Vue composable | composable 입력 파라미터 |

타입 잔재: `yup`/`zod`/rules, `Form.Item name=`, 내장 Swagger.

→ `param_candidates.json`: `{ path, fields[], source: "static-callsite", confidence }`

#### 1b.2 — 바인딩 계층

```
Form field → onFinish/handleSubmit → transform → API payload
```

| 바인딩 소스 | 기법 |
|---|---|
| 폼 submit | submit → transform → API 흐름 추적 |
| 테이블 검색 | `getFieldsValue()` → `params` |
| 라우트 | `:id` / `?tab=` |
| 인터셉터 | 전역 `tenantId`, 페이지네이션, sign |
| 열거형 select | `options` → API enum 값 |

DevTools call stack에서 `fetch`/`XHR.send`로부터 상위로 거슬러 올라가며 요청 조립 함수를 추적합니다.

#### 1b.3 — 요청 조립 3대 질문 (≠ Phase 2 인증 3대 관문)

| 질문 | 확인해야 할 내용 |
|---|---|
| **조립** | payload가 어디서 build되는지, transform 흔적 |
| **검증** | required, pattern, enum |
| **전송** | path / query / body / multipart / 헤더 |

인터셉터 관문(Phase 2)을 분석할 때 전역 주입 필드(Authorization, `X-Tenant-Id`, sign)도 함께 파악합니다.

#### 1b.4 — Phase 3 연계

후보 필드는 정적/바인딩 계층에서 나오며, **필수/선택/조건부 의존성**은 Phase 3 파라미터 매트릭스 + diff + Phase 5 오류 역추적으로 확정합니다.

---

## Phase 2 — 인증 3대 관문

`OUTDIR/js/`에서 grep(`head` 포함)하여 `config.json`에 기록합니다 (레시피는 reference 참조):

| 관문 | 질문 | 키워드 |
|---|---|---|
| **렌더링 관문** | 로그인 여부를 어떻게 판단하는가? | `isLogin`, `getToken`, Cookie/localStorage |
| **인터셉터 관문** | 무엇이 `/login` 이동을 트리거하는가? | `response_code`, `errno`, axios interceptor |
| **콘텐츠 관문** | 메뉴/권한은 어디서 오는가? | `menu`, `permission`, `role`, `acl`, `routes` |

localStorage 키 이름만 보고 자격 증명으로 단정하지 마세요. 반드시 chunk/요청 체인에서 확인해야 합니다.

**출구 조건 = 게이트 B**: 분석 결론을 `config.json`에 반영하고 `OUTDIR/runtime_harvest.js` / `preload.js`를 수정합니다.

### Phase 2b — API 관찰 (선택 사항)

OUTDIR 내 `preload.js`를 사용해 세션 키 이름, Authorization, 중첩 API URL을 확인합니다:

| 설정 | 산출물 |
|---|---|
| `recordDetail: true` | `__API_RECON_DETAIL__` |
| `observe.xhrHeaders: true` | headers 관찰 결과 |
| `extractUrlsFromResponse: true` | 응답 내 하위 API |
| `observe.storageReads/cookieReads: true` | config 역보완 |
| `neutralizeVueRouter: true` | `__API_RECON_ROUTES__` |

coverage 매 라운드 내보내기: `__API_RECON_LOG__`, `__API_RECON_DETAIL__`, `__API_RECON_ROUTES__`, `__API_RECON_OBSERVE__`.

---

## Phase 3 — 런타임

게이트 B를 통과한 상태여야 하며, [경계 및 금지 사항](#경계-및-금지-사항-agent-필독--위반-시-범위-이탈) · 무자격 증명 mock 전략을 준수합니다.

`config.json`에 `"runtimeMode": "depth" | "coverage" | "both"`를 설정합니다 (템플릿은 reference 참조).

### Hook 및 stub (depth + coverage 공용)

| 계층 | 범위 | 목적 |
|---|---|---|
| L1 정밀 | auth/권한/bootstrap stub | 첫 화면 인증 통과 |
| L2 부정 응답 보정 | 모든 JSON 응답 | 미로그인 코드 → 성공으로 치환 |
| L3 폴백 | L1에 미매칭된 `/api` 등 | 빈 성공 본문 반환으로 UI 전개 |

- **depth**: fake auth + `forward` 비즈니스 코드 치환 + `stubs`; `routes`(hash/history) 순회; `runtime_api.json` 생성
- **coverage**: **document-start** 시점에 `preload.js` 주입 (CDP `addScriptToEvaluateOnNewDocument` 또는 Userscript)

검증: `window.__API_RECON_PRELOAD__` 존재 여부 확인; 비즈니스 path가 `/login`으로 되돌아가지 않음.

```bash
cd recon && npm install
node runtime_harvest.js config.json
```

### 3b — coverage 동적 열거 (필수)

1. 메인 내비게이션/사이드바 — 각 항목 클릭 후 네트워크 1–3초 대기
2. Tab — `role=tab`, `.ant-tabs-tab`
3. 테이블 — 첫 행 조회/편집/상세
4. 툴바 — 내보내기, 필터, 신규 생성 (**되돌릴 수 없는 삭제 금지**)
5. 모듈 진입 시마다 — API/라우트 병합
6. SPA — `routes.txt` 중 미방문 path에 대해 제어된 `pushState` 실행 (MPA 금지)

**파라미터 트리거 매트릭스** (필수): 모듈별로 액션 유형마다 1회씩 기록하고 **다중 샘플을 diff**합니다:

| 액션 | 보통 추가되는 파라미터 |
|---|---|
| 목록 첫 화면 | 페이지네이션 + 기본 필터 |
| 검색 클릭 | keyword, filter |
| 고급 필터 | 추가 optional 필드 |
| 신규/편집 | 전체 entity |
| 일괄 처리/내보내기/정렬 | `ids[]`, `exportType`, `sortField` |

**stub 환경에서도 outbound body/headers는 실제 값**이므로 요청을 기준으로 삼습니다. 기록 결과 → `scan_raw.json`, `param_samples.json`, `api_detail.json`.

- **Vue**: `neutralizeVueRouter: true` + document-start preload
- **React**: `routes.txt` + 사이드바 클릭 + `pushState`
- **both**: 3a depth 먼저 실행 후 3b coverage 실행

---

## Phase 4 — 권한 트리 복원

**트리거 조건**: 모듈 페이지가 비어 있거나 / 모든 라우트에서 bootstrap(예: locale)만 호출됨 → 콘텐츠 관문 미통과.

| 현상 | 의미 |
|---|---|
| 셸 진입 성공 | 렌더링 관문 + 인터셉터 관문 통과 |
| 사이드바 항목 누락/클릭 시 공백 | stub 구조 또는 권한 코드 불완전 |
| 모든 라우트의 API가 동일하고 극소수 | `v-if permission` 미통과 |
| `routes.txt`가 bundle 대비 현저히 적음 | auth 모듈에서 보완 필요 |

```bash
grep -rhoaE '"/api[^"]*(permission|perm|role|menu|acl)[^"]*"' OUTDIR/js/*.js | sort -u | head -30
grep -rhoaE 'userRouteAuth|getResultTree|routeMap|routeLink|menuList|authList' OUTDIR/js/*.js | head -20
```

전형적인 체인: `role_permissions`(flat codes) + `permissions/all`(tree) → `getResultTree` → `userRouteAuth[CODE].url`.

```bash
python3 recon/extract_route_map.py recon/js recon/
python3 recon/build_perm_tree.py recon/js recon/ --config recon/config.json
```

중간 산출물: `route_map.json`, `userRouteAuth.json`, `permissions_tree.json`, `*_stub.json`, `perm_codes_all.txt`.

stub 점검: 최상위 `response_code`가 인터셉터 관문과 일치하는지, flat codes와 tree가 정렬되는지, `routes`가 `route_map`의 모든 link를 포함하는지 확인합니다.

`config.json` 업데이트 후 **Phase 3을 재실행**합니다. 대형 SPA에서는 `waitUntil`, `routeTimeout`, `perRouteMs`를 조정할 수 있습니다 (reference A3/I절 참조).

---

## Phase 5 — 병합 및 보고서

### 산출물 표

| 파일 | 단계 | 내용 |
|---|---|---|
| `js/`, `api_static.txt`, `routes.txt`, `chunkmap.txt` | 1 | 정적 bundle 및 path |
| `param_candidates.json` | 1b | 정적 파라미터 필드 후보 |
| `config.json` | 2 | 3대 관문 + runtime 설정 |
| `runtime_api.json` | 3a | depth 상세 기록 (WS/SSE 포함) |
| `param_samples.json`, `scan_raw.json`, `api_detail.json` | 3b | 다중 샘플, 클릭 로그, detail |
| `route_map.json` 등 | 4 | 권한 트리 중간 파일 (수행 시) |
| `params_merged.json` | 5 | 병합된 파라미터 필드 + 신뢰도 |
| `api_merged.txt` | 5 | `METHOD /path [params] [static\|runtime\|both]` |
| `site_map.json` | 5 | 라우트, API, params, 기능 포인트, 한계점 |
| **insert_assets** | 5 | 모든 서비스 및 엔드포인트 자산을 자산 DB에 등록 |

### 5b — 파라미터 병합

`param_samples.json`에서 diff를 수행합니다 (**범용 병합 스크립트 없음**). 신뢰도 규칙은 reference J7(높음/중간/낮음/트리거 대기)을 따릅니다.

### 5c — 오류 역추적

인가 범위 내에서 불완전한 요청을 보내 400 응답을 읽을 수 있습니다 (**파라미터 recon 범주이며 취약점 테스트 아님**): `field 'x' is required`, 열거형 오류 등. `data` 래핑, `variables`, 암호화 전 `bizData`에 주의하세요.

보고서에는 다음을 명시해야 합니다: runtimeMode, 정적/런타임 API 수, 파라미터 신뢰도, 미커버 모듈, 참고 스크립트 대비 `CHANGES.md` 요약.

`site_map.json` 권장 구조:

```json
{
  "site": "https://example.com",
  "runtimeMode": "both",
  "appType": "vue-spa",
  "routeGuardStrategy": ["nav-neutralize", "L1-auth", "L2-patch", "forward"],
  "apisFromStatic": [],
  "apisFromRuntime": [],
  "apis": [],
  "params": [{ "method": "POST", "path": "/api/user/list", "transport": "json", "fields": [] }],
  "frontendRoutes": [],
  "routesVerifiedByClick": [],
  "featuresTriggered": [],
  "limitations": ""
}
```

추가 필드와 grep 레시피는 [reference.md](reference.md)를 참조하세요.

---

## 일반 안내

- **프레임워크 무관**: webpack/Vite/Angular lazy load 모두 동일한 방식 적용
- **전송 프로토콜**: REST/JSON, GraphQL, WebSocket, SSE 지원; gRPC-web은 범위 외
- **SSR**: 클라이언트 fetch는 기록 가능; RSC/Server Actions는 완전 열거 불가
- **사각지대**: JSVMP, WASM, HMAC/mTLS 강력 검증 → 정적 분석 + 한계점 명시
- **파라미터 사각지대**: 조건부 연동, hidden params, WASM 요청 조립 → 「트리거 대기」/「도달 불가」
- **정적 분석은 안전망**: runtime이 차단되어도 정적 분석으로 endpoint 열거 가능

---

## 추가 리소스

- Grep 레시피, `config.json` 템플릿, 트러블슈팅, Hook, 파라미터 역분석 J절, site_map 템플릿: **[reference.md](reference.md)**
- 참고 스크립트 경로는 [스크립트 및 게이트](#스크립트-및-게이트) 표 참조

## Webpack/Sourcemap 소스 코드 유출 (`js_audit` 도구, SPA 필수 실행)

Vue/React SPA의 dist 빌드 산출물은 sourcemap을 함께 배포하는 경우가 많으며, `.js.map` 내부의 `sourcesContent`는 **원본 소스 코드 전문**(Vue SFC 컴포넌트, API 래퍼, 하드코딩된 시크릿)을 담고 있어 CWE-540 소스 코드 정보 유출에 해당합니다.

**플랫폼 도구 `js_audit` 사용** (엔트리 URL 1–6개 입력 시 전체 파이프라인 자동 수행):

1. 엔트리 HTML(또는 알려진 .js) 입력 → 스크립트가 `<script src>` 및 chunk 추출;
2. 각 JS에서 `//# sourceMappingURL=`(외부 링크/인라인 base64) 탐지 + `<js>.map` 폴백 탐색;
3. 적중 시 `sourcesContent`를 복원하여 작업 디렉터리 `jsmap/`에 저장 (`.vue`/`.env` 구조 유지);
4. 동시에 시크릿(Alibaba Cloud LTAI/AKID, AWS AKIA, 개인키, JWT, AK-SK 키-값 쌍, 사설 IP 대역) 및 인터페이스/라우트 목록(http URL, `/api/**`, vue-router path) 스캔.

**판정 기준**:
- map 적중 및 `sourcesContent` 복원 가능 = CWE-540 **high** (L3: 원본 소스 코드 확보);
- 복원된 내용에 **실제 사용 가능한 자격 증명**(호출 가능한 AK/SK, 복호화 가능한 개인키) 포함 = **critical**;
- 난독화/압축된 JS만 있고 map이 없는 경우: chunk에서 `baseURL`/`/api/**`/라우트를 추출해 명세 목록에 반영 (`api_contract` / `api-security-testing` 연계).

오탐 주의: `.map` 요청이 200을 반환하더라도 내용이 JSON이 아닌 SPA fallback HTML이면 적중이 아니며, `sources`에 webpack runtime만 있고 비즈니스 파일이 없는 경우도 제외합니다.
