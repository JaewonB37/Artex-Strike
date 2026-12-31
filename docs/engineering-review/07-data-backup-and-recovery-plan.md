# 07 데이터 백업 및 복구 방안

> 이번 개선(`fd6cde8f`)으로 구현된 실행 가능한 방안이며, 격리 테스트 DB에서 실제 백업→복구 훈련을 완료함(06 보고서 §2 훈련 기록 참조).

## 1. 백업 대상 및 도구 매트릭스

| 배포 형태 | 데이터베이스 | 애플리케이션 데이터 | 설정/키 | 도구 |
|---|---|---|---|---|
| Linux/macOS 바이너리 | PostgreSQL(DB명은 설치 기준, 기본 `artex-strike`) | `/opt/artex_strike/data/`(`traffic`/`tasks`/`sessions`/`uploads`/…) | `/opt/artex_strike/config.json` + `/opt/artex_strike/jwt.key` | `scripts/backup.sh` |
| Linux Docker | compose `pgdata` 볼륨 | compose `./data` 바인드 마운트 | data 볼륨 내부/컨테이너 env | 동일(`--dsn`으로 매핑 포트 지정) |
| Windows Docker | compose `<프로젝트>_pgdata` 볼륨 | compose `<프로젝트>_artex-strike-data` 볼륨 | LLM 등 설정은 DB 저장 | `scripts/backup-windows.ps1`(양 볼륨 전체 포함) |

핵심 사실(증거 확인 완료): `jwt.key`는 `data` 디렉터리가 아닌 **실행 파일 디렉터리**(`server/auth.go:52-59`)에 위치함 — 유실 시 모든 세션 토큰이 무효화됨. LLM `api_key`는 DB에 평문 저장됨(`db/schema.sql:404`) — **백업 파일 자체에 모든 평문 키가 포함**되므로 반드시 민감 정보로 취급하여 보관해야 함.

## 2. 백업(`backup.sh`)

```bash
sudo scripts/backup.sh --as-postgres artex-strike --data-dir /opt/artex_strike/data --config-dir /opt/artex_strike
# 또는 DSN 환경
scripts/backup.sh --dsn 'postgres://artex_strike:PW@127.0.0.1:5432/artex_strike?sslmode=disable' --keep 7
```

보장 규칙(PJ-003 대응 4중 오판 방지 게이트):
1. `set -euo pipefail` — `pg_dump`가 도중 실패해도 `gzip`이 정상 종료되어 성공으로 위장되는 현상 방지;
2. 덤프 비어있지 않음 + `CREATE TABLE` 개수 ≥ 1 — 「빈 DB 덤프 / 연결 실패 0바이트」 차단;
3. 모든 산출물 sha256 → `SHA256SUMS` → 즉시 `sha256sum -c` 재읽기 자가 검증;
4. 어느 단계든 실패 시 → 비정상 종료 코드 + `ERR` trap으로 불완전 디렉터리 경로 출력 — **업그레이드 절차는 반드시 백업 종료 코드 0을 먼저 확인해야 함**.

보존 정책: `--keep N`(디렉터리명 시간순으로 오래된 백업 삭제, 최신본 유지).

## 3. 복구(`restore.sh`)

```bash
systemctl stop artex-strike artex-strike-hostd
scripts/restore.sh --backup /var/backups/artex_strike/backup-<타임스탬프> --as-postgres artex-strike --yes
systemctl start artex-strike artex-strike-hostd
```

순서: ① 전체 디렉터리 `sha256sum -c`(통과하지 못하면 1바이트도 변경하지 않음) → ② 잔류 연결 종료 → DROP/CREATE → `zcat` 복원 → 생성 테이블 수 재확인 → ③ 데이터 디렉터리 tar 순차 압축 해제 → ④ `config.json`/`jwt.key` 복원(권한 600). `--yes`는 기존 DB DROP을 위한 명시적 확인 게이트.

Windows Docker 복구: `artex-strike` 앱 컨테이너 중지 → `docker exec -i <프로젝트>-postgres-1 psql -U artex-strike -d artex_strike < backups\backup-<타임스탬프>\db.sql` → 데이터 볼륨 tar 압축 해제(명령은 배포 매뉴얼 Windows 백업 구간 참조).

## 4. 훈련 요건(제도화)

- 메이저 버전 업그레이드 직후마다: 최신 백업을 **scratch DB**(`--dsn`으로 임시 DB 지정)에 복원하여 `tasks`/`findings` 행 수가 업그레이드 전과 일치하는지 표본 확인.
- 매 분기: 「백업 → 테스트 환경 파기 → 복구 → 스모크 테스트(로그인+태스크 생성)」 전체 절차 1회 수행.
- 훈련 기록은 운영 대장에 등재하며, 본 방안은 개선 작업과 함께 최초 훈련을 완료함(06 보고서 §2 훈련 기록).

## 5. 경계 및 알려진 공백(등록 사항)

- `install.sh` 자체의 SHA256은 릴리스 `SHA256SUMS`에 미포함(P3, TLS를 주 신뢰 앵커로 사용) — 장기적으로 편입 예정.
- LLM 키 평문 저장으로 인해 백업에 평문 키가 자연히 포함됨 — 장기적으로(`08-technical-debt-governance-plan.md` §6) 저장 시 암호화 검토; 현재는 디렉터리 700 권한 + 외부 반출 전 민감 파일 2종 제거로 완화.
- macOS 바이너리 형태는 기존 문서 전체에 백업 안내가 없었음 — `backup.sh`를 동일하게 적용 가능(`--data-dir`/`--config-dir`에 launchd 설치 디렉터리 지정), 매뉴얼에 전용 절 추가 예정(P3).
