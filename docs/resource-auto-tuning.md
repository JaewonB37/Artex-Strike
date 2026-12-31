# 리소스 자동 적응 (용량 탐지 / 플랜 / 작업 및 스캔 게이트)

> 내부 버전 v0.9.73에서 백포트됨. 공개 버전에서는 기본값이 **비활성화**입니다. 켜지 않으면 worker는
> 기존 설정 또는 기본값 3을 유지하며, 작업 제한·스캔 스케일링·Go 런타임 수정이 모두 일어나지 않습니다.
> 업그레이드해도 기존 배포 환경의 동작은 전혀 바뀌지 않습니다.

## 1. 해결하려는 문제

동일한 바이너리가 2C4G VPS, 32C64G 베어메탈, 그리고 `mem_limit`/`cpus`가 제각각인 컨테이너에서 실행됩니다.
고정 `workers=3`과 고정 스캔 동시성은 양극단 환경 모두에 부적합합니다. 소형 머신은 스캔/크래킹 작업에
CPU와 메모리를 모두 점유당하고, 대형 머신은 장시간 자원을 충분히 활용하지 못합니다. 리소스 자동 적응은
다음 세 가지 일을 수행합니다.

1. 기동 시 CPU, 메모리, 로드, cgroup 제한, 데이터 디렉터리 디스크를 **읽기 전용**으로 탐지합니다.
2. 전체 머신 규모에 따라 등급별 보수적 플랜(worker 수, 백그라운드 작업 동시성, 스캔 속도, Go 힙 상한,
   크래커 저부하 파라미터)을 산출합니다.
3. 사용자가 명시적으로 활성화하면 해당 플랜을 런타임에 적용하며, 매시간 재계산하여 스케일 업/제한 변경을 추적합니다.

## 2. 기본 정책 (제로 체인지)

| 설정 | 기본값 | 설명 |
| --- | --- | --- |
| `resource_auto_tune` | `false` | 꺼져 있으면 탐지 및 표시만 수행하고 런타임 동작은 변경하지 않음 |
| `resource_mode` | `auto` | 활성화 시 용량 기반 자동 산출; `manual` 선택 시 아래 수동 재정의만 사용 |
| `resource_threshold_high` | `85` | 예약 임계값, 현재는 저장만 수행 (능동 스로틀링 없음) |
| `resource_threshold_critical` | `95` | 예약 임계값, 현재는 저장만 수행 (능동 작업 일시중지 없음) |
| `resource_auto_pause_scans` | `true` | 위와 동일, 저장만 수행 |
| `resource_manual` | `{}` | 전체 객체 교체; 생략된 필드는 자동 플랜을 따름 |

핵심 원칙: **명시적으로 설정되지 않은 경우에만 자동 값을 사용합니다.**

- DB에 `workers` 설정이 이미 존재하는 경우(기존 DB 또는 사용자가 수동 지정) → 항상 해당 값을 우선하며 플랜이 덮어쓰지 않습니다.
- `workers`가 한 번도 설정된 적 없고 사용자가 자동 튜닝을 켠 경우 → 그때만 플랜 산출 값을 사용합니다.
- `workers`의 명시적 설정 값이 손상된 경우(숫자 아님 / `<=0`) → 플랜을 따르지 않고 기본값 3으로 폴백합니다.
- 설정 페이지에서 수동으로 `workers`를 재정의해 저장하면 `workers` 설정에도 함께 기록됩니다(사용자의 명시적 동작이며 조용한 덮어쓰기가 아님).

리소스 설정 페이지에서 「플랜」은 권장 값을, 「적용 중」은 실제 적용 값을 표시합니다. 둘이 다르다면 명시적 설정이 우선 적용된 것입니다.

## 3. 탐지 및 폴백

- Linux: `/proc/meminfo`, `/proc/self/cgroup`, `/proc/loadavg`, cgroup v1/v2의
  `memory.max|memory.limit_in_bytes`와 `cpu.max|cpu.cfs_quota_us`를 읽고, 데이터 디렉터리에 대해
  `statfs`를 호출합니다(디렉터리가 아직 없으면 접근 가능한 상위 조상 디렉터리를 탐색).
- 컨테이너: `memory.max`/`memory.limit_in_bytes`와 `cpu.max`가 호스트 값보다 작으면 제한 값을 채택하고
  `mem_from_cgroup` / `cpu_from_cgroup`을 표시합니다. 컨테이너 내부에서 제한을 읽지 못하면 호스트 값으로
  추정하고 설정 페이지에 「과대 추정될 수 있으므로 `mem_limit`/`cpus` 설정을 권장」 경고를 표시합니다.
