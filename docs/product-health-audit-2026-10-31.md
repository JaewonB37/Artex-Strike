# ARTEX 제품 전면 점검 보고서 (2026-10-31)

> 4개 병렬 조사: ① 프론트엔드 25개 페이지 + 10개 작업 탭 ② 백엔드 285개 HTTP API ③ Agent 전체 파이프라인
> ④ PM 과거 문서 5건 대조. 본 문서는 이번 점검의 요약 및 실행 목록이며 **file:line 근거를 포함**합니다.
> [제품 최적화 목록-2026-10-29](product-optimization-checklist-2026-10-29.md) / [레드팀 역량 구축-2026-10-30](redteam-capability-building-2026-10-30.md)과 상호 보완 관계이며 대체하지 않습니다.

## 1. 결론 요약

| 영역 | 발견 사항 |
|---|---|
| P0 결함 | **11건** (§2, 모두 소규모 수정 가능, 단일 릴리스로 일괄 해결 권장) |
| 신규 기능 기회 | **15건 이상** (§3, 레드팀 핵심 라인 우선) |
| 사용자 경험(UX) 개선 | **14건** (§4) |
| 중복/잔여물 정리 | **10종** (§5, 이 중 mock 잔여 코드 6,719줄) |
| 보안 메모 | 6건 (§6, 기록용·긴급 아님) |
| 문서 대조 | 과거 문서 5건 중 허위 기재 없음; 사실관계 구식 3곳 수정 필요 (§7) |

**잘 구현된 부분(샘플 점검 확인, 결함만 지적하는 편향 방지)**: bcrypt + 로그인 이중 속도 제한, 비밀번호 변경 시 JWT 키 로테이션, 업로드 `MaxBytesReader` + 경로 정규화 + zip 화이트리스트, SQL 전면 파라미터화, C2/인텔리전스 자격증명 응답 마스킹, CAS 기반 인텐트 수령/종료 상태 전이의 레이스 컨디션 부재, PM 문서 5건과 코드 간 높은 일치도.

---

## 2. P0 결함 목록 (차기 버전 필수 수정)

### 프론트엔드 (3)

| # | 결함 | 위치 | 수정 방안 |
|---|---|---|---|
| F1 | **B2 등급 삭제 확인창 부재군**: MCP 서버/LLM 설정/커스텀 도구/알림 채널 삭제가 모두 클릭 즉시 삭제됨 | `web/src/app/(main)/system/mcp/page.tsx:202`, `system/llm/page.tsx:872`, `system/tools/page.tsx:646`, `system/notify/page.tsx:215` | 확인 대화상자 일괄 추가(작업/취약점/자산 기준과 통일) |
| F2 | **로그인 실패 원인 누락**: 네트워크 단절/500/계정 잠금 모두 일괄적으로 "사용자명 또는 비밀번호 오류"로 오표시 | `web/src/app/(auth)/login/page.tsx:79-80` | HTTP 상태 코드/오류 응답 본문에 따라 안내 문구 분기(잠금 남은 시간 포함) |
| F3 | **`llm-records` 필터 변경 시 페이지 번호 미초기화**: 주석에는 초기화한다고 적혀 있으나 의존성 배열이 비어 있음 | `web/src/app/(main)/function/llm-records/page.tsx:191-193` | 의존성 배열 보완 |

### Agent 파이프라인 (5)

