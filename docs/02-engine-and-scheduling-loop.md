# ARTEX 설계 문서 02: 엔진과 스케줄링 폐루프

> v0.3.15 코드에서 재구축함(원본 설계 문서 유실). 본 문서는 `server/engine.go`, `server/engine_timeout.go`, `server/manager.go`, `server/goals.go`, `agent/planner.go`, `agent/worker.go`, `agent/goals.go` 등의 구현을 역추적해 정리했습니다.

**이 문서에서 다루는 내용**: 엔진은 이벤트 기반의 폐루프(closed loop)입니다. 그래프가 변경되면 즉시 `planner`를 깨우고, `planner`는 의도(intent)를 `frontier`에 발행하며, `worker`가 의도를 가져가 실행하고 결과를 기록하면, 그 기록이 다시 다음 라운드를 트리거합니다. 이 과정은 목표가 하나씩 증명되거나 예산/타임아웃으로 종료될 때까지 반복됩니다. 이런 구조를 택한 이유는 침투 테스트의 진행 속도가 본질적으로 불균일하기 때문입니다. 어떤 방향은 초 단위로 결론이 나지만, 어떤 익스플로잇 체인은 선행 사실(fact)을 기다려야 합니다. 폴링 방식 스케줄링은 비용을 태우며 공회전하거나 반응이 느려집니다. 본 문서는 깨우기(wakeup) 메커니즘, `planner`/`worker`의 책임 경계와 불변식, 의도 상태 머신의 모든 전이 경로, 일시정지/취소/삭제/타임아웃의 각 종료 처리, 그리고 `worker` 간 "실행 과정 단위"의 정보 교환을 다룹니다.

## 1. 이벤트 기반 깨우기: notify + debounce + 하트비트

태스크마다 하나의 `Task`(`server/manager.go:29`)가 있으며, 용량 1의 `notify` 채널을 보유합니다. 모든 그래프 변경 진입점(worker 완료, finding 보고, 사용자의 목표/힌트 추가 또는 의도 삭제 등)은 논블로킹으로 `t.Notify()`(`server/manager.go:1751`)를 호출하고, 이벤트 유형에 따라 `pendingTriggers`에 구조화된 이벤트(`NotifyDone`/`NotifyFinding`/`NotifyGoal`/`NotifyHint`/`NotifyCancelled`/`NotifyGoalDeleted`/`NotifyGoalEdited`, `server/manager.go:1762-1851`)를 기록합니다.

`planner` 루프(`server/engine.go:800`)는 두 가지 신호로 깨어납니다.

- **에지(Edge)**: `t.notify`가 `runRound("edge")`를 트리거.
- **하트비트(Heartbeat)**: `heartbeat` 타이머가 `plan_heartbeat_seconds` 주기로 `runRound("heartbeat")`를 트리거—데드락 안전망 역할을 하며, 실행 중인 의도를 순찰(장시간 진전 없으면 `steer_work`로 방향 교정, 방향 자체가 틀렸으면 `kill_work`로 손절). 하한은 600초(`db/tasks.go:83`).

`runRound`는 먼저 **debounce(800ms, `NewEngine` 기본값)**를 적용해 한 번에 몰린 여러 `notify`를 단일 기획 라운드로 병합합니다. 이어서 게이트를 차례로 통과합니다: planner 미준비 → 즉시 반환(LLM 설정 완료 후 자동 복구), paused / deleting / 종료 상태 / settling / goalless(open goal이 없을 때의 종료 여부는 frontier 소진 여부로 결정, `server/engine.go:845-858`)를 모두 통과한 뒤에야 `beginTaskOperation`으로 실행 중 카운트에 산입하고 실제로 `planner.Plan`을 호출합니다.

