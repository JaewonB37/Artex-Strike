# AGENTS.md — AI 협업 규범 (Agent Harness 가이드)

> 이 문서는 본 저장소에서 작업하는 AI 코딩 에이전트(Claude Code / ZCode / Codex 등)를 위한 지침이다.
> 목표: 채팅 기록을 읽지 않아도 정확하게 빌드·테스트·릴리스하고 알려진 함정을 피할 수 있게 한다.
> 사람용 문서는 [README.md](README.md)와 [docs/](docs/)를 참고한다.

## 0. 프로젝트 한 줄 요약

Artex Strike = AI 자율 침투 테스트 플랫폼(Go 모놀리식 백엔드 + Next.js 정적 내보내기 프런트엔드 + PostgreSQL 단일 저장소).
planner/worker 이중 역할 멀티 에이전트 자율 추진, 이중 그래프 아키텍처(자산 그래프×탐색 그래프), 3계층 차단 규칙, 전 과정 증거 기록을 제공한다.
삭제된 원 저작자 저장소(기준선 v0.3.15)를 인계받아 독립적으로 발전 중인 프로젝트다. **인가된 테스트 전용**(README 면책 조항 참고).

## 1. 자주 쓰는 명령

```bash
# 백엔드 빌드(둘 다 통과해야 한다)
go build ./...

# 프런트엔드: 타입 검사 + 정적 내보내기(주의: 반드시 web/ 디렉터리에서 실행한다. NEXT_EXPORT=1은 Git Bash 문법이며,
# `npm run build:static`은 사용하지 않는다 — Windows cmd에서는 해당 스크립트의 환경 변수 문법이 실패한다)
cd web && npx tsc --noEmit
cd web && NEXT_EXPORT=1 npx next build

# 전체 테스트: 실제 PG(Docker) 연결, -p 1은 제거 금지(패키지 간 데드락), 매번 새 DB를 생성한다(공유 DB에서
# 반복 실행하면 고정 이름 fixture의 유니크 키가 충돌해 거짓 실패가 발생한다)
docker run -d --name artex-strike-audit-pg -e POSTGRES_PASSWORD=artex_striketest -e POSTGRES_USER=artex_strike \
  -e POSTGRES_DB=artex_strike -p 15432:5432 postgres:16-alpine
docker exec artex-strike-audit-pg psql -U artex-strike -d postgres -c "DROP DATABASE IF EXISTS artex_strike_ci; CREATE DATABASE artex_strike_ci OWNER artex_strike"
ARTEX_PG_DSN="postgres://artex_strike:artex_striketest@127.0.0.1:15432/artex_strike_ci?sslmode=disable" go test -p 1 ./... -count=1

# 릴리스 빌드(로컬 크로스 컴파일 검증용. 정식 릴리스는 CI에서 수행한다)
ARTEX_SKIP_FRONTEND=1 ARTEX_SKIP_NPM_CI=1 ARTEX_COMPRESS=0 ARTEX_PACKAGE=0 \
  ARTEX_OUTPUT=/abs/path/artex_strike ./build.sh --target linux/amd64
```

## 2. 테스트 기준선 (FAIL이 자신의 변경 때문인지 판정)

- **알려진 부하성 flaky**(단독 실행 시 항상 통과, 전체 실행 시 간헐 발생하므로 회귀로 오판하지 않는다):
  `TestChatMentionWorkerReceivesServerDetails`, `TestNotifyDigestSegmentsAndDefersRemainder`(공유 DB 잔여 데이터),
  `TestChatUnavailableReasonDistinguishesStates`(Windows TempDir 정리 경쟁 상태),
  `TestFindingTrafficAPIAndExport`, `TestFindingTrafficArchiveV3RoundTripAndRetry`,
  `TestTrafficRetentionStatusEndpoint`, `TestRecoverTaskFileStagingRestoresOrFinishes`
  (Windows에서 traffic 인덱스/transcripts 핸들이 해제되지 않아 TempDir 정리 시 unlinkat이 directory is not empty 오류를 반환한다).
- **판정 방법**: `go test ./server/ -run <name> -count=1`로 단독 실행해 통과하면 환경 문제다.
- **Windows 특이사항**: `evidence` 디렉터리 fsync는 이미 GOOS 분기 처리되어 있다. 디렉터리 fsync에 의존하는 새 코드를 추가하지 않는다.

## 3. 릴리스 절차 (tag → CI → Release)