| # | 결함 | 위치 | 수정 방안 |
|---|---|---|---|
| A1 | **`list_worker_traces`가 3개 도구 목록 모두에 미등록** — v0.3.87 listener 미등록과 동일 유형(구현/문서/목록 3곳 불일치) | `agent/tools.go:2214`; 목록은 `tools.go:2268` / `tools_insert.go:673,706` | 소속(mainagent 측) 명확화 후 등록 및 `BuiltinToolSeeds` 동기화(`toolcatalog.go:34`) |
| A2 | **`expand_digest` 순수 읽기 도구가 `writeExpTool`로 등록됨**: `ReadOnly`/`Concurrent` 플래그가 유실되어 스케줄러에서 직렬화됨 | `agent/tools_digest.go:121` | `readExpTool`로 변경 |
| A3 | **stall 마무리 프롬프트가 존재하지 않는 `finish_task` 호출을 유도**(실제는 `goal_met`) — 마무리 시점에 불필요한 도구 오류 발생 | `agent/tools.go:2323` | 문구 1줄 수정 |
| A4 | **planner 프롬프트가 존재하지 않는 개요 필드 `sites_without_endpoints`를 언급**, 또한 `list_assets` 파라미터 설명이 구식(`q`/`company_id` vs 실제 `dsl`/`type`/`ids`) | `agent/planner.go:309,313` | `graphOverviewData` 실제 출력과 일치화 |
| A5 | **최종 플래닝 라운드에 월클락 타임아웃 부재**: `runFinalPlannerRound`가 동기적으로 `Plan`을 호출하며 `fctx`에 deadline이 없음 — 동일 원인 행(hang) 발생 시 `settleTask`가 영구적으로 `settling` 상태에 고착(기수정된 `plannerRoundTimeout`과 동일 유형) | `server/engine_timeout.go:270` vs `engine.go:845/972-1002` | `runPlannerRound`의 goroutine + 타임아웃 래퍼 재사용 |

### 백엔드 (3)

| # | 결함 | 위치 | 수정 방안 |
|---|---|---|---|
| S1 | **C2 설정 저장 실패 무시**: `_ = s.m.pg.SetSetting(...)`으로 오류를 삼킴 | `server/c2_relay.go:271-277` | 500 반환 + 로깅 |
| S2 | **ask 승인 무한 대기 가능**: 규칙에 timeout 미선언 시 `HandleAsk`가 무한 블로킹, 운영자 부재 시 worker가 작업 타임아웃까지 멈춤 | `intercept/intercept.go:788-796` | 전역 기본값(예: 6시간 후 blocked 전환 및 알림) 추가, 시스템 설정에서 재정의 가능 |
| S3 | **`goal_met` 무통제 직통**: 한 마디로 전체 작업을 종료하지만 차단 도구 집합에 포함되지 않음 | `agent/tools.go:1351`; `intercept/intercept.go:144-149` | 설정 가능한 차단 도구 집합에 편입 + 내장 judge 규칙 「마무리 시 정량적 완료 기준 대조」(기본 allow, 감사 접점 확보) |

---

## 3. 신규 기능 제안 (레드팀 가치 × 구현 비용 순)

### 3.1 레드팀 핵심 라인 ("더 정교하고 날카롭게" 방향 정렬)

| # | 기능 | 설명 | 비용 | 가치 |
|---|---|---|---|---|
| N1 | **리스너 & C2 관리 페이지** | 백엔드 API 6개 완비(listeners 4 + c2 2, `server.go:864-869`)이나 **프론트엔드 진입점 전무** — 레드팀 핵심 역량이 UI에서 전혀 보이지 않음. 페이지 구성: 리스너 목록/시작·중지/세션 캡처 조회 + C2 출구 3종 형태 폼(응답 마스킹) | 낮음(순수 프론트엔드) | 매우 높음 |
| N2 | **scope-aware 차단 규칙** | 현재 `ruleMatches`는 순수 문자열 매칭(`intercept/intercept.go:690-701`). `task_scope`/자산 테이블을 `Match`에 전달하면 「범위 외 도메인 일괄 deny」 작성 가능 — 동시에 "작업 도중 인가 범위를 축소해도 실행 중인 인텐트를 재검사하지 않는" 공백 해소(`tools.go:1187`은 기록 시점에만 검사) | 중간 | 높음 |
| N3 | **`http_replay` 도메인 도구** | `traffic_*`에서 녹화된 요청 1건을 선택해 파라미터 수정/계정 교체 후 재전송 — authz 테스트의 원자적 작업, `auth_request`/`diff_responses`의 "명령 조합 후 Bash 실행" 패턴과 승인 체인 재사용 | 중간 | 높음 |
| N4 | **api-authz skill** | `api_contract`(목록 확보) → `auth_request`(이중 계정) → `diff_responses`(차이 판별) 3종 세트를 방법론으로 연결; CWE→skill 인덱스(`tools_vulnintel.go:41`)가 이미 준비되어 있어 CWE-862/639 태깅 시 즉시 연동 | 낮음 | 중상 |
| N5 | **`Guard.Attributions` planner 환류** | `guard/guard.go:189`에서 blocked/error/ok를 이미 집계하지만 한 번도 환류되지 않음 — `graph_overview`의 stall 블록에 통합하면 planner가 "WAF에 40회 차단됨"을 인지하고 전략 전환 가능(Observer 미완성 기능의 마지막 구간) | 낮음 | 높음 |
| N6 | **포스트 익스플로테이션 체인 인텐트 템플릿**(레드팀 로드맵 1) | planner todolist가 이미 직렬 체인을 지원 — "셸 획득→권한 상승 열거→자격증명→횡적 이동" 템플릿 추가 시 공격 체인 반자동 전개 | 중간 | 높음 |
| N7 | **인텐트 단위 토큰 예산** | `TokenStatsByWorker`에 이미 인텐트별 집계 기준 존재(`db/exploration.go:1544`), `idleStop` 판정 기준에 연결(현재는 라운드 수+월클락만 존재)해 "고빈도 저효율 라운드" 차단 | 중간 | 중간 |