```mermaid
sequenceDiagram
  autonumber
  participant EV as 그래프 변경 debounce(800ms)
  participant P as planner(매 라운드 새 세션)
  participant FR as frontier(open intent 큐)
  participant W as worker ×N
  participant DB as 이중 그래프 + activity

  EV-->>P: 깨우기(에지/하트비트)
  P->>DB: 상황 조회(graph_overview 프리페치 후 이번 라운드 user 입력에 결합)
  P->>FR: add_intent로 0..4개 의도 발행(asset_ids/parent_ids 포함)
  Note over P,FR: 대부분 라운드는 0개 발행—새 방향이 없으면 종료
  W->>FR: claimNext: Frontier(20) 순차 CAS open→running
  W->>DB: 의도의 asset_ids 원본 자산을 조회해 system에 주입
  W->>W: 실제 도구 실행(Bash/HTTP/WebFetch 전 과정 기록 프록시 경유)
  W->>DB: 발견 즉시 fact/asset/finding 기록 + 스텝별 activity 기록
  W-->>EV: NotifyDone(intent_id) → 1로 복귀(폐루프)
```

**첫 라운드 트리거 중복 제거**(`server/engine.go:772-776`): 시드(seed) 의도가 있는 태스크에서는 시드가 이미 worker에 의해 `running`으로 선점되었을 수 있습니다. 따라서 `open` 개수만 세지 않고 `HasActiveIntent()`(`open` **또는** `running`, `db/exploration.go:1155`)로 판정해 worker 선점과의 레이스 컨디션 및 불필요한 추가 기획 라운드를 방지합니다.

## 2. 태스크 시작: launchTask → 목표 분해 → engine.Run

모든 생성 경로(HTTP `createTask`, 오케스트레이션 `spawn_task`)는 `launchTask`(`server/goals.go:28`)를 공유합니다: 루트 자산 시딩 → (선택적) 시드 의도 → `admitTask(bootstrap)`. `admitTask`는 **유일한 진입 통제 경로**(`server/goals.go:99`)입니다. 동시 실행 상한이 켜져 있을 때 상한 도달 / LLM 미준비 / 먼저 대기 중인 태스크 존재 시 영속 FIFO 큐에 대기시킵니다(`queued_at` 나노초 정렬로 같은 초에 생성되어도 FIFO 보장). 그렇지 않으면 `startAdmittedTask`가 먼저 **0번째 라운드 목표 분해**(`startTaskEngine`, `server/goals.go:42`)를 실행합니다. `DecomposeGoalsWithProvider`(`agent/goals.go:110`)가 LLM으로 목표 텍스트를 검증 가능한 goal 노드로 분해해 DB에 저장(`set_goals`)하고, 동시에 운영 제약(`set_constraints`)과 테스트 범위(`add_task_scope`)를 추출합니다. **분해가 완료된 뒤에야 `engine.Run`을 시작**해 planner가 goal보다 먼저 실행되는 레이스를 막습니다.

LLM이 아직 준비되지 않아도 태스크 생성은 가능합니다. 루프는 기동된 채 설정이 유효해질 때까지 대기합니다. 종료/일시정지된 태스크의 재개는 `admitTask(resume)`를 거치며, 대기열에 있던 `bootstrap` 모드는 유지되어(`queue_mode`) 재개 후에도 목표 분해가 누락 없이 수행됩니다.

## 3. planner: 유일한 의도 생성자 + 깨우기 간 공유 todolist

`planner`는 **시스템에서 유일하게 합법적인 의도 생성자**(`agent/planner.go:23`)이며, 깨어날 때마다 기억이 없는 **완전히 새로운 세션**으로 시작합니다. 무상태 세션에서도 안정적으로 전진할 수 있게 해 주는 두 가지 메커니즘이 있습니다.

1. **상황 프리페치(Pre-fetch)**: `graph_overview` 반환값을 이번 라운드의 user 입력에 직접 결합하고(`renderGraphOverview`, `agent/planner.go:287`), 트리거 이벤트(어떤 의도가 끝났고 어떤 결론과 fact id를 냈는지, 누가 finding을 보고했는지, 사람이 무엇을 추가했는지)를 맨 앞에 붙입니다(`renderTriggers`, `agent/planner.go:173`). system prompt에는 정적인 기획 본문만 남겨 **매 라운드 동일하게 유지함으로써 프롬프트 캐싱 효율을 극대화**합니다.
2. **깨우기 간 공유 todolist**(`Planner.todoFor`, `agent/planner.go:108`): exploration마다 `TodoStore`를 하나씩 유지해 깨우기 간에도 상주시킵니다. 직렬 익스플로잇 체인(인젝션 지점 → 자격 증명 → 측면 이동 → 권한 상승)을 한 번 기록해 두고, 이후 매 라운드에서는 "선행 단계가 완료되고 의존하는 fact가 이미 존재하는" 단계에 대해서만 의도를 발행하며 `TodoWrite`로 목록을 갱신합니다. 이를 통해 한꺼번에 병렬 발행해 하위 단계가 아직 없는 선행 결과를 못 찾아 공회전·중복 실행되는 문제를 방지합니다.