1. `CHANGELOG.md`에 새 섹션을 추가한다(**편집 전 앵커 존재 여부를 반드시 확인한다** — 과거 str.replace 앵커 불일치로 섹션 전체가 조용히 누락된 사례가 있다).
2. commit → push main → `git tag v0.3.x` → push tag → GitHub Actions가 5개 플랫폼 zip + SHA256SUMS + Docker + Release를 자동 생성한다.
3. CI 게이트는 로컬과 동일하다: `go build ./...`, `go test -p 1`(실제 PG), 프런트엔드 tsc + `NEXT_EXPORT=1 next build`.
4. **프롬프트 변경은 `SeedPromptVersioned`를 통해 기배포 인스턴스에 자동 반영된다**(사용자가 수동 수정한 항목은 영향 없음) — worker/planner 기본 템플릿 변경 시 별도 마이그레이션을 작성할 필요가 없다.
5. **차단 규칙 추가는 seed 배치 방식을 따른다**(v1…v5 선례): `seedBuiltinInterceptRulesBatch` 외에 **반드시** 이름 기반 보충 시딩 + enabled 도구 집합 병합을 함께 구성한다(v4/v5에서 flag 조기 반환으로 새 규칙이 누락된 실제 업그레이드 결함 교훈이 있다).
6. github.com 대상 git push는 로컬 프록시 불안정으로 자주 실패한다 — `git -c http.proxy= -c https.proxy= push` 직결 + 재시도 루프(30-45s 간격) + `git ls-remote`로 반영 여부를 확인한다.

## 4. 주요 함정 (실제로 겪은 문제)

- **기본 빌드에는 프런트엔드가 포함되지 않는다**: `go build ./cmd/artex-strike`은 stub을 생성한다(페이지에 「프런트엔드 미내장」 오류 표시). 내장하려면 반드시
  `-tags embedui`를 지정하고 먼저 `cp -r web/out server/webui/dist`를 수행한다. 태그 없이 현장에서 컴파일한 바이너리를 정식 배포판으로 쓰지 않는다.
- **dev 버전 번호에서는 원클릭 업데이트가 비활성화된다**: `CompareVersions`는 순수 3단 버전만 인식하며 `0.3.95-dev` 같은 형식은 비교 불가로 판정된다.
  로컬 크로스 컴파일 검증 시 `ARTEX_BUILD_VERSION` 전달에 주의한다.
- **next build의 cwd는 반드시 `web/`이어야 한다** — 과거 `web/src`에서 잘못 실행해 산출물 `.next`가 `git add -A`로 저장소에 포함된 적이 있다.
- **짧은 sleep으로 타이머를 기다리는 테스트는 작성 금지**: `1ms 타임아웃 + sleep 2ms 단언`은 CI 고부하 환경에서 실패한다(로컬에서는 통과).
  유한 폴링을 사용한다.
- **구현한 도구는 반드시 등록한다**: `agent/tools_*.go`의 도메인 도구는
  `PlannerTools/WorkerTools/MainAgentTools` 3개 목록(tools.go / tools_insert.go)에 넣어야 하며,
  `agent/toolcatalog.go`의 BuiltinToolSeeds도 검토한다. listener(v0.3.87)와
  list_worker_traces(v0.3.89) 모두 「구현만 하고 미등록」 문제를 겪었다.
- **정적 내보내기는 서버 측 redirect()를 지원하지 않는다**: 조용히 무시되어 라우트가 404 페이지로 내보내진다. 클라이언트 측
  `router.replace`를 사용한다(v0.3.88 루트 라우트 수정 선례).
