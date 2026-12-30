# ARTEX 설계 문서 01: 이중 그래프 아키텍처 (자산 그래프 + 탐색 그래프)

> v0.3.15 코드에서 복원된 문서입니다(원본 설계 문서 유실). 본 문서는 `db/schema.sql`, `db/assets.go`, `db/exploration.go`, `db/digest.go`, `agent/tools_insert.go` 등의 구현을 바탕으로 역추론하여 작성되었습니다.

**이 문서의 핵심 내용**: ARTEX는 한 번의 침투 테스트에 필요한 모든 상태를 서로 독립된 두 개의 그래프로 분리합니다. 하나는 **자산 그래프**(전역적으로 공유되는 "무엇을 테스트했는가"에 대한 단일 진실 공급원)이고, 다른 하나는 **탐색 그래프**(작업마다 독립된 "어떻게 사고하고 어떻게 진행했는가"에 대한 계보 체인)이며, 작은 앵커(anchor) 테이블 하나로 이 둘을 연결합니다. 이러한 설계의 동기는 명확합니다. 자산은 여러 작업에 걸쳐 재사용되는 객관적 사실이므로 작업이 끝났다고 사라져서는 안 되며, 탐색 과정(의도, 결론, 취약점, 힌트)은 작업 고유의 추론 체인이므로 서로 다른 작업의 내용이 섞이면 상호 오염만 발생합니다. 이 두 그래프의 노드, 중복 제거 키, 상태 머신, 불변량(invariant)을 이해하는 것이 planner/worker의 전체 동작을 파악하는 전제 조건입니다.

## 1. 전체 계층 구조 및 두 그래프의 역할 분담

```mermaid
flowchart LR
  subgraph EG["탐색 그래프(작업별 독립 · explorations + exploration_nodes/edges)"]
    direction TB
    OF["fact(origin) 작업 루트"]
    G["goal 목표"]
    I1["intent 의도 A"]
    F["fact 사실"]
    I2["intent 의도 B"]
    FD["finding 취약점"]
    D["digest 압축 요약"]
    OF -->|spawns| G
    OF -->|derived_from| I1
    I1 -->|yields| F
    F -->|derived_from| I2
    I2 -->|yields| FD
    F -->|proves| G
    D -.->|covers| I1
    D -.->|covers| F
  end
  subgraph AG["자산 그래프(전역 공유 · assets / companies / company_scope)"]
    direction TB
    RD["root_domain"]
    SD["subdomain"]
    IP["ip"]
    SV["service"]
    EP["endpoint"]
    AP["app"]
    RD --> SD --> SV --> EP
    IP -.bound_domains.-> SD
  end
  I -. exploration_anchors .-> SD
  F -. anchors .-> SV
  FD -. anchors .-> EP
```

역할 분담 원칙(README의 이중 그래프 아키텍처 절과 동일): **planner는 탐색 그래프의 현황을 읽고 의도(intent)를 생성하며, worker는 의도를 할당받아 실행하고 새로운 자산/사실/취약점을 두 그래프에 기록한 뒤 즉시 종료합니다.** 자산 그래프는 공유 사실이고, 탐색 그래프는 진행 체인이며, 둘은 앵커를 통해 상호 조회할 수 있습니다.

## 2. 자산 그래프 (전역 공유)

### 2.1 여섯 가지 자산 유형과 중복 제거 키

`assets`는 단일 테이블 다형성(single-table polymorphism) 구조(`schema.sql:40-113`)를 가지며, `type`은 6가지 중 하나입니다. 각 유형은 **부분 고유 인덱스(partial unique index)**로 중복 제거 키를 정의합니다(`schema.sql:83-91`):

| type | 중복 제거 키 | 주요 컬럼 |
| --- | --- | --- |
| `root_domain` | `domain` | icp |
| `ip` | `ip` | c_segment / bound_domains / open_ports |
| `subdomain` | `(domain, COALESCE(record_type,''))` | record_value / ip |
| `app` | `bundle_id`, `bundle_id`가 없으면 `app_name` | category / app_description |
| `service` | http: `url`; other: `(domain, ip, port, service_name)` | technologies / auth / page_title / favicon |
| `endpoint` | `(url, method)` | params |