planner의 산출 규율은 프롬프트에 명시되어 있습니다(`agent/planner.go:298`). **하드 하한선**: 목표가 미달성이고 `open`/`running` 의도가 하나도 없을 때는 반드시 최소 1개의 의도를 발행해야 합니다(그렇지 않으면 태스크가 교착됨). 그 외의 경우 0개 발행은 정상 결과이지만 이유(이미 커버됨 / 의존성 대기)를 밝혀야 합니다. 중복 제거는 주로 `summary`와 `open`+`running`+`recent_done`을 대조해 수행하며, `done` 의도는 "실질적인 새 메커니즘"이 등장했을 때만 재발행합니다. `exhausted`/`blocked`는 trace로 실제 어디까지 진행됐는지 확인한 뒤 이어서 발행 / 재발행 / 접근법 변경을 결정합니다. 한 라운드에 최대 4개 의도를 단일 `add_intent`로 일괄 제출합니다.

**목표 판정** 또한 planner의 핵심 책임입니다. 하나씩 `prove_goal(goal_id, evidence_id)`로 증명하며, 정량 검수(커버리지, flag 개수 등)는 반드시 실측값을 대조해야 하고 성급한 완료 처리는 엄금합니다. 마지막 goal이 `met` 상태가 되면 엔진은 `SetTaskStatus("done")`을 호출하고 `cancelExec(AbortGoalMet)`으로 실행 중인 worker를 취소합니다(`server/engine.go:886-894`).

## 4. frontier 의도 큐와 worker 선점

`frontier`는 `exploration_nodes` 중 `kind='intent' AND state='open'`인 행들이며, `priority DESC, id ASC`(동일 우선순위 FIFO) 순으로 정렬됩니다(`Frontier`, `db/exploration.go:1136`; 부분 인덱스 `idx_expnodes_frontier` 지원). worker 루프(`server/engine.go:916`):

```
루프: paused/settling/종료 상태 → 1s 대기 후 계속
  → claimNext: Frontier(20)를 순차적으로 ClaimIntent 시도(CAS open→running, owner=work#N)
  → 선점 성공 → runWorkerStep → runIntent
  → 선점 실패 → sleep 800ms 후 재시도
```

CAS 선점은 **하나의 의도에 동시에 최대 하나의 worker만 배정**됨을 보장합니다. 재시작 후 남아 있던 `running` 의도는 `ResetRunningIntents`가 일괄적으로 `open`으로 되돌립니다(`db/exploration.go:312`, worker는 transcript에서 이어서 실행하므로 재개방이 안전함). 사용자가 `paused` 의도에 메시지를 보내면 `runDetachedIntent`(`server/engine.go:1171`)를 타는데, 풀 외부의 독립 고루틴에서 **CAS `paused→running`**으로 즉시 이어 실행합니다(`open`을 거치지 않으므로 풀이 가로채지 못함). 풀 슬롯을 차지하지 않고 사용자에게 즉각 응답합니다.

## 5. worker 실행과 쓰기(write-back): 완료 즉시 종료

worker는 의도를 **하나** 맡아 완료하고 발견 내용을 두 그래프에 기록한 뒤 즉시 종료합니다(`agent/worker.go:23`). 세 가지 책임 경계가 system prompt에 명시되어 있습니다: 새로운 방향을 만들지 않는다(단서는 fact summary에 적어 planner에게 넘김), 다른 의도를 수행하지 않는다, 기록(write-back)한 것만 인정된다. 의도 자체는 **system prompt에 배치**되며(기동 지시 및 앵커 자산 원본 데이터 포함, `agent/worker.go:384-420`), system은 매 실행마다 다시 조립되므로 컨텍스트 압축으로 절대 날아가지 않아 긴 실행에서도 의도가 항상 유지됩니다. 전역 상황 overview는 user 메시지로 내려 배치합니다(약간의 지연/stale 허용).

