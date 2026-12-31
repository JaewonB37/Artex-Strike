<div align="center">

**🇰🇷 한국어** | [🇬🇧 English](README.en.md) | [🇯🇵 日本語](README.ja.md) | [🇷🇺 Русский](README.ru.md) | [🇨🇳 中文](README.ch.md)

<img src="screenshots/artex-strike-logo.png" width="96" alt="Artex Strike"/>

# Artex Strike

**AI 자율 침투 테스트 플랫폼 · 한 줄 목표에서 납품 가능한 `.hwp` / `.docx` 결과보고서까지**

> **Artex Strike** — 정찰부터 검증·보고까지 하나의 콘솔에서 수행하는 AI 자율 레드팀·보안 점검 플랫폼.

[![CI](https://github.com/JaewonB37/Artex-Strike/actions/workflows/ci.yml/badge.svg)](https://github.com/JaewonB37/Artex-Strike/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-AGPL--3.0-blue)](LICENSE)
![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)
![Next.js](https://img.shields.io/badge/Next.js-16-000000?logo=next.js&logoColor=white)
![PostgreSQL](https://img.shields.io/badge/PostgreSQL-16-4169E1?logo=postgresql&logoColor=white)
![Platform](https://img.shields.io/badge/platform-Linux%20%7C%20macOS%20%7C%20Windows%20Docker-lightgrey)

**Go 모놀리스 백엔드** · **Next.js 정적 내장 프론트엔드** · **PostgreSQL 단일 저장소** · **멀티 에이전트 자율 실행**

📦 [빠른 시작](#빠른-시작) · 🗄️ [취약점 인텔 스냅샷](https://github.com/JaewonB37/Artex-Strike/releases/tag/intel-snapshot) · 🖼️ [스크린샷](#스크린샷)

<img src="screenshots/ko/artex-dashboard.png" width="880" alt="Artex Strike — 대시보드"/>

<sub>↑ Artex Strike 콘솔 · 한국어 / English / 日本語 / Русский / 中文 지원 (합성 데모 데이터, 라이트 / 다크 2모드)</sub>

</div>

---

## 주요 특징

- **멀티 에이전트 자율 침투 실행**: `planner`가 탐색 의도(`intent`)를 투입하고 `worker`가 CAS로 인출해 실행하며, `mainagent`가 사용자 대화를 담당합니다. 모든 상태는 이중 그래프(자산 그래프 × 탐색 그래프)와 PostgreSQL에 기록됩니다.
- **코드 수준의 범위 제어 & 증거 체인**: 프롬프트에만 의존하지 않고 `task_scope` 하드 가드, Program Profile HTTP 제약, 3계층 차단 규칙(Rule + LLM Judge + Approval), MITM 요청 단위 트래픽 증거(L1~L4)로 통제합니다.
- **글로벌 보안 생태계 연동**:
  - 사이버 공간 검색엔진: **Shodan(+무료 InternetDB)**, **Censys**
  - 자산 정찰/동기화: **reNgine-ng**
  - 프록시 구독/출구 라우팅: **sing-box**
  - 알림 채널: **Slack**, **Discord**, **Microsoft Teams**, **Telegram**, **Email(SMTP)**, **Webhook**
- **레드팀 / 퍼플팀 운영 기능**:
  - **MITRE ATT&CK** 태깅 & **Navigator v4.5 JSON** 내보내기
  - 공격 타임라인 / 공격 경로 요약, 마스킹된 자격 증명 검증 매트릭스, RoE(운영 시간창·잠금 정책)
  - 네이티브 C2(임플란트 등록 승인, Payload Lab) + `ligolo-ng` / `chisel` 피벗
- **로컬·클라우드 LLM 지원 (33개 프리셋)**:
  - **Apple Silicon MLX** (`mlx_lm.server`), **LM Studio**, **Ollama** 등 로컬 LLM과 Anthropic / OpenAI / DeepSeek / 호환 게이트웨이 멀티 채널 로테이션 및 서킷 브레이커 지원
- **네이티브 `.hwp` 템플릿 보고서**:
  - 업로드된 한글(`.hwp`) 원본 서식(폰트·크기·색상·표 구성·로고·점선 목차)을 그대로 보존해 표지·진단 일정·요약·취약점 상세를 채워 내보내며, `.docx` 내보내기도 지원합니다.
- **취약점 인텔리전스 (사전 동기화 스냅샷 지원)**:
  - **NVD(45만+ CVE)** · **CISA KEV** · **FIRST EPSS** · **GHSA** · **GitHub PoC** · **nuclei-templates** 통합 수집 및 `search_vulns` / `get_vuln` / `get_poc` / `scan_with_nuclei` 에이전트 도구 자동 연동
  - 병렬 연결성 테스트(20초 타임아웃 + 자동 재시도 + 통과 시 이전 오류 자동 정리)
- **운영 편의성**:
  - `ARTEX_KEY_DIR` 볼륨으로 **컨테이너 재빌드 후에도 로그인 세션(7일) 유지**
  - 라이트 / 다크 2모드 원클릭 전환, 불투명 상단 바, 전 페이지 통일된 카드 디자인 및 여백

---

## 빠른 시작

> **PostgreSQL 16**이 필요합니다(Docker Compose / 설치 스크립트 자동 구성).
> 콘솔 기본 바인드 주소는 `127.0.0.1:8787`입니다.

### 1. Docker Compose (권장 — Windows / macOS / Linux)

침투 도구 체인(nmap, nuclei, httpx, subfinder, sqlmap, impacket, playwright 등)이 이미지 안에 내장되어 있어 호스트에 별도 도구를 설치할 필요가 없습니다.

```powershell
git clone --depth 1 https://github.com/JaewonB37/Artex-Strike.git
cd Artex-Strike
copy .env.example .env    # Linux/macOS는 cp 사용. 최소한 POSTGRES_PASSWORD 변경

# Windows (Docker Desktop, WSL2 백엔드)
docker compose -f docker-compose.yml -f docker-compose.windows.yml up -d

# macOS (Docker Desktop / OrbStack)
docker compose -f docker-compose.yml -f docker-compose.macos.yml up -d

# Linux
docker compose up -d
```

- 콘솔 접속: `http://127.0.0.1:8787`
- 컨테이너 내부 셸 접속(필요 시): `docker exec -it artex-strike-artex-strike-1 bash`
- 업데이트: `docker compose pull && docker compose up -d`

> **Mac 참고**: Apple Silicon에서는 `ARTEX_BUILD_CONTEXT=. docker compose -f docker-compose.yml -f docker-compose.macos.yml up -d --build`로 직접 빌드한다. 자세한 절차는 [MAC_HANDOFF.md](MAC_HANDOFF.md) 참조.

> **Windows 참고**: `docker-compose.windows.yml`은 NTFS 바인드 마운트 병목을 피하기 위해 `artex-strike-data`, `artex-strike-secrets`(JWT 키 보존용) named volume을 사용하며, 리버스 셸 포트 `4444-4450`을 사전 매핑합니다.

### 2. 사전 수집된 취약점 인텔리전스 복원 (선택)

새 PC에서 NVD 45만+ CVE를 처음부터 다시 수집하지 않고 바로 채워 넣으려면 [`intel-snapshot` 릴리스](https://github.com/JaewonB37/Artex-Strike/releases/tag/intel-snapshot)에서 두 파일을 받아 `backup\` 폴더에 넣은 뒤 복원할 수 있습니다.

- `01-vulnintel.sql.gz` (약 105 MB — `vuln_cves`, `vuln_cpe_products`, `vuln_pocs`, `vuln_sync_state` 4개 테이블)
- `nuclei-templates.tgz` (약 10 MB — `.git` 제외 템플릿)

```powershell
# 빈 DB 최초 기동 전 docker-compose.yml 의 postgres volumes 에 아래 1줄 추가 시 자동 적재:
# - ./backup/01-vulnintel.sql.gz:/docker-entrypoint-initdb.d/01-vulnintel.sql.gz:ro

# 이미 기동된 DB에 수동 복원할 경우:
docker cp .\backup\01-vulnintel.sql.gz artex-strike-postgres-1:/tmp/01-vulnintel.sql.gz
docker exec artex-strike-postgres-1 psql -U artex_strike -d artex_strike -c "DROP TABLE IF EXISTS vuln_cpe_products, vuln_pocs, vuln_cves, vuln_sync_state CASCADE;"
docker exec artex-strike-postgres-1 sh -c "gunzip -c /tmp/01-vulnintel.sql.gz | psql -U artex_strike -d artex_strike"

# nuclei-templates 복원:
docker run --rm -v artex-strike_artex-strike-data:/data -v "${PWD}\backup:/backup" alpine tar xzf /backup/nuclei-templates.tgz -C /data
```

### 3. 초기 설정 (3분)

1. `http://127.0.0.1:8787` 접속 → 관리자 비밀번호 초기화(8자 이상)
2. **시스템 → LLM**에서 모델 채널 설정 (클라우드 API 또는 로컬 **LM Studio / Ollama / MLX**)
3. **대상 → 작업**에서 새 작업을 만들고 승인 범위와 한 줄 목표 입력
4. 점검 완료 후 **보고서** 탭에서 **한글(HWP) 내보내기** 또는 `.docx` 내보내기 실행

---

## 스크린샷

> 아래 스크린샷은 `NEXT_PUBLIC_MOCK=1` 합성 데모 데이터로 촬영한 실제 **Artex Strike** 콘솔 화면입니다.

| 대시보드 | 작업 목록 |
| :---: | :---: |
| ![대시보드](screenshots/ko/artex-dashboard.png) | ![작업 목록](screenshots/ko/artex-tasks.png) |

| 탐지된 취약점 | 취약점 인텔리전스 |
| :---: | :---: |
| ![탐지된 취약점](screenshots/ko/artex-findings.png) | ![취약점 인텔리전스](screenshots/ko/artex-vulnintel.png) |

| C2 / 리스너 | 스킬 라이브러리 |
| :---: | :---: |
| ![C2](screenshots/ko/artex-c2.png) | ![스킬 라이브러리](screenshots/ko/artex-skills.png) |

| 시스템 설정 | 로그인 |
| :---: | :---: |
| ![시스템 설정](screenshots/ko/artex-settings.png) | ![로그인](screenshots/ko/artex-login.png) |

---

## 내장 자산 요약

| 분류 | 수량 / 내용 |
|---|---|
| **내장 스킬** (`skills/`) | **41개** — Web/API, AD, Entra ID/M365, CI/CD 공급망, SSO/IdP, VDI/Bastion, 퍼플팀 디브리프, 경영진 보고, 클라우드/K8s, AI/LLM, APK/모바일, 소스코드, reNgine-ng, 스마트 컨트랙트, 무선/하드웨어 등 |
| **MCP 프리셋** | **11개** — Shodan(+InternetDB), Censys, Playwright, Chrome DevTools, Burp Suite, Fetch, Sequential Thinking, Memory, Filesystem, HexStrike, Context7 |
| **LLM 프리셋** | **33개** — Apple Silicon MLX, LM Studio, Ollama, Anthropic, OpenAI, DeepSeek, Google Gemini, Groq 등 |
| **호스트 도구** | **92개** — nmap, masscan, naabu, subfinder, dnsx, httpx, katana, ffuf, nuclei, sqlmap, impacket, netexec, certipy, bloodhound-python, ligolo-ng, chisel, frida, jadx, semgrep, gitleaks 등 |
| **플레이북** | **5개** — Web 풀 플로우, 내부 도메인(AD), APK 리버스 + API, 정찰 전용 자산 목록화, 미니프로그램 |
| **보고서 출력** | 네이티브 **`.hwp`**(원본 템플릿 서식·로고·목차 점선 탭 리더 유지) 기본, `.docx` 지원 |

---

## 레드팀 / 퍼플팀 연동 API & LLM 도구

- **LLM 도구 (`agent/tools_redteam.go`)**:
  - `tag_finding_attack`: 발견 항목에 MITRE ATT&CK 기법 ID 및 블루팀 탐지 상태(`alerted` / `logged` / `blocked` / `missed`) 기록
  - `get_attack_path`: 진입 자산·검증 자격 증명·주요 공격 타임라인·ATT&CK 기법 집계 조회
  - `credential_vault_list` / `credential_vault_record`: 마스킹된 자격 증명 검증 매트릭스 관리
  - `get_roe_policy`: 교전 규칙(운영 시간창·잠금 정책) 확인
- **REST API (`server/redteam_ops_api.go`)**:
  - `GET /api/tasks/{id}/attack-timeline`
  - `GET /api/tasks/{id}/attack-navigator` (ATT&CK Navigator v4.5 JSON)
  - `GET /api/tasks/{id}/attack-path`
  - `GET /api/tasks/{id}/credential-matrix`
  - `PUT /api/findings/{id}/redteam-meta`
  - `GET / PUT /api/roe/policy`

---

## 로컬 개발 & 테스트

```bash
# 프런트엔드 타입 검사 + 정적 내보내기
cd web && npx tsc --noEmit && NEXT_EXPORT=1 npx next build

# 백엔드 빌드 (프런트엔드 내장)
cp -r web/out server/webui/dist
CGO_ENABLED=0 go build -tags embedui -o artex-strike ./cmd/artex-strike

# 전체 테스트 (실제 PostgreSQL 필요, -p 1 필수)
ARTEX_PG_DSN="postgres://artex_strike:artex_striketest@127.0.0.1:15432/artex_strike_ci?sslmode=disable" go test -p 1 ./... -count=1
```

---

## 기원 및 라이선스

본 프로젝트는 [Autumn-27/ARTEX](https://github.com/Autumn-27/ARTEX) → [JaewonB37/Artex-Strike](https://github.com/JaewonB37/Artex-Strike)을 기반으로 글로벌화·한국어화하고, 레드팀/퍼플팀 기능·네이티브 `.hwp` 템플릿 보고서·로컬 LLM(MLX/LM Studio) 연동·UI 통일을 더해 발전시킨 **Artex Strike**입니다.

- **라이선스**: **AGPL-3.0** ([LICENSE](LICENSE) 참조)
- **면책 조항**: 본 도구는 **사전에 서면 승인된 보안 점검, 개인 학습, 격리된 로컬 환경 검증 전용**입니다. 무인가 시스템에 대한 스캔·탐지·익스플로잇을 엄격히 금지하며, 모든 법적 책임은 사용자에게 있습니다.

<div align="center">

**Artex Strike** — 방어선의 균열을 찾아내고, 그 균열을 증명해 보이겠다.

</div>