### 3.2 후속 배치 (정보 계층 / 납품 계층 / 기존 로드맵)

| # | 기능 | 설명 |
|---|---|---|
| N8 | 발견당 비용 뷰 (PM P1 / M19) | 토큰 비용 × 발견 수 효율 대시보드, dashboard에 카드 1장 추가 |
| N9 | frontier 에이징(aging) | 고정 `priority DESC` 정렬에서 저우선순위 인텐트가 장기 기아 상태에 빠질 수 있음(`db/exploration.go:1264`), age 항목 추가 |
| N10 | stopped 인텐트 감사 윈도우 | `graph_overview`가 done/blocked/exhausted만 수집(`tools.go:499`)해 kill된 항목이 개요에서 사라짐 — killed 카운트 윈도우를 보강해야 `kill_work` 손절 복기 가능 |
| N11 | 재검증 결론 Word 보고서 반영 (PM P2) | 현재 `report/`가 retest 데이터를 소비하지 않음 |
| N12 | 차단 규칙 히트 통계 (PM P5) | 규칙별 hit 수 집계, 승인 페이지에서 어떤 규칙이 차단 중인지 즉시 확인 |
| N13 | 작업 복기 타임라인 (PM P4) | 시간축 기준 인텐트/팩트/발견 재생 |
| N14 | MCP 출구 M25 | hostd 도구 카탈로그를 MCP 서버로 노출하여 외부 AI agent가 ARTEX를 구동 |
| N15 | Windows 포스트 익스플로테이션 패키지 / sliver 브리지 / 레드팀 보고서 템플릿 | 기존 로드맵 2/3/5 |

---

## 4. 사용자 경험(UX) 개선 목록

**프로세스 수준 (P1)**

| # | 항목 | 위치 |
|---|---|---|
| O1 | **콜드 스타트 온보딩 부재**: 첫 로그인 시 빈 작업 목록에 "먼저 LLM 설정" 안내 없음; 새 작업 생성 시 LLM 설정 체인이 비어 있어도 제출이 허용되어 실행 후에야 실패 | `tasks/page.tsx:3167`, `llm/page.tsx:449` |
| O2 | **설정 페이지에 8개 이상의 독립 저장 버튼**: dirty 상태 표시 없고 서로 인지 불가, 저장 누락 빈번 | `system/settings/page.tsx:85-268` |
| O3 | **차단 진입점 3곳 3명칭**: 사이드바 「승인 기록」 / 작업 탭 「차단 승인」 / 세션 내장 — 동일 컴포넌트에 3가지 제목 | `sidebar-items.ts:98`, `detail/page.tsx:60` |
| O4 | **dashboard 전체 조회**: `api.findings()` 미페이징으로 발견량 증가 시 첫 화면 로딩 저하 | `dashboard/page.tsx:191` |
| O5 | **업로드 진행률/실패 재시도 부재**(workspace/chat/작업 첨부파일 3곳) | `workspace:148`, `chat:716`, `tasks:3158` |
| O6 | **Sync 2단계 데이터 소스 생성**: 빈 소스를 먼저 만들고 나중에 채워 넣는 방식이며, "활성화 조건 미충족" 시 무엇이 부족한지 미설명 | `sync/page.tsx:112-127` |
| O7 | 프록시 풀 수정 후 반드시 수동 "저장 및 즉시 적용" 클릭 필요(스스로 toast로 알림) | `proxypool/page.tsx:173` |
| O8 | **모바일 반응형 사실상 미지원**: 4대 테이블 페이지의 반응형 클래스 수 0 | tasks/findings/traffic/dashboard |
| O9 | 빈 상태/로딩 상태 불일치: Skeleton이 3개 페이지에만 존재, findings에 빈 상태 문구 없음 | 전체 사이트 |
| O10 | 폴링 중첩: 승인 배지 5초 + dashboard + 작업 10초 + job 1.2초가 백오프 없이 동시 실행 | `nav-main.tsx:176` 등 |