- 비-Linux: CPU 코어 수만 탐지합니다. 메모리/디스크/로드는 알 수 없음(unknown)으로 표시하며, 플랜은 8G 기준으로 보수적 추정 후 경고를 출력합니다.
- 어떤 단일 항목 탐지가 실패하더라도 `warnings`에만 추가하고 **기동을 차단하지 않으며**, 시스템 설정을 수정하지 않습니다.
- 환경변수 `ARTEX_RESOURCE_PROC` / `ARTEX_RESOURCE_SYSFS`로 탐지 루트 경로를 재정의할 수 있습니다
  (테스트 또는 비표준 마운트용). `ARTEX_RESOURCE_CONTAINER=1`은 컨테이너 환경으로 강제 처리합니다.

## 4. 플랜 등급

| CPU (쿼터 포함) | worker | 백그라운드 작업 전역 상한 |
| --- | --- | --- |
| <=2 | 2 | 2 (worker당 1개) |
| <=4 | 3 | 6 |
| <=8 | 4 | 8 |
| <=16 | 6 | 12 |
| >16 | 8 | 12 |

- 메모리가 `<=4G`이면 worker 상한을 2로 제한합니다. 메모리를 탐지하지 못하면 8G로 추정합니다.
- 단일 작업(task)의 백그라운드 작업 상한 = `max_jobs/2` (1–6).
- 스캔 속도 배율 = `사용 가능 CPU / 8`, 범위는 `0.3–1`로 클램핑. `scan_with_nuclei`는 배율이 `<1`일 때
  자동으로 `-rate-limit`을 부여하며(기준 150 req/s, 최소 10), 수동 명령에도 프롬프트로 동일한 파라미터를 안내합니다.
- `GOMEMLIMIT` = 사용 가능 메모리의 55% (512MB–28GB); `GOMAXPROCS` = CPU 코어 수 올림.
- 크래커: `>=8`코어 및 `>=16G`일 때 `-w 2 / 3600s`, 그 외에는 `-w 1 / 1800s`. 공개 버전에는 내부 버전의
  opsec 명령 재작성 계층이 없으므로, 해당 파라미터는 플랜과 프롬프트에만 기록하고 수동 명령에 강제 적용하지는 않습니다.

## 5. 런타임 게이트

- **백그라운드 작업**: `job_start`가 먼저 슬롯을 획득하며, 전역/단일 작업 상한을 초과하면 대기열에 진입합니다
  (최대 10분, 타임아웃 시 조치 가능한 오류 반환). 슬롯은 작업 프로세스 종료 후 반환되며, 플랜이 비활성화되어 있으면 no-op입니다.
- **nice/timeout**: 플랜이 활성화되어 있고 Linux에 `nice`가 있으면 작업을 `nice -n 10`으로 실행합니다.
  `--foreground --kill-after`를 지원하는 GNU `timeout`이 있으면 내부 스크립트에 작업 월클록(wall-clock) 상한
  (플랜 활성화 시 6시간)을 감쌉니다. 타임아웃 시에도 종료 코드(rc)를 기록하므로 작업 상태가 「종료 코드 없음」으로 남지 않습니다.
- **스캔 속도 제한**: `scan_with_nuclei`가 자동으로 `-rate-limit`을 추가하며, Bash 도구 설명에
  「리소스 자동 적응」 권장 문구(nuclei/ffuf/hashcat/john 파라미터)를 덧붙입니다. 플랜이 꺼져 있으면 설명은 변하지 않습니다.
- **Go 런타임**: 플랜이 활성화될 때만 `debug.SetMemoryLimit`과 `runtime.GOMAXPROCS`를 설정합니다.
  비활성화하면 프로세스 기동 시점의 원래 값(Go 1.25+는 기본으로 cgroup 쿼터 반영)과 무제한 힙으로 복원합니다.

## 6. API 및 설정 페이지

- `GET /api/resource`: 경량 용량 재탐지 후 `capacity`/`plan`/`settings`/`effective`를 반환합니다.
- `PUT /api/resource`: 부분 업데이트. `auto_tune`, `mode`, 두 임계값, `auto_pause_scans`, `manual`을
  지원합니다. 수동 재정의 항목은 범위를 개별 검증하여 범위를 벗어나면 400을 반환합니다. `manual: {}`는 모든 재정의를 초기화합니다.
- `POST /api/resource/retune`: 재탐지 및 플랜 재계산(설정 페이지의 「다시 탐지」 버튼).
- 설정 페이지 「실행 및 동시성 → 리소스 자동 적응」 카드: 용량/근거/경고, 플랜 항목, 적용 값,
  자동/수동 전환, 임계값, 4개 수동 재정의, 저장 및 적용, 다시 탐지, 권장 작업 동시성 원클릭 적용.
- 「권장 작업 동시성 원클릭 적용」은 `task_concurrency_enabled`를 명시적으로 켜고 권장 값을 기록하며,
  다른 설정은 조용히 변경하지 않습니다.

## 7. systemd / Docker

