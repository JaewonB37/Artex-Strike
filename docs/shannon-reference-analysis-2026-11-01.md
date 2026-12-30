# Shannon (KeygraphHQ) 벤치마킹 분석 — 2026-11-01

> 연구 대상: [KeygraphHQ/shannon](https://github.com/KeygraphHQ/shannon) (AGPL-3.0, 약 5.3만 줄 TS, 50k stars)
> 로컬 소스코드: `D:\xiangmu\aiai\shannon` (클론 완료, 원문 직접 grep 가능)
> 방법: 3개 병렬 심층 분석(prompts 전체 80개 파일 / worker 오케스트레이션 168개 파일 / CLI+Docker+docs), 주요 인용은 원문 재확인 완료.

## 0. 한 줄 결론

Shannon의 경쟁력은 '멀티 Agent' 자체가 아니라 **보안 방법론을 상태 머신으로 컴파일해 낸 점**에 있다. 취약점 유형마다 하나의 평탄한 스키마(큐 JSON), 단계마다 하나의 상태 전이, 판단마다 실행 가능한 질문 1개, 산출물마다 단 하나의 구조화된 도구 출구를 둔다. 프롬프트의 약 30–35%가 금지 항목/오탐 목록, 15%가 자가 점검, 20%가 출력 스키마이며, 실제 '방법론'은 25%에 불과하다 — 이 비율 자체가 핵심 설계다.

또한 전체 포지셔닝이 ARTEX와 다르다. **Shannon = 화이트박스(소스코드 분석) + 단발성 스캔 + UI 없는 로컬 CLI**인 반면, **ARTEX = 블랙박스 중심 + 상시 가동 플랫폼 + 듀얼 그래프 현황 + 실전 SRC 작전**이다. 따라서 통째로 이식할 수 없으며 메커니즘만 추출해야 한다.

---

## 1. 포지셔닝 차이 총괄

| 차원 | Shannon | ARTEX | 결론 |
|---|---|---|---|
| 테스트 모드 | 화이트박스(소스코드 + 실환경), proof-by-exploitation | 블랙박스 중심(자산 매핑 + 프로빙), vulnintel 인텔리전스 | 시나리오가 다름; 화이트박스 정찰 아이디어는 선택 모드로 참고 가능 |
| 오케스트레이션 | Temporal 워크플로 (Docker 내 worker, 5종 취약점 병렬) | Go 자체 개발 Manager + PG + 듀얼 그래프 + 인텐트 상태 머신 | Temporal은 미도입; 내결함성 시맨틱만 차용 |
| 진입점 | CLI (setup/start/status/scans/resume) | 웹 플랫폼 (태스크/발견/자산/트래픽/보고서) | ARTEX가 제품 형태에 가까움; 상태 계약만 차용 |
| Prompt | 독립 txt + @include + handlebars | 코드 내장 + DB 편집 가능 (`promptcatalog.go`) | ARTEX의 편집성이 우수; 방법론 골격만 차용 |
| 보고서 | Markdown (증거 서사 + SARIF 선택) | Word (공문 서식 v0.4.4) + 트래픽 증거 | 증거 서사 구조만 차용하고 형식은 유지 |
| 인증 테스트 | `login_type`/TOTP/email 로그인 완전 모델링 + 사전 검증 | 구조화된 자격 증명 모델 부재 | **명확한 공백, SRC 시나리오에 보강 가치 높음** |
| 비용 | agent별 tokens+costUsd 정산 (CLI 미표시) | `llm_usage` 테이블에 tokens 기보유, 금액 미환산 | 금액 환산 + 표시만 추가하면 됨 |
| 샌드박스 | 스캔당 ephemeral Docker 1개 (읽기 전용 repo) | 단일 바이너리 직실행 + hostd | 대규모 변경이므로 방향만 기록 |

---

## 2. 벤치마킹할 만한 메커니즘 (주제별, P0 최우선)

### A. Prompt 방법론 (P0, 의존성 없음, 효과 최대)

**A1. vuln 분석 prompt의 12단 골격** (`apps/worker/prompts/vuln-*.txt`, 각 233–324줄, 5개 유형이 절 단위로 정렬됨):

```
role/objective(성공 기준을 '산출물 형태'로 기술) → critical 4대 원칙(단계 격리 포함) →
starting_context(단일 진실 공급원 = 상위 deliverable) → system_architecture(내 앞뒤 단계가 누구인가) →
definitions('무엇이 취약점인가'를 먼저 정의) → data_format_specifications(출력 JSON 필드별 예시) →
methodology(항목마다 If failed → classify → suggested attack 포함) →
proof_obligation_criteria(증거 문턱) → false_positives_to_avoid(유형별 전용 오탐 목록) →
confidence("when uncertain, round down") → negative_results_documentation(안전 경로도 기록) →
deliverable_tools + conclusion_trigger(단일 출구 + STOP)
```

**A2. slot 분류로 '인젝션 여부'를 판정 가능한 문제로 차원 축소** (`vuln-injection.txt:143-145`):
`SQL-val/like/num/enum/ident | CMD-argument/part-of-string | FILE-path/include | TEMPLATE-expression | DESERIALIZE-object | PATH-component` + '방어-컨텍스트 매칭표'(val은 bind, enum/ident는 화이트리스트; **sanitize 이후 다시 concat된 경우 '미방어'로 간주**). 원문:

> "If concat occurred **after** sanitization, treat that sanitization as **non-effective** for this path."

**A3. 3상태 판정 질문** (`exploit-injection.txt:234`) — 차단되었을 때 실행 가능한 질문 1문장으로 오탐과 blocked를 구분:

> "Is this preventing factor a security implementation designed to stop this attack, or an external operational constraint?" (보안 메커니즘 = 오탐; 외부 운영 제약 = blocked)

**A4. L1–L4 증거 사다리** (`exploit-injection.txt:209-229`): L1 인젝션 지점 확인 / L2 구조 제어 가능 / L3 데이터 유출 또는 장악 / L4 치명적 영향. **L3 이상이어야 `exploited` 및 ≥low 표기 허용**, L1–L2는 `blocked`만 가능. 정량 하한: 초기 확인 ≥3개 페이로드, 차단 의심 시 8–10개 변형, 단일 취약점 도구 호출 >10–12회 시 반드시 스크립트로 격상. `Bypass Exhaustion Protocol`을 다 소진하기 전에는 분류 금지.

**A5. 관찰 vs 추론의 문장 단위 경계** (`shared/exploitation/_reporting-standards.txt:9`):

> "Make claims only about what you directly observed. What you infer from an observation — what a value points at, what a response implies, what would follow — is not evidence. Where the observation is narrower than the claim you want to make, make the narrower claim."

**A6. 결과 없으면 등급도 없음 + 자기모순 탐지** (`shared/exploitation/_severity-reasoning.txt`):

> "If nobody ends up holding anything they should not … then the finding has no consequence to rate, and there is no tier low enough to be correct."
> "**Your own rationale must not refute your finding.** If the sentence you wrote for severity_rationale contains the reason the attack does not matter… you have written the argument for closing the finding, not for rating it."

**A7. 적대적 재검토의 정보 격리** (`sast/capella/review.prompt.hbs`):

> "Assume every finding is a false positive by default… Explicitly ignore the original finder's prose reasoning and justification, as they may be hallucinated."

**ARTEX 적용 지점**: `agent/promptcatalog.go` (worker/reporter/goals 3종 기본 프롬프트가 모두 DB 편집 가능). A3/A4/A5/A6의 원문 수준 문구를 worker와 reporter의 규율 문단에 주입하고, A2의 slot 표를 worker의 '파라미터 단위 프로빙' 지침에 반영한다(블랙박스 시나리오에서는 '파라미터 위치 vs 필터링 강도' 매트릭스로 단순화 가능). **신규 의존성 없이 프롬프트 1회 개정만으로 배포할 수 있다.**

---

### B. 보고서 및 증거 서사 (P0, v0.4.4 공문 서식 작업 연계)

Shannon의 보고서 구조 (`sample-reports/shannon-report-crapi.md`, 934줄):

- Executive Summary + **Summary by Vulnerability Type** (유형별 1단락, '발견되지 않은 유형'도 이유를 명시: 예컨대 XSS는 "exploitation attempts were blocked by framework-level protections")
- 유형별 장으로 나눈 **Exploitation Evidence**, 취약점마다 통일된 구조:
  `Summary (Vulnerable location / Overview / Impact / Severity) → Prerequisites → Exploitation Steps (번호 매긴 curl + 실제 응답) → Proof of Impact (번호 매긴 증거) → Notes (verify=False 등 관찰 세부사항)`
- 보고서는 **git에 커밋된** 증거만 조립(`reporting.ts readCommittedFile`)하며, 빈 유형은 플레이스홀더로 렌더링해 '누락된 유형이 안전한 것으로 오인되는 문제'를 방지
- `report-executive.txt`는 작문가가 아니라 **DB 저장 도구**: `set-report-meta` 1회 + `add_finding` 항목당 1회 호출 후 렌더러가 Markdown을 생성 — **자유 산문이 끼어들 여지가 없음**
- 제목 규칙: "names the defect and where it lives, and **never a consequence**"; "only ever makes a title more precise, **never louder**"; 모호한 완화어(Theoretical/Potential) 금지
- '미발견'을 빈칸으로 두지 않음: `negative_results_documentation`으로 점검 결과 안전한 경로도 기록해 커버리지를 입증하고 중복 테스트 방지

**ARTEX 적용 지점**: `agent/promptcatalog.go`의 `ReporterDefaultPrompt`는 이미 기본 구조(개요/영향/재현/증거/PoC/근본 원인/수정)를 갖추고 있으나 3가지 공백이 있다:
1. **Prerequisites** (악용 전제 조건: 어떤 계정/설정/네트워크 위치가 필요한지) 누락 — SRC 심사에서 가장 중요하게 보는 항목
2. **Proof of Impact 번호 목록** ('무엇을 실제로 달성했는지'를 증거와 1:1 매핑) 누락
3. **'미발견/안전 검증 완료' 장** 누락 — 현재 보고서는 확정된 취약점만 기술하며 '해당 유형을 테스트했고 안전함'을 입증하는 커버리지 선언이 없음
4. '제목에 결과를 쓰지 않고 hedge 표현을 금지'하는 규칙 추가 가능
아울러 `report/docx_build.go`의 `writeMarkdownish`에서 `### 전제 조건` 등의 소제목 인식을 추가해 Word 문서에서도 규격 소제목으로 출력되도록 한다.

---

### C. 구조화 제출 + 검증 피드백 루프 (P0–P1, 엔지니어링 ROI 높음)

Shannon의 하드 가드레일(프롬프트 문구보다 한 차원 높은 신뢰성):

- `add_exploit`은 **판별 유니온** `exploited | blocked`이며 `Type.Union` 2차 검증을 거침; `vulnerability_id`는 반드시 해당 유형 큐에 존재해야 하며, 불일치 시 **유효한 ID 목록**을 반환 — "you either typo'd an ID or imagined one"
- 검증 실패 시 `retryable:true` 도구 오류로 피드백해 모델이 같은 세션 안에서 **국소적으로 자가 수정**하도록 유도(전체 재실행 방지)
- 미처리 큐 ID는 `## Unprocessed Vulnerabilities`로 렌더링해 누락을 가시화
- 필수 증거 체크리스트: 페이로드, DB 핑거프린트, 현재 사용자/스키마, 전체 테이블명, 최민감 테이블 상위 5행 — 하나라도 빠지면 exploited로 인정하지 않음
- 오탐은 납품 도구를 **절대** 타지 않고 비공개 파일 `*_false_positives.md`에만 기록

**ARTEX 적용 지점**: `report_finding` 도구(`agent/worker.go`)에 이미 필수 파라미터가 있으므로 다음을 추가할 수 있다:
1. `finding_severity`와 `evidence`의 **조합 검증**(critical/high는 evidence 내에 실제 응답 조각/HTTP 상태/명령 출력이 포함되어야 함 — 미충족 시 inferred로 하향하거나 재시도 반려)
2. 모델이 자가 수정할 수 있도록 구조화된 오류 + 유효 열거값(기존 vulnclass 목록) 반환
3. 보고서는 해당 finding에 이미 바인딩된 트래픽 증거만 인용(기존 traffic binding 메커니즘 활용, reporter prompt에서 "`binding_id` 인용 시 존재 여부 확인" 강제)

---

### D. 오케스트레이션 및 내결함성 (P1)

| 메커니즘 | 원문/파일 | 이식 가능성 |
|---|---|---|
| 콘텐츠 주소 지정 아티팩트 | `reconciliation/contracts.ts` `ArtifactRef{path,artifactKind,sha256,inputs,counts}`; 발행 전 producer 큐를 재조회해 해시 비교 | 중: ARTEX 듀얼 그래프 노드에 `sha256` 계보를 추가해 '입력이 바뀌었는데도 그대로 발행되는' 문제 방지 |
| agent별 git 체크포인트 | 각 agent가 자신의 파일만 커밋(`agent-git-paths.ts`); resume = `reset --hard` + `clean -e 완료 경로` | 낮음-중: ARTEX는 PG 상태 머신으로 체크포인트가 대체로 충족됨; 병렬 오염 방지를 위해 '자기 스코프만 커밋' 규율만 차용 가능 |
| 폐쇄형 성능 저하 코드 | `PartialReasonCode` 8종 + `ReportProgress` 3상태; 원인 집합이 종결 상태를 결정하며 노출면은 safe-message 프로젝션 공유 | 높음: ARTEX 태스크 상태에 `partial_reasons[]`(예: llm_unavailable/timeout/guard_denied)를 보강해 프론트엔드에서 일관되게 렌더링 |
| 미지 항목 즉시 오류 처리 | `ActivityMirrorError`; CLI 버전이 뒤처지면 업그레이드 명시 안내 | 높음: ARTEX SSE/프론트엔드 계약 버저닝, 알 수 없는 이벤트는 묵살하지 않고 명시적 경보 |
| 계층적 타임아웃/취소 | agent 2시간 + 하트비트, durable `WAIT_CANCELLATION_COMPLETED` vs agent `TRY_CANCEL` | 중: ARTEX에 타임아웃은 이미 있음; '취소 시맨틱 계층화'(디스크 기록 단계는 취소 완료 대기) 차용 가능 |
| 단일 파생 상태 | `derive.ts` 단일 상태 유도, `render.ts`와 `status-json.ts`가 공유 | 높음: 프론트엔드 태스크 상세 페이지/SSE가 모두 동일한 파생 스냅샷을 소비 |

---

### E. 인증 및 교전 규칙 (P1, 실전 SRC의 명확한 공백)

`configs/config-schema.json`:

- `authentication.login_type ∈ form|sso|api|basic`; `credentials{username,password,totp_secret}`(Base32 검증) + `credentials.email_login{address,password,totp_secret}`; `login_flow: string[]`(1–20개, 항목당 ≤500자); `success_condition.type ∈ url_contains|element_present|url_equals_exactly|text_contains`
- 로그인 실행: 프롬프트 내 `$username/$password/$totp`를 **리터럴 치환**하고 TOTP는 실시간 계산(`generate-totp.ts`). 선행 단계 `validate-authentication`이 실제 브라우저로 로그인을 1회 수행해 `submit_auth_result{login_success, failure_point}`를 산출 — **자격 증명이 틀렸음을 스캔 시작 전에 즉시 파악**
- `rules.avoid[] / rules.focus[]`(각 ≤50개, `type ∈ url_path|subdomain|domain|method|header|parameter|code_path`); `rules_of_engagement` 자유 텍스트 ≤1000자를 모든 프롬프트에 주입; `report{min_severity,min_confidence,sarif}`
- 한계점 유의: **기술적으로 강제되는 것은 `code_path`뿐**(permission deny 규칙으로 변환)이며 나머지 유형은 프롬프트에 텍스트로 렌더링될 뿐이다. **속도 제한도 문구상 약속일 뿐** 코드 레벨 스로틀링은 없다.

**ARTEX 적용 지점**: 태스크 생성/대상 설정에 구조화된 인증 블록(폼 로그인/API 토큰/Cookie/TOTP/커스텀 헤더 + 성공 판정 조건)을 추가하고, worker 기동 전 **로그인 자가 점검**(HTTP 프로브 또는 브라우저)을 1회 수행해 실패 시 worker가 맹목적으로 탐색하기 전에 '자격 증명 사용 불가'를 즉시 보고한다. 이는 ARTEX가 '로그인 이후 취약점'을 제대로 공략하기 위한 핵심 단계다.

---

### F. 비용 및 관측성 (P1–P2)

- Shannon은 agent별로 `AgentMetrics{durationMs,inputTokens,outputTokens,cacheRead/WriteTokens,costUsd,numTurns,model}`을 기록해 `totalCostUsd` + `usageAccountingComplete`(정산 불완전 시 명시 표기)로 집계
- 현황: **CLI에는 비용 미표시**(기존 공백)
- **ARTEX 적용 지점**: `llmrec`에 이미 `llm_usage` 테이블(profile/worker/status/input/output tokens)이 있으므로 모델 단가표 → `cost_usd` 컬럼/뷰 → 태스크 상세 페이지 및 전역 사용량 페이지에 '해당 태스크 비용 + agent별 분포 + 정산 완전성 여부'를 표시하면 된다. 기존 테이블이 그대로 데이터 소스이므로 변경 폭이 작다.

---

### G. 샌드박스 및 배포 (P2, 방향만 기록, 단기 착수 비권장)

- Shannon: 스캔당 ephemeral Docker 1개; repo 읽기 전용 마운트 + 쓰기 가능 오버레이 4개(`.shannon/deliverables`/`scratchpad`/playwright); non-root(UID 리매핑); `--shm-size 2gb`; 이미지에 `worker-protocol` 라벨 게이트; Temporal이 제어면, bind mount 로그가 데이터면 역할
- 단, 이 격리는 **프로세스+파일시스템 수준이지 네트워크 수준이 아니다**(`safety.md`에서 "프로덕션 공격 금지"로만 제약)
- ARTEX는 단일 바이너리 + hostd 형태가 달라 전체 컨테이너화의 득실은 별도 평가가 필요하다. **추진한다면** Shannon에 없는 '기본 출구 차단 + 대상 화이트리스트'를 최소한으로 추가해야 한다.
- 배포: npx + Docker Hub 멀티 아키텍처 + cosign. ARTEX는 이미 release + LAN 로컬 저장소 + 원클릭 업데이트를 갖추어 동등 역량을 확보했다.

---

## 3. 그대로 옮기지 말아야 할 것

1. **Temporal**: ARTEX의 PG 상태 머신 + 인텐트 CAS로 충분하며, Temporal 도입은 운영 복잡도만 키워 득보다 실이 크다.
2. **Temporal 외부의 'CLI 수동 복제 타입'**: Shannon 스스로 `scan/pipeline.ts` 주석에서 타입 드리프트 위험을 인정한 반면교사. Go에서는 동일 module 내 타입 공유로 충분하다.
3. **전면 화이트박스 전제**: Shannon의 vuln/exploit prompt는 '소스코드 열람 및 file:line 지정 가능'을 강하게 전제한다. ARTEX 블랙박스 시나리오에서는 'slot/방어 매칭' 아이디어만 차용하고 소스코드 위치 지정 지침은 그대로 쓸 수 없다.
4. **ephemeral 컨테이너**: ARTEX의 hostd/트래픽 프록시/MITM은 호스트 네트워크 스택에 깊게 의존하므로 전체 컨테이너화는 아키텍처급 개조이며, 기능 하나를 위해 곁들여 할 작업이 아니다.
5. **npx 방식 배포**: 제품 형태가 달라 불필요하다.

---

## 4. 권장 실행 로드맵 (3개 배치, 모두 독립 배포 가능)

**1차 배치 (P0, 순수 prompt + 보고서 구조, 1개 버전)**
1. Reporter 보고서 템플릿 업그레이드: 취약점별 `전제 조건`, `Proof of Impact` 번호 목록 추가; 보고서 말미에 '점검 완료 및 미발견' 커버리지 선언 추가; 제목 규칙(결과 미기재, hedge 금지).
2. worker/reporter prompt 주입: 관찰 vs 추론 경계(A5 원문), 결과 없으면 등급 없음 + 자기모순 탐지(A6), 3상태 판정 질문(A3).
3. `report_finding` 증거 강도 검증: 높은 심각도에는 실제 응답 조각을 요구하며, 미충족 시 재시도 반려.

**2차 배치 (P1, 엔지니어링 강화, 2–3개 버전)**
4. 인증 설정 + 스캔 전 로그인 자가 점검(E).
5. 태스크 상태에 `partial_reasons[]` 보강 + 비용 표시(D의 폐쇄형 성능 저하 코드 + F).
6. 프론트엔드/SSE 계약 버저닝 + 미지 이벤트 경보(D).

**3차 배치 (P2, 필요에 따라)**
7. 커버리지 매트릭스를 Shannon처럼 낡아 버리는 수기 표가 아니라 '실행 가능한 역량 레지스트리'(class → agent → 탐지 케이스 → 최근 벤치마크 증거)로 구축.
8. 듀얼 그래프 노드 입력 추적에 콘텐츠 주소 지정/계보(`ArtifactRef`) 적용.
9. 샌드박스 방향 평가(전체 컨테이너화보다 출구 화이트리스트 우선).

---

## 부록: 바로 참고할 수 있는 원문 위치

| 주제 | 파일 |
|---|---|
| vuln 분석 12단 골격 | `apps/worker/prompts/vuln-injection.txt` (5개 유형 동형) |
| exploit 증거 사다리/판정 질문 | `apps/worker/prompts/exploit-injection.txt:209-234` |
| 관찰 vs 추론 | `apps/worker/prompts/shared/exploitation/_reporting-standards.txt:9` |
| 심각도 자기모순 | `apps/worker/prompts/shared/exploitation/_severity-reasoning.txt` |
| 악용 전제 조건 기록 | `apps/worker/prompts/shared/exploitation/_exploit-scope.txt` |
| 적대적 재검토 | `apps/worker/prompts/sast/capella/review.prompt.hbs` |
| 보고서 샘플 (실제 3건) | `sample-reports/*.md` |
| 인증/교전 규칙 스키마 | `apps/worker/configs/config-schema.json` |
| 상태 파생/JSON 계약 | `apps/cli/src/scan/derive.ts`, `status-json.ts` |
| 샌드박스 레시피 | `apps/cli/src/docker.ts:424-531` |
