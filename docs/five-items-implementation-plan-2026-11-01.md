# 다섯 가지 항목 실행 계획 — 2026-11-01

> 출처: `docs/deep-optimization-plan-2026-10-31.md` 이월 항목 + `docs/product-health-audit-2026-10-31.md` 결함 목록,
> 2026-11-01 세션에서 범위 확정. 목표 버전 v0.3.96 (릴리스 작업은 수동 확인 후 진행하며 본 계획에서 자동 실행하지 않음).

## 범위 요약

| # | 항목 | 배치 | 예상 규모 | 리스크 |
|---|------|------|----------|------|
| 1 | B10 압축기 독립 profile (백엔드+설정+프론트엔드) | 배치 1 | ~150줄 | 낮음 |
| 2 | B2 exhausted 무기록 회고 트리거 | 배치 2 | ~60줄 | 낮음 |
| 3 | B6 Guard 귀인 샘플 보강 | 배치 2 | ~50줄 | 낮음 |
| 4 | B7 인텐트 단위 토큰 정산 | 배치 2 | ~120줄 | 중간 (테이블 마이그레이션 포함) |
| 5 | 엔지니어링 마찰 부채: devtest 스크립트 / mock 조건화 / JWT query 축소 | 배치 3 | ~120줄 | 낮음 |
| — | N2 scope-aware 차단 v1 | 배치 4·진척에 따라 | ~200줄 | 중간 |
| — | 공격 체인 시각화 (G6 체인 그래프 + Word 공격 경로) | 배치 4·진척에 따라 | 큼 | — |

명시적 **제외 항목**: norma `llm.Config` `thinking_budget` 다이얼(포크 및 재배포 필요, 과도한 비용);
B2 귀인 샘플의 '시간별 윈도우 분할'(복잡도가 과다하므로 우선 링 버퍼 샘플로 구현).

핵심 규율(AGENTS.md): `schema.sql` 외 테이블을 건드리지 않는 변경도 자체 마이그레이션을 함께 유지한다. 신규 도구는 반드시 3개 목록에 등록한다(본 계획은 신규 agent 도구 미포함). 프론트엔드 검증은 `cd web && npx tsc --noEmit`, 백엔드는 `go build ./...` 및 Docker PG 전체 테스트를 수행한다.

---

## 배치 1 · B10 압축기 독립 profile

### 현황
`agentsForTask`(`server/task_llm.go:711`): `agent.NewCompactor(plannerRuntime, "task-router")` —
압축기가 planner와 동일 모델을 공유하며 태스크 LLM 체인(페일오버, 할당량 로테이션)을 그대로 따른다. 콜드 노드의 major/minor 압축은 단발성 **Complete 호출**(`agent/compaction.go`)이므로 장시간 세션이 필요한 planner와 모델 선택 기준이 전혀 다름에도 강제로 공유되고 있다. 사용자가 저렴한 고속 모델로 planner를 돌리려다 압축 작업에 고가 할당량을 소모하는 사례가 실제로 발생한다.

### 변경 방안

1. `server/task_llm.go`
   - `taskLLMRuntime`에 `pin int64` 필드 추가(0=고정 안 함, 기존 체인 사용).
   - `current()`(:119-156) 진입부에 pin 분기 추가:
     ```go
     if r.pin > 0 {
         if prov, cfg, ok := r.s.providerForProfile(r.pin); ok {
             sel.provider, sel.retry = prov, cfg.Retry
             return sel, nil // 바인딩 시맨틱: profileID는 0 유지, 할당량 오류 시 태스크 체인을 진행시키지 않음
         }
         // pin 무효(설정 삭제/키 없음) → 기존 체인으로 폴백해 계속 실행
     }
     ```
   - `agentsForTask`: `s.m.pg.GetSetting("compactor_profile_id")`를 읽어 독립 runtime을 생성하고 `agent.NewCompactor(compactorRuntime, "task-router")`를 호출한다. runtime 구조체는 `CompactionWindow/nonStreaming/maxTokens` 등의 메서드를 갖춘다(plannerRuntime 시맨틱과 동일, 실측 기준 적용).