쓰기 3종 세트(`tsx.WorkerTools()`, `agent/tools_insert.go:644`):
- `insert_assets` → 자산 그래프(자산 인터셉트 게이트 경유, 04편 참고);
- `record_fact` → 탐색 그래프(**의도당 1건 요약**, `evidence`/`confidence` 포함, 부정 결론도 기록);
- `report_finding` → 탐색 그래프 + `findings` 테이블(실제 트리거로 PoC 확보 필수, 단순 핑거프린트 매칭은 불인정).

매 스텝 실행은 `emitActivity`를 통해 activity로 기록됩니다(저장 및 SSE 브로드캐스트 단일 지점, `server/engine.go:640`). 쓰기 실패 시 3회 재시도하며, 그래도 실패하면 조용히 버리지 않고 **명시적으로 로그를 남깁니다**(FK 현장 진단 `ExplorationDiag` 포함). finding이 DB에 저장되면 즉시 planner를 깨웁니다(`NotifyFinding`으로 finding 컨텍스트와 함께 중간 깨우기).

## 6. 의도 상태 머신의 모든 전이 경로

`runIntent`(`server/engine.go:982`)는 유일한 실행 + 정산 지점입니다(풀 경로와 사용자 메시지 경로 공용). 종료 상태 분기는 순서대로 판정되며, 오래된 상태가 덮어쓰지 않도록 **모두 CAS**(`CompareAndSetIntentState`, `db/exploration.go:363`)로 처리합니다.

| 상황 | 종료 상태 | 설명 |
| --- | --- | --- |
| 정상 완료 | `done` | worker가 `ReasonCompleted` 반환 |
| 실행 오류 (할당량 외) | `blocked` | LLM/네트워크 장애로 사실상 탐색 실패 |
| 스텝 상한 도달 / 실행 타임아웃 | `exhausted` | 절반쯤 탐색하다 중단되어 일부만 기록됨—planner가 이미 커버된 것으로 오인해 건너뛰지 않고 다른 각도를 시도하도록 구분 |
| LLM 체인 소진 | `blocked` + `blocked_reason=llm_quota_exhausted` | 사용자가 체인을 저장/초기화하면 `ReopenIntentsByBlockedReason`으로 일괄 재개방 |
| 태스크 일시정지 | **`open`으로 복귀** (비종료 상태) | resume 후 다시 선점되며, worker는 transcript에서 이어 실행 |
| 마무리(settling) 단계 강제 취소 | `exhausted` | 타임아웃 마무리이므로 `blocked`로 오분류하지 않음 |
| 태스크 이미 종료 상태 | `stopped` | 완료 후 취소된 마무리 실행 |
| planner `kill_work` / 사용자 단일 의도 취소 | `stopped` (취소 시 먼저 `paused`로 park 후 정리) | 쓰기 없음, 자동 재선점 없음 |
| work 단위 pause / 사용자 단일 의도 일시정지 | `paused` | `ControlWork`가 worker의 쓰기 완전 중단까지 대기 후 반환 |
| 사용자 소프트 삭제 (임의의 선행 상태) | `deleted` + `delete_reason` | 노드와 계보 보존(`SoftDeleteIntent`) |
| 사용자 물리 삭제 | 물리 삭제 | `CancelIntent` 독점 캐스케이드 삭제 |

종료 시에는 예외 없이 `NotifyDone(intent_id)`로 planner를 깨웁니다. **`model_error`로 종료된 의도는 최대 2회, 3초 간격으로 추가 재실행**(`server/engine.go:71-75`)해 provider 회복 시간을 줍니다. 단, 의도가 여전히 현재 work 소유이고 태스크가 일시정지/종료/마무리 상태가 아닐 때만 적용되며, 할당량 오류로 이미 태스크 LLM 커서가 다음으로 넘어간 경우에는 재실행하지 않습니다(예비 모델에서 전체 의도를 재실행해 중복 부작용이 생기는 것을 방지).