- **순수 읽기 도구는 readTool/readExpTool을 사용한다**: writeTool을 쓰면 ReadOnly/Concurrent 플래그가 사라져 스케줄러에서 직렬화된다.
- **대화/보고서에 절대 기재하지 말 것**: Shodan/Censys API key, LLM API key, 모든 비밀번호 평문 — 자격 증명은 런타임 설정에만 넣는다.
- **범위 제어 S 시리즈(v0.4.134, 내부판 이관)의 불변 조건** — 아래 진입점을 수정할 때는 반드시 쌍으로 유지해야 하며,
  그렇지 않으면 「에이전트 자체 인가」 허점이 다시 열린다:
  - 두 가지 하드 술어: **인가** = `state='approved' AND source<>'auto'`, **커버리지** =
    `state IN ('approved','coverage')`. `loadScopeBaseline`/`ScopeAllowsHost`/
    `ClassifyAssetsForTask`/`CandidatesInApprovedScope`는 인가 술어만 인정한다.
  - `AddAgentScope(source="agent")`는 `pending`으로 저장된다(승인 전에는 통과 불가). goals 분해
    (`scopeSource="manual"`)와 운영자 UI만 바로 approved된다. 공용 접미사와 과도하게 넓은 대역은 거부한다.
  - `http_request`/`session_login`은 전송 **전**에 범위를 판정하며(`targetScopeError`),
    조회 실패 시 fail-closed로 동작한다. 차단 시 `scope_violations`에 기록한다(best-effort, 차단을 막지 않음).
  - `scopeGuardError`는 하드 가드(fail-closed)다: fact/finding 앵커는 자체 범위 자산만 허용한다.
    `scopeWarning`은 통과 후 귀속 안내이며 둘 다 연결해야 한다.
  - `insert_assets`는 쓰기 전 `CheckAssetCandidatesIntercept` + `CandidatesInApprovedScope`를 거친다:
    차단 규칙에 걸리면 DB에 저장하지 않으며, 범위 초과 자산은 전역 등록 + 격리 구역(작업에 연결하지 않음)으로 보낸다.
  - 자동 범위 확장(`AddAutoScope`)은 운영자 기준선만 인정한다. 기준선이 없는 구형 작업의
    `CandidatesInApprovedScope`/앵커 필터는 호환성을 위해 통과시킨다(`hasScope=false`).
  - IP 출구 P0: 프록시 풀이 「설정되었으나 전부 서킷 브레이크」 상태이면 반드시 fail-closed로 동작해야 한다(traffic 업스트림 콜백과
    `Manager.ProxyAddr` 두 곳 모두). 기동 시 로컬 Clash 포트를 자동으로 가로채지 않는다.
  - 관리면 강화 #34(v0.4.135): 4개 설정 키 `admin.path_prefix_enabled/path_prefix/`
    `admin.host_allow_enabled/host_allowlist`는 의도적으로 settingsPayload에 포함하지 않는다(진단 패키지에
    Host 토폴로지가 노출되지 않게 함). adminGuard는 securityHeaders 바깥 래퍼 계층에 두며 모두 꺼진 경우 필드별로 그대로 통과시킨다. 경로 접두사
    센티널 `__PJ_BASE__`의 3곳 상수(next.config.mjs/base-path.ts/admin_prefix.go)는 반드시
    일치해야 하며, CI 2중 게이트 + 프런트엔드 루트 절대 URL은 반드시 `withBase()`/`sseUrl()`을 거친다(예외 행에는
    `base-path-allow` 주석 필수). TOTP 상태 `data/mfa`는 workspaceProtectedDirs에 포함되고
    wsSecret은 모든 핸들러에서 차단한다. 이 계층을 수정할 때는 admin_guard_host/prefix, mfa_api, totp,
    prefix_transform, listen_addr, workspace_protected, webui_embed 테스트를 유지한다.
  - 게이트 테스트: `db/task_scope_s0_test.go`, `db/task_scope_s1_test.go`,
    `db/company_scope_state_test.go`, `db/task_asset_quarantine_test.go`,
    `db/scope_violations_test.go`, `agent/scope_s0_test.go`, `agent/scope_s1b_test.go`,
    `agent/scope_s2_test.go`, `server/assets_scope_test.go`, `server/proxypool_test.go`의
    `TestExtractExitIPV4AndV6`.

## 5. 디렉터리 요약

```
cmd/            진입점(artex-strike / artex-strike-hostd 특권 도우미 / artex-strike-maint 유지보수 도구)
agent/          멀티 에이전트 계층(planner/worker/mainagent 프롬프트 및 도구. 3개 도구 목록은 tools.go/tools_insert.go)
db/             PostgreSQL 단일 저장소(schema.sql 멱등 마이그레이션, 차단 규칙 seed 배치 v1-v5)
server/         HTTP 인터페이스 및 엔진 스케줄링(모든 라우트는 server.go:680-1000 부근에 등록)
intercept/      3계층 차단(규칙 + LLM judge + ask 승인. judge prompt는 prompt.go)
listener/       콜백 수신기. guard/        승인 게이트(Attributions가 planner 상황판으로 회류됨)
traffic/ vulnintel/ llmpool/ selfupdate/ report/(수동 작성 OOXML, 서드파티 문서 라이브러리 도입 금지) skills/
web/            Next.js 프런트엔드(src/app 라우트, lib/api.ts 단일 API 래퍼)
docs/           설계 문서 + 단계별 보고서(날짜가 붙은 문서는 시점별 스냅샷이며 최신일수록 권위가 높음)
```

## 6. 문서 권위 순서 (동일 주제는 최신 문서 기준)

`docs/deep-optimization-plan-2026-10-31.md`(현재 로드맵) > `docs/product-health-audit-2026-10-31.md`(결함 기준선) >
`docs/model-routing-strategy.md`(모델 선정) > `docs/redteam-capability-building-2026-10-30.md` > `docs/product-optimization-checklist-2026-10-29.md`
(이력, 35% 완료 시점 스냅샷). 배포 및 장애 해결: `docs/deployment-manual.md`(LAN 소스 설치 레시피 포함).
인수인계 배경: `docs/project-handover.md`.
