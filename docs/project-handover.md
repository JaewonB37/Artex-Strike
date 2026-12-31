# ARTEX 프로젝트 인수인계 문서

> 업데이트: 2026-11-01 (대상 버전 v0.3.95; v0.3.83 기준 인수인계 내용도 전반적으로 여전히 유효하며, 이후 변경 이력은 문서 말미 「v0.3.84 이후」 참고).
> 목적: 인수받는 사람이 이전 대화 기록을 보지 않고도 프로젝트를 온전히 넘겨받을 수 있도록 함.
> 함께 읽을 문서: `docs/01-dual-graph-architecture.md`(아키텍처), `docs/deployment-manual.md`(배포 및 트러블슈팅),
> `docs/vuln-discovery-capability-comparison.md`(역량 현황 및 로드맵).

---

## 0. 핵심 요약 카드

| 항목 | 값 |
|---|---|
| 프로젝트 | ARTEX —— AI 자율 모의해킹(침투 테스트) 시스템 |
| 기술 스택 | Go 1.26 (백엔드) + Next.js 15/React (프론트엔드, 정적 내보내기) + PostgreSQL (단일 저장소) |
| 본 저장소 | `github.com/JaewonB37/Artex_Offensive-ko` (로컬 `D:\xiangmu\aiai\ARTEX`) |
| 출처 | 원작자 `Autumn-27/ARTEX`(**원본 저장소는 작성자가 삭제함**)로부터 인수, 원작자 최종 확정판 **v0.3.15**(2026-10-10) 기반 |
| 현재 버전 | v0.3.95 (본 문서 업데이트 시점 기준; 버전별 상세는 CHANGELOG 참고) |
| 포지셔닝 | **독립적으로 진화하는 레드팀 작전 플랫폼** (README는 독립 프로젝트 관점으로 서술; 공격적 기능은 로드맵에 따라 순차 구현) |
| 릴리스 방식 | `v*` 태그 생성 후 푸시 → GitHub Actions가 5개 플랫폼 zip + SHA256SUMS + Docker 이미지 + GitHub Release 자동 생성 |
| 주요 명령 | `./install.sh` (배포) / `./start.sh` (데몬 실행) / `./build.sh` (빌드) / `./reset-password.sh` |

---

## 1. 프로젝트 개요

### 1.1 시스템 소개

ARTEX는 **AI 자율 침투 테스트 플랫폼**입니다. 사람이 목표를 한 문장으로 내리면 시스템이
「목표 분해 → 정찰 → 취약점 발굴 → 검증 → 보고서 작성」의 전 과정을 자동으로 수행하며, 사람은 언제든 개입해 방향을 교정할 수 있습니다.

핵심 동작 방식(상세 내용은 `docs/01-dual-graph-architecture.md` 참고):

- **이중 Agent 오케스트레이션**: `planner`(기획자)가 전체 상황을 읽고 의도(intent)를 분해해 할당하면, `worker`(실행자)가 의도 하나를 맡아 독립적으로 실행하고 결과를 기록합니다. 사람은 메인 Agent(`mainagent`)를 통해 관찰하고 개입합니다.
- **이중 그래프 아키텍처**: 자산 그래프(전역 공유, 태스크 간 호스트/도메인/IP/핑거프린트 재사용) + 탐색 그래프(태스크별 독립, 의도→work→사실/발견/자산의 탐색 경로 기록). 두 그래프는 "앵커(anchor)"로 연결됩니다.
- **도구 계층**: Agent는 60개 이상의 도구(`nmap`/`nuclei`/`sqlmap`/`ffuf` 등 호스트 도구 + 플랫폼 내장 취약점 인텔리전스/트래픽 조회/자격 증명 재사용/응답 차분/계약 열거 등 도메인 도구)를 호출할 수 있으며, 모든 호출은 인터셉트 통제 계층(규칙 매칭 → LLM 판정 → 수동 승인)을 거칩니다.
- **증거 체인**: MITM 기록 프록시가 모든 HTTP 송수신 내역을 보존하며, 발견 사항(finding)에 트래픽 증거를 바인딩하고 보고서를 Word로 내보낼 수 있습니다.
- **통제 체계**: 명령 인터셉트 규칙은 3단계(명시적 차단 10개 / LLM 판정 위임 12개 / 수동 확인 1개)로 나뉘며, 규칙별 타임아웃 정책을 지원합니다. 고위험 명령은 반드시 수동 승인을 거치도록 설정할 수 있습니다.