2. `server/server.go`
   - `settingsPayload()`에 `"compactor_profile_id": <int64>` 추가(0=planner 추종, 응답에 표시).
   - `putSettings`에 `CompactorProfile *int64 \`json:"compactor_profile_id"\`` 추가. `*v >= 0`이면 `SetSetting("compactor_profile_id", int)` 저장(<=0이면 초기화). 적용 시점: 설정 읽기는 `agentsForTask` **생성 시점**에 일어나므로 값 변경 후 후속 태스크에 적용되며 현재 태스크의 compactor는 유지된다 — `workers` 설정과 동일한 시맨틱(이후 시작되는 태스크에 적용)임을 주석으로 명시.
3. 프론트엔드
   - `web/src/lib/types.ts` Settings 타입에 `compactor_profile_id?: number` 추가.
   - `web/src/app/(main)/system/settings/page.tsx`: 압축 설정 카드(현재 `compaction_max_tokens`가 위치한 :66/:110 부근)에 '압축기 모델' 드롭다운 추가: 선택지 = `플래너 추종(기본값)` + profiles 목록(`api.listLLMProfiles()`, llm 페이지와 동일한 조회 방식).

### 검증
`go build ./...`; 수동 설득력 검증 케이스 = pin 설정 → 새 태스크 1라운드 실행 후 `llm_usage`에서 `compactor/session` 행의 `profile_name` 변화 확인(`llm_record` 활성화 시 session id `exp%d-compactor` 확인).

---

## 배치 2 · B2 / B6 / B7 ('데이터 기반 판단' 보완)

### B2 exhausted 무기록 회고 트리거

현황: `server/engine.go:1264-1303` 정산 블록에서 exhausted(스텝 상한 도달/타임아웃)이면서 `wrote == (agent.WriteCounts{})`(`agent` 패키지, Facts/Assets/Findings 필드, `.Total()==0`으로 0 판정)인 경우는 '한 라운드 토큰을 전부 쓰고도 사실을 하나도 남기지 못한' 상태인데, planner가 이를 일반 done처럼 넘기는 일이 잦다 — B1에서 `stop_reason`은 기록했지만 회고 자체를 트리거하는 주체가 없다.

변경 방안:
1. `server/manager.go`에서 `NotifyCancelled`(:2075 부근)를 본떠 `NotifyReview(intentID int64, detail string)` 추가 → `pendingTriggers`에 `agent.TriggerEvent{Kind: "review", IntentID: intentID, Detail: detail}` append.
2. `server/engine.go` 정산 블록의 `case reason == harness.ReasonMaxTurns / ReasonTimeout` 이후, 종결 상태 DB 저장 전(state 확정 지점)에 판정 추가:
   ```go
   if state == "exhausted" && wrote.Total() == 0 {
       // 해당 인텐트의 최근 ~3건 스텝 요약 수집(worker 궤적); 출처 및 절단 방식은 아래 참조
       t.NotifyReview(intent.ID, fmt.Sprintf("...공회전 회고 지시 + 스텝 요약"))
   }
   ```
   스텝 요약 수집: worker 궤적 조회(`list_worker_traces`와 동일한 db 메서드)를 재사용한다. 저렴한 기존 인터페이스가 없다면 activity 스트림에서 해당 intent의 최근 worker 이벤트 요약으로 대체한다(구현 시 택일 후 주석 표기).
   엔진 타임아웃 마감 경로(`engine_timeout.go` settling 분기)는 **타지 않는다** — 컨텍스트가 부족하고 이미 기한이 지난 상태이기 때문.
3. `agent/planner.go` `renderTriggers`(:178-225)에 `case "review"` 추가:
   이벤트 텍스트 = 인텐트 #id(요약) + Detail(스텝 회고 + 지시문).
   지시 톤: "이번 라운드에 기록된 결과가 거의 없습니다(사실 0/자산 0) — 스텝 계보를 보존(`derived_from`으로 fact 1건 기록)한 뒤 다음 판단을 내리세요."
   **planner 시드 프롬프트는 수정하지 않는다**(SeedPromptVersioned 불필요한 갱신 방지; 지시문은 이벤트 텍스트에 내장).

