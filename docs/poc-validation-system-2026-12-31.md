# PoC 검증 랩(pocrunner) 설계 — 2026-12-31

> 목표: 공개 취약점 인텔에서 수집한 PoC를 **외부와 격리된 Docker 환경**에서 실행해,
> "실제로 작동함"이 관측된 것만 `verified_pocs`로 승격 저장한다. 이후 관련 CVE/KVE로 재귀 확장한다.
> **인가된 테스트 전용**이며, 임의 코드 실행이므로 격리·안전이 기능보다 우선한다.

## 1. 현재 상태(기준선)

- `vulnintel`은 PoC를 **링크(참조)로만** 저장한다(`vuln_pocs`: source,url,cve_id,kind,stars). 본문 수집·실행은 없다.
- `vulnintel/nuclei.go`에 nuclei 설치 감지(`NucleiInstalled`), 템플릿 동기화/카운트, `ScanArgs`가 있다.
- 격리/안전 블록이 이미 존재: egress / egress-guard(fail-closed 출구), honeyguard(untrusted 처리),
  port_oast(OAST 콜백), listener(역방향 콜백).

## 2. 파이프라인(5단계)

1. **수집(collect)** — `vuln_pocs` 및 nuclei 템플릿 트리에서 후보를 만들어 `poc_validation_candidates`에 넣는다.
2. **정적 분류(classify)** — 실행 전 위험도 라벨(`safe`/`suspicious`/`blocked`). `blocked`는 실행 큐에서 제외.
3. **격리 실행(execute)** — `pocrunner.Sandbox`(Docker 구현)로 일회성 컨테이너에서 실행. egress 차단이 기본.
4. **작동 판정(judge) → 승격(promote)** — 관측 가능한 영향(oracle)이 있을 때만 `verified_pocs`로 저장.
   실패도 사유를 남겨(`state=failed`) 무한 재시도를 막는다.
5. **재귀 확장(expand)** — 검증된 PoC가 가리키는 컴포넌트/제품의 다른 CVE/KVE를 수집 큐로 되돌린다.

## 3. 데이터 모델 (db/schema.sql, 멱등)

- `poc_validation_candidates` — 검증 큐. `(source,url,cve_id)` 유니크. `state`: pending/running/verified/failed/skipped.
  `risk`: unknown/safe/suspicious/blocked. `attempts`/`last_error`로 재시도·진단.
- `verified_pocs` — 작동 관측된 PoC만. `(cve_id,source,url)` 유니크. `payload`(검증 시점 스냅샷),
  `oracle`(marker/oast/matcher), `confidence`(confirmed/probable), `evidence`, `env_digest`(재현 환경 지문).

## 4. 코드 구조 (pocrunner 패키지)

- `pocrunner.go` — 도메인 타입(Candidate/RunSpec/RunResult/Verdict), 순수 판정 `Judge`,
  오케스트레이터 `Verifier.VerifyOne`, `Sandbox`/`Store` 인터페이스.
- `sandbox_docker.go` — `DockerSandbox`(하드닝된 `docker run`), `DockerAvailable` 능력 게이트,
  순수 함수 `hardenedRunArgs`(격리 불변식을 한곳에서 강제).
- `store.go` — `DBStore`(PostgreSQL 백엔드). `NextPending`은 `FOR UPDATE SKIP LOCKED`로 동시 워커 안전.

### 판정(Judge) 규칙 — 거짓 양성 방지

| 관측 | oracle | confidence |
|---|---|---|
| 대상/출력에서 고유 마커 | marker | confirmed |
| 아웃오브밴드 콜백(OAST/listener) | oast | confirmed |
| 러너 매처 적중만 | matcher | probable |
| 정상 종료했지만 영향 관측 없음 | — | inconclusive(미작동) |

러너가 `exit=0`이어도 **관측 가능한 영향이 없으면 작동으로 보지 않는다.**

## 5. 격리 불변식 (hardenedRunArgs가 강제, 수정 시 테스트 유지)

- `--network none`(기본) — 외부 egress 불가. 대상 연동 시에만 **내부 전용망** 이름 지정.
- `--read-only` + `--tmpfs /tmp(noexec,nosuid)` — 파일시스템 불변, 쓰기는 휘발.
- `--cap-drop ALL` + `--security-opt no-new-privileges` + `--user 10001:10001` — 권한 최소화, 비루트.
- `--pids-limit` + `--memory`(+swap 동일) + `--cpus` — 자원 상한(fork bomb/고갈 방어).
- `--rm` + context 타임아웃 — 흔적 제거, 벽시계 상한.
- **PoC가 실제 외부 호스트를 때리지 못하게**: 작동 판정은 "실행 성공"이 아니라 격리 대상/콜백에서의 **관측**으로만.

테스트 게이트: `pocrunner/pocrunner_test.go`(`TestHardenedRunArgsEnforcesIsolation`,
`TestJudge*`, `TestVerifyOne*`), `pocrunner/store_test.go`(PG 라운드트립, DSN 없으면 skip).

## 6. CI 호환성

- CI는 PG는 있지만 **docker-in-docker는 없다.** 그래서:
  - 실행 경로는 `DockerAvailable()` 능력 게이트 뒤에 둔다(`NucleiInstalled()`와 같은 패턴).
  - 오케스트레이션/판정/스토어 로직은 **fake 샌드박스 + PG**로 전부 테스트한다(docker 불요).
  - 샌드박스 불가 시 후보는 `failed`가 아니라 `skipped`(작동 미확인 ≠ 실패).

## 7. 안전·법적 제약

- 수집물은 전부 **untrusted**. 정적 분류 `blocked`는 실행조차 하지 않는다.
- egress는 fail-closed. 검증은 **격리 대상**에 대해서만 수행하고 실제 외부 자산을 겨냥하지 않는다.
- 출처/라이선스/provenance를 `verified_pocs`에 함께 남긴다(url, env_digest).

## 8. 단계(phase)와 범위

- **이번 MVP(완료):** 스키마 2종 + `pocrunner` 라이브러리(샌드박스 인터페이스/Docker 구현/판정/스토어) + 테스트.
  자율 엔진/에이전트 도구에는 **아직 연결하지 않는다**(안전 우선, 코어를 먼저 굳힘).
- **다음 단계:** (a) 수집기 — `vuln_pocs`/nuclei 템플릿 → 후보 적재, (b) 정적 분류기,
  (c) 대상 카탈로그(Vulhub류)로 "동일 환경" 재현, (d) 백그라운드 잡/엔진 배선,
  (e) 에이전트 도구 등록(tools.go/tools_insert.go 3목록 + toolcatalog + intercept 규칙 검토),
  (f) 재귀 확장 루프. 각 단계는 능력 게이트 + 테스트와 함께 증분 도입.

## 9. 푸시 규칙

- origin = `JaewonB37/Artex-Strike`에만 푸시. 어떤 artex-strike 원격에도 푸시 금지.
