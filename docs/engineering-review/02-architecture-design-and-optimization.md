# 02 아키텍처 설계 및 최적화 제안

> 원칙: 기존 기술 스택과 비즈니스 기능 경계를 유지하며 대규모 재작성은 지양함. 아래 제안은 모두 점진적 개선 로드맵으로, 「효과 대비 리스크 비율」 순으로 정렬함.

## 1. 현행 아키텍처 점검

```
cmd/{artex-strike,artex-strike-maint,artex-strike-hostd}      진입 계층
  └─ server(API+엔진+스케줄링+조립, 79,636줄/144개 파일)   ← god package ①
       ├─ agent(planner/worker/도구 런타임, 27,450줄)      ← 21+ 전역 Fn을 통해 server/db에 역의존
       ├─ db(PostgreSQL 접근 계층, 32,392줄/86개 파일)     ← god package ②
       └─ llm*(pool/quota/presets/rec/guard 5개 소형 패키지, 경계 명확 ✓)
지원 계층: evidence/guard/hostd/hosttools/egress/intercept/listener/c2/enrich/
        honeyguard/i18n/mihomo/docpreview/report/vault/notify/opsec/…(단일 책임 ✓)
프론트엔드: web(Next.js 정적 내보내기; api.ts 2,152줄 407개 메서드; mock 계층 9,190줄 3자 수동 동기화)
```

계층화 방향은 올바름(`port_oast`는 `Store` 인터페이스로 db와 HTTP 계층을 분리하며, `llm*` 소형 패키지들은 세분화되어 있으면서도 경계가 명확함). 두 개의 대형 구조적 부채와 하나의 결합 지점이 존재함:

## 2. 제안 사항(우선순위 순)

### 1. `server` 패키지 도메인별 분할(P2, 장기)
`server`가 HTTP 라우팅, 탐색 엔진, 스케줄러, C2 릴레이, 진단, 조립 주입을 모두 담당하고 있음. **한 번에 모두 분할할 필요 없음**: 기존 파일 경계를 기준으로 「패키지 내 구획 정리 → 독립 패키지 승격」 2단계로 진행:
- 1차(저리스크): `server/` 아래 이미 독립 파일로 구성된 도메인을 바로 패키지로 승격 — `server/traffic_retention.go`→`retention`, `server/storage_patrol.go`→`patrol`, 진단 수집→`diag`.
- 2차: engine 관련 파일(`engine*.go` 12개 파일 ~9,000줄)을 `engine` 서브 패키지로 통합하고, `Manager`는 생명주기 오케스트레이션만 유지.
- 효과: 컴파일 격리, 테스트 범위 축소, 코드 리뷰 가독성 향상. 각 차수별 독립 롤백 가능.

### 2. 전역 콜백 주입 → 의존성 주입 인터페이스(P2)
현황: `agent` 패키지에 15개의 exported `XxxFn` 전역 변수가 존재하며, `server`가 `assembly.go`(16곳)와 `server.go`(5곳 Override)에서 값을 할당함. 테스트 시 수동으로 save/restore 해야 하며(`finding_retests_test.go:63-67`), 주입 누락 시 조용히 기능이 저하됨.
개선 방향: `agent.Deps struct{...}`(또는 소형 인터페이스 집합)를 정의하고 `agent.NewToolSet(deps)` 생성자 주입 방식으로 전환. 전역 Fn은 한 버전 동안 deprecated 별칭으로 유지하면서 호출 지점을 점진적으로 `ToolSet` 필드로 수렴. **21곳을 한 번에 바꿀 필요 없음** — 도구군별로 3~4차례 나누어 진행하면 매 차수 컴파일 시점에 검증 가능.

### 3. 핵심 로직 단일 구현화(지속)
이번 개선에서 `streamEventCommitsOutput`(P1-09)을 단일화함. 동일 패턴 후보: `truncate` 계열 14곳(`report`로 통합하거나 `textutil` 소형 패키지 신설하여 말줄임표 규칙 통일), `cmd/artex-strike-maint/main.go:180`의 `loadDSN`을 `config.PostgresDSN()` 호출로 변경(1줄).

### 4. `db` 패키지 분할(P3, 원기)
`db`의 86개 파일은 도메인별(findings/assets/exploration/kb/llm…)로 이미 독립 파일화되어 있어 서브 패키지 승격 효과가 `server`보다 낮으므로 가장 후순위로 둠. 우선은 파일 상단에 도메인 구획 주석만 정리.

### 5. 프론트엔드 경계 정리(P2)
- `api.ts` 407개 메서드 단일 객체 → 도메인별로 `api/{tasks,findings,llm,system}.ts` 분할 + 통합 진입점 제공, 타입도 도메인에 맞춰 함께 분할(`types.ts` 3,363줄 동시 분할).
- mock 3자 동기화(api 407개 메서드 / handler 93개 분기 / 백엔드 라우트) 비용이 가장 큼 — 먼저 handler에 「api 메서드 커버리지」 테스트(api 객체 메서드를 열거하여 handler 분기 존재 여부 단언)를 추가해 드리프트를 즉시 실패로 감지한 뒤 자동 생성을 검토.
- `tasks/page.tsx`(4,344줄, 83개 `useState`): 이미 20개의 내장 컴포넌트가 분리되어 있으므로 컴포넌트 단위로 `_components/`로 외출하는 작업은 리스크 0의 단순 이동이며, PR당 컴포넌트 1개씩 진행 가능.

### 6. 마이그레이션 도구화(P2)
현황은 `schema.sql` 말미에 DDL을 추가하고 기동 시 전체 재실행하는 방식임. 경량 버전 관리 도입: `schema_migrations` 테이블 + 번호 순으로 `migrations/NNN_*.sql` 실행, 기존 `schema.sql`은 기준선으로 유지. 대형 DB에서 기동할 때마다 DDL 전체 재실행으로 발생하는 배타적 잠금(exclusive lock) 구간 방지. `08-technical-debt-governance-plan.md` §6 참조.

### 7. 명시적 미변경 항목
- `pivot` 디렉터리는 공개판에 존재하지 않음(증거 조사로 정정);
- i18n 루트/프론트엔드 이중 사전은 sync 스크립트+게이트 기반의 의도된 설계이며 중복 결함이 아님;
- `egress-guard`의 `ARTEX_*` 명명은 명시된 업스트림 호환성 유지 목적이므로 보존;
- `dist/`(1.3GB)와 루트 디렉터리의 `artex-maint.exe`는 **추적되지 않은 로컬 작업공간 산출물**이므로 `.gitignore` 추가 또는 로컬 정리 권장(저장소 커밋 금지).