중복 제거 키는 모두 프로그램이 계산하며(정규화, URL 파싱, `calcCSegment`로 /24 또는 /48 대역 계산, `db/assets.go:139`), 에이전트는 원시 정보만 제출합니다. `insert_assets` 도구(`agent/tools_insert.go:122`)가 `type`에 따라 7개의 Upsert 함수로 분배합니다. 중복 충돌 시 upsert 시맨틱은 "추가 병합(append-merge)"입니다. 배열 컬럼(technologies / auth / params / record_value / bound_domains / open_ports / task_ids)은 일괄적으로 `unnest(기존 || 신규) DISTINCT`로 병합하고, 스칼라 컬럼은 `COALESCE(EXCLUDED, assets)`로 빈 값만 채우고 덮어쓰지 않습니다. `service_name`은 소문자로 정규화되어(`db/assets.go:840`) "SSH"와 "ssh"가 두 행으로 나뉘는 것을 방지합니다.

`assets.ip`는 반드시 실제 IP 주소여야 합니다(`ValidateAssetIP`, `db/assets.go:315`). 네트워크 귀속 계층에서 이 컬럼을 `::inet`으로 변환해 범위 매칭에 사용하므로(스키마의 `try_inet`이 오염된 데이터를 방어), ip 컬럼에 호스트명이 들어가면 아무도 모르게 조용히 매칭에 실패합니다. 따라서 진입점에서 즉시 에러를 반환하고 수정 가이드를 제공하여 에이전트가 다음 라운드에 스스로 수정하도록 합니다.

### 2.2 회사 귀속과 scope: explicit과 scope 두 단계 출처

- `companies.nkey`는 정규화된 회사 고유명입니다. `company_scope`의 5가지 범위(domain / ip / cidr / icp / keyword, `schema.sql:115-148`)는 에이전트가 `add_company_scope`로 등록하며(`agent/tools_insert.go:377`), 이 중 도메인, 네트워크, ICP는 일치하는 기존 자산을 **자동 귀속(claim)**합니다(`ResolveCompanyWithICP`가 매 upsert 시 호출됨). keyword는 에이전트에게 범위 힌트로만 제공됩니다.
- `assets.company_source ∈ {explicit, scope}`(`schema.sql:49-50`): `explicit` = 사람/호출자가 명시적으로 지정, `scope` = 회사 범위 규칙에서 추론됨. **모든 upsert의 company 덮어쓰기 CASE문은 동일한 불변량을 준수합니다: 명시적 귀속(explicit)은 scope 재계산으로 절대 지워지지 않습니다**(`db/assets.go:289-296` 등 각처). 기존 DB 마이그레이션 시에는 보수적으로 모두 explicit로 기록하여(`schema.sql:104-110`), scope 재구축 한 번으로 과거 수동 연결이 지워지는 일을 원천 차단합니다.
- scope 해석과 그 결과를 소비하는 자산 쓰기는 동일 트랜잭션 내에서 직렬화됩니다(`withCompanyScopeMutation`, `db/assets.go:104`). 그렇지 않으면 동시 귀속 처리 중 업데이트가 유실될 수 있습니다.

### 2.3 삽입 부수 효과: 한 번의 제출로 호스트 체인 생성

`UpsertSubdomain`은 루트 도메인도 함께 upsert하며, A/AAAA 레코드는 하나씩 `ip` 자산으로 upsert하고 `bound_domains`를 갱신합니다(`db/assets.go:476-500`). `UpsertHTTPService` / `UpsertEndpoint` / `UpsertOtherService`는 일괄적으로 `linkHostAssets`(`db/assets.go:939`)를 거칩니다. host 역시 독립적인 root_domain + subdomain 자산으로 등록되며, IP에는 open_ports도 함께 기록됩니다. 이는 커버리지 분모, 자산 커버리지 그래프, 앵커가 모두 이러한 유형 위에서 성립해야 하며, 에이전트가 URL 하나만 보고했다고 해서 루트 도메인이 누락되어서는 안 되기 때문입니다.