### 1.2 인수 배경 (핵심 사실)

- 원작자 **Autumn-27**의 저장소 `Autumn-27/ARTEX`가 2026-10 전후로 **삭제**되면서 기존 링크, Release 다운로드, Docker 이미지 소스가 모두 무효화되었습니다.
- 본 저장소는 **원작자의 전체 git 히스토리**(2026-07-26 초기화부터 v0.3.15 확정판까지 총 462개 커밋)를 보존한 상태에서 유지보수를 이어가고 있습니다.
- **인수 기준선 = 태그 `v0.3.15`**(원작자 최종 확정판, 2026-10-10). 그 이후의 모든 변경 사항은 우리가 작업한 것입니다(3절 참고).
- 인수 후 포지셔닝(2026-10-17 확정): **안정적인 자체 운영 + 경량 유지보수**—기능을 무리하게 늘리기보다 배포 안정성, 실전 활용성, 장애 발생 시 신속한 원인 파악을 우선시합니다.

---

## 2. 소스 코드 출처 및 업스트림

### 2.1 코드 출처 목록

| 코드/의존성 | 출처 | 상태 |
|---|---|---|
| ARTEX 본체 | 원작자 `Autumn-27/ARTEX` (삭제됨) | **본 저장소 = 원작자 전체 히스토리 + 우리의 158개 커밋**. 기준선 태그 `v0.3.15` |
| norma SDK (agent 엔진 프레임워크, `github.com/Autumn-27/norma`) | 원작자의 라이브러리(삭제되진 않았으나 향후 접근 불가 사태 대비) | **`go.mod`의 replace로 유지보수자 포크(`github.com/chu0119/Norma v0.4.4`)를 가리키도록 변경**(`go.mod` 66행 부근 주석 참고). SDK 동작을 수정하려면 포크 저장소를 수정하고 새 버전을 푸시해야 함 |
| 경량 버전 | `JaewonB37/Artex-Strike-skill` | ARTEX 방법론의 단일 스킬 버전(독립 저장소, 본 저장소와 코드 의존성 없음) |
| Docker 이미지 | `ghcr.io/jaewonb37/artex_offensive-ko` (amd64/arm64, release 파이프라인에서 자동 푸시; Docker Hub는 `DOCKERHUB_USERNAME`/`TOKEN` secrets 설정 시에만 푸시) |
| 서드파티 참고 | Cairn (블랙보드 아키텍처, 텐센트 클라우드 해커톤 프로젝트) | 저장소 히스토리에 스냅샷 커밋이 남아 있으며 참고용으로만 존재 |

### 2.2 「원작자 코드」와 「우리의 수정분」 구분 방법

git 히스토리가 자연스러운 경계선 역할을 합니다.

```bash
git log v0.3.15..HEAD --oneline     # 인수 이후 전체 커밋 기록
git diff --shortstat v0.3.15 HEAD   # 인수 이후 변경량: 280개 파일, +3.4만 / -1800행
git log --oneline v0.3.15           # 이 이전의 462개 커밋은 모두 원작자 코드
git diff v0.3.15 HEAD -- <경로>     # 임의의 파일을 원본 기준선과 행 단위로 비교
```

### 2.3 원본 기준선 백업 위치 (검증 완료, 2026-10-29)

| 백업 | 상태 |
|---|---|
| **메인 저장소 태그 `v0.3.15`** (가장 확실한 증거) | ✓ 정상. 커밋 `2e59e96`을 가리키며, 해당 462개 커밋의 작성자는 Autumn-27(338)/pphua(44)/Autumn(43) 등 다수—개변되지 않은 실제 업스트림 히스토리. GitHub에 v0.3.15 Release(5개 플랫폼 zip + SHA256SUMS)도 별도 존재 |
| **로컬 디렉터리 `D:\xiangmu\ARTEX`** (인수 당시 남긴 사본) | ✓ 깨끗함. HEAD가 `a27b9ab`(= v0.3.15 + README 경량 버전 상호 링크 1건)에 머물러 있으며, v0.3.15와의 내용 차이는 README 2줄뿐 |
| `D:\xiangmu\aiai\ARTEX-upstream` | ⚠️ **원본 백업 아님**—서드파티 `trhhubsd/ARTEX`의 단일 커밋 스냅샷(인수 이전 상태, v0.3.15와 140개 파일 차이)이므로 비교 기준으로 쓰면 안 됨 |
| `D:\xiangmu\norma` | norma 포크의 로컬 소스 코드(`go.mod` replace 대상에 대응) |

