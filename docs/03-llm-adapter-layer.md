# ARTEX 설계 문서 03: LLM 연동 계층

> v0.3.15 코드에서 복원된 문서입니다(원본 설계 문서 유실). 본 문서는 `llmpool/`, `llmrec/`, `server/task_llm.go`, `server/llmpool.go`, `agent/provider.go`, `db/llmretry.go`, `db/llmhealth.go`, `db/llm_usage.go` 등의 구현을 바탕으로 역추론하여 작성되었습니다.

**이 문서의 핵심 내용**: 시스템 전체(planner / worker / 메인 에이전트 / 대화 / 목표 분해 / 폴백 심판)는 "설정 해석 → 재시도 → 서킷 브레이커 → 페일오버 → 녹화 → 계측"으로 이어지는 하나의 LLM 연동 파이프라인을 공유합니다. 이렇게 계층을 나눈 이유는 침투 테스트 과정에서 수천 번의 모델 호출이 발생하며 잔액 소진, 키 만료, 속도 제한(rate limit), 게이트웨이 불안정이 예외가 아닌 일상이기 때문입니다. 또한 세션 도중 모델을 전환하더라도 출력이 중복되어서는 안 됩니다(그렇지 않으면 대화 이력이 손상되고 도구 부수 효과가 두 배로 발생합니다). 본 문서는 3계층 라우팅 우선순위, 2단계 서킷 브레이커 판정 기준, 핵심 안전 불변량인 "커밋 전 안전 윈도우(pre-commit safety window)", 그리고 5계층 재시도와 토큰 계측 귀속 규칙을 설명합니다.

## 1. 3계층 라우팅 우선순위

모든 실제 호출은 `taskLLMRuntime.current()`에서 해석되며(`server/task_llm.go:110`), 우선순위는 고정입니다:

1. **에이전트 바인딩**(`agents.llm_profile_id`): 특정 역할에 모델이 명시적으로 지정되면 계속 해당 모델에서 실행됩니다. 기본값은 **독점(exclusive)**이며 실패 시 그대로 실패합니다. `llm_pool_bind_fallback`이 켜져 있을 때만 체인으로 폴백합니다(`poolForBinding`, `server/llmpool.go:147`).
2. **작업 LLM 프로필 체인**(`task_llm_profiles`, `schema.sql:696-730`): 작업에 체인이 구성되면 `position` 순서대로 정렬됩니다. 각 항목은 `ready | quota_exhausted` 상태를 가지며, **할당량이 소진된 항목은 사용자가 체인을 저장/초기화할 때까지 건너뜁니다**(초기화 시 모든 실패 상태도 함께 클리어됨, `ReplaceTaskLLMProfiles`, `server/manager.go:1050`). 체인의 선두는 `active_llm_profile_id`입니다.
3. **전역 설정**: DB의 활성 프로필, 또는 환경 변수(`FromEnv`, `agent/provider.go:145`)로 폴백합니다.

해석 실패 시 계층별 처리: 작업 체인이 존재하지만 모두 소진된 경우 → `taskLLMError{chainExhausted}`를 반환해 강제 정지합니다(**절대 전역 설정으로 조용히 폴백하지 않으며**, `SetAuthoritativeAgentResolver`가 이를 전담 보장합니다, `server/engine.go:713`). 체인이 소진된 작업이 몰래 전역 키를 사용해 계속 실행되면 타인의 비용을 소모하고 사용자가 체인을 구성한 의도에도 어긋나기 때문입니다.