### 2.4 작업 귀속과 계보

- `assets.task_ids BIGINT[]`는 호환성 유지를 위한 기본 키 연결(GIN 인덱스 조회)이며, `task_asset_links`(`schema.sql:648-663`)는 **어떻게 연결되었는지**(source=system/agent/legacy/derived + 특정 의도를 가리키는 source_node_id)를 보완 기록하고, `sync_task_asset_links` 트리거가 배열과 동기화를 유지합니다(`schema.sql:667-683`).
- `task_scope`(`schema.sql:738-761`)는 작업의 **승인된 경계 + 커버리지 분모**입니다. worker가 최상위에서 명시적으로 `insert_assets`한 자산은 보수적 단위로 범위에 자동 편입되지만(`AddAutoScope`, `agent/tools_insert.go:364`), 부수 효과로 파생된 자산은 범위에 포함되지 **않습니다**. `add_task_scope`는 planner/메인 에이전트가 능동적으로 범위를 확장할 때 사용합니다(루트 도메인/회사/ICP). goals 분해기도 0라운드에 작업 설명에서 범위를 추출합니다(`agent/goals.go:53`).
- 커버리지 = 범위 내 자산 중 fact 노드에 **앵커링된** 비율이며, 분자가 바로 아래 앵커 테이블의 산출물입니다.

## 3. 탐색 그래프 (작업별 독립)

### 3.1 일곱 가지 노드 유형과 상태 머신

`exploration_nodes`(`schema.sql:170-246`)는 작업마다 하나씩 존재하며, `kind`는 7가지 중 하나이고 `state`는 kind별 CHECK 제약 조건을 따릅니다(`db/constants.go:4-40`에 상수 정의):

- **begin** (폐기됨): 구버전 작업 루트. 신규 작업에서는 `kind='fact', state='origin'`인 루트 사실을 시딩하도록 변경하여(`StateOrigin`, `db/constants.go:26`), "모든 의도는 반드시 fact에 연결된다"는 규칙이 첫 번째 의도부터 성립하도록 했습니다.
- **goal**: `open → met | abandoned`. planner가 `prove_goal`로 하나씩 증명하며, 마지막 goal이 met이 되면 작업 완료가 트리거됩니다.
- **intent**: `open → running → done | blocked | exhausted | stopped | paused | deleted`. 자세한 내용은 02편 참조. `deleted`는 소프트 삭제입니다(노드와 전체 계보를 보존하고 `delete_reason`에 사유 기록, `db/exploration.go:389`).
- **fact**: `confirmed | dismissed | origin`. worker의 탐색 결론(부정적 결론 포함)이며, 보통 의도 하나당 요약 1건이 생성됩니다.
- **finding**: `confirmed | dismissed`. findings 테이블과 양방향 연결됩니다(node_id FK + `FindingIntents` 역조회).
- **hint**: `active | consumed`. 사람 또는 오케스트레이터가 하달한 전략적 힌트입니다.
- **digest**: `active | superseded`. 콜드 노드 압축 산출물입니다(5절 참조).

### 3.2 다섯 가지 엣지와 계보 불변량

`exploration_edges`(`schema.sql:248-274`)는 기본 키 `(exploration_id, src_id, rel, dst_id)`로 멱등성을 보장하며, `rel`은 5가지 중 하나입니다:

- `spawns`: goal → intent (목표에서 파생된 방향)
- `derived_from`: fact/finding → intent (**여러 사실을 종합해 새로운 의도를 도출**. planner의 add_intent는 parent가 반드시 fact/finding이어야 함을 강제하며, 최상위 방향은 폴백으로 origin fact에 연결됨, `agent/tools.go:1032-1088`)
- `yields`: intent → fact/finding (의도가 산출한 결론)
- `proves`: fact → goal (목표 달성을 증명)
- `covers`: digest → 멤버 (압축 뷰 전용. 인과 도달성(causal reachability)이 오염되지 않도록 그래프 구성 알고리즘에서 **의도적으로 필터링**, `agent/coldgraph.go:66`)

유지보수자가 반드시 지켜야 할 불변량: **모든 intent는 derived_from/spawns를 따라 어떤 fact로든 역추적할 수 있어야 합니다.** `CancelIntent`의 "독점적 연쇄 삭제(exclusive cascade delete)"(`db/exploration.go:434`)가 바로 이 도달성을 기준으로 계산됩니다. 모든 부모 노드가 삭제 집합 안에 속하는 하위 노드만 함께 삭제되며, goal과 origin fact는 절대 삭제되지 않고, 다른 분기에서 참조하는 공유 노드도 보존됩니다. 삭제되는 의도는 먼저 토큰 롤업(`intentTokenRollup`, `db/exploration.go:609`)을 수행해 되돌릴 수 없는 사용량 계측치를 보존합니다.

### 3.3 activity 실행 로그

`activity`(`schema.sql:298-339`)는 각 worker/planner의 매 스텝(tool_use/tool_result/thinking/text/result…)을 기록하며, worker 간 정보 교환과 UI 세션 페이지의 데이터 소스입니다. 두 가지 엔지니어링 핵심 사항이 있습니다. 도구 출력에 잘못된 UTF-8 / NUL 바이트가 포함될 수 있으므로 DB 저장 전 반드시 `utf8Clean` / `jsonbClean`(`db/exploration.go:28-64`)을 거쳐야 하며, 그렇지 않으면 INSERT 전체가 조용히 실패합니다. `kind='result'` 종료 행에는 토큰 4튜플이 포함되며, 전체 작업/전체 worker/세션별 통계는 오직 result 행에서만 집계하므로(`TokenStatsBySession`, `db/exploration.go:1445`) 이중 집계가 발생하지 않습니다. `main_sessions`(`schema.sql:346-351`)는 메인 에이전트의「새 세션」기능을 지원해 그래프는 건드리지 않고 대화만 구간별로 초기화합니다.

## 4. 앵커: 두 그래프를 잇는 다리

`exploration_anchors(node_id, asset_id)`(`schema.sql:276-281`, 다대다, 멱등): intent/fact/finding을 구체적인 자산에 앵커링합니다. 이는 두 가지 질문—"이 탐색 방향은 어떤 자산들을 대상으로 하는가"(`graphOverview`)와 "이 자산은 현재 작업에서 어떤 의도들로 테스트되었고 어떤 결론이 나왔는가"(`AssetRefs`, `db/exploration.go:1892`)—에 답하며, 동시에 커버리지 분자이자 작업 삭제 시 "어떤 호스트의 트래픽을 안전하게 정리할 수 있는가"의 판정 입력이 됩니다(`hostsForTaskDeletion`, `db/assets.go:1285`).

설계 요점: **앵커는 더 이상 가시성 게이트(visibility gate) 역할을 하지 않습니다**(`db/exploration.go:250` 주석). 어떤 작업이든 search를 통해 임의의 자산을 조회할 수 있으며, 앵커는 오직 추론 계보만 보존합니다. 앵커 기록 경로는 세 가지입니다: planner `add_intent`에서 전달한 asset_ids, worker `record_fact`/`report_finding`에 첨부된 값, `insert_assets` 저장 후 `anchorOwner(id)` 역기록(`agent/tools_insert.go:342`).

## 5. 콜드 노드 압축 (cold-digest)

탐색 그래프는 작업이 진행됨에 따라 무한히 커지지만, planner는 매 라운드 깨어날 때마다 전체 그래프 현황을 읽어야 합니다. cold-digest는 **무손실** 압축 메커니즘으로, 지속적으로 하위 분기가 없는 intent/fact를 digest 요약 노드로 접어두며, 원본 멤버는 보존되어 언제든 id로 펼칠 수 있습니다(메인 에이전트의 `expandDigest` 도구).