> 결론: 언제든지 `git diff v0.3.15 HEAD`로 원본 코드와 행 단위로 비교할 수 있으며, 태그와 GitHub Release가 이중 백업 역할을 합니다. 절대적인 안전이 필요하면 `git archive v0.3.15` 결과물을 별도 매체나 클라우드에 읽기 전용 사본으로 보관할 수 있습니다.

변경 사항은 주로 `vulnintel/`(신규), `intercept/`(대폭 수정), `agent/tools_*.go`(신규 도구), `server/`(API 및 조립), `web/src/app/`(프론트엔드 페이지), `docs/`(문서)에 집중되어 있습니다(상세는 3절 참고).

---

## 3. 변경 이력 (인수 후 작업 내용)

**기능 배치** 단위로 정리했습니다(각 배치는 여러 태그에 대응). 각 항목에 "어디를 수정했는지"를 명시했으며, 행 단위 이력은 위 git 명령으로 직접 조회할 수 있습니다.

### 배치 1: 구조적 보강 (v0.3.16–v0.3.17, 2026-10 중순)

인수 직후 가장 먼저 수행한 작업—「저장소가 언제든 다시 사라질 수 있는」 구조적 리스크 제거:

- **norma 의존성 분리**: `go.mod` replace로 유지보수자 포크 `chu0119/Norma v0.4.4`를 지정(커밋 `1ee0ad7`). import 경로를 일괄 변경하지 않고 replace를 택한 이유는 변경 범위를 최소화하면서 업그레이드 추적을 유지하기 위함.
- **CI 게이트**(`.github/workflows/ci.yml`): backend(build + vet + PG 전체 테스트, 패키지 간 데드락 방지를 위해 `-p 1` 직렬 실행) + frontend(`tsc` + 정적 내보내기). **`-p 1`은 반드시 유지해야 하며**, 이유는 `ci.yml` 주석에 기록되어 있음(크로스 패키지 PG 데드락이 두 라운드 내에 안정적으로 재현됨).
- **설계 문서 재구축**: `docs/01-04` 핵심 설계 문서 4편 작성(원작자가 기존 docs 디렉터리를 삭제했었음).

### 배치 2: 자체 운영 기능 강화 (v0.3.18–v0.3.33)

- **취약점 인텔리전스 DB `vulnintel/` (신규 패키지)**: NVD CVE 동기화 + CISA KEV 실전 악용 목록 + GitHub PoC 수집 + nuclei 템플릿 연동 + 자산 핑거프린트→CVE 매칭 + 버전 범위 구조화 매칭 + 설정 및 진단이 가능한 UI 페이지(`/system/vulnintel`). 연계 agent 도구 `search_vulns` / `get_vuln` / `get_poc` / `scan_with_nuclei`.
- **프록시 풀 `traffic/pool.go` + `/system/proxypool` 페이지**: 요청별 아웃바운드 IP 로테이션(라운드 로빈 / 스티키 / 스티키 랜덤 / 랜덤 4가지 전략 + 실패 서킷 브레이커 + 헬스 체크 + 일괄 가져오기/검증).
- **실전 필수 기능 2종**: `net_context` 도구(Docker 컨테이너 콜백 IP 확인) + 취약점 중복 보고 방지(쓰기 계층 핑거프린트 중복 제거 + 2차 확인 병합).
- **태스크 종료(수렴) 메커니즘**: `graph_overview`에 stall 상태(연속 무산출 라운드)를 주입하고, planner 프롬프트에 「한계 효용 기반 종료」 섹션을 추가해 태스크가 무한 공회전하며 토큰을 태우는 현상 방지.
- **Word 보고서 내보내기**(`report/docx.go`): 최소 기능의 자체 구현 OOXML 생성기(외부 의존성 없음). 태스크 보고서와 단일 발견 사항 모두 내보내기 가능하며, `vulnclass` 분류별로 접어서 집계.
- **`vulnclass` 표준 열거형**: 19개 화이트리스트 + 별칭 정규화 테이블(쓰기 계층에서 정규화해 집계와 핑거프린트가 동일 기준선 사용).