```mermaid
flowchart TB
  REQ["planner / worker / main / 대화 / 분해의 각 호출"] --> A{"agent 바인딩?"}
  A -->|있음| B["해당 profile 독점<br/>(bind_fallback 활성 시 체인 연결)"]
  A -->|없음| C{"작업 체인 비어 있지 않음?"}
  C -->|예| D["체인 선두 = active_llm_profile_id<br/>quota_exhausted 항목 건너뜀"]
  C -->|아니오| E["전역 활성 설정 / env"]
  B --> SDK["norma llm.Provider<br/>(SDK 내층: 연결 재시도+빈 응답 재시도+속도 제한)"]
  D --> POOL["llmpool.Pool(선택, 전역 스위치)<br/>서킷 브레이커 중/컨텍스트 초과 멤버 건너뜀"]
  E --> POOL
  POOL --> SDK
```

## 2. 순서 기반 페일오버 체인 (llmpool)

`llmpool.Pool`은 `llm.Provider` 인터페이스를 구현하며 순서가 정해진 멤버 체인을 감쌉니다(`llmpool/pool.go:82`). 체인 구성은 server 측에서 수행합니다(`poolChain`, `server/llmpool.go:80`): **체인의 선두는 항상 현재 활성 설정**이며(전역 활성 또는 바인딩 항목, Rank=`RankActive`가 모든 사용자 우선순위보다 앞섬), 그 뒤로 `priority DESC` 순으로 배치되고 `pool_exclude=true`인 프로필은 체인에 들어가지 않습니다. 동일한 rank의 멤버는 **번갈아 선두를 맡아**(`rotateGroups`, `pool.go:189`) 같은 우선순위로 여러 개를 설정하면 자연스럽게 부하가 분산됩니다.

매 호출 전 `order()`가 필터링을 수행합니다: 서킷 브레이커 쿨다운 중인 멤버와 이번 요청을 컨텍스트 윈도우에 담을 수 없는 멤버를 건너뜁니다(대략 ~3.5자/토큰으로 보수적 과대 추정, `estimateTokens`, `pool.go:274`). **모든 멤버가 필터링된 경우에도 체인 선두는 시도합니다**—엔진이 멈춰 서는 것이 한 번 더 실패하는 것보다 나쁘기 때문입니다(`pool.go:181`).

**유일한 절대 규칙(본 모듈의 핵심)**: 멤버는 **호출자에게 어떠한 이벤트도 전달하기 전까지만** 포기할 수 있습니다(`pool.go:79-82`). 일단 text/tool_use가 한 번이라도 yield된 후 모델을 바꿔 재전송하면 출력이 중복되고 세션 이력이 오염되므로, 스트림 도중 발생한 실패는 그대로 상위로 전달해 harness의 재개 로직에 맡깁니다. 다행히 이 메커니즘이 대응하려는 장애(402 잔액 부족, 401 키 오류, 429, 5xx)는 모두 연결 수립 단계에서 드러나므로 자연스럽게 안전 윈도우 안에 들어옵니다.

페일오버 판정 기준(`shouldFailover`, `pool.go:231`):
- **절대** ctx 취소로 페일오버하지 않음—사용자 작업 중지나 타임아웃 상황에서 예비 키를 태우는 것은 낭비이자 종료 상태 진단을 오염시킴;
- **절대** 400으로 페일오버하지 않음—요청 자체에 문제가 있으므로 어디로 보내도 동일함;
- 401/402/403/404/408/429 및 5xx는 페일오버; 상태 코드가 없는 오류(연결 리셋/DNS/타임아웃)도 페일오버.

## 3. 2단계 서킷 브레이커와 백오프 계단

`llmpool.Registry`(`llmpool/health.go:44`)는 **프로세스 전역으로 공유되는** 서킷 브레이커 레지스트리입니다. 무관한 설정 변경으로 Pool을 재구성하더라도 이미 파악된 결과는 지워지지 않아, 한 작업에서 특정 프로필의 잔액 부족을 발견하면 다른 작업도 즉시 해당 프로필을 건너뜁니다. 2단계 판정(`Trip`, `health.go:138`):

