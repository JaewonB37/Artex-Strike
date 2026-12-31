# 03 문제 목록 및 우선순위

> 검토 기준: main @ `7bd23d7e`(2026-12-24 기준). 모든 항목은 `file:line` 증거를 포함하며, 「수정 완료」 항목에는 개선 커밋 해시를 기재함.
> 등급 기준: P0=데이터 유실/손상/운영 환경 오조작; P1=시스템 이상/리소스 정리 실패/업그레이드 실패/테스트 신뢰 불가/잘못된 릴리스; P2=유지보수 효율/엔지니어링 품질/사용자 경험; P3=규범/문서/장기 개선.

## 1. 재검토 결론 총괄(PJ-001~011)

| 번호 | 명칭 | 재검토 결론 | 개선 상태 |
|---|---|---|---|
| PJ-001 | 테스트 데이터베이스 격리 미흡 | **성립(P1)** | ✅ 수정 완료(`e1975b40`) |
| PJ-002 | Windows Docker 백업 불완전 | **성립(P1)** | ✅ 수정 완료(`fd6cde8f`) |
| PJ-003 | 백업 실패 시 성공으로 오판 가능 | **성립(P1)** | ✅ 수정 완료(`fd6cde8f`) |
| PJ-004 | TestMain defer 정리 무효화 | **성립(P2)** | ✅ 수정 완료(`e1975b40`) |
| PJ-005 | PostgreSQL 패키지 간 테스트 충돌 | **성립(P2, 원인 규명 완료)** | 관리 항목(`-p 1` 유지, 잠금/격리 확보) |
| PJ-006 | Release 전체 테스트 게이트 부재 | **성립(P1)** | ✅ 수정 완료(`bb098799`) |
| PJ-007 | 프론트엔드 Lint 누적 기술 부채 | **성립(P2)** | ✅ 증분 게이트 구축(`bb098799`); 잔여분 정리 계획은 08 참조 |
| PJ-008 | 과거 명칭 및 설정 잔재 | **성립(매뉴얼 P1 / 나머지 P3)** | ✅ 수정 완료(`cdc7ec71`) |
| PJ-009 | 멀티 플랫폼 릴리스 일관성 | **대체로 양호(P3 소규모 공백 2건)** | ✅ Go 버전 드리프트 수정(`bb098799`); `install.sh` 체크섬은 보류 |
| PJ-010 | 테스트 인프라 중복 구현 | **성립(P2)** | 관리 항목(08 참조, 1차에서 defer 데드코드 3건 제거) |
| PJ-011 | 프론트엔드 자동화 테스트 커버리지 부족 | **성립(P1)** | 관리 항목(08 참조, 현재 순수 함수 테스트 8개 57개 케이스 전부 통과) |

## 2. P0(0건)

데이터 유실/손상/운영 환경 오조작 등급에 해당하는 문제는 발견되지 않음. P0에 가장 근접한 2건(테스트의 운영 DB 무음 연결 PJ-001, Windows 백업 DB 볼륨 누락 PJ-002)은 모두 이번 개선에서 종결됨.

## 3. P1(확정 9건)