### 배치 3: 역량 확장 배치 (v0.3.34–v0.3.35)

- **인터셉트 규칙에 `judge` 액션 추가**: 규칙에 매칭되면 LLM 판정으로 넘길 수 있음(기존 판정 파이프라인 재사용, 규칙이 명시적으로 판정을 요구하면 전역 LLM 스위치 우회). `db/schema.sql`의 action CHECK, `intercept/`, `guard/`, 프론트엔드 인터셉트 페이지 수정.
- **취약점 인텔리전스 페이지를 읽기 전용에서 설정·진단 가능 형태로 개편**: NVD Key / GitHub Token / 프록시 / PoC 스위치 / 백필 일수를 모두 설정 가능(마스킹 표시)하게 하고, 소스별 오류에 이해하기 쉬운 해결 가이드와 수동 동기화·연결성 프로브(`POST /api/vulnintel/sync|probe`) 추가.
- **프록시 풀 일괄 가져오기 + 능동 검증 + 스마트 전환**(bulk/check API, 헬스 체크 고루틴, `sticky_host_random` 전략).

### 배치 4: 공회전 제어 및 배포 안정화 (v0.3.36–v0.3.76, 산발적 수정)

- **공회전 판정 로직을 `PreToolUse`로 이전**(v0.3.76, `779f1d4`)—기존 구현이 실제로 한 번도 동작하지 않던 버그 수정.
- worker 쓰기(write-back) 카운트 분리 집계, chat 세션 목록 오버플로, 태스크 폴링 `taskMissing` 등 실전 피드백 기반 버그 다수 수정(상세는 git log 참고).

### 배치 5: 인터셉트 규칙 전면 정비 (v0.3.77–v0.3.78)

- **내장 인터셉트 규칙 전면 재검토**(`db/intercept_builtin_rules.go` 신규, 규칙의 단일 진실 공급원): 「비가역성 × 대상 객체」 기준으로 3계층 분류—명시적 차단 10개(`mkfs`/`dd`/`shred`/포크 폭탄/`iptables` 초기화/종료/`DROP DATABASE` 등 하드 deny), LLM 판정 12개(`rm -rf`, `DELETE` 요청, 초기화성 경로 등 컨텍스트 기반 판단), 수동 확인 1개(listener 라이프사이클).
- **규칙별 timeout 실제 적용**(기존 `timeout_*` 3개 컬럼은 동작하지 않는 죽은 필드였음). 핑거프린트 검증이 포함된 일회성 마이그레이션(기존 DB만 마이그레이션, 신규 DB는 새 기본값 직접 시딩).
- v0.3.78에서 마이그레이션 파라미터 위치 오류 수정(로컬 SQLite에서는 안 잡히고 CI의 실제 PG에서만 드러난 버그).

### 배치 6: 배포 강화 + 미들웨어 도구 (v0.3.79–v0.3.81)

- **`hosttools/`에 「미들웨어 프로토콜」 카테고리 15개 도구 추가**(`gmqtt`/`pika`/`pymongo`/`zeep`/`netmiko`/`napalm`/`confluent-kafka` 등, 순수 라이브러리는 `pip --break-system-packages` 사용).
- **NVD 속도 제한 게이트**(`vulnintel/ratelimit.go`): 메인 동기화와 패스트레인이 할당량을 공유하고 API 키 유무에 따라 페이지 간격을 자동 계산—미적용 시 익명 등급의 5회/30초 제한에 서로 충돌.
- **`install.sh` 3중 보강**: 모든 오류 코드에 대한 다운로드 재시도 + `SHA256SUMS` 검증 강제 + DB 역할(role)이 이미 존재할 때 비밀번호 동기화(미적용 시 클린 설치가 실패함). `start.sh`에 크래시 루프 상한 추가(5회 실패 후 조용히 무한 재시작하지 않고 systemd에 `failed` 상태가 정확히 표시되도록 함).
- **`skills/vuln-hunting` 신규 추가**: 능동적 취약점 발굴 7차원 방법론(객체 치환 / 프로세스 분해 / 상태 머신 / 데이터 경계 / 리소스 가정 / 오류 경로 / 조합) + `reference.md` 명령 템플릿. `scopesentry` skill의 frontmatter 수정(기존 `## name:` 형식은 norma가 파싱하지 못해 스킬이 사실상 비활성화되어 있었음).
- **최근 고위험 패스트레인**(`vulnintel/fastlane.go`): `publishedDate` 기준으로 최근 7일 내 CVSS ≥ 9.0 또는 KEV만 수집. 독립 커서·독립 락으로 30분마다 실행되어 방금 공개된 고위험 취약점이 수십 분 내에 DB에 반영되고 자산과 연동됨.