- **확정적 실패**(`isHardFailure`: 401/402/403/404, 즉 잔액 부족/키 만료/모델 미존재) → **첫 번째 실패에서 즉시 차단(trip)**. 이런 장애는 사람이 고치지 않으면 회복되지 않으므로 연속 카운팅이 무의미합니다.
- **소프트 실패**(429/5xx/네트워크) → 연속 `softTripAfter=3`회 실패 시 차단(설정 가능, 음수=소프트 차단 비활성화).
- 쿨다운은 계단식으로 증가합니다: 1차 차단 1분, 2차 5분, 이후 매번 30분(`backoff`, `health.go:21`; 고정값 설정 가능). `Pass` 성공 시 즉시 카운터를 초기화하고 DB 행을 삭제합니다.

메모리 상태를 기준으로 하며, `llm_profile_health` 테이블은 오직 **재시작 시 쿨다운 윈도우를 잃지 않기 위해** 존재합니다(`newLLMHealthRegistry`, `server/llmpool.go:22`). 로드 시 `open_until > now()`인 행만 읽어오므로 재시작 도중 쿨다운이 만료된 프로필은 자연스럽게 정상 상태로 복귀해 다음 호출에서 하프오픈(half-open) 탐침을 수행합니다. 쓰기는 비동기 best-effort이며, UI에서 수동으로「즉시 복구」(`Reset` → `ClearLLMHealth`)할 수 있습니다.

## 4. 작업 수준 할당량 페일오버 (task_llm)와 커밋 전 안전 윈도우

전역 체인 위에는 **작업 체인 전용** 페일오버 계층(`streamTaskLLM`/`completeTaskLLM`, `server/task_llm.go:287/237`)이 하나 더 있으며, 오직 한 가지 상황만 처리합니다: **잔액/할당량 소진을 명확히 나타내는 오류**. 판정 조건은 의도적으로 좁게 잡혀 있습니다(`IsQuotaExhaustedMessage`, `agent/provider.go:292`): 일반 429, 속도 제한 문구("quota metric"/"rate limit"/rpm/tpm), 401/403/5xx는 일괄적으로 전환을 트리거하지 **않습니다**. 공급업체가 일반 속도 제한을 "quota exceeded"라고 표현하는 경우가 매우 흔하므로, `insufficient_quota`, `billing_hard_limit`, `credit balance`, `余额不足` 같은 확정적 문구(속도 제한 표현이 없고 401/5xx 상태가 아닐 것)만 인정합니다.

흐름 시퀀스:

```mermaid
sequenceDiagram
  participant R as 역할(planner/worker)
  participant T as task_llm 런타임
  participant DB as task_llm_profiles
  R->>T: Stream(req)
  T->>T: current()로 active profile 선택
  loop 커밋 전 안전 윈도우(기본 2회, 0.5s부터 지수 상한 4s)
      T->>T: 동일 provider 재실행(일시적 오류 및 committed=false일 때만)
  end
  alt 명확한 할당량 소진
      T->>DB: MarkTaskLLMProfileQuotaExhaustedAtRevision(revision으로 stale 방지)
      T->>T: activity에 llm_switch / llm_failover 기록(감사)
      T->>T: 다음 profile로 동일 논리 요청 재실행(전달된 출력 없음, 안전)
  else 체인 소진
      T-->>R: taskLLMError{chainExhausted}
      R->>R: 의도를 blocked + blocked_reason=llm_quota_exhausted로 표기
  end
```

`committed`의 정의는 `streamEventCommitOutput`(`task_llm.go:386`)에 있습니다: text delta / thinking delta / tool_input JSON / message 경계 이벤트가 한 번이라도 나타나면 전달 완료(committed)로 간주합니다. commit 전에는 재시도 가능한 모든 실패를 그대로 재실행할 수 있지만, commit 후에는 상위로 전달하기만 합니다. **할당량 소진은 예외입니다**: 이미 commit되었더라도 해당 프로필을 소진 상태로 마킹해야 하지만(체인 전진은 되돌릴 수 없는 장부 기록), 오류를 chainExhausted가 **아닌** `taskLLMError`로 감싸 반환하여 worker 측이 예비 모델에서 의도 전체를 재실행하지 않도록 합니다(`isTaskLLMRouterError`가 이를 model_error 재실행 대상에서 제외, `server/engine.go:82`)—부분 스트리밍 출력이 이미 도구 실행을 유발했을 수 있으므로 재실행 시 부수 효과가 중복되기 때문입니다.

