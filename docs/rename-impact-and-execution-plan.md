# 프로젝트 개명: 영향 범위 점검 및 실행 계획 (2026-11-02)

> 상태: **실행 완료**. 2026-11-02에 **破军 / Artex Strike (`artex-strike`)**으로 확정되었으며, 코드 식별자·바이너리·설치 디렉터리·환경변수·이미지·GitHub 저장소 모두 전환 완료(v0.4.19). 본 문서는 개명 영향 범위 점검 기록 및 마이그레이션 참고 자료로 보존합니다.

## 1. 후보명 및 중복 조회 (확정 전 완료)

| 중국어 | 영문/저장소명 | 의미 | 추천도 |
|---|---|---|---|
| 破军 | Artex Strike / `artex-strike` | 북두칠성 제7성 · 공격/돌파 상징 | ★★★★★ |
| 烛龙 | Zhulong / `zhulong` | 산해경 · 눈을 뜨면 낮이 됨 | ★★★★ |
| 伯劳 | Shrike / `shrike` | 정밀하고 사나운 맹금 | ★★★☆ |
| 长缨 | Changying / `changying` | 창룡을 묶는 긴 끈 | ★★★ |

이름 확정 직후 착수 전 수행할 3가지:
1. GitHub 저장소명 사용 가능 여부(사용자/조직 내 동명 존재 여부)
2. PyPI/npm/GitHub 동명 프로젝트 및 상표 간이 조회(악성코드나 유명 제품과 충돌 방지)
3. 도메인 사용 가능 여부(`.com`/`.io` 간이 조회, README 및 이미지명 참고용)

## 2. 영향 범위 점검 (전체 저장소 스캔 완료)

| 계층 | 위치 | 규모 | 설명 |
|---|---|---|---|
| Go module | `github.com/JaewonB37/Artex-Strike` | **177개 `.go` 파일** | module path 변경 = 전체 저장소 import 치환 |
| 바이너리 | `artex` / `artex-strike-hostd` / `artex-strike-maint` | 13개 파일(`build.sh`, `install.sh`, CI, docs) | 메인 프로그램 / 특권 헬퍼 / 유지보수 도구 |
| 배포 저장소 | `JaewonB37/Artex-Strike`(`install.sh` `REPO`) | 상수 1곳 + README/문서 링크 | GitHub 저장소명 변경 시 URL 전체 변경 |
| 자가 업데이트 | `selfupdate.Repo = "JaewonB37/Artex-Strike"` | 변수 1개(`ldflags`로 재정의 가능) | 저장소명 변경 시 반드시 동기화 |
| 이미지 | `ghcr.io/JaewonB37/Artex-Strike`(`install.sh` `IMAGE`) | 1곳 + Dockerfile/compose | 이미지 재푸시 필요 |
| 설치 레이아웃 | `INSTALL_DIR=/opt/artex_strike`, `SERVICE=artex`, `RUN_USER=artex` | `install.sh` + systemd 템플릿 | 디렉터리/서비스명 변경 시 마이그레이션 필요 |
| 환경변수 | `ARTEX_*` | 35개 파일 | 예: `ARTEX_PG_DSN` 등 |
| 프론트엔드 브랜딩 | 11개 파일(사이드바/로그인 페이지/app-config/auth/mock/문서 제목 등) | 11 | 별도로 favicon/logo/HTML title 포함 |
| 문서 | README 21곳, 배포 매뉴얼 61곳 | 대형 파일 2개 + docs 나머지 | README는 새 브랜드 기준으로 재작성 필요 |
| DB / 데이터 | 테이블명, 설정 키, `data/` 디렉터리 | 테이블명 유지; 데이터 디렉터리는 설치 레이아웃 따름 | 마이그레이션 스크립트는 §4 배치 4 참조 |

## 3. 명명 적용 규칙 (확정 후 기입)

신규 명칭을 중국어 `{CN}`, 영문 `{EN}`(소문자 `{en}`)이라 할 때:

| 항목 | 기존 값 | 신규 값 |
|---|---|---|
| Go module | `github.com/JaewonB37/Artex-Strike` | `github.com/chu0119/{en}` (또는 신규 조직) |
| 메인 바이너리 | `artex` | `{en}` |
| 특권 헬퍼 | `artex-strike-hostd` | `{en}-hostd` |
| 유지보수 도구 | `artex-strike-maint` | `{en}-maint` |
| 설치 디렉터리 | `/opt/artex_strike` | `/opt/{en}` |
| systemd | `artex.service` | `{en}.service` |
| 실행 사용자 | `artex` | `{en}` |
| 환경변수 | `ARTEX_*` | `{EN}_*` |
| 데이터 디렉터리 | `data/` | 설치 디렉터리 따름(호환용 심볼릭 링크 선택 유지) |
| 프론트엔드 title/브랜드 | ARTEX | `{CN}` / `{EN}` |
| GitHub 저장소 | `JaewonB37/Artex-Strike` | `chu0119/{EN}` (또는 `{CN}` 병음) |
| 이미지 | `ghcr.io/JaewonB37/Artex-Strike` | `ghcr.io/chu0119/{en}` |