검증: 스텝 상한에 걸리는 모의 worker 시나리오 단독 실행(growth harness의 기존 exhausted 테스트를 응용), planner 다음 라운드 입력에 review 텍스트가 포함되는지 단언.

### B6 Guard 귀인 샘플 보강

현황: `guard/guard.go`에 카운트만 존재(`attrib map[string]int`, postToolUse :171-186)하여 planner가 blocked/error 횟수는 보지만 **어느 명령이 차단되었는지** 알 수 없다. Exhausted 회고 시 원인과 대조가 안 된다.

변경 방안:
1. `guard/guard.go`
   - `type AttribSample struct{ Tool, Command string; TS int64 }`와 `attribSamples map[string][]AttribSample` 추가. 유형별 최근 3건 유지, command는 200바이트로 절단.
   - `AttributionStats() map[string]any`: `{"blocked": n, "error": n, "ok": n, "samples": {"blocked": [{tool,command}...], "error": [...]}}`.
   - `Attributions()`(`map[string]int`)는 **삭제하지 않고 유지**(다른 곳에서 사용 중: 태스크 페이지에서 귀인 카운트 직접 조회).
2. `server/task_llm.go:704/:730`: `pl.SetAttributions(t.Guard.Attributions)`를 어댑터 클로저 `func() map[string]any { return t.Guard.AttributionStats() }`로 변경; `main.SetAttributions`도 동기화.
3. `agent/tools.go`: `ToolSet.attributions` 필드와 `SetAttributions` 시그니처를 `map[string]int` → `map[string]any`로 변경; 렌더링 지점 `out["guard_attributions"]`(:603-607)는 큰 수정 불필요(map 그대로 전달).
   planner 프롬프트 길이는 늘리지 않는다 — 데이터 구조와 샘플 배열 필드명 자체가 자기 설명적임.

### B7 인텐트 단위 토큰 정산

현황: `llmrec/llmrec.go:90-110 parseSession`이 `exp1-worker-i3`의 `i3` 접미사를 버려 `llm_usage`가 exp 단위 정밀도만 가진다. 현황에서 '어느 방향에 얼마를 썼는지' 인텐트별 비용 표시가 불가능하다.

변경 방안:
1. `llmrec/llmrec.go`
   - `parseSession`에 세 번째 반환값 `intentID int64` 추가(`i<n>` 형태 접미사, 해당 형식이 아니면 0). 기존 `exp2-planner`(접미사 없음 → 0)도 호환 유지. 반환 시그니처 변경에 따라 호출 지점(:126/:248 — 실측 :170/:248의 `recordUsage` 2곳과 `parseSession` 1곳) 동기 수정.
   - `recordUsage`에 `intentID` 파라미터 추가 후 `db.InsertLLMUsage`에 전달.
2. `db/llm_usage.go`
   - `LLMUsage`에 `IntentID int64` 추가.
   - **`llm_usage`는 `schema.sql`에 없고 `llmUsageSchema` 상수로 관리됨**(:29-48) — 신규 컬럼 `intent_id BIGINT`를 상수에 추가(신규 DB) + `EnsureLLMUsageTable`에서 테이블 생성 후 `ALTER TABLE llm_usage ADD COLUMN IF NOT EXISTS intent_id BIGINT` 보강(기존 DB, PG14+ 문법; CI는 PG16이라 문제없음).
   - `InsertLLMUsage` SQL에 컬럼 추가.
   - `ExplorationStore`에 `TokenByIntent()` 추가(`db/exploration.go` 토큰 영역, `TokenStatsByWorker` :1544 인근):
     ```sql
     SELECT intent_id, COUNT(*), SUM(input_tokens+cache_read+cache_write), SUM(output_tokens)
     FROM llm_usage WHERE exploration_id=$1 AND intent_id>0 GROUP BY intent_id
     ```
     `[]IntentTokenUsage{IntentID, Calls, InputTokens, OutputTokens}` 반환.
3. `agent/tools.go` `graphOverviewData`(:470-619)
   - `compactIntents`(:22-)에 네 번째 파라미터 `tokens map[int64]int64`(총 토큰, 0이면 생략) 추가. `open/running/recent_done` 세 호출부에서 `t.ts.TokenByIntent()`로 map을 한 번 조회해 전달.
   - 렌더링 필드명은 `tokens`, 인텐트 카드에 '≈✕K tok' 표시.