```mermaid
stateDiagram-v2
  [*] --> open: add_intent
  open --> running: worker CAS 선점
  running --> done: 완료
  running --> blocked: 오류 / LLM 체인 소진
  running --> exhausted: 스텝/시간 예산 소진
  running --> stopped: kill_work / 태스크 종료 상태
  running --> paused: 단일 의도 일시정지
  running --> open: 태스크 일시정지(큐 복귀, 이어 실행)
  running --> deleted: 사용자 소프트 삭제
  paused --> running: 사용자 메시지(풀 외부)/재실행
  blocked --> open: 재실행/LLM 체인 초기화
  exhausted --> open: 재실행
  deleted --> [*]
```

## 7. 일시정지 / 재개 / 취소 / 삭제

- **태스크 일시정지**: `Engine.Pause`가 `paused`를 설정하고 `cancelExec`을 호출해 실행 중인 planner/worker의 exec ctx를 취소합니다(`server/engine.go:178`). 실행 중이던 worker는 pause 원인을 감지해 의도를 `open`으로 되돌립니다. `execContextFor`는 paused 기간 동안 **이미 취소된 상태의 ctx**를 발급해 선점→실행 간 레이스 컨디션을 막습니다(`server/engine.go:324`). Resume 시 paused를 해제하고 Notify로 새 기획 라운드를 깨웁니다.
- **단일 의도 제어**: `ControlWork`(pause/cancel, `server/engine.go:427`)는 `workExecution{cancel, done}`을 등록하고 `detachWork`의 `done` 신호로 worker가 쓰기를 완전히 멈췄음을 확인한 뒤에야 반환해 의도 삭제 정리와의 레이스를 방지합니다. 취소 경로는 먼저 의도를 `paused`로 park한 뒤 API 측에서 취소 정리를 수행하므로, HTTP 연결이 끊겨도 유령 `running` 행이 남지 않습니다.
- **planner 방향 교정/손절**: `SteerWork`가 메시지를 큐(`steerBox`)에 넣으면, worker의 `steerHooks.PreToolUse`가 다음 도구 호출 직전에 큐를 비우고 **해당 호출을 차단**한 뒤 메시지를 피드백으로 모델에 주입해 다시 계획하게 합니다—프로세스를 죽이지 않습니다(`server/engine.go:493/531`).
- **삭제**: `BeginDelete`가 원자적으로 장벽을 세워(`deleteMu` 하에 `paused` + `deleting`) 이미 진입한 writer는 모두 `inflight`에 반영되고 후속 진입은 차단됩니다. 데이터 정리 후 `StopTask`가 태스크 레벨 runtime ctx를 취소하고 모든 고루틴 종료를 대기한 뒤 메모리 상태를 항목별로 정리합니다(`server/engine.go:187/247`).

## 8. 태스크 레벨 타임아웃 마무리 시퀀스

`timeout_seconds`가 지정된 태스크는 **절대 월클럭(wall-clock)**을 사용합니다. 최초 실제 실행 시 `stampFirstRun`이 `first_run_at`/`deadline_at`을 기록합니다(`server/engine_timeout.go:96`, 프로세스 내 최초 1회만 기록). 이후 흐름은 다음과 같습니다.

```mermaid
flowchart TB
  A["deadlineCoordinator 시각 도달"] --> B["① markSettling (최초 호출만 유효)"]
  B --> C["② 신규 의도 발행 중단 / 일반 깨우기 폐기<br/>worker 선점 중단, planner는 notify 무시"]
  C --> D{"④ inflight 0 대기 (grace 300s)"}
  D -->|타임아웃| E["강제 cancel(AbortSettleDrainTimeout)<br/>마무리 감지 분기에서 exhausted로 분류"]
  D -->|배출 완료| F["⑤ 최종 라운드 planner<br/>(독립 ctx로 pause/cancel에 중단되지 않음,<br/>Final에 타임아웃 마무리 문구 주입, 의도 발행 없이 목표 판정만 수행)"]
  E --> F
  F --> G["⑥ SetTaskStatusGuarded로 종료 상태 확정<br/>모든 목표 met→done / 미달성 목표 존재→timeout<br/>목표 없는 태스크는 최종 라운드 met 판정 (최초 종료 상태 기록자 승리)"]
```