### 배치 7: 취약점 발굴 역량 배치 (v0.3.82, 2026-10-22)

오픈소스 동종 제품 11종과의 격차 분석(`docs/vuln-discovery-capability-comparison.md`, M1–M25 메커니즘 목록) 이후 1차로 구현한 항목:

- **`agent/tools_auth.go` `auth_request`**: 자산에 등록된 자격 증명을 바로 실행 가능한 인증 포함 `curl` 명령으로 변환(권한 상승/인가 우회 검증의 전제 조건; POSIX 단일 따옴표 이스케이프는 실제 셸 파싱 테스트로 검증).
- **`agent/tools_diff.go` `diff_responses`**: 두 HTTP 응답의 구조적 차분 비교(인가 우회 / 열거 가능성 / 상태 머신 3개 차원 공용). 파일 모드는 순수 Go로 계산하고, URL 모드는 Python 스크립트를 생성해 Bash로 실행(트래픽 녹화와 승인 체인 유지). Go와 Python 두 구현 간 실제 실행 대조 테스트 완비.
- **`vulnintel/ghsa*.go` GitHub Advisory Database 제2 데이터 소스**: NVD가 신규 공개 CVE에 버전 범위를 채워 넣지 않는 공백을 보완(semver 범위 파싱 + 보수적 판정: 파싱 불가 시 일괄 「영향 가능성 있음」 처리). 새 테이블을 만들지 않고 `vuln_cves(source='ghsa')`를 재사용해 `search_vulns`에 즉시 반영. 커버리지 경계 주의: **패키지 생태계가 있는 컴포넌트만 커버하며 PHP 코어 계열 CVE는 GHSA에 없음**.
- **`agent/tools_contract.go` `api_contract`**: 대상의 OpenAPI/Swagger/Postman 계약을 탐지해 엔드포인트 목록을 파싱(인증이 필요한 엔드포인트를 별도 분류—인가 우회 발굴 대상 목록).
- **`server/skill_tags.go` 스킬 표준화 태그**: `SKILL.md` frontmatter `tags:`(CWE/ATT&CK/class) 지원. 내장 스킬 4종에 태깅 완료. norma는 알 수 없는 필드를 무시하며 호환성 게이트 테스트로 보장. UI 스킬 페이지에 태그 배지 표시.

### 배치 8: 모바일 대응 (v0.3.83, 2026-10-23)

- Playwright 모바일 뷰포트(390×844)로 30개 페이지를 전수 점검해 7곳 수정:
  - **모달/드로어 오버플로 4곳**: 도구 편집 `min-w-[480px]`, LLM 편집 `min-w-[420px]`, 도구 상세 `w-[30vw]`, Agent 편집 `w-[45vw]` → 「모바일 전체 너비, `sm:`부터 데스크톱 너비」 패턴으로 통일(데스크톱 동작 유지).
  - **헤더 압박으로 인한 세로 줄바꿈 3곳**: 프록시 풀 제목, Skill 통계 숫자(목록 칼럼 `w-64`가 통계 칼럼을 압박 → 모바일 세로 스택으로 변경), 트래픽 페이지 녹화 배지 → `flex-wrap`/`min-w-0` 추가.
- 테이블 페이지는 기존 결정대로 「가로 스크롤 기본 보장」을 유지하고, 카드형 레이아웃은 후속 과제로 남김.

---

## 4. 디렉터리 구조 (각 디렉터리의 역할)

백엔드 (Go, 모듈 `github.com/JaewonB37/Artex-Strike`):