체인 상태 변경(stale 방지를 위한 revision 적용: 사용자가 도중에 체인을 수정하면 이전 전진 결과는 무효화됨) 시 activity 감사 행을 기록합니다(`emitTaskLLMTransition`, `task_llm.go:618`). kind는 `llm_switch`(자동 전환) / `llm_failover`(체인 소진) / `llm_switch`+mode=manual(사용자 수동 전환)입니다.

## 5. 5계층 재시도

동일한 일시적 장애에 대해 5개의 독립적인 방어선이 존재하며 각각 독립적으로 설정할 수 있습니다(`RetryRule` 시맨틱 통일: 횟수 0=내장 기본값, -1=비활성화, >0=사용자 지정; 간격 0=지수 백오프, >0=고정 밀리초, `db/llmretry.go:20`; 해석 우선순위: 프로필 오버라이드 → 전역 정책 `llm_retry_policy` → 내장 기본값, `sameProviderRetryPolicy`, `task_llm.go:414`):

| 계층 | 적용 범위 | 내장 기본값 | 구현 |
| --- | --- | --- | --- |
| connect (연결) | SDK 내부, 스트림 시작 전(리셋/타임아웃/429/5xx) | 3회, 지수 상한 8s | `llm.Config.MaxRetries` |
| empty (빈 응답) | SDK 내부, 완료되었으나 content block 0개(openai 포맷 전용) | 2회 | `llm.Config.EmptyResponseRetries` |
| stream (동일 provider 안전 윈도우) | 본 프로젝트, 출력 전달 전 스트림 끊김/과부하/스트림 내 429 | 2회, 0.5s 시작 지수 상한 4s | `streamTaskLLM` 재실행 루프 |
| breaker (서킷 브레이커 쿨다운) | llmpool, 요청 간 공유 | 소프트 차단 3회 + 1/5/30min | `llmpool.Registry` |
| intent (의도 재실행) | engine, model_error 종료 후 의도 전체 | 2회, 고정 3s | `runIntent` 재시도 루프 |

계층을 나눈 이유: SDK는 "200 응답을 받기 전"까지만 책임지며, 일단 스트림이 시작된 뒤 도중에 끊기면 재시도하지 않습니다. 이를 stream 계층이 보완하며, `isRetryableStreamError`(`task_llm.go:431`)는 할당량(체인에 위임), 컨텍스트 초과(harness 압축에 위임), 확정적 4xx를 제외합니다—**재시도 가능 여부의 기준은 "동일 실패에 대한 재실행이 의미가 있는가"입니다**.

## 6. 요청 녹화 데코레이터 (llmrec)

`llmrec.Recorder`는 각 provider 바깥을 감싸며(`llmrec/llmrec.go:118`), 매 호출마다 두 행을 기록합니다:

- **경량 계측 행**(`llm_usage` 테이블): **녹화 스위치와 무관하게 항상 기록합니다**—설정 페이지의 토큰 통계를 구동하므로 실패하거나 중단된 호출까지 포함해야 정확히 집계됩니다(`recordUsage`, `llmrec.go:267`).
- **상세 트레이스 행**(`llm_records` 테이블, 전체 요청/응답 포함): `llm_record` 설정 스위치로 제어합니다. 정규화된 뷰 외에도 **원시 wire 패킷**을 함께 담습니다. `llmrec.Capture`가 ctx에 부착되어 실제 바이트를 볼 수 있는 `quotaAwareTransport`에서 채워집니다. norma 내부에서 직접 body를 구성하고 SSE를 디코딩하므로 Recorder가 보는 것은 이미 디코딩된 뷰이며, 운영 게이트웨이를 디버깅할 때는 오직 wire 바이트만이 ground truth입니다. norma의 연결 재시도로 인해 한 번의 Stream에서 여러 번의 HTTP 시도가 발생할 수 있으며, 각 시도의 상태 코드와 body를 개별 보존합니다(버려진 시도야말로 속도 제한/게이트웨이 장애 진단의 핵심입니다, `llmrec/capture.go:23`).