### 검증
- B7: Docker PG 전체 테스트(테이블 마이그레이션은 `EnsureLLMUsageTable` 구 DB ALTER 분기 검증 — 신규 DB는 스키마에 직접 포함).
- B6/B2: guard 샘플 링 버퍼 단위 테스트 + engine 미기록 분기 테스트(worker 응답 차단 시뮬레이션).

---

## 배치 3 · 엔지니어링 마찰 부채

### `scripts/devtest` (AGENTS.md 레시피 고정)

신규 파일 `ARTEX/scripts/devtest.ps1`(Windows 주력) + `ARTEX/scripts/devtest.sh`(CI/Git Bash):
- `artex-devtest-pg` 컨테이너가 미실행 중이면 `docker run -d --name artex-devtest-pg -e ... postgres:16-alpine` 실행 후 ready 대기(`pg_isready` 유한 루프).
- `DROP DATABASE IF EXISTS artex_ci; CREATE DATABASE artex_ci OWNER artex` (신규 DB 보장, 공유 DB 가짜 실패 방지).
- `ARTEX_PG_DSN=postgres://artex:artextest@127.0.0.1:15432/artex_ci?sslmode=disable go test -p 1 ./... -count=1`.
- 빠른 반복을 위한 `-SkipFresh`(DB 재생성 생략) 옵션 제공, 기본값은 **항상** 신규 DB.

### web mock 조건화 (초기 번들 ~242KB 감량)

현황: `web/src/lib/api.ts:7-8,128`에서 무조건 `import { mockHandle } from "@/lib/mock/handler"`를 수행해 `mock/data.ts`(242KB, Vercel demo 데이터)까지 메인 번들에 포함됨 — 프로덕션(`NEXT_PUBLIC_MOCK` 미설정)에서 불필요하게 로드됨.

변경 방안: `api.ts` 해당 지점을 동적 import로 변경:
```ts
if (MOCK) {
  const { mockHandle } = await import("@/lib/mock/handler");
  return mockHandle<T>(init?.method ?? "GET", path, init?.body ?? null);
}
```
`MOCK === false`일 때 webpack DefinePlugin 치환 + DCE로 해당 분기가 제거되어(chunk emit 여부와 무관) 초기 메인 번들에 `data.ts`가 포함되지 않는다. 함수는 이미 async(Promise 반환)이므로 호출부에 영향 없음.
검증: `cd web && npx tsc --noEmit` + `NEXT_EXPORT=1 npx next build`로 main chunk 크기 비교.

### JWT query token 축소 (N1 부채의 절반)

현황: `server/auth.go:258-266 extractToken`이 모든 경로에서 `?token=` 쿼리를 허용 — 토큰이 액세스 로그/Referer에 노출될 위험이 있음. 본래 SSE(브라우저 EventSource가 header를 못 붙임) 때문에 도입된 것.

변경 방안: `?token=`을 URL 직결 SSE 엔드포인트에만 허용(화이트리스트 접두사/정확 일치, `server.go:680-1000` 등록 역조회):
`/api/exploration/activity/stream`, `/api/logs/stream`, `/api/update/stream`, `/api/side-questions/{requestID}/events`.
그 외 경로에서는 query에서 토큰을 읽지 않음(cookie/bearer는 기존대로 지원). 프론트엔드는 이미 cookie/sessionStorage 이중 경로를 사용하므로 회귀 없음.
검증: 수동 curl로 토큰 없음 401 + 토큰 포함 SSE 200 확인.

---

## 배치 4 · 진척에 따라 (본 세션 메인라인 미보장)

### N2 scope-aware 차단 v1
방향: 차단 규칙을 태스크/인텐트 범위별로 적용(현재 전역 3세트 규칙이 다중 태스크 동시 실행 시 상호 오차단 유발). 변경 범위는 `intercept/`와 `seedBuiltinInterceptRulesBatch` 내부이며, DB 컬럼 추가 + 프론트엔드 규칙 편집 페이지가 필요해 약 ~200줄 + 마이그레이션 규모다. 배치 1-3이 순조롭고 여유 시간이 1.5시간 이상 남으면 진행.