**백엔드 연계 (P1/P2)**

| # | 항목 |
|---|---|
| O11 | `GET /api/tasks`, `/api/companies`, `/api/conversations` 전체 미페이징(findings/intercept의 기존 페이징과 통일 가능) |
| O12 | 프록시 풀 헬스체크 3개 키(`proxypool_check_target` 등)가 백엔드 읽기만 존재하고 쓰기 진입점 전무(`proxypool_api.go:29-31`) |
| O13 | 「활성 작업」 명시적 전환 진입점 부재: `POST /api/active`용 UI가 없어 다중 작업이 URL `?task=`에 암묵적으로 의존 |
| O14 | 개요 리니지 무음 절단: `Edges(5000)`/`Intent(300)` 상한 초과 시 planner가 인지 불가(`tools.go:462,493`) — 최소한 로깅 필요 |

---

## 5. 중복/잔여물 정리 목록

| # | 항목 | 규모 | 처리 제안 |
|---|---|---|---|
| R1 | **Mock 일체**: `lib/mock/data.ts`+`handler.ts`, `NEXT_PUBLIC_MOCK`에서만 활성화되나 프로덕션 번들에 전량 포함 | 6,719줄 | 삭제 또는 빌드 시 조건부 제외(mock 미리보기 가치 vs 번들 청결도) |
| R2 | `api.ts`에 정의되었으나 참조 0건인 메서드 ×16 (`gc`/`audit`/`frontier`/`findingStats`/`tokenDaily`/`agentVariables` 등) | ~16곳 | 연결(일부는 §3 기능 대응) 또는 삭제 |
| R3 | 데드 컴포넌트: `date-range-picker`, `event-calendar-views`, `nav-documents`/`nav-secondary`(주석 처리됨), `sidebar-support-card`(외부 템플릿 작성자 링크 포함) + **미사용 shadcn 컴포넌트 약 20개** | ~25개 파일 | 삭제 |
| R4 | `fmtTokens` ×7 / `fmtBytes` ×6 / `fmtDuration` ×2 중복 구현 | — | `lib/format.ts`로 통합 |
| R5 | 채팅 입력 이중 구현(chat 페이지 Composer vs sessions-tab InputGroup), 전송/중지/업로드 로직이 병렬 진화 | — | 단일 컴포넌트로 통합 |
| R6 | 사용자 메뉴 이중화: 상단 바 `AccountSwitcher`(항상 단일 사용자, 다중 사용자 UI는 장식) + 사이드바 `NavUser` | — | `AccountSwitcher` 삭제, 사이드바 유지 |
| R7 | 레거시 API: `GET/POST /api/llm`(profiles로 대체), `GET /api/logs`(history+stream으로 대체), 토큰 통계 5개 엔드포인트 일부 중복 | — | deprecated 표시 후 차기 버전 삭제 |
| R8 | Agent 내부: `intp`/`idp` 동일체(`tools.go:352-357`), 리니지 엣지 분류 switch 두 곳 필드별 중복(`tools.go:462-474` vs `776-788`), `relatedTaskOverviews` 중복 조회(`tools.go:812-828`), `defaultUnbound` 데드 설정+구식 주석(`toolcatalog.go:52-60`) | — | 소규모 리팩터링 |
| R9 | 구식 문서: 도구 수 54→63(역량 비교 §1), CWE 미저장 3곳 중복 서술(모두 0.3.84에서 완료됨), M25 출처 오기(PM 목록이 아니라 취약점 발굴 역량 비교 문서 출처) | — | 문서 수정 |
| R10 | not-found 페이지 전체 영문 + 영문 지원 카드 잔존 | — | 현지화 및 외부 링크 삭제 |