| 디렉터리 | 용도 |
|---|---|
| `cmd/` | 프로그램 진입점. `cmd/artex-strike`(메인 서비스)과 `cmd/artex-strike-hostd`(호스트 특권 헬퍼) |
| `agent/` | AI agent 계층: `planner`/`worker`/`mainagent` 3역할 오케스트레이션, 의도 할당, 컨텍스트 조립, **전체 도메인 도구**(`tools_*.go`: 인텔리전스/자격 증명/차분/계약 등), 공회전 종료(`idlestop`) |
| `db/` | PostgreSQL 단일 저장 계층: `schema.sql`(전체 테이블 스키마, 멱등 마이그레이션) + 각 테이블 Store + 내장 인터셉트 규칙 시드 + skill 가시성 |
| `server/` | HTTP 서비스 계층: 전체 API 라우팅, 세션/태스크 관리, agent 조립(도구 주입), skill 파일 관리, LLM 풀 배선, 알림 인터페이스 |
| `intercept/` | 명령 인터셉트: 규칙 매칭 → LLM 판정(`judge`) → allow/ask/deny; 감사 trace; 판정용 컨텍스트(작업 디렉터리/사용자 메시지 배경) |
| `guard/` | 도구 호출 통제 게이트: `intercept`의 판정을 agent 도구 실행 체인에 연결 |
| `traffic/` | MITM 트래픽 기록 프록시 + 아웃바운드 프록시 풀(로테이션/서킷 브레이커/헬스 체크) |
| `vulnintel/` | 취약점 인텔리전스: NVD/KEV/GHSA 동기화, PoC 수집, nuclei 템플릿 관리, 자산 핑거프린트→CVE 연동, 패스트레인, 속도 제한 게이트 |
| `hosttools/` | 호스트 도구 목록 및 설치 레시피(apt/pip/github 3종 소스), 「미들웨어 프로토콜」 그룹 포함 |
| `hostd/` | 호스트 특권 헬퍼(root 실행, unix socket `/run/artex_strike/hostd.sock`): 도구 설치 및 특권이 필요한 동작 실행. 메인 서비스는 일반 사용자로 실행되고 모든 특권 작업은 여기를 경유 |
| `llmpool/` | LLM 다중 설정 라운드 로빈 풀: 우선순위 기반 장애 조치(failover), 서킷 브레이커, 헬스 기록(429/5xx 시 전환) |
| `llmrec/` | LLM 요청/응답 녹화(트러블슈팅 및 감사용) |
| `report/` | 보고서 생성: 태스크 보고서/단일 발견 사항의 Word 내보내기(내장 중문 템플릿, 의존성 없는 자체 구현 OOXML) |
| `notify/` | 알림 발송: 딩톡(DingTalk)/페이슈(Feishu)/기업위챗(WeCom) 채널, 필터 규칙, 요약 주기, 전송 재시도 |
| `evidence/` | 발견 사항의 증거 보존 및 버전 관리 |
| `enrich/` | 자산 자동 보강: 신규 자산 적재 시 DNS 조회 / HTTP 프로빙 트리거 |
| `selfupdate/` | 원클릭 자가 업데이트: GitHub Release 조회 → 다운로드 검증 → 교체 및 재시작 |
| `proxyprobe/` | 프록시 가용성 프로빙 |
| `listener/` | 내장 리스너(콜백 수신용, 하이브리드 배포용) |
| `sidequestion/` | 사이드 질문(메인 태스크를 방해하지 않는 경량 질의응답) |
| `mcphttp/` | MCP(Model Context Protocol) HTTP 서비스 래퍼 |
| `config/` | 설정 파일 로더 |
| `skills/` | 내장 skill 소스 파일(`SKILL.md` + 참고 문서/스크립트), 기동 시 시딩되며 UI에서 관리 가능 |
| `scripts/` | 보조 스크립트(설치 스크립트 정적 검사 등) |
| `docs/` | 설계 문서(`01-04` 핵심 설계, 배포 매뉴얼, 역량 비교, 본 문서) |
| `dist/` | 로컬 빌드 산출물 |
| `screenshots/` | README 스크린샷 |

프론트엔드 (`web/`, Next.js App Router + Tailwind + shadcn/ui):

