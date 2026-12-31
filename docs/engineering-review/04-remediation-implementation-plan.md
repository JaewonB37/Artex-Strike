# 04 상세 개선 실행 방안

> 본 문서는 이번 【실행 완료】된 개선 작업의 실행 방안과 【계획 중】인 기술 부채의 실행 방안을 기록함. 실행 완료 부분은 대안 비교 및 채택 사유를 포함하며, 각 문제의 상세 항목(근본 원인/영향/검증/롤백)은 `03-issue-list-and-priorities.md` 참조.

## 1차: 데이터 보호 및 테스트 환경 격리(실행 완료, `e1975b40`)

**PJ-001 방안 비교**
| 방안 | 내용 | 평가 |
|---|---|---|
| A(엄격한 이중 변수) | 테스트는 `ARTEX_TEST_PG_DSN`만 인식, CI/스크립트 전체를 새 변수로 교체 | 격리는 가장 철저하나 CI+devtest+문서를 동시 수정해야 해 파급 범위가 큼 |
| B(2단계 우선순위+폴백 차단) ✅권장 | `ARTEX_TEST_PG_DSN` > `ARTEX_PG_DSN`, `config.json` 절대 미참조; TestMain 센티넬로 런타임 경로 폴백 차단 | 격리 목표 100% 달성; CI/devtest 변경 0건; 신규 환경 1줄 설정 가능 |
| C(테스트 내장 설정 화이트리스트) | DB명이 `*_test`/`*_ci`인지 검증 | DB 수준 오연결만 방지하며 동일 DB 오용 방어 불가, 명명 규칙 드리프트 취약 |

B안 채택. 실행 항목:
1. `config.TestPostgresDSN()`: env-only; `db.TestDSN()`에서 위임 호출;
2. 36개 `_test.go` 일괄 전환(정규식 `db.DSN()`→`db.TestDSN()`, `db` 패키지 내 단독 `DSN()`→`TestDSN()`, `evidence`의 env 직접 읽기 패턴은 제외);
3. TestMain 어댑터: `ARTEX_TEST_PG_DSN`이 있으면 프로세스 내에서 `ARTEX_PG_DSN`으로 승격(`NewManager` 등 런타임 경로 테스트 호출 34곳을 한 지점에서 일괄 처리); 두 env가 모두 없으면 `ARTEX_TEST_NO_CONFIG_DSN=1` 설정, `PostgresDSN()`은 센티넬 감지 시 `config.json` 폴백 거부;
4. 회귀 테스트 `TestPostgresDSNNoConfigFallback`(env-only + 센티넬 두 경로 모두 검증).

**PJ-004 방안**: `defer`를 순차적 명시적 정리로 교체 — `code := m.Run(); unlock; conn.Close(); os.Exit(code)`; `evidence` 패키지는 원래 `return m.Run()`의 올바른 패턴이므로 참조 기준으로 유지.

**N-CI-1 방안**: `devtest.ps1` 변수명 수정 + 컨테이너/DB명을 bash 버전과 통일(`artex-strike-devtest-pg`/`artex_strike_ci`/`artex-strike:artex_striketest`)하여 양 플랫폼 간 드리프트 제거.

## 2차: 백업·복구 신뢰성 확보(실행 완료, `fd6cde8f`)

**방안 비교(백업 구현 수단)**
| 방안 | 평가 |
|---|---|
| A: `artex-strike-maint`에 `backup`/`restore` 서브커맨드 추가 ✅장기 최적 | Go 설정 파서 재사용 가능; 다만 이번에는 최소 diff 원칙에 따라 shell로 우선 구현하고 `08-technical-debt-governance-plan.md` §6 장기 항목으로 등록 |
| B: 독립 shell 스크립트 ✅이번 채택 | 릴리스 없이 즉시 적용 가능; `pipefail`+sha256+종료 코드 규칙 완비; `--dsn`/`--as-postgres`로 두 인증 방식 모두 지원 |
| C: 순수 문서 명령 | 현행 방식이며 드리프트에 취약함이 입증됨(DB명 하드코딩), 폐기 |

