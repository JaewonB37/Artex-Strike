# 감사 수정 계획 v0.4.87

> 출처: 2026-11-18 3개 Agent 감사(백엔드 보안 B / 기능 품질 F) + 조사(A) 실행 목록 중
> 「금주(P1/P2 수정)」 배치, 총 7건. 완료 후 「차기 배치」로 진행.

## 범위 (7건, 감사 번호 대응)

| 번호 | 등급 | 제목 |
|---|---|---|
| B4 | P2 | mihomo 구독으로 `listeners`를 주입해 공용망 포트를 개방할 수 있는 문제 |
| F4 | P2 | `poc_scaffold` cmdi 정규식 이중 이스케이프 미탐(false negative) |
| F3 | P2 | `job_start` 동일 이름 동시 실행 시 고아 프로세스 발생(일시정지/삭제로 종료 불가) |
| B2 | P2 | `auth/init` 최초 초기화 선점(race) 구간 |
| B3 | P2 | 인증된 엔드포인트에 요청 본문 크기 상한 부재(메모리 DoS) |
| F2 | P2 | 작업 삭제/아카이브 시 `intercept_pending`/`task_progress`/`credentials` 미정리 |
| F1 | P2 | `auth_index`와 `list_assets` 자격증명 순서 불일치 |

## 수정 방안

### B4: `mihomo/mihomo.go` `writeConfig`
- delete 목록에 `delete(cfg, "listeners")` 추가
- 테스트: `listeners: [{listen: 0.0.0.0}]`가 포함된 YAML 재작성 후 설정에 `listeners` 키가 없음을 검증

### F4: `agent/poc_scaffold.go` cmdi 템플릿
- `r"uid=\\d+\\("` → `r"uid=\d+\("` (백틱 원본 그대로 전달)
- 테스트: 생성된 스크립트에 올바른 정규식이 포함되고 `\\d`가 없음을 검증

### F3: `agent/tools_jobs.go` `jobStart`
- `jobLifecycleMu.RLock()`을 `Lock()`으로 상향: 동일 이름의 「기존 읽기→기존 종료→시작→등록」 전 구간 상호 배제
- 테스트: 2개 goroutine이 동일 이름으로 `job_start` 동시 호출 → 생존 프로세스 1개, meta 1개, 정리 시 종료 가능 확인

### B2: `server/auth.go` + `cmd/artex-strike/main.go`
- `ensureSetupToken(dataDir)` 신규 추가: 비밀번호 미초기화 시 `<dataDir>/setup-token` (0600) 보장
- `authInit`에서 `X-Setup-Token` 일치 요구; 성공 후 파일 삭제; 비밀번호 기설정 시 403 유지
- 테스트: 토큰 없음 거부 / 토큰 포함 성공 및 파일 삭제 / 기설정 후 403

### B3: `server/server.go`
- `limitBody(32<<20)` 미들웨어 신규 추가(`requireAuth` 바깥층), `POST /api/workspace/upload`(512MB) 및 `POST /api/chat/upload`(128MB) 예외 적용
- 테스트: 40MB JSON → 413; 예외 경로는 영향 없음

### F2: `db/tasks.go` + `db/task_archives_restore.go`
- `DeleteTaskCascadePrepared` 트랜잭션에 DELETE 추가: `intercept_pending`(`task_id::text`), `task_progress`, `credential_access_log`, `credentials`
- `CompleteTaskArchive`에 추가: `task_progress` / `credentials` / `credential_access_log`
- 테스트: 하드 삭제 및 아카이브 후 4개 테이블이 비어 있음을 검증

### F1: `agent/tools_auth.go` + `agent/tools_http.go`
- `parseAuthEntries`에서 정렬 제거 및 무효 항목 자리표시자 유지(DB 배열과 동일 길이·동일 순서)
- `session_login`: 모두 빈 자리표시자 항목이면 「auth_index=N은 유효한 자격증명 항목이 아님」 오류와 함께 유효 인덱스 목록 반환
- `auth_request`: 인덱스 미지정 시 첫 번째 유효 자격증명 선택
- 도구 설명 동기화: `auth_index`가 자산 `auth` 배열의 원본 순서에 대응함을 명시

## 검증

1. 항목별 신규 단위 테스트(`mihomo`/`poc_scaffold`/`jobs`/`auth`/`server`/`agent`)
2. 전체 회귀 테스트: `go build/vet` + `go test -p 1 ./db ./agent ./server ./guard ./intercept ./mihomo ./egress ./vault ./traffic`(`artex_strike_ci` 재생성) + `tsc`
3. Kali 실기 검증:
   - Windows 로컬 임시 인스턴스: `auth/init` 토큰 없음 403 → 토큰 포함 200 및 파일 삭제 → 기설정 후 403
   - Kali: `listeners`가 포함된 YAML로 `mihomo start` → 디스크 저장 설정에 `listeners` 없음 확인
   - Kali: 진단 패키지 내보내기 회귀 검증(19개 섹션 오류 0건)
   - Kali: 배포 후 health/버전 행 확인

## 릴리스

`CHANGELOG` v0.4.87(수정 섹션에 감사 번호별 기재) → tag/push → CI → Kali에 v0.4.87 배포.

## 리스크 및 호환성

- B2는 동작 변경: 신규 배포 시 `setup-token`을 읽어야 함(로그+파일 이중 경로); 이미 비밀번호가 설정된 기존 배포에는 영향 없음
- B3 전역 32MB 제한은 일반 JSON 요청에 체감 영향 없음; 대용량 업로드 경로 2곳은 명시적 예외 처리
- F1은 기본 `auth_index` 의미를 변경함(더 이상 token 우선 아님) — 더 예측 가능하며 도구 설명도 동기화됨