| 경로 | 용도 |
|---|---|
| `web/src/app/(main)/` | 로그인 후 메인 화면. `dashboard/`(대시보드), `chat/`(대화), `function/`(태스크/발견/자산/트래픽/워크스페이스 등 업무 페이지), `system/`(시스템 관리: LLM/Agent/도구/인터셉트/인텔리전스/프록시 풀/스킬/MCP/알림/호스트 환경/로그/설정) |
| `web/src/app/(auth)/` | 로그인 / 최초 설정 |
| `web/src/components/` | shadcn/ui 기본 컴포넌트 |
| `web/src/lib/` | API 클라이언트(`api.ts`) 및 타입 정의(`types.ts`) |

루트 디렉터리 스크립트: `install.sh`(배포 단일 진입점, 바이너리/Docker 듀얼 모드) · `start.sh`(데몬 기동, 크래시 상한 5회) · `build.sh`(크로스 컴파일 패키징) · `reset-password.sh` · `.github/workflows/`(`ci.yml` 게이트 + `release.yml` 릴리스).

---

## 5. 인수 후 작업 가이드

### 5.1 일상 개발

1. 백엔드 변경 시 필수 통과 항목: `go build ./... && go vet ./...`; PG 연결 후 `go test -p 1 ./...`(CI와 동일 명령, `-p 1` 제거 금지). 로컬에 PG가 없으면 `server/` 패키지의 테스트 23개가 필연적으로 실패하므로 CI 결과를 기준으로 삼고, 로컬에서는 「수정 전후 실패 수 비교」로 회귀 여부를 판단.
2. 프론트엔드 변경 시 필수 통과 항목: `cd web && npx tsc --noEmit && NEXT_EXPORT=1 npx next build`.
3. 최소 diff 원칙: 무관한 리팩터링을 곁들이지 않으며 lock 파일은 건드리지 않음.

### 5.2 릴리스

```bash
git tag -a v0.3.x -m "..." && git push origin main --follow-tags
```

태그 푸시 시 release 워크플로가 자동 실행됩니다(프론트엔드 내보내기 → 5개 플랫폼 크로스 컴파일 → zip + SHA256SUMS + Docker 이미지 + GitHub Release). 이미 설치된 서버에서는 웹 페이지의 「시스템 설정 → 즉시 업데이트」를 누르거나 `start.sh`의 자가 업데이트 경로를 활용할 수 있습니다. 업그레이드는 멱등적이며 `config.json`을 덮어쓰지 않고 스키마 마이그레이션도 모두 멱등적으로 동작합니다.

### 5.3 실기기 검증

- 사내 테스트 서버: Kali(내부망 주소는 로컬 메모리 참고, ARTEX 기설치, Web `:8787`).
  주의: 이는 구버전의 전체 인터페이스 바인딩 설치 상태이며, 신버전 기본값은 `127.0.0.1:8787`입니다. LAN 접속이 필요하면 `install.sh --listen=0.0.0.0:8787`로 재실행하거나 NIC 주소를 명시적으로 바인딩해야 합니다.
  업그레이드 방법: release의 `install.sh` 다운로드 → `sudo bash install.sh`. 테스트 서버의 GitHub 연결이 불안정하므로 `--install-proxy=http://127.0.0.1:7897`(로컬 clash) 옵션을 추가합니다.
- 운영 테스트 서버(`ssh-remote` 프로필, 내부망 주소는 로컬 메모리 참고)—SSH 자격 증명이 아직 설정되지 않았으므로(`servers.json`에 플레이스홀더 상태) 사용 시 유지보수자에게 비밀번호를 요청해야 합니다.
- 모바일 대응 검증: Playwright 뷰포트 390×844로 페이지별 스크린샷 확인(이번 라운드에서도 이 방식으로 검증함).

### 5.4 문서 색인

| 문서 | 내용 |
|---|---|
| `docs/01-dual-graph-architecture.md` | 자산 그래프/탐색 그래프 역할 분담, 앵커, 콜드 압축, 스키마 마이그레이션 설계, 코드 수정 전 불변식 체크리스트 |
| `docs/02-engine-and-scheduling-loop.md` | planner/worker 오케스트레이션 및 라이프사이클 |
| `docs/03-llm-adapter-layer.md` | provider/모델 설정, 라운드 로빈 풀, 사고형 모델 예산 주의사항 |
| `docs/04-approval-and-interception.md` | 인터셉트 3계층 규칙 및 판정 파이프라인 |
| `docs/deployment-manual.md` | 배포, 업그레이드, 트러블슈팅(「웹 페이지가 안 열리는데 서비스는 정상」 대응 절차 포함) |
| `docs/vuln-discovery-capability-comparison.md` | 오픈소스 동종 제품 11종 비교, M1–M25 메커니즘 목록, 완료/예정 항목 |
| `docs/command-intercept-rules-remediation-plan.md` | 인터셉트 규칙 3계층의 판정 근거 |