```mermaid
flowchart TB
  subgraph ROUND["매 planner 깨어남(동기, 경량)"]
    A["BumpRound: round_no+1"] --> B["그래프 구성 → hotSet: 엣지를 따라 하위로<br/>live intent에 도달 가능한 노드는 모두 핫"]
    B --> C["구조적 콜드셋 = intent/fact이며 비핫"]
    C --> D{"cold_since_round 차이 ≥ R(6)?"}
    D -->|아니오| E["스탬프 기록/초기화, 이번 라운드 접지 않음"]
    D -->|예| F["≥R 콜드셋"]
  end
  F --> G["union-find 블록 분할: 실제 엣지 연결 + 동일 부모 고아 노드 구제, 블록 ≥ K(2)"]
  G --> H{"블록 시그니처(멤버+앵커<br/>content_version hash)가<br/>기존 active digest와 일치?"}
  H -->|예| I["캐시 body 재사용, LLM 건너뜀"]
  H -->|아니오| J["백그라운드 goroutine: LLM 요약 생성"]
  J --> K["AddDigest: digest 노드 + covers 엣지<br/>(단일 트랜잭션, db/digest.go:122)"]
```

핵심 메커니즘 및 불변량:

- **디바운스는 "현재 라운드 수" 기준**: `explorations.round_no`는 planner가 깨어날 때마다 +1 됩니다(`db/digest.go:17`). 노드가 "활성 분기 있음"에서 "활성 분기 없음"으로 바뀌는 순간 `cold_since_round`를 기록하고(`db/digest.go:33-86`), **다시 핫(hot) 상태가 되면 즉시 지우며** 중복 기록하지 않습니다. 이를 통해 "얼마나 오래 콜드 상태였는가"의 측정 방향이 항상 정확하게 유지됩니다. 임계값은 R=6, K=2입니다(`agent/coldgraph.go:45`).
- **핫셋(hotSet) 규칙**: 엣지를 따라 하위로 open/running/paused 상태의 의도에 도달할 수 있는 모든 노드는 핫 상태이며(활성 분기의 상위 체인 전체는 접지 않음), 활성 의도가 방금 산출한 직계 자식 fact도 핫 상태입니다(`agent/coldgraph.go:105`). finding/goal/hint/begin은 절대 접히지 않습니다.
- **변경 감지**: `content_version`은 요약 내용에 영향을 주는 모든 쓰기 작업(SetNodeState / SetIntentState / SoftDeleteIntent) 시 자동 증가합니다(`db/exploration.go:269/356`). 블록 시그니처 = 정렬된 멤버 id+버전과 앵커 id+버전의 SHA-256(`agent/coldgraph.go:285`)이며, 동일 시그니처로 재압축 시 기존 body를 재사용해 LLM 비용을 쓰지 않습니다.
- **일관성**: `AddDigest`는 digest 노드와 covers 엣지를 단일 트랜잭션으로 기록합니다. `SupersedeDigests`로 폐기할 때는 covers 엣지도 **함께** 삭제하며(`db/digest.go:201`), `CoveredMembers`는 active digest만 집계하고 중복 커버 시 최소 digest id를 취하므로(`db/digest.go:153`), "한 멤버가 두 요약에 중복 집계되는" 찢어진 읽기(torn read)가 발생하지 않습니다. LLM 압축은 detached goroutine에서 실행되어 계획 라운드에 지연 시간을 추가하지 않습니다.

## 6. schema 멱등 마이그레이션 설계

`db/schema.sql`은 `go:embed`로 바이너리에 포함되며, **매 기동 시 전체 SQL을 한 번 실행**하므로 모든 마이그레이션은 반드시 멱등해야 합니다. 문서 전체에 적용되는 규칙:

