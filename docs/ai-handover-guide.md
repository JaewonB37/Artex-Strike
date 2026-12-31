# AI 인수인계 가이드 (본 프로젝트를 인계받는 AI는 먼저 끝까지 읽으십시오)

> 최종 업데이트: 2026-11-07 (v0.4.62 릴리스 및 테스트 머신 배포 완료)
> 대상 독자: 포군(Artex Strike) 프로젝트를 인계받는 AI 어시스턴트. 본 문서는 코드 읽기, 테스트 실행, Linux 조작이 가능함을 전제로 합니다.
> 자격 증명(SSH / DB 비밀번호 / LLM 키)은 **이 저장소에 기록하지 않으며**(공개 저장소임), 유지보수자의 로컬 메모리 파일에만 존재합니다. 필요 시 유지보수자에게 요청하십시오.

## 1. 프로젝트 개요

**포군(Artex Strike)**(`github.com/JaewonB37/Artex_Offensive-ko`, 2026-11-02 이전 명칭 ARTEX)은 **LLM 멀티 에이전트 자율 침투 테스트 플랫폼**입니다. 한 줄의 목표만 주면「목표 분해 → 정찰 → 취약점 발굴 → 익스플로잇 → 포스트 익스플로잇 → 보고서」전 과정을 자동으로 수행하며, 사람이 언제든 개입해 방향을 교정할 수 있습니다.

- **Go 모놀리식 백엔드**(`github.com/JaewonB37/Artex-Strike`, Next.js 정적 프론트엔드 내장 `-tags embedui`)
- **PostgreSQL** 단일 영속 계층(`schema.sql` 멱등 마이그레이션)
- 에이전트 엔진은 **norma SDK** 기반(포크: `go.mod`에서 `github.com/chu0119/Norma`로 replace)
- 포지셔닝: Linux 서버 상시 배포, 승인된 침투 테스트 / SRC 전용
- 이력: 삭제된 Autumn-27/ARTEX(v0.3.15 베이스라인)에서 포크했으며, 이후 700건 이상의 커밋은 현 유지보수자가 독자적으로 발전시켰습니다. 대외 서술은 일괄 **독립 신규 프로젝트**로 통일합니다.

**전체 버전 이력은 [CHANGELOG.md](../CHANGELOG.md) 참조**(버전별 상세 기록). 본 문서는「현재 상태, 파일 위치, 작업 방법」만 다룹니다.

## 2. 저장소 및 환경 지도

| 위치 | 내용 |
|---|---|
| `D:\xiangmu\aiai\ARTEX` | 메인 저장소 워크스페이스 (Windows, Git Bash) |
| `github.com/JaewonB37/Artex_Offensive-ko` | 메인 저장소 (PUBLIC, `ghcr.io/jaewonb37/artex_offensive-ko` 이미지가 태그에 따라 자동 배포) |
| `D:\xiangmu\ARTEX-SKILL` → `JaewonB37/Artex-Strike-skill` | 단일 스킬 이식형 버전 (v2.0, 플랫폼 방법론과 동일 출처, 변경 시 양방향 동기화 필요) |
| `github.com/chu0119/Norma` | agent harness SDK 포크 (`go.mod` replace가 여기를 가리킴; SDK 수정 시 별도 릴리스 후 replace 버전 갱신 필요) |
| **Kali 테스트 머신** | 실제 실행 인스턴스 (내부망 주소와 SSH 사용자는 로컬 메모리 참조, paramiko 직결) \| 서비스: `systemctl {artex-strike,artex-strike-hostd}`, 디렉터리 `/opt/artex_strike`, DB는 PostgreSQL **`artex`**(과거 잔류명), 인스턴스는 `artex-strike` 사용자로 실행 |
| 로컬 Docker | 테스트용 PG: 컨테이너 `artex-strike-audit-pg` (포트 15432, 테스트 전 `docker start`) |
| 공인망 서버 | 반배포 인계 상태 (IP는 로컬 메모리 참조; 사용자 자체 관리, v0.3.85+nginx), 임의로 건드리지 말 것 |

