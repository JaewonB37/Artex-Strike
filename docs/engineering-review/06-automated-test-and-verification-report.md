# 06 자동화 테스트 및 검증 보고서

> 검증 기준: main @ `dd141313`(2차 패치 후). 모든 검증은 로컬 격리 환경(독립 PG 컨테이너 `artex-strike-audit-pg-ci`@127.0.0.1:15434/artex_strike_ci; 로컬 Docker Desktop 엔진)에서 실행했으며, 운영 데이터나 외부 대상에 연결한 항목은 없음.
> 실행 일자: 2026-12-24 ~ 12-25.

## 1. 결과 총괄표

| # | 점검 항목 | 명령/방식 | 결과 | 비고 |
|---|---|---|---|---|
| 1 | Go 컴파일 | `go build ./...` | ✅ PASS | |
| 2 | Go Vet | `go vet ./...` | ✅ PASS(0건 발견) | |
| 3 | Go 전체 단위+통합 테스트 | `ARTEX_TEST_PG_DSN=... go test -p 1 ./... -count=1`(신규 DB) | ✅ PASS | 유일한 예외: `evidence` 패키지의 부하성 flake 1건은 단독 실행 시 통과(이번 변경과 무관, `evidence`의 마지막 실질 변경은 #78); 개선 전 기준선과 동일한 flake |
| 4 | 1차 영향 패키지 회귀 | `db`/`server`/`agent`/`config`/`evidence` 5개 패키지 `-p 1` | ✅ 전체 통과 | 신규 `ARTEX_TEST_PG_DSN` 변수로 엔드투엔드 검증 |
| 5 | 신규 회귀 테스트 | `go test ./config/ -run TestPostgresDSN` | ✅ PASS | env-only + 센티넬 2개 경로 |
| 6 | PJ-001 센티넬 부정 검증 | env 없이 `go test ./server/` 실행 | ✅ 설계대로 FAIL | 오류 메시지가 `ARTEX_TEST_PG_DSN`을 지목 — **테스트가 더 이상 `config.json`으로 조용히 폴백하지 않음을 입증**(즉, PJ-001 원래 결함을 역방향으로 고정 차단) |
| 7 | 프론트엔드 단위 테스트 | `npm test`(`node:test`) | ✅ 57 pass / 0 fail | |
| 8 | 프론트엔드 타입 검사 | `npx tsc --noEmit` | ✅ 오류 0건 | |
| 9 | 프론트엔드 Lint 게이트 | `npx biome lint .` vs `web/lint-baseline.txt` | ✅ 200 ≤ 203 GREEN | 이번 개선으로 기존 오류 3건도 함께 해소 |
| 10 | 프론트엔드 정적 내보내기 빌드 | `NEXT_EXPORT=1 npx next build` | ✅ exit 0(prerendered static) | npm script의 `NEXT_EXPORT=1` 접두사는 Windows cmd에서 실행 불가해 bash에서 환경 변수를 직접 설정해 동등 실행 — Windows 로컬에서 `npm run build:static` 실행 시 알려진 환경 제약이며 CI(ubuntu)는 영향 없음 |
| 11 | i18n 5개 언어 게이트 | `node scripts/i18n-check.mjs` | ✅ ok | 키 정합 + 바이트 수준 일치 |
| 12 | compose 단언 | `config --format json` + 단언(로컬에 `jq` 부재해 Python으로 동등 구현) | ✅ 4/4 | main/windows/macos 루프백 바인딩 + `ARTEX_BIND_IP=0.0.0.0` 개방 동작 |
| 13 | Shell 구문 검사 | `bash -n`(`install.sh`/`apply-systemd-limits`/`backup`/`restore`/`check_install`/`check_start`) | ✅ 6/6 | |
| 14 | PowerShell 구문 검사 | `Parser::ParseFile`(`devtest.ps1`/`backup-windows.ps1`) | ✅ 2/2 | |
| 15 | workflow YAML | `yaml.safe_load`(`ci.yml`/`release.yml`) | ✅ 2/2 | |
| 16 | **백업→복구 실전 훈련** | §2 참조 | ✅ 종결 | 도중 드러난 결함 수정 및 재검증 포함 |
| 17 | 릴리스 워크플로 정적 점검 | YAML 검증 + `needs` 체인 수동 검토 | ✅ | 실제 tag 릴리스는 미실행(§4 미검증 항목 참조) |

## 2. 백업/복구 훈련 기록(PJ-002/003 종결 증거)

환경: 격리 테스트 DB `artex_strike_ci`(비즈니스 테이블 84개, schema+seed 완비).

1. **1차 훈련에서 실제 결함 2건 노출**(훈련의 핵심 가치 입증):
   - Docker 환경 호스트에 `pg_dump`/`psql` 클라이언트가 없음 → `backup`이 exit code 127로 명시적 실패(**오판 방지 게이트는 설계대로 동작**했으나 Docker 사용자는 기능 사용 불가);
   - `restore`의 `DROP`이 대상 DB에 연결된 상태로 실행됨(PostgreSQL은 현재 연결된 DB의 `DROP`을 금지).
2. **수정**(`dd141313`): `backup.sh`/`restore.sh`에 `--docker-exec <컨테이너>` 추가(컨테이너 내부 `pg_dump`/`psql` 실행, 산출물은 호스트에 저장); `restore`의 `DROP`/`CREATE`는 `postgres` 유지보수 DB 연결로 변경; 복원 `psql`에 `-v ON_ERROR_STOP=1` 추가.
3. **재검증(실전 종결)**:
   - `backup.sh --docker-exec artex-strike-audit-pg-ci --db artex_strike_ci --db-user artex-strike` → 84개 테이블 덤프 → `SHA256SUMS` 재읽기 자가 검증 통과 → **exit 0**
   - `restore.sh --backup <동일 디렉터리> --docker-exec ... --yes` → sha256 검증 → DROP/재생성 → 복원(`ON_ERROR_STOP` 활성) → **exit 0**
   - 최종 상태 대조: 복원 후 `public` 테이블 수 = **84 = 백업 시점 84** ✓
   - 부정 경로 재검증: 불완전 백업(`SHA256SUMS` 없음) → `restore`가 복원 거부 exit 1 ✓(1차 훈련에서 이미 확인)

## 3. 수정 전후 비교

| 영역 | 개선 전 | 개선 후 |
|---|---|---|
| 테스트→운영 DB 격리 | 게이트 없음, `config.json` 무음 폴백 | env-only + 센티넬, 부정 검증 재현 가능 |
| Windows 로컬 테스트 | `devtest.ps1` 변수명 무효화 = 무음 거짓 통과 | `ARTEX_TEST_PG_DSN` 전체 경로 정상 동작 |
| TestMain 정리 | 4개 패키지 `defer` 데드코드 | 명시적 `unlock`/`Close` |
| 릴리스 게이트 | tag 직접 배포 시 테스트 0건 | `backend-tests` 필수 게이트(`needs` 체인) |
| 백업 범위 | Windows DB 볼륨 누락; DB명 `artex` 하드코딩; 검증 부재 | 양 볼륨 + 파라미터화 + sha256 + 훈련 종결 |
| 백업 실패 처리 | 파이프라인 오류 삼킴 가능 | `pipefail` + 덤프 검증 + 종료 코드 전달 + `ON_ERROR_STOP` |
| 매뉴얼 실행 가능성 | 구버전 명칭 명령 24곳 그대로 실행 시 실패 | 전체 수정(이력 구간 보존) |
| i18n 게이트 | 문서에만 명시, CI 미연동 | CI 실제 실행 |
| 프론트엔드 lint | 203 err 게이트 없음 | 증분 기준선 203(현재 200) |
| 파괴적 작업 피드백 | 삭제/로딩 실패 무음 처리 | toast + 오류 상태 배너 |

## 4. 미검증 항목(사실대로 등록)

1. **실제 tag 릴리스**: `release.yml` 신규 게이트는 YAML 검증 + `needs` 체인 검토를 완료했으나 실제 tag 푸시는 수행하지 않음(정식 배포가 트리거됨) — 최초 릴리스 시 `backend-tests` job 동작으로 확인.
2. **Windows/macOS 네이티브 엔드투엔드**: Windows 로컬에서 `devtest.ps1` 구문 및 변수 경로, `backup-windows.ps1` 구문 검증 완료; 실제 Windows Docker 배포 환경에서의 전체 백업 실행은 미수행(compose 스택 상주 필요).
3. **CI workflow 실제 실행**: 로컬에서 GitHub Actions 트리거 불가; YAML은 `safe_load` 검증 완료, 각 단계는 로컬 동등 명령과 1:1 대조 완료.
4. **백업 스크립트 `sudo -n -u postgres` 경로**: 로컬 머신에 `postgres` 시스템 사용자가 없어 해당 분기는 미실측(로직은 `--docker-exec` 분기와 동형이며 후자는 실측 완료).
5. `scripts/check_install_sh.sh`/`check_start_sh.sh`: `bash -n` 통과; 내장 단언은 CI 미연동(N-CI-5, 08에 등록).

## 5. 결론

개선 변경 사항은 모두 검증을 통과했으며 회귀 없음. 훈련 중 드러난 신규 결함 2건도 즉시 수정 및 재검증 완료. 현재 안정적인 배포 가능 요건을 충족함(최종 보고 §9 참조).