### P1-01 테스트가 런타임 운영 DB에 조용히 연결될 수 있음(PJ-001)
- **모듈**: `config` / `db` / 모든 DB 의존 테스트
- **대상**: `config/config.go:204-216`(`PostgresDSN` 폴백 체인); `db/db_test.go:56-63`(`testDSN` 직통); 34곳의 `NewManager(t.TempDir(),"")` 테스트
- **현황**: `testDSN(t) → DSN() → config.PostgresDSN()` 경로에서 환경 변수가 미설정이면 `config.json`으로 폴백(운영 기동과 동일한 설정 파일 사용, `config/config.go:130-142` 경로 탐색에 실행 파일 인접 경로 포함)
- **문제**: 테스트 프로세스에 격리 게이트가 전혀 없어 스키마 마이그레이션+seed+패키지 간 DELETE 정리가 운영 DB에 직접 실행됨
- **근본 원인**: DSN 해석이 운영 단일 경로뿐이며 테스트 전용 진입점이 없음
- **영향**: 개발/운영 동일 호스트 환경에서 테스트 실행 즉시 운영 데이터 오조작 발생
- **수정**(`e1975b40`): `config.TestPostgresDSN`/`db.TestDSN` 신설(`ARTEX_TEST_PG_DSN`/`ARTEX_PG_DSN`만 허용, `config.json` 절대 미참조); 36개 테스트 파일 전환; TestMain 센티넬 `ARTEX_TEST_NO_CONFIG_DSN=1`로 `NewManager` 런타임 경로에서도 폴백 차단
- **리스크/호환성**: CI와 `devtest.sh`는 이미 `ARTEX_PG_DSN`을 설정하므로 영향 없음; 신규 환경은 `ARTEX_TEST_PG_DSN` 1줄 설정 필요
- **검증**: `TestPostgresDSNNoConfigFallback` 회귀 테스트(PASS); 신규 DB 5개 패키지 `-p 1` 전체 통과
- **롤백**: `revert e1975b40`

### P1-02 Windows Docker 백업에서 데이터베이스 볼륨 누락(PJ-002)
- **대상**: `docker-compose.windows.yml:14-15`, `docs/deployment-manual.md`(구:164), `README.md`(구:1117)
- **문제**: 백업 명령이 `artex-strike-data` 앱 볼륨만 백업하고 `pgdata`(전체 태스크/취약점 발견/설정의 실제 저장소) 백업 경로가 전혀 없음. Linux 매뉴얼 목록에도 `config.json`/`jwt.key` 누락(`jwt.key` 유실 = 전체 세션 토큰 무효화, `server/auth.go:52-59`)
- **수정**(`fd6cde8f`): `scripts/backup-windows.ps1`(볼륨 핫 카피 대신 컨테이너 내 `pg_dump`로 DB 덤프 + 양 볼륨 패키징 + `SHA256SUMS` 자가 검증); 매뉴얼/README 동기화
- **검증**: 스크립트 Parser 구문 검사 통과; Linux 측 `backup.sh`는 격리 테스트 DB에서 실전 훈련 통과(06/07 참조)
- **롤백**: `revert fd6cde8f`(기존 명령은 git 이력에 보존)

### P1-03 백업 실패 시 성공 오판 가능 + DB명 구버전 하드코딩(PJ-003)
- **대상**: `docs/deployment-manual.md`(구:205-227)
- **문제**: `pg_dump artex | gzip`에 `pipefail`이 없어 도중 실패해도 오류를 내지 않음; DB명이 `artex`로 하드코딩되어 신규 설치 DB(`artex-strike`)에서 그대로 실행 시 실패; 검증도 `tar -tzf|wc -l`뿐이며 저장소 전체에 복구 훈련 자료 부재
- **수정**(`fd6cde8f`): `backup.sh`에 `set -euo pipefail` + 덤프 비어있지 않음/생성 테이블 수≥1 검증 + `SHA256SUMS` 재읽기 자가 검증 + 비정상 종료 코드 적용; `restore.sh` 선검증(실패 시 1바이트도 변경 안 함); 배포 매뉴얼에 §1b 복구 및 훈련 요건 신설
- **검증**: 격리 환경 실전 backup→restore 훈련 완료(06 보고서 §2 훈련 기록)

### P1-04 Release가 테스트를 완전히 우회 가능(PJ-006)
- **대상**: `.github/workflows/release.yml`(구 전문), `ci.yml:4-7`
- **문제**: `release`와 `ci` 간 결합이 전혀 없음(`needs`/`workflow_run` 없음); `ci`는 tag에 트리거되지 않아 로컬 커밋에 tag만 붙이면 테스트 없이 바로 릴리스 가능하며, 릴리스 산출물도 `go test`/`vet` 없이 독립 재빌드됨
- **수정**(`bb098799`): `release`에 선행 `backend-tests` job 신설(`build`/`vet`/`go test -p 1`, 동일 기준 PG service); `binaries`의 `needs`를 `[frontend, backend-tests]`로 지정; YAML `safe_load` 검증 통과
- **롤백**: `bb098799` 중 `release.yml` 부분 revert