`backup.sh` 핵심 규칙: `set -euo pipefail`; 덤프 검증(비어있지 않음 + `grep -c '^CREATE TABLE'`≥1); 데이터 디렉터리 **전체** 1단계 하위 디렉터리 패키징(`pigz -p2 -1`로 메모리 제한, 과거 OOM 교훈 반영); `config.json`/`jwt.key` 필수 포함; `SHA256SUMS` 생성 후 **즉시 재읽기 자가 검증**; `--keep N` 보존 정책; `ERR` trap으로 불완전 디렉터리 경로 출력. `restore.sh`: 선검증 → 연결 종료 → DROP/CREATE → 복원; `--yes` 명시적 확인 게이트. Windows: `backup-windows.ps1`은 컨테이너 내 `pg_dump` 사용(`pgdata` 핫 카피 시 WAL 반쪽 기록 충돌 방지) + 양 볼륨 패키징 + sha256 자가 검증.

## 3차: CI/CD 품질 게이트(실행 완료, `bb098799`)

**PJ-006 방안 비교**
| 방안 | 평가 |
|---|---|
| A: `workflow_run`으로 `ci` 의존 | tag 이벤트와 PR/main run 간 연결이 취약해 「동일 커밋의 CI 통과」 보장 불가 |
| B: `release` 내 동일 기준 테스트 job 내장 ✅ | tag 커밋에서 직접 게이트 실행되어 의미론이 가장 강력함; ~30줄 YAML 중복은 감수 가능(`ci` 진화와 결합도 낮음) |
| C: `workflow_call` 재사용 | 가장 깔끔하나 `ci`를 reusable workflow로 리팩터링해야 해 변경 범위가 큼, 08에 등록 |

B안 채택: `release`에 선행 `backend-tests` job 신설(`build`/`vet`/`test -p 1` + PG16 service, `ci`와 동일 기준), `binaries`에 `needs: [frontend, backend-tests]` 적용. 부수 개선: `release` Go 버전을 `go-version-file: go.mod`로 통일(N-CI-4); `ci` frontend에 `node scripts/i18n-check.mjs` 연동(N-CI-2); Biome 증분 게이트 — `web/lint-baseline.txt`를 203으로 고정하여 `count > base` 시 실패(로컬 dry-run `203==203` GREEN; 0건 달성 후 기준선 0으로 전체 게이트 승격).

## 4차: 설정 통일 및 문서 보완(실행 완료, `cdc7ec71`)

배포 매뉴얼 24곳의 운영 명령 `artex`→`artex-strike` 수정(§0b 마이그레이션 구간 / 이력 기록 구간 / `egress-guard` 호환 명명 3가지 호환 로직은 유지); `install.sh` + `README` 제거 안내에 `artex-strike-hostd` 유닛/바이너리 정리 및 `daemon-reload` 보강, Docker `down -v` DB 삭제 경고 추가.

## 5차: 프론트엔드 누적 이슈 1차(실행 완료, `610f8e06`)

- N-FE-1: `llm-records` 전체 기록 삭제(파괴적 작업) 실패 toast + 성공 알림 추가; 목록/설정 로딩 실패 알림 보강.
- N-FE-2: `settings` 메인 로딩 실패 시 `loadError` 상태 + 페이지 상단 alert 배너 + 재시도 버튼 추가(실패 시 폼에 표시되는 값이 기본값임을 명확히 인지할 수 있도록 처리); `detectPython` 실패 toast 추가.
- N-ARCH-1: `streamEventCommitsOutput`을 `llmpool.StreamEventCommitsOutput`으로 통합(`llmpool`이 하위 계층이고 `server`가 이미 의존하므로 순환 의존 없음).
- 신규 문구 키 6개 × 5개 언어 반영, `i18n-check` 통과, `tsc` 오류 0건, 단위 테스트 57/0.

## 6차(계획): 공통 기반 모듈 중복 코드 정리

- `truncate` 계열 14곳 → `textutil`(또는 `report`) 단일 `Truncate` 신설;
- TestMain advisory-lock 4벌 → `internal/testutil`(Go 1.24+ `internal/` 제약 활용), `evidence` 패턴 기준;
- 단독 `os.Getenv("ARTEX_PG_DSN")` 테스트 파일 11개 → `db.TestDSN()`(skip 규칙 보강);
- `fmtTime` 15곳 → `lib/time.ts` 단일 구현; `/api/version` 4곳 → `api.ts` 단일 메서드.

각 차수 공통 절차: Git diff 자가 점검(무관한 변경 없음 확인) → 회귀 테스트 보강 → 관련 패키지 테스트 → 빌드 검증 → `STATUS`/05 기록 갱신.