usage 합산 세부 사항: Anthropic 계열은 토큰 정보를 두 이벤트로 나누어 보냅니다—`message_start`는 입력 측만, `message_delta`는 출력 측만 담고 있으므로 반드시 `Usage.Add`로 합산해야 하며, 그대로 덮어쓰면 입력 토큰이 0으로 지워집니다(`llmrec.go:189-209`).

Recorder는 프로필마다 각각 감싸므로 **실패한 시도도 해당 프로필 명의로 귀속됩니다**(`server/llmpool.go:60` 주석 참조).

## 7. 세션 헤더 / 프록시 / 429→402 정규화

- **세션 헤더**: `session_header_key`가 비어 있지 않으면 매 요청에 사용자 지정 HTTP 헤더를 추가하며, 값은 현재 세션 id입니다(ctx에서 `transcript.SessionIDFrom`으로 조회, `agent/provider.go:338-347`). session-id 기반으로 프롬프트 캐싱이나 스티키 라우팅을 수행하는 게이트웨이(예: opencode zen은 이 헤더가 없으면 즉시 400 반환)를 위한 기능입니다. 값이 provider가 아닌 요청 ctx에 부착되므로 하나의 공유 provider에서도 세션별로 서로 다른 헤더 값을 보낼 수 있습니다.
- **User-Agent**: `user_agent`가 비어 있지 않으면 모든 모델 요청의 UA를 교체합니다(`agent/provider.go:377-384`). 기본값(빈 값)은 SDK/Go의 `Go-http-client/1.1`을 유지하며, 일부 게이트웨이/WAF는 이 기본 시그니처를 즉시 차단합니다. 설정 페이지에서는 두 그룹의 템플릿을 제공합니다: **코딩 도구**(Claude Code, Codex CLI, Gemini CLI, OpenCode, Zed, GitHub Copilot, Roo Code, Kilo Code—이들의 UA는 `도구명/버전 (플랫폼; 아키텍처) 터미널` 또는 `도구명/버전 sdk/... runtime/...` 형태로 브라우저와 완전히 다름)와 **브라우저**(Chrome/Safari/Edge/Firefox 등), 그리고 직접 입력도 가능합니다. 주입 지점이 `quotaAwareTransport`이므로 SDK의 연결 재시도, 빈 응답 재시도 및「연결 테스트」「모델 불러오기」요청에도 모두 적용되며 프로필 저장 즉시 반영됩니다. 저장 경로에서 CR/LF를 거부하고(`server/server_mgmt.go`), transport 측에서도 제어 문자를 공백으로 치환해 DB 직접 수정을 통한 검증 우회를 막습니다.
- **프록시**: `proxy`는 http/https/socks5를 지원하며, **빈 값 = 직접 연결이며 `*_PROXY` 환경 변수로 폴백하지 않습니다**(`agent/provider.go:400-419`, 명시적으로 `transport.Proxy=nil` 설정). LLM 출구는 사용자가 명시적으로 설정하는 경계이므로 환경 변수 때문에 의도치 않게 우회되어서는 안 됩니다. 이는 타깃 트래픽용 전역 출구 프록시(`m.ProxyAddr`)와는 완전히 독립된 경로입니다.
- **429→402 정규화**: `quotaAwareTransport`가 429 응답을 가로채어 body가 `IsQuotaExhaustedMessage`에 일치하면 상태 코드를 402로 바꿔 반환합니다(`agent/provider.go:364-379`). SDK의 재시도 루프가 모든 429를 일시적 오류로 취급하기 때문입니다. 정규화하지 않으면 잔액 부족 프로필이 헛된 재시도를 다 소진한 뒤에야 전환되지만, 402로 변환하면 작업 라우터가 즉시 페일오버하며 분류 및 감사를 위해 원본 body도 보존합니다. 단순 읽기가 아닌 tee 방식을 사용합니다: 200 응답은 계속 스트리밍해야 하는 SSE이고, 429 분기에서 읽은 body는 tee를 통해 Capture에 기록됩니다.

