# 내부판 흡수 분석 (2026-11-22)

> 대상: 내부판 v0.9.34 → v0.9.67 (33개 버전, 2026-11-15 → 11-22).
> 기준선: Artex Strike v0.4.95. 이미 동기화된 동등 항목은 별도 표기하여 중복 구현을 방지한다.
> 결론 요약: **내부판의 가장 큰 증분은 '포스트 익스플로잇(후속 침투) 엔진'이라는 완전한 역량 도메인**이다 (v0.9.47/57/58/59/61/65/66 총 7개 버전에 걸쳐 반복 개선).
> 그다음으로 'opsec 요청 거버넌스 governor'와 '검증 우선 도구 모음'이 크다. 단발성 수정 항목은 바로 동기화할 수 있다.

## 1. 블록별 비교 및 흡수 판정

### ① 포스트 익스플로잇 엔진 (v0.9.47/57/58/59/61/65/66 —— 최대 증분, L 규모)

내부판에서 7차례 반복 개발해 완성한 역량 도메인:
- **`postex_states` 상태 머신**: 태스크별·호스트별로 detect/foothold/verify/enumerate/privesc/persist/cleanup/done 8단계 구성. autopilot 태스크는 30초마다 점검해 단계 인텐트를 자동 배정(priority 80)하며, 단계당 최대 2회 시도 후 실패 시 `blocked`로 전환해 무한 재시도를 방지한다.
- **통합 액세스 세션**: `access_sessions`로 WebShell/리버스 셸/SSH/WinRM/C2 agent를 단일 모델로 통합. `access_register/probe/exec/upload/download` 일체 제공.
- **WebShell 도구**: `webshell_deploy`(multipart/원본 쓰기 + 재읽기 검증), `webshell_exec`(태스크 격리). v0.9.66에서 HTTPS 자체 서명 인증서 이슈 수정(InsecureClient가 녹화 프록시를 경유해 검증 우회).
- **권한 유지(영속성)**: `persistence_plan/install/verify`(cron/systemd/SSH keys/Windows 예약 작업/서비스/레지스트리 Run). v0.9.48에서 Windows cmd 큰따옴표 이스케이프 수정. 태스크 종료 시 자동 cleanup.
- **횡적 이동 오케스트레이션**: `lateral_discover/plan/move`(SSH 비밀번호/개인키 + WinRM 네이티브 NTLM, 자격 증명 로그인만 수행하고 페이로드는 투하하지 않음). 대상당 2회 실패 시 건너뜀. `auto_lateral`은 autopilot에서 기본 활성화, 단일 태스크당 5대·깊이 1 제한.
- **통합 터널**: `access_tunnel_start/stop/list` — SSH 네이티브 SOCKS/포트포워딩, chisel 리버스 SOCKS(무작위 인증 + 무작위 파일명 + 종료 시 정리), AdaptixC2 커넥터 편입(독립 HTTP 클라이언트로 GPL 코드 없음). `http_request`가 `tunnel_id`를 지원해 기존 터널을 경유 가능.
- **마감 교훈(65/66 2회 감사)**: blocked/failed를 종결 상태로 고정해 중복 배정 방지(실측에서 권한 상승 인텐트가 17회 재할당된 바 있음), 단계 전환 시 attempts 초기화, 단계별 인텐트 격리, 오프라인≠실패 처리, 플랫폼 자체 호스트 제외(169.254 APIPA 제외 포함), 수동 차단 버튼, RCE findings 분기에서 종결 상태 존중, 배정 전 상태 재조회.
- **`opsec_profile` 연동**: quiet는 자동 임플란트/권한 상승/영속성/횡적 이동 미수행; balanced는 권한 상승·횡적 이동은 수행하되 자동 영속성은 미수행; aggressive는 전부 활성화.

**판정: 흡수 권장, 단 Artex Strike의 인가 정책에 맞춰 경량화 필요** — Artex Strike은 SRC/인가 고객 대상이므로 `auto_postex/auto_persist`는 기본 비활성화(수동 태스크는 상태만 누적)하고, quiet/balanced 프로필 시맨틱을 유지해야 한다. WebShell/영속성 도구는 guard 심사 체인 + 태스크 인가 경계에 연동한다. 작업량은 L(상태 머신 + 세션 모델 + 4종 도구 + 횡적 이동 + 터널)이므로 2개 배치로 분할 권장: 1차 '액세스 세션 + WebShell + 영속성 기록'(M), 2차 '자율 추진 + 횡적 이동 + 터널'(L).

### ② opsec 요청 거버넌스 governor (v0.9.61 —— M 규모, 방향 조사 OPSEC P0와 높은 중복)