**테스트 데이터베이스**: 로컬 `ARTEX_PG_DSN='postgres://artex_strike:artex_striketest@127.0.0.1:15432/artex_strike_ci?sslmode=disable'`. 테스트 실행 전 `docker exec artex-strike-audit-pg psql -U artex_strike -d postgres -c "DROP DATABASE IF EXISTS artex_strike_ci; CREATE DATABASE artex_strike_ci;"` 실행(공유 DB 잔류 데이터로 인한 거짓 실패 방지).

## 3. 핵심 메커니즘 → 코드 위치 (수정 지점)

| 메커니즘 | 코드 | 핵심 사항 |
|---|---|---|
| 멀티 에이전트 오케스트레이션 폐루프 | `server/engine.go`(plannerLoop/workerLoop/runIntent), `agent/planner.go`, `agent/worker.go`, `agent/mainagent.go` | 그래프 변경 디바운스로 planner 기상 → add_intent 배포 → worker 수령·실행·기록. **오케스트레이션 로직 수정 전 engine.go 상단과 각 분기 주석을 반드시 읽을 것(전부 실측 트러블슈팅 기록)** |
| 이중 그래프 아키텍처 | `db/exploration*.go`(탐색 그래프), `db/task_scope.go`+`db/assets*.go`(자산 그래프) | 노드 테이블 `exploration_nodes`(kind=goal/intent/fact/finding/hint/digest), payload는 JSONB—**summary 컬럼이 없으므로 `payload->>'summary'` 사용**. `activity` 테이블은 **task_id 컬럼이 없으므로 `exploration_id` 사용** |
| 의도 종료 상태 및 정지 사유 | `server/engine.go` runIntent 말단 분기, `db/task_context.go` 상수 | 사유 코드는 `blocked_reason` 컬럼에 기록: max_turns/timeout/error/task_timeout/shutdown/killed/**idle_stop**. `ReasonStopHookPrevented`에도 전용 분기 존재(v0.4.62) |
| idle-stop (무증분 종료) | `agent/idlestop.go` | nudge 3라운드 → prevent 5라운드 → **run context 취소**(`AbortIdleStop` cause)로 실제 종료. 쓰기 계열 도구(record_fact/insert_assets/report_finding/save_evidence)는 차단하지도 라운드를 카운트하지도 않음. 종료 사유는 `blocked_reason=idle_stop`에 기록(v0.4.62에서 기존 미노출 문제 수정) |
| 작업 종료 마무리 | `server/engine_timeout.go`(settleTaskWithReason/runFinalPlannerRound/TaskClock), `server/auto_finish.go` | goal_met/timeout/auto_idle/auto_coverage/auto_rounds. goalless 작업(open goal 없음)은 frontier 소진 시 즉시 done. 마무리 전 `warnFindingsWithoutReport`로 보고서 누락 취약점 경고 |
| 종료 상태 부활(revival) | `server/goals.go` admitTaskWhen + `server/engine_timeout.go` resetTerminalRevival | 모든 종료 상태(done/failed/timeout) 부활 시: first_run_at/deadline_at 초기화(새 예산) + 엔진 게이트 초기화 + 대기 중인 마무리 작업 초기화 + **canceled blocked 의도 재개방**. 회귀 테스트: `server/task_revival_deadline_test.go` |
| 증거 등급화 및 기계적 검증 | `agent/finding_recorder.go`(validateFindingEvidence/validateMechanicalEvidence), `agent/tools.go` addFinding(ToolOutputLedger 증거 출처 검증) | critical/high는 기계적으로 재현 가능한 증빙(HTTP 상태 코드/curl 출력/도구 탐지 결과)이 필수이며 단순 버전 매칭은 반려됨. 보고 시 동일 의도 산출물 자동 역추적 바인딩 및 자산 자동 앵커링 |
| 스킬 체계 | `skills/` 디렉터리(21개), `agent/assembly.go`+`server/assembly.go`(wireAgentAugment + SkillIndexBlock을 renderSystem에 주입), `db/db.go` builtinSkillVisibility | **새 skill 추가 시 필수 3가지**: ①SKILL.md frontmatter(name/description, 하나라도 누락되면 로드 시 빈 값) ②builtinSkillVisibility 기본 바인딩 추가(미추가 시 게이트 테스트 실패) ③배포 패키지/이미지에 포함(build.sh에 `cp -R skills` 이미 존재). 게이트 테스트: `db/skill_visibility_test.go`(모든 skill은 바인딩 또는 optOut 필수; src-hunting 지식 베이스 무결성) |
| Skill 메타 도구 호출률 | `server/assembly.go`(SkillIndexBlock → renderSystem에 빠른 참조 블록 주입) | **교훈**: Skill은 메타 도구여서 system prompt에서 명시적으로 환기하지 않으면 모델이 거의 호출하지 않음(과거 56k 호출 중 단 8회).「에이전트가 능동적으로 쓰길 바라는 모든 것」은 system prompt에 넣어야 함 |
| MCP | `server/server_mgmt.go`(pgSaveMCP 등), `mcphttp/client.go`(HTTP/SSE), norma `mcp` 패키지(stdio), 프론트엔드 프리셋 `web/src/app/(main)/system/mcp/page.tsx` mcpPresets | 내장 FOFA MCP는 `mcp-servers/fofa/`(uv로 실행, 상대 경로는 서비스 cwd=/opt/artex_strike 또는 /app 의존). **프리셋 9개**; 프리셋 추가 시 mcpPresets 배열 수정 |
| js_audit (SPA 소스 유출) | `agent/tools_jsaudit.go` | 탐지 체인: HTML→script/chunk→sourceMappingURL+`.map` 폴백→sourcesContent 복원·저장→키/엔드포인트 스캔. **SPA fallback 200≠탐지**(JSON+sources가 있어야 인정) |
| http_probe / auth_request / diff_responses / api_contract | `agent/tools_probe.go` 등 | 통일된 패턴: **스크립트 생성+명령 조합만 수행하고 직접 요청을 보내지 않음**—트래픽이 정상적으로 MITM 증거 기록과 승인 절차를 거치도록 함. 신규 도메인 도구도 이 패턴으로 작성 |
| 취약점 인텔리전스 | `vulnintel/`, `agent/tools_vulnintel.go`(search_vulns/get_vuln/get_poc/scan_with_nuclei) | NVD+KEV+GHSA+PoC 동기화; 버전 구간 3상태 판정;「버전 매칭≠취약점」 |
| 차단 3계층 게이트 | `intercept/`, `guard/`, `db/intercept_builtin_rules.go` | deny/judge/ask; 규칙 배치별 시딩(settings flag로 배치 기록, 사용자가 삭제/수정한 규칙은 부활하지 않음) |
| 작업 Playbook | `db/task_playbook_seed.go` | 내장 템플릿 4종(웹 전 과정/내부망 도메인/APP+API/순수 정찰); settings flag `task_playbooks_v1` |
| Word 보고서 | `report/`(의존성 없는 수제 OOXML), `report/fonts/` 공문서 폰트 | odttf 폰트 내장; docx→PDF 렌더링 검증 레시피는 메모리의「docx 渲染验证配方」참조 |
| 프론트엔드 | `web/src/`(Next.js 정적 내보내기), 빌드 `NEXT_EXPORT=1 npx next build` → `web/out`을 `server/webui/dist`로 복사 | 이미지 확대 ZoomableImageDialog; 데이터 뷰어 ArtifactDataViewerDialog; MCP 프리셋은 system/mcp/page.tsx |

## 4. 릴리스 절차 (표준 절차, 단계 생략 금지)

1. **코드 수정 + 테스트**: `go build ./... && go vet ./...`; 테스트 DB 초기화(§2 참조); `go test ./... -count=1`(알려진 병렬 flake는 §5 참조, 단독 재실행으로 판정); 프론트엔드 수정 시 `cd web && npx tsc --noEmit && NEXT_EXPORT=1 npx next build`.
2. **프론트엔드 동기화**: `rm -rf server/webui/dist && cp -r web/out/. server/webui/dist/`(**프론트엔드 수정 시 반드시 재수행**, 그렇지 않으면 바이너리에 구 프론트엔드가 내장됨).
3. **CHANGELOG.md** 항목 추가(replace 조용한 실패 방지를 위해 앵커 `assert` 확인).
4. **commit + tag + push**: `git add -A && git commit && git tag v0.4.x && git push origin main v0.4.x`. 버전 번호는 소폭 증가(사용자가 메이저 버전 상승을 명시적으로 금지). 로컬 네트워크의 GitHub 연결이 불안정하므로 push 실패 시 먼저 재시도하고, 이후 저장소 레벨 프록시 사용(`git config http.proxy http://127.0.0.1:7897` 설정 완료).
5. **CI(`release.yml`) 자동화**: linux amd64+arm64 크로스 컴파일 → zip+SHA256SUMS → GitHub Release → **docker 멀티아키텍처 이미지 ghcr 푸시**. ⚠️ CI는 자체 패키징 결과물로 수동 업로드된 동명 자산을 덮어씁니다(정상 동작이며 최종적으로 일관됨). CI의 SHA256SUMS 내용이 오래된 경우 수동으로 덮어써야 합니다.
6. **Kali 배포**(paramiko 레시피): `dist/artex-strike-linux-amd64/artex_strike`을 sftp로 업로드 → `systemctl stop artex-strike`(hostd 포함) → `install -m 0755 /tmp/artex_strike /opt/artex_strike/.artex-strike.new && mv -f ... /opt/artex_strike/artex_strike`(ETXTBSY 안전 교체) → `chown artex-strike:artex-strike` → start → `journalctl -u artex-strike | grep ARTEX`으로 버전 행 확인 → `/api/health` 200 확인. skills/mcp-servers/프론트엔드를 수정한 경우 이들도 함께 동기화(또는 `install.sh`를 `file://` 로컬 소스로 실행).

## 5. 테스트 규율

- **병렬 flake 목록**(전체 실행 시 간헐 실패, 단독 실행 시 항상 통과, 코드 결함 아님): `TestChatMentionWorkerReceivesServerDetails`, `TestConversationBatchDeleteReportsMissing`, `TestNotifyDeliveriesHistoryAndRetry`, `TestNotifyChannelAPICreateValidation`, `TestTaskTemplateHTTPCRUD` 등—판정법: 단독 재실행 확인. **새 코드로 인한 신규 실패는 반드시 수정해야 하며, flake를 핑계로 넘어가서는 안 됩니다.**
- Windows 로컬에서 `go test ./docpreview`가 간헐적으로 Defender에 의해 exe가 잠길 수 있음—`go test -c -o`로 수동 컴파일 후 실행.
- Git Bash에서 한글/중국어 curl 요청 시 GBK 인코딩 깨짐 발생: JSON body를 UTF-8 파일로 저장해 `--data-binary @file`로 전송.
- paramiko 셸은 bash 배열을 인식하지 못함; 다단계 스크립트는 `bash -s`로 stdin에 전달.
- Kali의 psql: `activity`는 `exploration_id`, `exploration_nodes`는 `payload->>'summary'` 사용; 복잡한 SQL은 파일로 작성해 base64로 전달한 뒤 `psql -f` 실행.

## 6. 알려진 이슈 및 미결 사항 (인계 후 진행 가능한 방향)

1. **skill 사용률 관측**(v0.4.60 빠른 참조 주입 후 검증 대기): 작업을 한 번 실행해 activity에 `Skill` tool_use가 나타나는지 확인.
2. **compactor 비용 절감**: 압축 출력 9.4M 토큰이 단일 항목 중 최고 비용(회고 `docs/retrospective-2026-11-06.md` 참조); 후보 방안 = `compaction_max_tokens` 하향 + 도구 출력 조기 트리밍.
3. **Metasploit RPC 브리지**(PentAGI 아이디어): HexStrike 프리셋을 이미 제공함(v0.4.60). 연동 효과를 지켜본 뒤 네이티브 브리지 구현 여부 결정.
4. **Kali에 SecLists 미설치**(2.5G, GitHub 대용량 파일 다운로드 차단)——네트워크 상태가 좋을 때 설치.
5. **Docker Hub 미배포**: 유지보수자가 `DOCKERHUB_USERNAME`/`TOKEN` secrets 설정 필요; README에는 ghcr만 안내.
6. **과거 작업 paused**(open 의도 19개): 사용자 지시 후 재개; 재개 시 종료 상태 부활 전체 흐름을 탐(v0.4.57 수정).
7. **저산출 타깃 기대치 관리**: 초반 좁은 공격면 안내 구현 완료(<10 자산); 향후「기대 산출 vs 실제」격차 안내로 확장 가능.
8. **병렬 테스트 flake 강화**: 공유 PG DB의 테스트 격리(현재는 DB 재생성으로 우회 중).

## 7. 사용자 선호 요약 (위반 시 재작업, 상세 내용은 메모리 파일 참조)

- **마이너 버전 소폭 진행**, 메이저 버전 올리지 않음; 각 배치마다 독립 릴리스.
- **타깃 데이터 원문 평문 보존**(공식 제출용 1차 데이터이므로 마스킹 금지); **플랫폼 자체 자격 증명은 마스킹 유지**.
- **재테스트는 순수 수동**, 자동 재테스트/알림 금지.
- **SQL 인젝션 보고서에는 반드시 실제 통과가 검증된 sqlmap 재테스트 명령 포함**.
- **작업은 끝날 때 끝내야 함**, 무한 스캔 금지(자동 마무리 기준 내장 완료, 설정 페이지에서 조정 가능).
- **GitHub 대외 창구**: Linux 전용 배포, README 한 줄 설치 명령, Contributors는 유지보수자만 유지.
- **외부 자산 통합**: 전체 패키지 이관 + 배포 체인 연결 + 계층별 검증(단위/E2E/배포 측) 전체 통과 후 패키징.
- **운영 버그 표준 절차**: 데이터 기반 근본 원인 실증 → 코드 수정 → 회귀 테스트 → 릴리스 및 배포.
- Kali는 자유롭게 조작 가능하나 **업그레이드/재시작 전 비종료 작업 존재 여부 확인 필수**; 명시적 지시 없이 사용자 대신 실제 스캔을 재실행하지 말 것.

## 8. 문서 색인

- [CHANGELOG.md](../CHANGELOG.md) — 전체 버전 상세 기록 (권위 문서)
- [retrospective-2026-11-06.md](retrospective-2026-11-06.md) — 12개 작업 효율/비용/채널 데이터 베이스라인
- [peer-tools-comparison-2026-11-06.md](peer-tools-comparison-2026-11-06.md) — 14개 프로젝트 비교 및 통합 목록
- [01-dual-graph-architecture.md](01-dual-graph-architecture.md) ~ [04-approval-and-interception.md](04-approval-and-interception.md) — 아키텍처 설계
- [deployment-manual.md](deployment-manual.md) — 배포/업그레이드/트러블슈팅 기록
- [public-deployment-hardening-2026-10-29.md](public-deployment-hardening-2026-10-29.md) — 공인망 배포 보안 강화 베이스라인
- [model-routing-strategy.md](model-routing-strategy.md) — 역할별 모델 배정 전략
