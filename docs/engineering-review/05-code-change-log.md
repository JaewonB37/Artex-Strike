# 05 코드 수정 기록

> 전체 변경 사항은 5개의 독립 커밋으로 반영됨(로컬 main, 미푸시 — 푸시는 사용자 확인 필요). 각 커밋은 독립 롤백 가능(`git revert <hash>`).

| # | Commit | 차수 | 파일 수 | 주제 |
|---|---|---|---|---|
| 1 | `e1975b40` | 1차 | 42 | PJ-001 테스트 격리 + PJ-004 TestMain 정리 + N-CI-1 `devtest.ps1` |
| 2 | `fd6cde8f` | 2차 | 5 | PJ-002/003 백업·복구 체계(`backup.sh`/`restore.sh`/`backup-windows.ps1` + 매뉴얼 §1/§1b) |
| 3 | `bb098799` | 3차 | 3 | PJ-006 릴리스 테스트 게이트 + i18n CI 게이트 + Biome 증분 기준선 + Go 툴체인 정렬 |
| 4 | `cdc7ec71` | 4차 | 3 | PJ-008 매뉴얼 24곳 잔재 정리 + 제거 절차 마무리 |
| 5 | `610f8e06` | 5차 | 14 | N-FE-1/2 프론트엔드 무음 실패 + N-ARCH-1 판정 통합 + 6개 키×5개 언어 |

## 파일별 상세 내역(커밋 순)

### `e1975b40`(1차)
- `config/config.go`: +`TestPostgresDSN()`(env-only); `PostgresDSN()`에 `ARTEX_TEST_NO_CONFIG_DSN` 센티넬 추가로 `config.json` 폴백 차단
- `db/db.go`: +`TestDSN()` 위임 함수 추가
- `db/server/agent/testmain_test.go`: env 어댑터(`TEST_PG_DSN` 승격/센티넬) + 명시적 `unlock`/`Close` 후 `os.Exit(code)` 호출(기존 `defer` 전부 데드코드였음)
- `evidence/testmain_test.go`: `TEST_PG_DSN` 승격 보강(기존 env 직접 읽기 유지)
- 36개 `*_test.go`: `db.DSN()`→`db.TestDSN()`; `db` 패키지 내 단독 `DSN()`→`TestDSN()`
- `config/config_test.go`: +`TestPostgresDSNNoConfigFallback`
- `scripts/devtest.ps1`: `ARTEX_PG_DSN`→`ARTEX_TEST_PG_DSN`; `artex_ci`→`artex_strike_ci`; `artex-devtest-pg`→`artex-strike-devtest-pg`
- `docs/engineering-review/STATUS.md`: 진행 앵커(차수별 지속 갱신)

### `fd6cde8f`(2차)
- `scripts/backup.sh`(신규): `--dsn`/`--as-postgres` 이중 인증, `pipefail`, 덤프 생성 테이블 수 검증, 전체 하위 디렉터리 패키징(`pigz -p2 -1`), `config`/`jwt.key`, `SHA256SUMS` 재읽기 자가 검증, `--keep`
- `scripts/restore.sh`(신규): 선검증, `--yes` 게이트, 연결 종료+DROP/CREATE, 데이터/설정 복원
- `scripts/backup-windows.ps1`(신규): 컨테이너 내 `pg_dump` + `pgdata`/`artex-strike-data` 양 볼륨 + sha256
- `docs/deployment-manual.md`: §1 전면 개편(표 형식 산출물 목록+경고) + §1b 복구 훈련; Windows 백업 구간 양 볼륨화
- `README.md`: Windows 백업 행 동기화

### `bb098799`(3차)
- `.github/workflows/release.yml`: +`backend-tests` job(PG16 service+`build`/`vet`/`test -p 1`); `binaries` `needs` 강화; `go-version`→`go-version-file`
- `.github/workflows/ci.yml`: +i18n 게이트 단계; +Biome 증분 게이트 단계; 구버전 「lint 게이트 미포함」 주석 삭제
- `web/lint-baseline.txt`(신규): `203`

### `cdc7ec71`(4차)
- `docs/deployment-manual.md`: 24곳 운영 명령/설명 `artex`→`artex-strike`; 고정 사용자명 `ARTEX`→`ARTEX`+호환 주석
- `install.sh`: 제거 주석에 `artex-strike-hostd` 유닛 정리+`daemon-reload`+`down -v` 경고 보강
- `README.md`: 제거 명령 보완

### `610f8e06`(5차)
- `web/src/app/(main)/function/llm-records/page.tsx`: 삭제/로딩 3곳 무음 처리 → toast(`+sonner` import)
- `web/src/app/(main)/system/settings/page.tsx`: +`loadError` 상태+페이지 상단 alert+재시도; `detectPython` 실패 toast
- `llmpool/pool.go`: `streamEventCommitsOutput`→exported `StreamEventCommitsOutput`(양측 주석 의미 통합)
- `server/task_llm.go`: 로컬 복사본 삭제; 2곳 호출을 `llmpool.StreamEventCommitsOutput`으로 변경; `+llmpool` import
- `i18n/locales/*.json` + `web/src/lib/i18n/dictionaries/*.json`: +6개 키×5개 언어(sync 후 바이트 단위 일치)

## Diff 자가 점검 결론

매 차수 커밋 전 `git status --short` + `git diff --cached --stat`로 확인: 무관한 파일 혼입 없음; `git status` 작업 트리 깨끗함(미추적 산출물 문서 디렉터리 `docs/engineering-review/`만 `STATUS`와 함께 커밋).