- 태스크 단위 `opsec_profile`(quiet/balanced/aggressive)로 속도/동시성/지터/예산/서킷 브레이커/다운로드 상한 제어.
- 신규 `opsec` 패키지로 네이티브 HTTP를 통합 래핑: 토큰 버킷 + 동시성 세마포어 + 지터 + 예산 + 429/5xx 서킷 브레이커 + WAF 감속. 카운트는 settings에 영속화하며, `opsec_status` 도구 및 planner 서킷 브레이커 경보 제공.
- guard가 nuclei/ffuf/katana/arjun/sqlmap/nmap/gobuster/feroxbuster/dalfox 명령에 속도 제한 파라미터를 자동 보완(직접 지정한 상한 초과분 클램핑, 낮은 지연값 상향, aggressive는 미수정).
- **지각 일관성**: 동일 태스크 내 고정 브라우저 프로파일(UA/Accept-Language/Sec-CH-UA)을 모든 도구에서 일관되게 사용하며, 요청마다 무작위 변경하지 않음.

**판정: 강력히 흡수 권장** — 방향 조사 OPSEC P0의 '스캐너 파라미터 게이트' + '지각 일관성'에 대한 검증된 구현체이므로, P0 배치를 내부판 인터페이스에 그대로 맞출 수 있다. 여전히 부족한 부분은 우리 고유의 uTLS뿐이다(내부판에서도 알려진 제한사항으로 명시). 작업량 M.

### ③ 검증 우선 도구 모음 (v0.9.61 —— S-M 규모)

`authz_matrix`(익명/다중 세션 매트릭스), `validate_oob`(listener 콜백 토큰), `jwt_probe`(alg=none/약한 키/kid/claim 변조), `cors_probe`, `graphql_probe`(인트로스펙션/배치/별칭), `upload_probe`(benign marker/이중 확장자/재읽기 검증).
모두 governor 속도 제한을 거치며, 기준선 확인 후 변형을 시도하고 `confirmed/likely/inconclusive`를 출력(자동 report 금지), 증거는 runDir에 0600 권한으로 저장.
추가로 `discovery_plan`(등급별 katana/ffuf/arjun 명령 조합) / `discovery_ingest`(JSONL 파싱 후 endpoint 등록) / `coverage_status`(10종 취약점 × 자산 매트릭스 공백 알림) 포함.

**판정: 흡수 권장** — 우리의 validators(RCE/XSS/SSRF 기계적 단언)와 상호 보완적이다. 내부판은 폭이 넓고(유형별 프로브 도구), 우리는 깊이가 있다(기계적 verdict + 마커 폐루프). 통합하면 검증 도구 계층이 OWASP 주요 유형을 빠짐없이 커버하게 된다. 작업량 S-M.

### ④ 전문가 체계 (v0.9.35-43/55 —— M 규모, 제품 형태 차이)

6종의 내장 전문가(verifier 증거 심사 / recon 정찰 확장 / exploit 익스플로잇 체인 / remediation 수정 권고 / reporter 보고서 / retester 재검증), 전문가 도구 화이트리스트 및 권한 매트릭스(읽기 전용/실행 가능 토글), 세션 그룹 접기, 인라인 리플레이. Artex Strike에는 이러한 형태가 없다(chat 대화는 있으나 태스크에 바인딩된 전문가 역할은 없음).

**판정: 가치는 분명하나 Artex Strike의 단일 관리자 형태와 마찰 소지 있음** — 전문가의 본질은 '태스크 컨텍스트에 바인딩된 전담 agent 세션'이다. v0.4.96+에서 별도 평가하되, 우선 'verifier 읽기 전용 전문가' 1종만 흡수해(evidence_check/독립 재현 규칙과 연동) 형태를 검증한 뒤 확장하는 것을 권장한다. 작업량 M.

### ⑤ 안정성 단발성 항목 (직접 동기화, 항목당 S 규모)