run 레벨과 태스크 레벨의 월클럭은 `clampMaxDuration`(`agent/taskclock.go`)으로 클램핑됩니다. worker의 `MaxDuration`은 `min(자체 예산, deadline까지 남은 시간)`으로 설정되며, 시각이 도래하면 SDK가 실행 중인 도구를 중단하고 그 자리에서 마무리 단계로 진입합니다(`Settlement` 프롬프트가 이미 파악한 내용을 먼저 기록한 뒤 한 문장으로 요약하도록 지시, `agent/worker.go:154`)—중간에 끊겨도 사실을 잃지 않습니다. `timeout→running` 부활 경로는 `resetTimeoutRevival`(`server/engine_timeout.go:87`)이 이전 상태를 깨끗이 초기화합니다.

## 8-보충. 태스크 자동 종료 판정 기준 (v0.5.0)

타임아웃만이 유일한 출구는 아닙니다. 매 정규 기획 라운드가 끝날 때마다(`server/engine.go`의 `runRound`) 엔진은 다음을 수행합니다.

1. `facts / findings / tested assets`의 정확한 카운트를 집계(`db.CountExplorationProgress`).
2. `task_progress`에 기록(`round_no` fencing으로 지연/중복 라운드가 중복 누적되지 않도록 방지): 세 카운트 중 하나라도 증가하면 `idle_rounds=0`, 아니면 `+1`.
3. 순수 함수 `evaluateAutoFinish`(`server/auto_finish.go`)로 판정:
   - **`goal_met`**: planner가 목표 달성을 명시적으로 판정하고 `open+running 의도 = 0` → 즉시 `done`(추가 planner 라운드 실행 안 함).
   - **`auto_idle`**: `round ≥ min_rounds`이고 연속 `idle_rounds` 라운드 동안 무증가이며 실행 중인 의도가 없음.
   - **`auto_coverage`**: 커버리지 ≥ 임계값(기본 0=비활성)이고 최소 1라운드 무증가이며 실행 중인 의도가 없음.
   - **`auto_rounds`**: 최대 기획 라운드 수(기본 80, 0=무제한) 도달. 의도가 남아 있어도 종료 가능(먼저 drain 수행).
4. 마무리 동작은 **`runRound` 내부에서 실행하지 않음**: `task.pendingSettleReason`만 등록해 두고, `plannerLoop`가 이번 라운드의 `inflight`를 해제한 뒤 `settleTaskWithReason`을 호출합니다(settle의 drain이 자기 자신을 포함해 5분을 헛되이 기다리는 현상 방지).
5. 마무리 종료 상태는 목표 달성 여부에 따라 결정됩니다: 모든 목표 `met` → `done`, 미달성 목표 존재 → `timeout`(목표 없는 태스크는 최종 planner 라운드가 판정), 사유는 activity에 기록됩니다. 최종 planner는 타임아웃 문구가 아닌 `plannerAutoFinishDefault`를 사용합니다.

전역 설정(시스템 설정 페이지 「태스크 자동 종료」): `auto_finish_enabled`(기본 켜짐), `auto_finish_idle_rounds`(3), `auto_finish_min_rounds`(5), `auto_finish_coverage_pct`(0=꺼짐), `auto_finish_max_rounds`(80). 사용자가 메인 agent를 통해 새 목표/힌트를 추가하면 해당 라운드의 trigger가 idle 카운트를 0으로 초기화합니다. 일시정지/대기 중인 태스크는 판정하지 않으며, 재개 후에도 카운트는 유지됩니다. 종료 상태에서 부활할 때는 `ResetTaskProgress`로 처음부터 다시 시작합니다.

## 8-보충 2. 커버리지 귀속과 상황 경량화 (v0.4.27)

태스크 5 실측 데이터(12.1억 input / 66개 취약점 중 64개 pending / 엔드포인트 커버리지 30%)에서 도출된 수정 사항들입니다.

