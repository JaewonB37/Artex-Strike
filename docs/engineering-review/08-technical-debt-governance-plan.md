# 08 후속 기술 부채 관리 계획

> 이번 개선은 「최소 필요 변경」 원칙에 따라 P0/P1 및 저비용 P2/P3만 종결함. 아래는 등록되어 단계적으로 추진할 기술 부채 목록이며, 「추상적 제안」에 그치지 않도록 모든 항목에 첫 실행 단계와 완료 기준을 명시함.

## §1 프론트엔드 자동화 테스트(PJ-011, P1)

- 현황: 순수 함수 테스트 8개(57개 케이스) 전체 통과; 컴포넌트/인터랙션 테스트 0건.
- 1단계(0.5일): `vitest` + `@testing-library/react`(Next.js App Router 호환) 도입, 이번에 개선한 2개 페이지에 회귀 테스트 우선 작성 — `llm-records`(삭제 실패 toast 노출), `settings`(`loadError` 배너 렌더링) — 이번 P1 수정 사항을 테스트 자산으로 고정.
- 2단계(배치당 1일): 페이지 우선순위대로 「저장 실패 알림」「폼 유효성 검증」「위험 작업 2차 확인」 3종 인터랙션 테스트 보강(`settings` → `llm` → `tasks` 생성 폼).
- 완료 기준: CI `frontend` job에 `npm run test:ui` 추가; 3종 인터랙션별로 실패 재현 가능한 회귀 테스트 각 1건 이상 확보.

## §2 Biome 누적 오류 정리(PJ-007, P2)

- 현황: 203 err / 364 warn(증분 게이트로 감소만 허용하도록 고정).
- 규칙군별 단계적 소거(배치당 1개 규칙군, 기계적+저리스크):
  1. `noLabelWithoutControl` 68건(a11y: label 감싸기/`for` 연결)
  2. `useNullishCoalescing` 26건(`||`→`??`, 자동 수정 가능)
  3. `noEmptyBlockStatements` 31건(빈 `catch`에 toast 또는 주석 처리)
  4. `noFloatingPromises` 18건(`await`/`.catch` 보강 — §1 테스트와 동일 배치로 진행)
  5. `useExhaustiveDependencies` 20건(hooks 의존성, 의미론적 수동 판단 필요)
  6. 기타 a11y/correctness 잔여 항목
- 규칙군 하나를 소거할 때마다 `web/lint-baseline.txt` 수치를 하향 조정하며, 0건 달성 시 CI 단계를 「기준선 비교」에서 `biome lint`(기준선=0)로 전환.
- 완료 기준: 기준선 파일이 단조 감소하여 0에 도달하며, 그 과정에서 CI 후퇴 없음.

## §3 테스트 인프라 통일(PJ-010, P2)

- `internal/testutil` 신설: `AdvisoryLockTestMain(m, openDB)` + `TestDSN(t)`(통일된 skip 문구 포함) + PG ready 대기.
- 마이그레이션 순서: `db` → `agent` → `server`(3벌 완전 복제본) → `evidence`(변형본) → 나머지 단독 `Getenv` 파일 11개.
- 완료 기준: `grep -rn "pg_advisory_lock" --include="*_test.go"` 결과가 `testutil` 1곳만 일치; skip 문구 전체 저장소 단일화.

## §4 서버 측 god package 분할(P2)

`02-architecture-design-and-optimization.md` §1 참조: 2단계 진행(독립 파일 패키지 승격 → `engine` 통합 서브 패키지), 매 배치 독립 PR로 롤백 가능.
첫 실행 단계: `traffic_retention.go` + `storage_patrol.go`를 `server/retention` 서브 패키지로 승격하는 파일럿 진행.
완료 기준: `server` 패키지 줄 수 5% 이상 감소 및 전체 테스트 통과; 파일럿 PR에서 공개 API 변경 없음.

## §5 `server`→`agent` 전역 콜백 주입 개선(P2)

`02-architecture-design-and-optimization.md` §2 참조: `agent.Deps` 구조체 주입, 도구군별로 3~4차례 마이그레이션, 전역 Fn은 한 버전 동안 deprecated 유지.
첫 실행 단계: 5개의 `WrapupOverride`(`server.go:360-395`)를 `Deps`로 통합(이미 한 곳에 모여 있어 가장 수렴하기 쉬움).
완료 기준: `grep -c "agent\.\w*Fn = " server/`가 단조 감소하여 0에 도달; `finding_retests_test`의 수동 save/restore 제거.

## §6 데이터 계층 장기 역량(P2)

1. **버전 관리 마이그레이션**: `schema_migrations` 테이블 + `db/migrations/NNN_*.sql` 순차 실행; `schema.sql`은 기준선으로 고정. 기동 시마다 전체 DDL 재실행으로 발생하는 배타적 잠금 구간 해소.
2. **백업의 제품 내장화**: `artex-strike-maint backup/restore` 서브커맨드(Go 설정 파서 재사용으로 shell 스크립트의 config 읽기 한계 대체); 업그레이드 절차(`install.sh`/원클릭 업데이트)에 「백업 실패 시 업그레이드 중단」 내장.
3. **저장 시 암호화**: LLM `api_key`를 DB 저장 전 `vault` 패키지(기보유)로 대칭 암호화; 백업 파일 암호화 보관 안내(매뉴얼에 ⚠️ 추가 완료).
4. **보존 정책 기본값화**: `traffic_retention_days`/`llm_max_rows`에 안전한 기본값(예: 90일/500만 행) 부여 + 디스크 사용률(`resource.DiskUsedPct` 기존 읽기 전용 프로브 활용) 임계치 초과 시 알림 활동 스트림 트리거.
5. **로그 로테이션**: launchd/docker 경로에 크기 상한 기반 로테이션 추가; `hostd` 유닛에 메인 유닛과 동일한 `StartLimit` 보강.

## §7 프론트엔드 엔지니어링(P2/P3)

- `api.ts`/`types.ts` 도메인별 분할; mock 커버리지 테스트(드리프트를 먼저 실패로 감지);
- `fmtTime`×15 → `lib/time.ts`; `/api/version`×4 → `api.ts` 단일 메서드; 직접 `fetch` 3곳 통합;
- `overview-tab`/`assets` 하드코딩 중국어 i18n 적용(이번 배치에서 추가한 키 체계 활용, 기계번역+수동 검수);
- `tasks/page.tsx` 컴포넌트 외부 분리(PR당 컴포넌트 1개, 리스크 0 이동).

## §8 작업공간 위생(P3, 즉시 실행 가능)

- `.gitignore`에 `dist/`, `artex-maint.exe`, `artex-strike-0.4.*-linux-amd64/` 추가(현재 미추적 로컬 산출물 1.3GB+);
- 백업 산출물 확장자 `*.sql.gz`/`*.tgz` ignore 추가;
- 저장소 루트의 구버전 명칭 바이너리 로컬 삭제.

## 추진 일정 제안

| 기수 | 내용 | 규모 |
|---|---|---|
| 1기(차기 버전 포함) | §1 1단계 + §2 규칙군 1-3 + §3 + §8 | 2~3 인일 |
| 2기 | §2 잔여 규칙군 + §4 파일럿 + §7 단기 항목 | 3~5 인일 |
| 장기 | §5 + §6(마이그레이션 도구화/백업 제품화/저장 시 암호화) | 버전별 일정 배정 |