### P1-05 `devtest.ps1` 환경 변수명 무효화(N-CI-1)
- **대상**: `scripts/devtest.ps1:3,23-25,32,69`
- **문제**: `$env:ARTEX_PG_DSN`을 설정하지만 Go 측은 `ARTEX_PG_DSN`만 인식(ARTEX→Artex Strike 개명 잔재) — Windows 로컬 전체 테스트가 계속 조용히 거짓 통과되거나 `config.json`에 오연결됨
- **수정**(`e1975b40`): `ARTEX_TEST_PG_DSN`으로 변경, 컨테이너/DB명을 bash 버전과 일치시킴(`artex-strike-devtest-pg`/`artex_strike_ci`); Parser 구문 검사 통과

### P1-06 배포 매뉴얼 운영 명령에 구버전 명칭 잔존(PJ-008)
- **대상**: `docs/deployment-manual.md` 24곳(`systemctl`/`journalctl`/`psql`/`chown`/`ALTER ROLE`/`rolname`/사용자명 ARTEX/로그인 예시)
- **문제**: 하나의 문서에 신구 명칭이 혼재하여 구 명칭대로 실행 시 실패(`psql -d artex` 연결 불가)
- **수정**(`cdc7ec71`): 24곳 전체 수정; §0b 업그레이드 마이그레이션 경로, v0.3.78 이력 기록 구간, `egress-guard` 호환 명명(명시된 호환 로직)은 보존

### P1-07 프론트엔드 파괴적 작업 실패 시 무음 처리(N-FE-1)
- **대상**: `web/src/app/(main)/function/llm-records/page.tsx:230,256`(구 줄번호)
- **문제**: 「해당 태스크의 전체 LLM 기록 삭제」 실패가 `.catch(()=>{})`에 삼켜져 사용자는 삭제된 것으로 오인하지만 실제로는 삭제되지 않음
- **수정**(`610f8e06`): 삭제 실패/성공 toast 추가; 목록 및 기록 설정 로딩 실패 시 알림 보강

### P1-08 설정 페이지 메인 로딩 실패 시 무음 처리(N-FE-2)
- **대상**: `web/src/app/(main)/system/settings/page.tsx:398`(구 줄번호)
- **문제**: `api.settings().catch(()=>undefined)`로 인해 폼에 기본값이 조용히 표시되며, 사용자가 이를 현재 설정으로 착각해 저장하면 기존 설정을 덮어쓸 위험 존재
- **수정**(`610f8e06`): `loadError` 상태 + 페이지 상단 오류 배너 + 재시도 버튼 추가; `detectPython` 실패 시 toast 보강

### P1-09 스트림 커밋 판정 로직 이중 수동 복제(N-ARCH-1)
- **대상**: `llmpool/pool.go`(구:158-172)와 `server/task_llm.go`(구:589-600)가 줄 단위로 동일
- **문제**: 풀(pool) 레벨과 태스크 체인 레벨의 failover가 각각 판정 로직을 보유해 한쪽만 수정 시 재전송 의미론 드리프트 발생(중복 출력/세션 오염 위험)
- **수정**(`610f8e06`): `llmpool.StreamEventCommitsOutput` 단일 구현으로 통합하고 `server` 측 복사본 삭제 후 참조로 전환

## 4. P2(확정 11건)