| 항목 | 출처 | 판정 |
|---|---|---|
| 모델 스트림 끊김 복구: thinking은 커밋된 출력으로 간주하지 않음 + 180초 스트림 유휴 워치독 | v0.9.50 | **동기화** (장기 태스크 안정성의 핵심) |
| prove_goal 엄격 판정: criteria 세미콜론 분리 후 항목별 proof 요구, proof 없는 met 거부 | v0.9.49 | **동기화** (우리 goal_gate보다 엄격 — 우리는 고위험 목표의 evidence 부재만 차단하지만, 내부판은 항목별 요구) |
| 일회용 관리자 비밀번호 (16자리 난수 로그 출력, 비밀번호 강제 변경) | v0.9.56 | **동기화** (우리 setup token보다 선점 방지에 유리 — 사용자가 파일을 찾을 필요 없이 즉시 로그인 가능) |
| 인증 쿠키화 (HttpOnly+SameSite=Lax) | v0.9.56 | 평가 필요 (우리는 localStorage token 사용, 프론트엔드 변경 수반) |
| 로그인 속도 제한 강화: 올바른 비밀번호는 전역 잠금에 막히지 않음 (관리자 잠김 방지) | v0.9.56 | **동기화** (우리 레이트 리미터에도 동일 문제 존재) |
| HTTP 보안 기본값 (ReadTimeout/IdleTimeout/MaxHeaderBytes) | v0.9.56 | **동기화** (한 줄 수준) |
| Windows 영속성 cmd 큰따옴표 이스케이프, 빈 body 임플란트 수정 | v0.9.48 | 포스트 익스플로잇 엔진과 함께 반영 |
| 스킬 제안 거버넌스: dedup_key/cluster_key/quality_score/hit_count | v0.9.50 | **우리 playbook에 동기화** (중복 제거/품질 점수 즉시 보강) |
| 스토리지 거버넌스 (트래픽 GC/태스크 중간 파일/트랜스크립트/아카이브/작업 로그 로테이션, v0.9.63 일체) | v0.9.63 | **흡수** — 우리 #25 트래픽 TTL의 상위 집합이므로 구현을 그대로 맞춰 설계 비용 절감 |
| 자산 DSL 최상위 OR가 태스크 격리를 벗어나는 문제 | v0.9.40 | 기보유 (v0.4.78 PR #15) ✓ |
| ReviewInput 스크립트 본문 스냅샷 | v0.9.60 | 기보유 (v0.4.89 v5) ✓ |
| 세션 폐기 jti+센티넬 | v0.9.60 | 기보유 (v0.4.89) ✓ |
| 대상 측 브랜드 제거 + UA 정렬 | v0.9.60 | 기보유 (v0.4.88/90 + 금번 감사) ✓ |
| 프리셋 벤더 파라미터 사전 채움 | v0.9.64 | **일부 누락** — 아래 참고 |

### ⑥ 프리셋 파라미터 사전 채움의 차분 (v0.9.64 —— S 규모, v0.4.93 공백 보완)

우리는 v0.4.93에서 session_header_key/user_agent/max_tokens_field를 이미 구현했다. 내부판에 추가된 항목은 다음과 같다:
- **`max_tokens` 사전 채움**: Anthropic 프로토콜 프리셋 전체에 출력 상한 사전 입력(Anthropic은 필수값, 누락 시 400). OpenCode Go는 8192 사전 입력.
- **모델 단위 파라미터 오버라이드**: ModelEntry가 동일 이름 필드를 지원(gpt-5.2 → max_completion_tokens, gpt-4.1 → max_tokens, 모델 전환 시 자동 보정).
- **`thinking_type/reasoning_effort` 사전 채움**: GLM은 `thinking.type=enabled` 사전 입력.
- **클라이언트 UA**: OpenCode Go는 `coding-agent/1.0` 사전 입력.

**판정: 전부 흡수** (S 규모, 일괄 보완).

### ⑦ 명확히 비채택

- **v0.9.52 인가 문구 삭제 / judge 대상 측 일괄 허용**: 내부판이 레드팀 작전용 컴플라이언스 성향으로 변화한 결과이며, Artex Strike의 SRC/고객 위탁 인가 원칙과 상반된다 — 우리의 인가 경계와 가드 체계를 그대로 유지한다.
- 포스트 익스플로잇의 기본 자동화 공격적 프로필(`auto_postex/auto_persist` 기본 true): Artex Strike은 SRC 대상이므로 기본값은 모두 비활성화하고 수동 태스크는 상태만 누적한다.
- UI 드로어 세부 배치(44/45/46): 필요에 따라 개별 검토.

## 2. 권장 흡수 배치

| 배치 | 내용 | 작업량 |
|---|---|---|
| **v0.4.96 (단발성 동기화)** | 프리셋 파라미터 사전 채움 보완(max_tokens/모델별 오버라이드/thinking/UA) + 일회용 관리자 비밀번호 + 로그인 속도 제한 강화 + HTTP 보안 기본값 + 모델 스트림 끊김 복구 + prove_goal 엄격 판정 + 스킬 제안 거버넌스 필드 | S |
| **v0.4.97 (opsec governor)** | opsec 패키지 + opsec_profile 3단계 + 스캐너 명령 정규화 + 지각 일관성 (= 방향 조사 OPSEC P0를 내부판 구현에 정렬) | M |
| **v0.4.98 (검증 도구 모음)** | authz_matrix/jwt_probe/cors_probe/graphql_probe/upload_probe/validate_oob + discovery_plan/ingest + coverage_status | S-M |
| **v0.4.99+ (포스트 익스플로잇 엔진, 2차 분할)** | 1차: access_sessions + webshell_deploy/exec + persistence_plan/install/verify + 스토리지 거버넌스; 2차: postex_states 자율 추진 + lateral + tunnels (quiet/balanced 마감 축소, auto_* 기본 비활성화) | M / L |
| **장기 평가** | verifier 읽기 전용 전문가 | M |

## 3. 원본 색인

내부판 CHANGELOG.md (`D:\xiangmu\超级渗透工具`) v0.9.34–0.9.67 각 절 참조. 핵심 구현 파일은 내부판 저장소를 기준으로 한다(postex_states, access_sessions, opsec 패키지, llmpresets 확장, webshell/persistence/lateral/tunnels 도구 그룹).