**1) `record_fact` 자동 앵커링 (커버리지 귀속)**. worker가 Bash `curl`로 대량 탐색한 뒤 `asset_ids` 없이 fact를 기록하면 커버리지 대조가 되지 않아 테스트하고도 미테스트로 남았습니다. 이제 모델이 앵커를 주지 않으면 `recordOneFact`(`agent/tools.go`)가 사실 텍스트에서 URL/호스트를 추출해 `AssetStore.ResolveHostAssets`(URL 정확/접두사, domain/root_domain)로 현재 태스크 자산을 역조회해 최대 6개까지 자동 앵커링합니다. 앵커는 provenance 엣지로서 커버리지 통계와 계보에만 영향을 주며 사실 본문은 바꾸지 않습니다. 모델이 `asset_ids`를 명시한 경우에는 개입하지 않습니다.

**2) 미테스트 자산 클러스터 정렬**. `ListUntestedAssetsWithSources`는 더 이상 `id` 순으로 정렬하지 않습니다. 정적 리소스(`js`/`css`/이미지/압축파일 등 확장자)는 맨 뒤로 내리고, 나머지는 「호스트 + 첫 번째 경로 세그먼트」 기준으로 클러스터링해 하나의 의도가 같은 클러스터의 엔드포인트 묶음을 한꺼번에 처리할 수 있게 합니다(태스크 5의 `/prod/prod-api`에는 동일 클러스터 69개가 존재).

**3) worker 상황 경량화**. worker 기동 시 `workerOverviewData`(`agent/tools.go`)를 사용하도록 변경해 `goals`/`hints`/카운트/최신 `findings`/`facts`/도구 목록/루트 태스크만 주입합니다. planner 전용인 `cold_digests`, 계보 `edges`, `TokenByIntent`, coverage CTE, `frontier`, `related_tasks`는 worker 대화에 일절 넣지 않습니다. worker가 전체 태스크 토큰의 76.8%를 차지하므로 고정 프리픽스를 1K만 줄여도 라운드 수만큼 효과가 증폭됩니다.

**4) 일시적 취소 재시도 + 의도 월클럭**. run 내부의 `context canceled`(provider 스트림 취소 등, 일시정지나 kill이 아닌 경우)를 `model_error`와 동일하게 취급해 백오프 재시도 2회 후에만 `blocked`로 떨어뜨립니다. `runIntent` 정산 시 `wall_ms`/`terminal`을 intent payload에 기록하고 `compactIntents`로 상황에 포함시켜 "이 방향이 얼마나 시간을 태웠는지"를 그래프에서 감사할 수 있게 합니다. 역할별 LLM 사용량 집계 조회는 `db.UsageByWorkerTask`를 사용합니다.

**5) 의도별 소프트 예산 및 중복 호출 차단 (v0.4.28, 동종 비교 P0 1차)**.
- 예산: `intentBudgetWatcher`(`server/engine_guard.go`)가 `runIntent`의 `emit` 외부를 감싸 activity의 누적 usage(`Input+Output`)를 읽고, `intent_budget_tokens`(기본 300만)에 도달하면 `SteerWork`로 마무리 알림을 1회만 주입합니다(프로세스는 죽이지 않음). 태스크 5 실측 기준 단일 의도 평균이 약 300만 input이며, 초과분은 대부분 공회전이었습니다.
- 중복 차단: `repeatTracker`(`engine_guard.go`)를 `steerHooks.PreToolUse`에 연결해 동일 도구 + JSON 정규화 기준 동일 입력 파라미터가 연속 3회 이상 반복되면 해당 호출을 차단하고 교정 피드백을 되돌려 줍니다. 동일 시퀀스는 최대 2회 차단 후 통과시켜 라이브락을 방지합니다. 두 기능 모두 settings에서 끌 수 있습니다.