## 4. 실행 계획 (5개 배치, 의존성 순서)

### 배치 1: 브랜딩 및 문서 (저위험, 선행 배포 가능)
- 프론트엔드: `app-config`, 사이드바, 로그인 페이지, document title, favicon/logo, 빈 상태 문구
- 새 브랜드 기준으로 README 재작성(포지셔닝/역량/아키텍처/설치/스크린샷)
- docs 전문 브랜드명 치환(과거 CHANGELOG의 구 명칭은 보존하고 이전 명칭 병기)
- **스크린샷 재촬영**: 현재 실제 화면으로 촬영하며 민감 정보 마스킹(대상 도메인/IP, 주민번호/전화번호, 작업명, 토큰)
- 검증: `npm run build:static` + 페이지 육안 점검

### 배치 2: 배포 식별자 (외부 링크 영향, 짧은 다운타임 윈도우 필요)
- GitHub 저장소 개명(기존 링크는 자동 301 리디렉션되나 release 에셋 직링크는 변경됨)
- `install.sh`의 `REPO`/`INSTALL_DIR`/`SERVICE`/`RUN_USER`/`IMAGE`
- `selfupdate.Repo` 기본값(또는 설치 시 `ldflags` 주입)
- CI(`release.yml`의 이미지명/에셋명), Dockerfile/docker-compose 서비스명
- 검증: 깨끗한 신규 머신에서 `install.sh --with-tools` 전체 설치 검증

### 배치 3: 코드 식별자 (가장 큰 변경)
- `go.mod` module path 변경 + 전체 저장소 import 치환(177개 파일; `gofmt -w` + 전체 `go build ./...`로 안전망 확보)
- 바이너리명/빌드 스크립트/설치 스크립트/서비스 템플릿/로그 접두사
- `ARTEX_*` → `{EN}_*`, **동시에 1개 버전 동안 구 변수명 호환 읽기 유지**(업그레이드 후 환경변수 무효화 방지)
- 프론트엔드 API 상수, `localStorage` 키, 페이지 제목
- 검증: `go test ./...`(로컬 임시 PG 기동) + CI 통과 + `build:static`

### 배치 4: 배포 마이그레이션 (Kali 실기)
- 데이터 디렉터리: `/opt/artex_strike` → `/opt/{en}`(심볼릭 링크 유지 또는 일괄 `mv` + systemd 갱신)
- 서비스: 구 `artex` 중지 → 신규 `{en}` 시작(롤백용으로 구 unit 파일 1개 버전 유지)
- 구버전 업그레이드 경로: 구 `install.sh`로 설치된 머신을 신버전 `install.sh`가 구 디렉터리를 인식해 마이그레이션할 수 있도록 지원
- 데이터베이스: 테이블명 불변(마이그레이션 불필요); 연결 문자열/설정 키 유지
- 검증: Kali 실기 마이그레이션 후 로그인, 작업 목록, 첨부파일, Word 내보내기 전체 정상 확인

### 배치 5: 검증 및 롤백
- 전체 검증: `go build ./...`, `go test`, `build:static`, `bash -n install.sh`
- GitHub: 신규 저장소 CI 통과, release 에셋명 정확성, 구 링크 301 동작 확인
- 롤백: 배치별 독립 commit/tag; 배치 3/4에서 구 명칭 심볼릭 링크 및 구 service 파일 유지

## 5. 사전 의사결정 항목

1. **GitHub 저장소**: 기존 `JaewonB37/Artex-Strike`을 개명할지(star/issue 이력 보존, 구 링크 301) 아니면 새 저장소를 만들지? (권장: 개명)
2. **Go module**: `github.com/chu0119/{en}`으로 변경할지, 아니면 기존 path를 유지하고 바이너리/브랜드만 바꿀지? (권장: 함께 변경해 코드 내 불일치 방지)
3. **데이터 디렉터리**: `/opt/{en}` 신규 디렉터리 + 일괄 마이그레이션으로 갈지, `/opt/artex_strike`을 유지하고 브랜드만 바꿀지? (권장: 마이그레이션하되 호환 심볼릭 링크 유지)
4. **`artex` 명령 별칭**(신규 바이너리로의 심볼릭 링크)을 1개 버전 동안 유지할지 여부?
5. **영문명 대소문자**: 저장소에 `{EN}`(가독성)을 쓸지 `{en}`(관례)을 쓸지?

## 6. 스크린샷 마스킹 체크리스트 (배치 1 실행 시 항목별 확인)

- 대상 도메인/IP/포트 → 마스킹 또는 `target.example.com`으로 치환
- 신분증 번호, 전화번호, 성명, 카드 번호 → 마스킹
- 작업명/기업명/의뢰처 → 마스킹
- Cookie/Token/JWT → 마스킹
- 파일 경로 내 실제 사용자 디렉터리 → 마스킹
