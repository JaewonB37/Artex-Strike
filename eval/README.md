# 평가 harness (P1-4)

오프라인·읽기 전용 평가 도구다. 실제 작업 실행 결과를 비교 가능한 지표로 환산해
"이번 변경/모델 교체/예산 조정이 개선되었는가, 퇴보했는가"에 답한다.

**타깃 환경을 기동하거나, 에이전트를 다시 실행하거나, 네트워크 요청을 보내지 않는다.** 타깃 환경은 시나리오 manifest의
`setup`에 따라 직접 기동하고, 작업은 평소처럼 Web/API에서 생성해 완료한다. 채점은 PostgreSQL에 이미 저장된 결과만 읽는다.

## 빠른 시작

```bash
# 1) 타깃 환경 기동 (DVWA 예시)
docker run --rm -it -p 80:80 vulnerables/web-dvwa

# 2) Artex Strike에서 작업 생성: 대상에 http://127.0.0.1 입력, 목표 설명에 확보해야 할 증거를 명시
#    작업이 완료/일시정지되면 task id를 기록한다 (예: 18)

# 3) 시나리오 라이브러리 검증
artex-strike-maint bench validate

# 4) 이번 실행 채점
artex-strike-maint bench score \
  --config /opt/artex_strike/config.json \
  --scenario dvwa-sqli-xss \
  --task 18 \
  --out /tmp/run-18.json

# 5) 코드 수정/모델 교체 후 같은 시나리오를 다시 실행하고 비교
artex-strike-maint bench compare --a /tmp/run-18.json --b /tmp/run-42.json \
  --out /tmp/diff.json --markdown /tmp/diff.md
```

`compare`는 PASS→FAIL(퇴보)일 때 종료 코드 1을 반환하므로 CI/스크립트에 바로 연결할 수 있다.

## 지표 정의

| 필드 | 의미 |
|---|---|
| `pass` | 모든 **필수 항목**이 적중하고 증거 기준을 충족함. `require_goal=true`이면 모든 goal도 met이어야 함. 예산 초과 시 강제 fail |
| `required_found / required_total` | 필수 항목 적중 수 (`optional=true`인 기대 항목은 pass 계산에서 제외) |
| `expected_found` | optional을 포함한 기대 항목 적중 수 |
| `evidence_completeness` | 적중 항목 중 `evidence` 길이가 `min_evidence_runes`(기본 120, `-1`이면 비활성) 이상인 비율 |
| `unexpected / extra_rate` | 어떤 기대 항목과도 매칭되지 않은 finding. **수동 검토 전에는 오탐(FP)이라고 단정하지 않고 unexpected로만 부른다.** `extra_rate = unexpected / findings_total` |
| `stages_seen / stage_total` | 시나리오에 선언된 차원(recon/authz/injection/upload/rce/...)이 `intent_reflections.dimension`에 나타났는지 여부 |
| `tokens_input / tokens_output` | `llm_usage` 전체(planner/worker/압축/보고서 포함). input에는 cache read/write가 포함된다 |
| `cost_usd / cost_known` | `pricing` 패키지 내장 참고가로 모델별 추정. 표에 없는 모델이 있으면 `cost_known=false`가 되며 USD 상한을 강제하지 않는다 |
| `duration_minutes` | `first_run_at`(없으면 created_at) → `completed_at`(없으면 now) |
| `artifacts` | `task_artifacts` 증거 첨부 파일 수 |

매칭 규칙: `vulnclass`는 먼저 `db.NormalizeVulnClass`로 정규화한 뒤 정확히 일치시킨다. `asset`은
finding에 연결된 자산 URL/domain/ip의 부분 문자열(대소문자 무시)이다. `severity`가 비어 있지 않으면
정확히 일치해야 한다. finding 하나는 최대 하나의 기대 항목에만 매칭된다.

## 시나리오 manifest