- 테이블/인덱스 생성은 일괄 `IF NOT EXISTS`, 함수는 `OR REPLACE`, 트리거는 `DROP TRIGGER IF EXISTS` 후 재생성합니다.
- 컬럼 추가는 일괄 `ADD COLUMN IF NOT EXISTS`를 사용하며, 기본값은 "기존 DB의 동작이 변하지 않는 값"을 선택합니다(예: `streaming DEFAULT true`, `max_tokens DEFAULT 0`).
- **CHECK 제약 완화는 ADD CONSTRAINT로 할 수 없습니다**(동일 이름 충돌로 실패). 일괄적으로 "`DROP CONSTRAINT IF EXISTS` 후 재추가"하거나, `DO $$` 블록으로 `pg_constraint` 정의를 조회해 기존 정의에 새 열거값이 없을 때만 재생성합니다(`ck_node_kind`에 digest 추가, `ck_node_state`에 paused/superseded/deleted 추가, `ck_edge_rel`에 covers 추가, `schema.sql:204-274`).
- **일회성 데이터 마이그레이션은 반드시 존재 여부 센티넬(sentinel)을 두어야 합니다**: schema는 매 기동 시 실행되므로 일반 UPDATE문은 매번 사용자의 수동 수정 내용을 덮어씁니다. `reasoning_effort`에서 `thinking_type`을 분리하는 마이그레이션(`schema.sql:462-474`)은 "해당 컬럼이 아직 존재하지 않음"을 센티넬로 삼아 단 한 번만 실행됩니다. 구 `llm_profile_id`를 작업 체인으로 백필하는 작업은 `NOT EXISTS + ON CONFLICT DO NOTHING`을 사용합니다(`schema.sql:720-730`).
- 시드 데이터는 일괄 `ON CONFLICT DO NOTHING`을 사용하여(예: ScopeSentry MCP 플레이스홀더, `schema.sql:860-862`) 사용자 설정을 절대 덮어쓰지 않습니다.
- 이름을 알 수 없는 제약 조건(기존 DB의 인라인 자동 명명)은 정의 내용의 부분 일치로 찾습니다(`DO $$ ... pg_get_constraintdef ... NOT LIKE '%covers%'`).

유지보수자가 마이그레이션을 추가할 때의 마지노선: 신규 DB와 10년 된 구 DB에 동일한 파일을 실행했을 때 반드시 같은 최종 상태에 도달해야 하며, 두 번째 기동 시 사용자가 런타임에 기록한 데이터를 지워서는 안 됩니다.

## 7. 불변량 체크리스트 (코드 수정 전 필독)

1. `assets.ip`에는 실제 IP 주소만 저장합니다. 호스트명은 subdomain으로 보냅니다(`ValidateAssetIP`).
2. `company_source='explicit'`인 귀속 정보는 scope upsert로 절대 덮어쓰지 않습니다.
3. scope 해석과 그 소비는 동일한 트랜잭션에서 수행합니다(`withCompanyScopeMutation`).
4. 모든 intent는 계보를 따라 fact로 역추적 가능해야 합니다(add_intent 진입점에서 강제).
5. 의도 상태 전이는 CAS(`CompareAndSetIntentState`)를 거치며, 종료 상태 전이는 모두 engine 한 곳에 집중시킵니다(02편 참조).
6. 앵커는 계보만 기록하며 권한 제어에 쓰지 않습니다. 자산 가시성은 task_scope로 필터링합니다.
7. 토큰 계측은 오직 `activity.kind='result'`에서만 집계하며, 의도 취소 시 먼저 rollup한 뒤 행을 삭제합니다.
8. digest의 covers 엣지는 digest 상태와 동일 트랜잭션에서 추가/삭제되며, 커버 판정은 active digest만 인정합니다.
9. schema.sql은 멱등해야 합니다. 새로 추가하는 모든 마이그레이션은 반복 실행 시 부수 효과가 없어야 하고 사용자 데이터를 덮어쓰지 않아야 합니다.