| 번호 | 명칭 | 증거 | 상태 |
|---|---|---|---|
| P2-01 | TestMain `defer`+`os.Exit`(PJ-004) | `db`/`server`/`agent` 3개 패키지 | ✅ 수정 완료(`e1975b40`) |
| P2-02 | i18n CI 게이트 유명무실(N-CI-2) | 3개 workflow 모두 `i18n-check.mjs` 미호출 | ✅ 수정 완료(`bb098799`) |
| P2-03 | 테스트 인프라 중복(PJ-010) | advisory-lock TestMain 4벌, DSN 해석 2가지 방식, PG 대기 3벌, `db` 패키지 정리 헬퍼 5개 | 관리 항목(08 §3) |
| P2-04 | Biome 누적 203 err / 364 warn | 규칙 분포는 06 보고서 참조 | 증분 게이트 구축 완료; 잔여분 정리는 08 §2 참조 |
| P2-05 | `server`/`db` 이중 god package | `server` 79,636줄/144개 파일; `db` 32,392줄/86개 파일 | 기술 부채(08 §4) |
| P2-06 | `server`→`agent` 21+곳 전역 가변 콜백 주입 | `assembly.go` 16곳 + `server.go` 5곳 Override; 테스트 시 수동 save/restore 필요 | 기술 부채(08 §5) |
| P2-07 | 초대형 파일 | `server.go` 5,687줄; `tasks/page.tsx` 4,344줄 83개 useState; `api.ts` 2,152줄 407개 메서드; mock 계층 9,190줄 | 기술 부채(08 §7) |
| P2-08 | LLM `api_key` 평문 DB 저장 | `db/schema.sql:404`; `pg_dump` 시 평문 키 그대로 노출 | 기술 부채 + 백업 경고(매뉴얼에 ⚠️ 추가) |
| P2-09 | retention 기본 전체 비활성 + 디스크 임계치 경고 부재 | `server/traffic_retention.go:17-35` | 기술 부채(08 §6) |
| P2-10 | 버전 관리 마이그레이션 도구 부재 | `schema.sql` 말미 추가 후 전체 재실행(멱등성 ~100%, 361곳 IF NOT EXISTS); `DROP+ADD CONSTRAINT` 매 재실행 시 배타적 잠금 | 기술 부채(08 §6) |
| P2-11 | 프론트엔드 `overview-tab` 다수의 하드코딩 중국어 i18n 미적용 | `overview-tab.tsx:1264-1268`, `1386-1423` 등 20+곳 | 기술 부채(08 §7) |

## 5. P3(8건)

| 번호 | 명칭 | 증거 | 상태 |
|---|---|---|---|
| P3-01 | release Go 버전 하드코딩 드리프트 | `release.yml:46` `"1.26"` vs `go.mod` `1.26.11` | ✅ 수정 완료(`bb098799`) |
| P3-02 | `SHA256SUMS`에 `install.sh` 자체 미포함 | `release.yml:133-135` | 등록 완료(TLS를 주 신뢰 앵커로 사용) |
| P3-03 | `truncate` 계열 14곳 중복 구현 | `agent/toollog.go:197` 등 증거 목록 참조 | 기술 부채 |
| P3-04 | `artex-strike-maint`의 `loadDSN`과 `config.PostgresDSN` 수동 동기화 | `cmd/artex-strike-maint/main.go:180` | 기술 부채 |
| P3-05 | `fmtTime` 15곳 중복 및 동작 불일치 | `findings/detail/page.tsx:158` 등 | 기술 부채 |
| P3-06 | `/api/version` 4곳 중복 요청 + `api.ts` 우회 직접 `fetch` | `update-card.tsx:87` 등 | 기술 부채 |
| P3-07 | compose 4444-4450 전체 인터페이스 바인딩(windows/macos) + `artex-strike` 서비스 healthcheck 부재 | `docker-compose.windows.yml:32` | 등록 완료 |
| P3-08 | 로그 로테이션 부재 / launchd 단일 파일 고정 / `hostd` 유닛 `StartLimit` 부재 | `install.sh:1537-1538`, `:1616-1673` | 기술 부채(08 §6) |

## 6. 통계

- P0: 0건; P1: 9건(전체 수정 완료); P2: 11건(3건 수정/게이트 구축 완료, 8건 기술 부채 계획 편입); P3: 8건(1건 수정 완료)
- PJ 목록 11건 전체 재검토 결론 도출: 11건 성립(PJ-009는 대체로 양호하여 P3 소규모 공백 2건으로 하향 조정)
- 신규 발견 문제(PJ 목록 외): N-CI-1~6, N-DB-1~3, N-FE-1~6, N-ARCH-1~2 — 이 중 P1 4건 수정 완료