## 8. 토큰 계측 귀속

귀속은 세 계층의 정보를 조합해 결정됩니다:

1. **세션 id 파싱**(`parseSession`, `llmrec.go:90`): `exp<N>-planner` / `exp<N>-worker-i<의도>` / `exp<N>-goals` / `conv-<id>` 등 문자열 안에 exploration id와 역할이 모두 들어 있습니다. 작업 등록 id는 task runtime이 `llmrec.WithTaskID`로 ctx에 명시적으로 부착합니다(파싱된 id와 다를 경우 명시적 값을 우선).
2. **Lane 오버라이드**: 표준 세션을 거치지 않는 호출(폴백 심판 등)은 `llmrec.WithWorker(ctx, "judge")`로 lane을 명시적으로 변경해 설정 페이지에서 심판 소모량을 별도로 확인할 수 있게 합니다(`server/intercept.go:51`).
3. **두 개의 장부**: `llm_usage`(호출당 1행, profile/lane/model별 집계, 설정 페이지 뷰)와 `activity.kind='result'`(실행당 1행, 작업 페이지 뷰). 작업 측 통계는 worker#N이 아니라 **의도(intent)** 기준으로 집계합니다(`TokenStatsBySession`, `db/exploration.go:1445`)—worker 슬롯은 재사용될 수 있으므로 재시도/재할당이 같은 행에 귀속되어야 하기 때문입니다.

## 9. 유지보수자 주의사항

- 새로운 LLM 호출 경로(새 에이전트/새 심판 등)를 추가할 때는 반드시 동일한 `llm.Provider` 해석 체인을 거쳐야 하며(속도 제한/서킷 브레이커/녹화 공유), 이를 우회해 자체 HTTP 클라이언트를 만들지 마십시오. 목표 분해 기능도 이 때문에 provider를 호출자 주입 방식으로 변경했습니다(`agent/goals.go:81` 주석).
- "페일오버/재시도를 해야 하는가"를 판단할 때는 먼저 자문하십시오: **이번 실패를 다른 모델에서 재실행할 때 출력이나 부수 효과가 중복되는가?** 그렇다면 상위로 예외를 던져야 하고, 그렇지 않을 때만 전환이 허용됩니다. 이것이 5계층 전체를 관통하는 일관된 기준입니다.
- 할당량 판정 문구(`IsQuotaExhaustedMessage`)를 수정할 때는 반드시 "좁게 잡는" 방향을 유지하십시오. 일반 속도 제한을 잔액 부족으로 오판하면 무의미한 로테이션으로 체인의 모든 키를 태워버립니다.

## 10. 네이티브 비전 (이미지 입력)

**기능 판정**(`llmpresets.ResolveVisionStored`)은 아래 순서로 해석되며, 결과는 요청 측 가드와 설정 페이지 UI에 동시에 사용됩니다(둘은 반드시 동일 출처여야 함):