---

## 6. 보안 메모 (기록용, 릴리스 차단 사유 아님)

1. JWT가 URL query 파라미터 전달을 허용하며 **모든 엔드포인트에 적용됨**(`auth.go:265`, SSE 지원 목적) — SSE 경로로 제한하여 토큰이 액세스 로그에 남지 않도록 권장
2. CSP / HSTS 미설정(`securityHeaders`, `server.go:4016-4028`; HTTPS 종단이 앞단인 경우 HSTS는 리버스 프록시에서 추가)
3. JWT 이중 저장(`localStorage` + 비-HttpOnly 쿠키, `api.ts:107-110`) — CSP 적용 후 리스크 통제 가능
4. 고권한 엔드포인트(custom 도구=임의 코드 실행, hostenv 패키지 설치, update/apply, listeners 시작·중지)는 단일 관리자 모델에서 의도된 기능이나, UI에 2차 확인 추가 권장(F1과 동일 배치)
5. hostd 큐 적재 중복 제거가 단일 요청 내 `seen`만 수행(`hostenv_api.go:189`), 요청 간 queued/running 동일 도구 중복 미제거(PM B6)
6. `/api/auth/status` 무인증 초기화 상태 응답(코드 주석상 인지된 저위험 항목, 유지)

---

## 7. PM 과거 문서 대조 결론

| 문서 | 완료율 | 비고 |
|---|---|---|
| 제품 최적화 목록-10-29 | 35% | 완료 5, 부분 2, 미착수 10 (B 시리즈 프론트엔드 UX 전면 미이행) |
| 레드팀 역량 구축-10-30 | 50% | 완료 목록 5/5 이행; 로드맵 0/5 미시작 |
| 프로젝트 평가 보고서-10-29 | 62% | P1-P4 전량 수정; 계획 항목 대부분 미착수 |
| 취약점 발굴 역량 비교 | 20% | 1차 배치 M1/M2/M3/M10/M14 전량 이행; 2/3차 배치 미착수 |
| 공용망 배포 보안 강화-10-29 | 100% | 전량 이행 |

**대조 3대 결론**: ① 허위 기재 단 1건도 없으며 미이행 항목은 모두 문서에 명시된 할 일임; ② 레드팀 문서 §4.1에 0.3.87 listener 미등록 릴리스 결함(0.3.88에서 보완)이 누락됨 — 향후 "완료 상태" 기술 시 검증 근거 첨부 필요; ③ 두 곳의 문서 사실관계 구식 항목(R9 참조) 수정 필요.

---

## 8. 권장 실행 배치

| 배치 | 내용 | 산출물 | 상태 |
|---|---|---|---|
| **배치 1 (P0)** | §2 11건 결함 | v0.3.89 | ✅ 릴리스 완료 |
| **배치 2 (레드팀 핵심)** | N1 리스너/C2 관리 페이지 + S3 차단 강화 + N5 Attributions 환류 | v0.3.90 | ✅ 릴리스 완료 (N2 scope-aware 연기) |
| **배치 3 (UX)** | O1 콜드 스타트 온보딩 + O3 명칭 통일 + O4 dashboard 페이징 | v0.3.91 | ✅ 릴리스 완료 (O2/O5/O9/O10 연기) |
| **배치 4 (정리)** | R3/R6/R10 신속 삭제 | v0.3.92 | ✅ 릴리스 완료 (R1/R2/R4/R7/R8 연기) |
| **배치 5 (대형 기능)** | N3/N4 http_replay+api-authz, N6 포스트 익스플로테이션 체인, N8 비용 뷰, 이후 N14 MCP 출구 | 이터레이션별 | 미시작 (연기된 N2 scope-aware 포함) |

**릴리스 이력**: v0.3.89 → v0.3.90 → v0.3.91 → v0.3.92(점검 4개 배치) → v0.3.93/94(심층 최적화 1단계·보고서) → v0.3.95(심층 최적화 2단계·Agent 판단력). 모두 `tsc` + `next build` + `go test`(실제 PG DB) 게이트 통과 후 릴리스됨.
후속 실행은 [심층 최적화 방안](deep-optimization-plan-2026-10-31.md) §4 상태표를 기준으로 합니다.