- `install.sh`(바이너리 배포)는 물리 메모리의 65%/80%, CPU 80% 기준으로
  `MemoryHigh/MemoryMax/CPUQuota/TasksMax`를 기록하며, 환경변수로 재정의하거나 끌 수 있습니다.

  ```bash
  sudo ARTEX_MEM_HIGH=16G ARTEX_MEM_MAX=24G ARTEX_CPU_QUOTA=600% ./install.sh --mode=binary
  sudo ARTEX_RESOURCE_LIMITS=0 ./install.sh --mode=binary   # 리소스 제한 지시어를 추가하지 않음
  ```

  입력 값은 정규화됩니다: `16g`/`16GB` → `16G`, `6` → `600%`, `0/off` → `TasksMax` 미기록.
  잘못된 형식은 즉시 오류를 반환하여 systemd가 조용히 무시하는 잘못된 값이 unit에 들어가지 않도록 합니다.
- 기존 배포에 drop-in 추가:

  ```bash
  sudo ./scripts/apply-systemd-limits.sh --dry-run
  sudo ./scripts/apply-systemd-limits.sh --mem-high 16G --mem-max 24G --cpu-quota 600%
  sudo ./scripts/apply-systemd-limits.sh --disable      # 이 스크립트가 생성한 drop-in 삭제
  ```

  스크립트는 drop-in 파일만 생성하고 후속 `daemon-reload`/`restart` 명령을 출력하며, 서비스를 자동 재시작하지 않습니다.
- Docker: 프로그램이 컨테이너 내부에서 cgroup 쿼터를 읽어 스케일링하며 **호스트는 수정하지 않습니다**. compose 파일의
  `mem_limit/mem_reservation/cpus/pids_limit`는 선택적 쿼터 소스(기본 주석 처리)이며, 설정하지 않으면 호스트 전체 용량으로
  추정하고 「과대 추정 가능」 경고를 표시합니다.

## 8. 롤백

1. 설정 페이지에서 「자동 튜닝 활성화」를 끄고 수동 재정의를 비우면 즉시 기본 동작으로 복귀합니다(작업 제한 해제,
   스캔 스케일링 해제, worker는 명시적 설정 값 또는 3으로 복귀).
2. systemd 기존 배포: `sudo ./scripts/apply-systemd-limits.sh --disable` 실행 후
   `systemctl daemon-reload && systemctl restart artex-strike`.
3. 재설치 시 `ARTEX_RESOURCE_LIMITS=0`을 지정하면 시스템 수준 리소스 지시어를 작성하지 않습니다.
4. DB 마이그레이션이나 신규 백그라운드 작업이 없으므로 스위치를 끄면 `resource_*` 설정 키만 남아 있을 뿐
   동작에 아무런 영향을 주지 않습니다.

## 9. 알려진 한계

- 임계값과 「임계치 도달 시 스캔/크래킹 일시중지」는 현재 저장만 되며 작업을 능동적으로 일시중지하지 않습니다
  (내부 버전과 동일, 향후 리소스 워치독용으로 예약됨).
- 공개 버전에는 opsec 명령 재작성 계층이 없으므로 hashcat/john/ffuf의 저부하 파라미터는 프롬프트 권장으로만
  제공되며 명령 수준에서 강제되지 않습니다. `job_start` 게이트와 `scan_with_nuclei -rate-limit`은 강제 적용됩니다.
- 비-Linux의 메모리/디스크 값은 보수적 추정치이므로 실제 용량을 대체할 수 없으며, 컨테이너에 쿼터가 미설정된 경우에도
  과대 추정될 수 있습니다.
- 플랜은 매시간 재계산되므로 스케일 업 후 최대 1시간 뒤에 런타임에 반영됩니다. 즉시 반영하려면 설정 페이지에서 「다시 탐지」를 누르십시오.
- worker 및 작업 동시성은 이후 시작되는 작업에만 적용되며, 실행 중인 작업은 재시작하지 않습니다.

## 10. 테스트

- `resource`: cgroup v1/v2(systemd 서비스 경로, `max`/`-1` 무제한, 콤마 구분 컨트롤러 목록 포함),
  파싱 폴백, 플랜 등급, 수동 재정의 클램핑, 작업 게이트 전역/단일 작업, 스캔 스케일링 및 nuclei 속도 제한,
  직렬화 왕복 테스트.
- `server`: 실제 PG 환경에서 `GET/PUT /api/resource` 및 `retune` 왕복, 기본 비활성화, 신규 DB 플랜 산출,
  기존 `workers` 미덮어쓰기, 수동 설정 write-through, 임계값/모드/재정의 항목 400 검증.
- `agent`: 비활성화 시 리소스 프롬프트 비어 있음, 활성화 시 플랜 렌더링. `vulnintel`: `-rate-limit`이 `>0`일 때만 전달됨.
- shell: `scripts/install_resource_test.sh`로 `install.sh`와 `apply-systemd-limits.sh`의 파라미터 정규화
  매트릭스 검증; CI에서 `bash -n` 및 compose 설정 검증 병행.
- 프론트엔드: `npm test`(순수 함수), `tsc --noEmit`, `NEXT_EXPORT=1 next build`.