1. 사용자 3상태 설정 `llm_profiles.vision_mode`: `''`=자동 / `on` / `off`(`profile` 출처, 최우선);
2. 탐침 캐시: `vision_probe`(`on`/`off`)이며 `vision_probe_sig`가 현재 `format|base_url|model` 핑거프린트와 일치(`probe` 출처);
3. 프리셋 모델 항목의 명시적 `ModelEntry.Vision`(`preset`);
4. 모델명 휴리스틱(`*-vl`, `vision`, `claude-3/4/5`, `gpt-4o/4.1/5`, `gemini-*`, `glm-4v`, `qwen*vl*`, `pixtral/llava/internvl` 등; `o1-mini/o3-mini` 제외, `name`);
5. 기본값 **꺼짐**(`default`)—텍스트 전용 모델로 나가는 요청에는 이미지가 포함되지 않으며 구버전과 바이트 단위로 동일합니다.

**요청 측 가드**(`agent.VisionGuard`): 꺼져 있을 때는 모든 image 블록(`tool_result` 내장 포함)을 재귀적으로 `[图片已省略：…]`로 치환합니다. 켜져 있을 때는 단일 요청당 최근 6장만 유지하고 이전 이미지는 플레이스홀더로 바꿉니다. 가드는 server 측에서 `llmrec.Wrap` **바깥**을 감싸므로(`providerForProfileEffort`) 감사 테이블에는 실제로 전송된 바이트가 기록됩니다. `llmrec`은 DB 저장 전 `image` 블록의 base64를 제거하며(작은 이미지 포함, `llmrec/llmrec.go:scrubImageB64`), transcript 디스크 저장 시 이미지 제거는 Norma v0.4.5가 담당합니다.

**view_image**(`agent/tools_image.go`): 읽기 전용 도구로, 경로는 `codeAuditResolve` + `EvalSymlinks`를 거쳐 작업 디렉터리 안으로 제한됩니다. 매직 바이트로 png/jpeg/gif/webp를 판별하며, 장당 ≤5MB, 1회 ≤4장, 총량 ≤10MB 제한이 있습니다. 「텍스트 헤더 + image 블록」을 반환하며 텍스트 헤더에는 이미지가 타깃/외부 출처이며 데이터로만 취급해야 함을 명시합니다. worker / mainagent 도구 목록과 비전이 켜진 chat 도구 세트에 등록되며, 비전 미지원 프로필에서 호출 시 조치 가능한 안내 에러를 반환합니다(설정 페이지에서 비전을 자동/지원으로 설정하고「비전 테스트」클릭).

**「비전 테스트」와 자동 탐침**(`server/vision_probe.go`, `POST /api/llm/vision-probe {profile_id}`): 64×64 순수 빨간색 PNG를 보내 색상을 묻고, 응답에 `红`/`red`/`crimson`이 포함되면 통과합니다(`max_tokens=64`, `thinking=disabled`, 30s 타임아웃). 주의할 함정 두 가지: `SessionHeaderKey`가 설정된 게이트웨이에는 일회성 session id를 붙여야 하며(없으면 400), `Provider.Complete`의 두 번째 반환값은 **본문이 아니라 stopReason**이므로 반드시 `msg.Text()`만 참조해야 합니다. 설정 저장 후 자동 모드이면서「미테스트/핑거프린트 변경」상태이면 백그라운드에서 1회 보완 테스트를 실행합니다(동일 프로필 동시 저장 중복 제거, 네트워크/게이트웨이 오류는 DB에 기록하지 않음, 기동 20초 후 기존 프로필 순차 보완 테스트, `ARTEX_VISION_AUTOPROBE=0`으로 비활성화 가능).

**MCP 이미지**: `mcphttp`의 `content[type=image]`를 더 이상 버리지 않고 `llm.ImageBase64Block`으로 변환하며(1회 최대 4장, base64 ≤7MB), `[工具返回 N 张图片]` 텍스트를 덧붙입니다. 텍스트는 기존대로 `<UNTRUSTED_TOOL_OUTPUT>` 경계를 거치고 이미지 블록은 원본 그대로 유지됩니다.
