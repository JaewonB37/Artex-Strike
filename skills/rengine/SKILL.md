---
name: rengine
description: reNgine-ng REST API 연동 및 플랫폼 자산 동기화 가이드. 사용자가 reNgine-ng, ASM 동기화, 프로젝트/스캔 이력에서 서브도메인·엔드포인트·IP 가져오기를 언급할 때 사용한다.
---

# reNgine-ng 자산 동기화 가이드

**reNgine-ng**는 글로벌 오픈소스 공격 표면 관리(ASM) 플랫폼입니다.
이 플랫폼은 `기능 → 동기화` 화면 및 `/api/sync/rengine/*` API를 통해 reNgine-ng의 **프로젝트(Project)** 또는 **스캔 이력(Scan History)**에서 수집된 자산을 플랫폼의 회사·자산 DB로 동기화합니다.

## 1. 연결 설정

1. 웹 UI에서 `기능 → 동기화`로 이동합니다.
2. **데이터 소스 생성** 버튼을 클릭하면 `reNgine` 설정 행이 생성됩니다.
3. 다음 정보를 입력하고 **저장 후 활성화**합니다:
   - **서버 URL**: reNgine-ng 웹 주소 (예: `https://rengine.example.com`)
   - **API Token 또는 Session Cookie**:
     - API 토큰만 입력하면 자동으로 `Authorization: Token <token>` 헤더로 전송합니다.
     - `Bearer <jwt>` 또는 `Token <token>`으로 시작하면 그대로 전송합니다.
     - `sessionid=<값>` 형식의 Django 세션 쿠키를 넣으면 `Cookie` 헤더로 전송합니다.
   - **TLS 인증서 확인 건너뛰기**: 사설/자체 서명 인증서를 쓰는 경우 체크합니다.

## 2. 동기화 API

| 메서드 | 경로 | 설명 |
| --- | --- | --- |
| `GET` | `/api/sync/rengine/status` | 데이터 소스 존재/설정/연결 상태 조회 |
| `POST` | `/api/sync/rengine/datasource` | URL, 인증 토큰/쿠키, TLS 옵션 저장 |
| `GET` | `/api/sync/rengine/projects` | reNgine-ng 프로젝트 목록 조회 (`/api/listProjects/`, `/api/projects/` 폴백) |
| `GET` | `/api/sync/rengine/scans` | 스캔 이력 목록 조회 (`/api/listScanHistory/`, `/api/scanHistory/` 폴백) |
| `POST` | `/api/sync/rengine/sync` | 선택한 프로젝트/스캔의 서브도메인·서비스·IP를 플랫폼 DB로 가져오기 |

## 3. 매핑 규칙

- `subdomain` → `/api/listSubdomains/` (서브도메인 + 연결된 IP/HTTP 서비스)
- `service` → `/api/listEndpoints/` (HTTP 엔드포인트/기술 스택/상태 코드)
- `ip` → `/api/listIps/` (IP + 오픈 포트/서비스)
- 프로젝트 단위 동기화 시 **기업 자동 생성 및 범위 설정**을 켜면 `/api/listTargets/`에서 루트 도메인을 읽어 회사 스코프에 등록합니다.