### 5.5 알려진 이슈 및 할 일 (인수 후 우선 확인)

- **NVD 아웃바운드 간헐적 TLS 실패**: 일부 네트워크 환경에서 `services.nvd.nist.gov` 핸드셰이크가 실패함(유지보수자 Windows 및 사내 테스트 서버에서 실측 재현). 인텔리전스 동기화 실패 시 여기를 먼저 확인하며, `vulnintel_proxy` 또는 시스템 프록시 설정으로 해결 가능.
- **GHSA 인텔리전스 마지막 한 조각**: GHSA의 CWE 필드가 파싱은 되었으나 아직 DB에 저장되지 않음. 적재 후 「CVE 탐지 → 해당 방법론 skill 자동 안내」 구현 가능(스키마 변경 필요, 역량 비교 문서 M1 참고).
- **2차 메커니즘 구현 예정**(가성비 순 정렬은 `docs/vuln-discovery-capability-comparison.md` 5절 참고): 3상태 수렴(`ruled_out` 시 통제 지점 명시), fuzzing 연동, LLM 루프 탐지, 커버리지 대장, 3모델 분리.
- **테이블 페이지 모바일 대응**: 현재는 가로 스크롤로 기본 대응 중이며, 핵심 목록 페이지의 카드형 레이아웃은 후속 과제로 보류.
- **LLM 무료 채널 불안정**: opencode zen의 `beam-free` 업스트림 속도 제한이 빈번함. 모델 관리에서 여러 채널을 등록하고 「LLM 라운드 로빈」 스위치를 켜면 429 발생 시 자동 failover됨.

---

## 부록: v0.3.84 이후 진화 요약 (2026-10-29 ~ 10-31, 8연속 릴리스)

| 버전 | 주제 | 핵심 내용 |
|---|---|---|
| v0.3.84 | 평가 개선 | 키 기준 속도 제한 게이트 재구축, GHSA CWE DB 적재 + skill 연동, CHANGELOG 누락 구간 보완 |
| v0.3.85 | 공용망 보안 강화 | 로그인 브루트포스 방지 / 핑거프린트 제거 / 비밀번호 변경 시 세션 폐기 / 보안 응답 헤더(기준선 문서 100% 이행) |
| v0.3.86 | 도구 배포 | 호스트 도구 원클릭 일괄 설치(`install-batch` + `hostd` 큐); listener 데드 코드 정리 |
| v0.3.87 | 레드팀 특화 | 콜백 리스너, C2 아웃바운드 3형태, `redteam-ops` skill, 포스트 익스플로잇 도구 9종, 분해 월클럭 |
| v0.3.88 | 버그 수정 | 루트 라우트 정적 내보내기 404, listener 도구 등록 누락 보완, CHANGELOG 보충 기재 |
| v0.3.89–92 | 전면 점검 | 4방면 점검(프론트엔드/API/Agent/문서 대조) → P0 11건, 리스너/C2 관리 페이지, Guard 귀인 피드백, 콜드 스타트 가이드, 데드 파일 24개 정리 |
| v0.3.93–94 | 보고서 1단계 | Word 표지/목차/머리글·바닥글/심각도 색상/Markdown 리치 렌더링/재검증 소절/트래픽 증거/산출물 분류/방법론 장/조치 로드맵/부록 자산 |
| v0.3.95 | Agent 2단계 | `stop_reason` 상황 반영, 의도 `hypothesis`/`success_criteria`, worker 5단계 프레임워크 + 우회 체크리스트, 이어달리기 요약, 프롬프트 일괄 개선(planner/goals/judge/compaction), 모델 라우팅 전략 |

현재 로드맵: `docs/deep-optimization-plan-2026-10-31.md` (승인 완료, 3단계 공격 체인 서사 + 2단계 대형 후속 항목 대기 중).
AI 협업 규범(빌드/테스트/릴리스/주의사항): 저장소 루트 `AGENTS.md`.