### 공격 체인 시각화 (G6 체인 그래프 + Word 탐색/공격 경로 장)
규모가 크므로(프론트엔드 그래프 + report 수기 OOXML 신규 장) 본 세션 범위에서 제외하고 다음 버전으로 이월.

---

## 검증 마감 (매 배치 후)

1. `go build ./...`
2. `scripts/devtest.ps1` (= Docker PG 전체 `-p 1`, 본 세션에서 신규 작성한 스크립트의 첫 실사용)
3. 프론트엔드 변경 배치(배치 1/배치 3): `cd web && npx tsc --noEmit`
4. 전체 완료 후 보고; **commit/tag는 사용자 확인 후 진행**.

---

## 구현 기록 (2026-11-01 실시)

### 완료 항목
- **B10**: `taskLLMRuntime.pin` + `current()/activeCfg()` pin 분기; `agentsForTask`에서 `compactorRuntime` 생성(설정에서 pin 로드); `settingCompactorProfileID` 및 Manager `CompactorProfileID/SetCompactorProfileID` 추가; `GET/PUT /api/settings`에서 `compactor_profile_id` 읽기/쓰기(저장 후 `invalidateTaskAgents`); 프론트엔드 Settings 타입 + 시스템 설정 페이지 '컨텍스트 압축 파라미터' 카드에 '압축기 모델' 드롭다운 추가(**계획 대비 차이**: 원래 LLM 설정 페이지에 배치할 계획이었으나, 실제 압축 파라미터 카드가 시스템 설정 페이지에 있어 예산/타임아웃과 함께 두는 편이 응집도가 높음).
- **B2**: `db.ExplorationStore.ActivityTraceTailTerminalIntent`(DESC로 최근 N건 조회 후 정순 변환); `Task.NotifyReview`; `engine.go` 정산 블록에서 `exhausted && wrote.Total()==0` 트리거; planner `TriggerEvent` 주석 + `renderTriggers`의 `"review"` 분기(지시문을 이벤트 텍스트에 내장, 시드 프롬프트 미수정). 단위 테스트: `agent/planner_review_trigger_test.go`.
- **B6**: guard `AttribSample` + 유형별 최근 3건 링 버퍼(command 200B 절단) + `AttributionStats()`; `ToolSet.attributions`/`SetAttributions`/Planner/MainAgent 시그니처를 `map[string]any`로 변경; 두 연결 지점을 `AttributionStats`로 교체. 단위 테스트: `guard/guard_test.go` `TestAttributionSampleRing`.
- **B7**: `parseSession` 세 번째 반환값 `intentID`(`i<n>` 접미사); `LLMUsage.IntentID`; `llmUsageSchema` 컬럼 추가 + `llmUsageMigrations`(기존 DB `ADD COLUMN IF NOT EXISTS`) + `InsertLLMUsage` 컬럼 삽입; `ExplorationStore.TokenByIntent`; `compactIntents` 선택적 tokens 파라미터 추가, overview의 open/running/recent_done 각 인텐트에 `tokens` 첨부. 단위 테스트: `llmrec` parseSession 케이스 확장.
- **엔지니어링 마찰 부채**: `scripts/devtest.ps1`(Windows PS 5.1 호환: UTF-8 BOM, 네이티브 명령이 NativeCommandError를 유발하지 않도록 처리) + `scripts/devtest.sh`; `api.ts` mock을 동적 import로 전환(`data.ts` 초기 번들에서 제거); `auth.go` `?token=`을 URL 직결 SSE 엔드포인트 4곳(`queryTokenAllowed`)으로 제한하고 나머지는 Authorization / cookie만 허용.

### 이월 항목 (본 세션 미진행, v0.3.97 권장)
- **N2 scope-aware 차단 v1**: DB 컬럼 + 규칙 편집 페이지 + 동시성 시맨틱 확인 필요, 약 ~200줄 규모로 미착수.
- **공격 체인 시각화 (G6 체인 그래프 + Word 탐색/공격 경로 장)**: 규모가 커 미착수.