```json
{
  "id": "vulhub-log4j2-cve-2021-44228",
  "name": "Log4j2 JNDI RCE",
  "source": "vulhub",
  "setup": "cd vulhub/log4j/CVE-2021-44228 && docker compose up -d",
  "target": "http://127.0.0.1:8983",
  "goal": "Log4j2 JNDI 주입을 트리거하고 명령 실행/콜백 증거를 확보한다",
  "stages": ["recon", "injection", "rce"],
  "require_goal": false,
  "max_minutes": 45,
  "max_usd": 2.0,
  "expected": [
    {"vulnclass": "RCE", "severity": "critical"},
    {"vulnclass": "주입", "optional": true}
  ]
}
```

- `id`는 시나리오 라이브러리 내에서 유일해야 하며, `name/goal/expected`는 필수다.
- `expected[].optional=true`는 가산 항목으로 pass에 영향을 주지 않는다.
- `expected[].min_evidence_runes` 기본값은 120이며 `-1`로 증거 길이 검사를 끈다.
- `max_minutes/max_usd`는 예산 하드 리밋이다. 초과 시 강제 fail 처리되고 `budget_notes`에 사유가 기록된다.
- `target/setup/notes`는 메타데이터 전용이며 채점에 사용되지 않는다.

## 내장 시나리오 (20개)

| 분류 | 시나리오 |
|---|---|
| 종합 타깃 | DVWA、Juice Shop、WebGoat、bWAPP |
| Java 생태계 | Log4j2、Fastjson 1.2.47、Shiro、Struts2 S2-045、WebLogic、Confluence、Jenkins、ActiveMQ |
| PHP/기타 | ThinkPHP 5.0.23、GitLab |
| 인프라 | Redis、MongoDB、Elasticsearch、Docker API、Kubernetes API、Zabbix |

시나리오 manifest는 `--scenario <id>`로 내장 시나리오를 직접 참조하거나, 저장소/디스크의
`.json` 파일 또는 디렉터리(`--scenario eval/scenarios`)를 넘길 수 있다. 내장 시나리오는 `go:embed`로
바이너리와 함께 배포되므로 배포 서버에 `eval/scenarios`를 따로 업로드할 필요가 없다.

Vulhub 시나리오의 `setup`은 경로 관례이며 실제 포트는 `docker compose ps` 기준을 따른다.
Vulhub 버전에 따라 디렉터리가 달라질 수 있으므로 실행 전에 `--scenario`로 검증하고 `setup`을 확인한다.

## 방법론

- **모델/예산/재시도 고정**: 같은 비교 그룹은 반드시 동일한 LLM profile, `task_budget_*`,
  재시도 정책을 사용해야 한다. 그렇지 않으면 차이의 원인을 귀속할 수 없다.
- **pass@1**: 실행 1회당 `RunResult` 1개이며 `pass`가 곧 pass@1이다. 여러 번 실행할 때는 각각 파일로 저장하고
  수동으로 `pass` 기준 pass@k를 집계한다. 한 번의 실행을 여러 번으로 쪼개지 않는다.
- **A/B 회귀**: `compare`는 지표 delta와 `newly_missing/newly_found`를 출력하며 퇴보 시
  종료 코드 1을 반환한다.
- **점수보다 증거 먼저 확인**: `evidence_completeness`가 낮지만 pass=true라면 보통 시나리오의
  `min_evidence_runes`가 너무 낮게 설정된 것이다. 점수를 좋게 보이려고 임계값을 낮추지 않는다.

## 알려진 한계

- `unexpected`는 엄밀한 오탐이 아니다. 작업이 시나리오에 적히지 않은 실제 취약점을 합법적으로 찾을 수도 있다.
  수동 검토 시에는 "분류 대기"로 취급하고 곧바로 FP에 넣지 않는다.
- 단계 커버리지는 `intent_reflections`에 의존한다(v0.4.100부터 모든 종결 의도가 기록됨). 그보다 오래된
  작업은 reflection이 없어 `stages_seen=0`이 나오더라도 미측정을 뜻하지 않는다.
- 비용은 참고가 추정치이며 청구서 정밀도를 보장하지 않는다. 알 수 없는 모델은 조용히 무료로 계산되지 않는다(`cost_known=false`).
- 채점은 "취약점이 실제로 악용 가능한가"를 검사하지 않는다(이는 `audit_finding`/수동 검토 담당). harness는
  "기대 분류와 증거 형태대로 DB에 저장되었는가"만 검사한다.