**6) 도구 출력 축소 / 증거 원문 대조 검증 / 인젝션 경보 (v0.4.29, P0b)**.
- 출력 예산: worker `MaxToolOutputChars=12000`(SDK 전역 Capture가 디스크 저장 + 포인터 반환 담당).
- 증거 대조 검증: `runIntent`가 `agent.ToolOutputLedger`(`tool_result`의 Detail, 즉 모델이 실제로 본 텍스트)를 생성하고, `report_finding`이 `evidence`(20바이트 이상 행)를 행 단위로 대조해 3단계 출처 판정을 수행합니다. 기본값은 `warn`이며, `finding_evidence_verify=block` 설정 시 `critical`/`high`에서 출처가 0건이면 반려합니다. 구현은 `agent/tool_outputs.go` + `agent/tools.go`의 `addFinding` 참고.
- 인젝션 경보: `scanInjection`(`server/engine_guard.go`)에서 고정밀 시그니처가 탐지되면 `SteerWork`로 경고를 주입합니다(의도당 최대 3회). `tool_output_injection_guard`로 비활성화 가능.

## 9. worker 간 과정 단위 정보 교환

가치 있는 관찰 결과는 정식 fact로 작성되지 않은 채 다른 worker의 **실행 과정** 속에 남아 있는 경우가 많습니다. 이를 위해 worker는 교차 work 검색 기능을 가집니다(`tsx.WorkerTools()`, `agent/tools_insert.go:653`).

- `search_all_worker_traces(q)`: 현재 태스크 내 **다른** work들의 activity를 키워드로 검색(`ActivityTraceSearchExcluding`이 자기 자신의 의도 스텝을 자동 제외, `db/exploration.go:1930`), 매칭 항목에 `intent_id` 포함.
- `get_worker_trace(intent_id, [step_ids])`: 특정 work를 지정해 스텝 요약을 나열하거나 id별로 **전체 detail** 조회(`ActivityByIDs`).
- `node_detail(id)`: 노드 id를 확보한 뒤 상세 정보 조회.

정보는 worker 간에 "실행 과정" 단위로 흐르지만 경계는 유지됩니다—각 worker는 여전히 자신이 선점한 의도 하나만 수행합니다. **읽기 경계에는 전용 종료 상태 보호가 적용됩니다**: 상속 시나리오(연관 태스크)의 trace 읽기는 모두 `ForTerminalIntent` 변형을 사용해 "의도가 종료 상태인지" 판정과 행 읽기를 단일 SQL에 묶습니다(`db/exploration.go:1517/1638/1790`). 원본 태스크에서 의도가 재개방되는 순간에도 새로 실행 중인 궤적이 누출되지 않으며, `thinking`/`usage` 행은 절대 외부에 노출되지 않습니다.

## 10. 공회전 턴 이어달리기

모델이 본문도 도구 호출도 없이 사고(thinking)만 출력한 턴은 harness가 자연 종료로 처리해 버려, 끝나지 않은 의도가 중도에 끊깁니다. `steerHooks.Stop`이 thinking-only 턴을 감지하면 프롬프트를 그대로 재전송해 다시 생각하게 하는 대신, 기존 사고를 이어받아 진행하라는 이어달리기 지시를 주입합니다. 상한은 `defaultEmptyTurnNudges=2`(`server/engine.go:531-620`)입니다. 주의할 점은 이 한도가 **의도당 총량**이며 `model_error` 재실행 루프 바깥에 위치한다는 것입니다(재실행해도 초기화되지 않음). harness 자체의 `stopHookActive`가 이미 "연속 공회전은 1회만 밀어줌"을 제한하고 있고, 이 게이트는 "도구 → 공회전 → 밀기 → 도구 → 공회전" 같은 병적 루프가 예산을 고갈시키는 것을 막아 줍니다.

## 11. 유지보수자 빠른 참조

| 변경 지점 | 위치 |
| --- | --- |
| 새 기획 트리거 이벤트 추가 | `manager.go` `Notify*` + `planner.go` `TriggerEvent`/`renderTriggers` |
| 새 의도 종료 상태 추가 | 스키마 `ck_node_state` + 엔진 `runIntent` 분기 + planner 프롬프트의 state 시맨틱 |
| 깨우기 주기 변경 | `NewEngine` debounce / `plan_heartbeat_seconds` |
| 타임아웃 시퀀스 변경 | `engine_timeout.go` 상수 + `settleTask` |
| worker 도구 추가 | `tools*.go` + `WorkerTools()` (인터셉트 도구 화이트리스트 기본 세트도 함께 확인) |
