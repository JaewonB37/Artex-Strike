# rea 스킬 통합: 평가 및 설계안 (issue #119)

> 관련 issue: #119 「rea 도구 및 부속 Skills 통합, 독립적 적응 및 스크립트 기반 갱신 지원」
> 업스트림: https://github.com/morluto/rea (TypeScript/Node, MIT License, desc:
> "Reverse engineer anything with agents, from app behavior down to native binaries.")
> 조사 기준: 업스트림 main @ eac728f39d5daa45654ba29363b13fe45a383973 (2026-12-01)

## 0. 결론 (TL;DR)

**「스킬 계층 통합」 방식을 채택합니다.** rea 전체(248MB 규모의 무거운 Node 저장소로 Artex Strike의 Go 모놀리식
아키텍처와 맞지 않음)를 통째로 가져오지 않고, rea의 가장 가치 있는 리버싱 방법론을 3개의 Artex Strike 내장 스킬
(`rea-binary-reversing` / `rea-app-behavior-analysis` / `rea-vuln-verification`)로 정제하여 내재화합니다.
도구 측면은 모두 Artex Strike의 기존 역량(Bash + 호스트 도구 + code_audit/js_audit/트래픽/자산/증거 체계)을
재사용하며, `scripts/sync-rea-skills.sh`를 통해 pin 기반 스크립트 갱신을 지원합니다.
rea의 bridge 분석기(Ghidra/IDA/Cutter/pwndbg 등)는 **Go 래퍼를 구현하지 않습니다**(사유는 §4 참조).

## 1. rea 역량 목록 (업스트림 실사 결과)

| rea 자산 | 내용 | 침투 테스트와의 관련성 |
|---|---|---|
| `.agents/skills/reverse-engineer-anything/SKILL.md` (34KB) + 8개 references | 핵심 방법론: 타깃 유형 우선 라우팅, 요약 우선, Evidence 대장, 정적/동적 대조, 관찰-추론-미확인 3분법 | **높음**: 방법론 이식 가능 |
| `bridge/ghidra` `bridge/ida` `bridge/cutter` `hopper_bridge.py` | 외부 디스어셈블러용 MCP/Python 브리지 | 중간: 본질적으로 GUI 도구를 Agent 호출용으로 노출 |
| `bridge/android` `bridge/mitmproxy` | APK 분해 / 트래픽 캡처 브리지 | 중간: Artex Strike에 이미 동등 기능 보유 (`apk-reverse` 스킬 + 플랫폼 traffic) |
| `bridge/pwndbg` `bridge/pwntools` | 디버깅 / 익스플로잇 개발 브리지 | 중간: 호스트 gdb/pwntools로 직접 대체 가능 |
| `bridge/native` `bridge/nativeaot` `bridge/process` `bridge/agentenv` | 네이티브 분석 / 프로세스 캡처 / 환경 패키징 | 중하: Bash 네이티브 명령으로 동등; AgentEnv는 rea 고유 제품 형태 |
| `docs/guides/native/*` (ELF/PE/Mach-O/Go/Rust/펌웨어), `docs/guides/runtime/*` (frida/process-capture), `docs/guides/web/*` | 포맷별 심층 분석 매뉴얼 (`native-investigation` 141KB 등) | 높음: 지식 밀도가 높아 필요에 따라 번역 활용 |
| `.agents/skills/rea-*` (bug-fix/changelog/ci-tests-audit/tool-design/analysis-optimization) | rea 개발자 내부용 스킬 | 없음: 침투 테스트 목적과 무관하므로 미반영 |

## 2. 역량 매핑표 (의사결정 근거)

### A. 직접 매핑 (코드 이식 불필요, Artex Strike에 이미 동등 역량 보유)

| rea 역량 | Artex Strike 기존 동등 기능 | 설명 |
|---|---|---|
| APK 분해 / Jadx / apktool / Frida 브리지 (`bridge/android`) | `apk-reverse` (decode/frida-run/rebuild-sign-install 스크립트 내장) + 호스트 도구 | 이미 보유 중이며 플랫폼 증거 체인에 더 잘 맞음 |
| 트래픽 캡처 (`bridge/mitmproxy`) | 플랫폼 traffic 캡처 (기본 활성화) + 호스트 mitmproxy | 이미 보유 중, 플랫폼 캡처는 MITM 흔적 기록 포함 |
| 브라우저 시나리오 재생 (`capture_browser_scenario`) | `playwright-cli` 스킬 | 이미 보유 |
| Electron/JS 정적 분석면 | `js_audit` + `binary-mobile-reversing` (asar 언패킹 섹션) | 이미 보유 |
| 컴포넌트/의존성 → CVE (`inspect_go_binary`/rust 의존성 목록 방식) | `go version -m` + `search_vulns`/`scan_with_nuclei` | 기존 도구 체인 존재 |
| 바이너리 하드닝 검사 (`inspect_binary_hardening`) | Bash `checksec`/`readelf -lW` | 명령 수준에서 동등 |
| 프로세스 관찰 (`bridge/process`) | Bash `strace`/`gdb`/`frida attach` | 명령 수준에서 동등 |
| 증거/결론 대장 (Evidence 체계) | `save_evidence` + `record_fact` + `report_finding` | 플랫폼 네이티브, 매핑 관계는 `evidence-workflows.zh.md` 참조 |

### B. 신규 스킬 필요 (이번 PR에서 구현)

| rea 방법론 | 신규 스킬 | 사유 |
|---|---|---|
| 네이티브 바이너리/펌웨어/패키징 산출물의 「선 라우팅-후 분해」 워크플로 + 포맷별 매뉴얼 | `rea-binary-reversing` | 기존 `binary-mobile-reversing`은 모바일 중심이고 네이티브 바이너리는 4줄뿐임; rea의 native 매뉴얼이 동종 중 가장 완성도 높음 |
| 런타임 관찰 (실행 주체 관찰, 정적↔동적 대조, hook/캡처 규율) | `rea-app-behavior-analysis` | Artex Strike에 독립된 「동적 행위 분석」 방법론 스킬이 없고 frida/strace/playwright가 곳곳에 흩어져 있음 |
| 리버싱 결론 → 재현 가능한 최소 검증 (재계산/실제 호출/차이 대조/대장 마감) | `rea-vuln-verification` | `pentest-verification`은 DB 적재 전 영향 단계 자가 점검용이며, 「리버싱→검증」 기술 실행 체인이 부족함 |

### C. 도구 래핑 평가 (검토 후 미구현 결정)

| 후보 | 결정 | 사유 |
|---|---|---|
| `bridge/ghidra`, `ida`, `cutter`, `hopper`의 Go 래퍼 | **미구현** | 해당 브리지는 호스트 GUI/서버 프로세스(Ghidra/IDA)에 의존하므로 래핑해도 프로토콜 계층만 한 겹 더 씌울 뿐임; Bash에서 headless 명령을 직접 호출하는 것이 동등하며 유지보수 비용이 0임 |
| rea MCP server 전체 연동 | **미구현** | Artex Strike의 Go 모놀리스 + norma 스킬 체계와 맞지 않으며, Node 런타임과 MCP 등록 복잡도 대비 효용이 스킬 계층 통합보다 낮음 |
| AgentEnv 환경 패키징 (`environments/desktop-build`) | **미구현** | rea 고유의 제품 형태이며 Artex Strike에는 대응 개념(AgentEnv 소비자)이 없음 |
| 펌웨어 추출 (`extract_firmware`) | **래핑 안 함, 명령 직접 사용** | `binwalk -e`/`unblob` 한 줄 명령이므로 스킬 문서에 명시하는 것으로 충분함 |

### D. 향후 선택 사항 (발전 항목으로 기록, 이번 PR 범위 외)

- 현장에서 「Ghidra headless 일괄 처리」 요구가 빈번해지면 Go 도구가 아닌 경량
  `scripts/ghidra_headless.sh` 래퍼를 검토할 수 있으며, 실제 사용량을 수집한 뒤 결정합니다.

## 3. 취사선택 사유 (전체를 그대로 가져오지 않는 이유)

1. **규모와 구조**: rea 저장소는 약 248MB의 Node/TypeScript 프로젝트이며 다중 에이전트 프레임워크 어댑터
   (`.claude-plugin`/`.cursor-plugin`/`.codex-plugin`)를 포함합니다. Artex Strike은 Go 모놀리스 + PostgreSQL이며
   스킬은 norma가 `skills/` 디렉터리에서 `SKILL.md`로 로드합니다. 전체를 가져오면 무관한 런타임 전체를
   끌어들여야 하며, 대부분의 내용(프레임워크 어댑터, npm 배포, CI)은 침투 테스트 작업에 가치가 없습니다.
2. **역량 중복**: rea의 APK/트래픽/브라우저 기능은 Artex Strike이 자체 증거 체인에 더 잘 맞는 구현을 이미 보유하고
   있으므로(§2-A), 이식하면 이중 경로와 유지보수 부담만 생깁니다.
3. **핵심 자산은 방법론**: rea에서 진정으로 희소한 가치는 「리버싱 워크플로 규율」— 선 라우팅, 요약 우선,
   관찰/추론/미확인 3분법, 정적≠실행, 증거 대장입니다. 이를 `SKILL.md` 형태의 로컬 스킬로 번역하는 것이
   비용이 가장 낮고 모델 프롬프트 효과도 가장 직접적입니다.
4. **라이선스 및 지속 가능성**: rea는 MIT 라이선스이므로 번역 및 출처 표기로 준수 가능하며, 스킬 텍스트를
   저장소에 버전 관리하고 pin 스크립트(§5)로 업스트림 갱신을 통제하면 「업스트림 main 추종」으로 인한 드리프트를 방지할 수 있습니다.

## 4. 3개 스킬 라인 설계 (이번 PR 산출물)

| skill | 역할 | 바인딩 (`builtinSkillVisibility`) | 트리거 시나리오 |
|---|---|---|---|
| `rea-binary-reversing` | 실행형 | pentest, worker | ELF/PE/Mach-O/.so, 펌웨어, Go/Rust/NativeAOT, 패키징 실행 파일 |
| `rea-app-behavior-analysis` | 방향+실행 | planner, pentest, worker | 동적 Hook, 프로세스/네트워크 행위, 정적↔동적 대조 (planner가 이를 근거로 방향 판단) |
| `rea-vuln-verification` | 실행형 | pentest, worker | 서명 재계산, 키 실제 호출, API 실제 타격, 최소 PoC, 버전 차이 대조 |

각 스킬의 디렉터리 구조는 통일되어 있습니다.

```
skills/rea-*/
  SKILL.md                    # 트리거 조건 / 핵심 규율 / 워크플로 / 도구 체인 매핑 / 출력 규범 / 출처 표기
  references/*.zh.md          # 수동 작성 압축 참고 문서 (포맷별 심층 분석 / 런타임 관찰 / 증거 대조)
  references/upstream/*.md    # 업스트림 원문 미러 (스크립트 자동 생성, 수동 수정 금지)
skills/rea-version.json       # 버전 기록: pin/commit/fetched_at/파일-blob sha 매핑
```

## 5. 스크립트 기반 갱신 (`scripts/sync-rea-skills.sh`)

- **pin**: 기본 pin은 스크립트에 고정되어 있으며(현재 `eac728f3…`), `--pin <commit|tag>`로 갱신할 수 있습니다.
  별도 재정의가 없으면 `skills/rea-version.json`의 기존 pin을 우선 읽습니다.
- **가져오기(fetch)**: blobless 얕은 클론(`--filter=blob:none`, 248MB 저장소에서 선택된 경로의 blob만 다운로드)을
  사용하며, 실패 시 `REA_RETRIES`(기본 3회)만큼 제곱 백오프로 재시도합니다.
- **변환**: 업스트림 references 원문 + 출처 헤더 주석(출처/커밋/blob sha1) → 로컬 `references/upstream/`
  미러에 기록합니다. **수동 작성한 `SKILL.md`와 `*.zh.md`는 절대 건드리지 않습니다.**
- **diff 후 갱신**: 파일별 `cmp`로 변경된 경우에만 쓰며, `--check` 모드는 갱신 필요 여부만 보고합니다(종료 코드 2).
- **멱등성**: pin과 업스트림이 모두 변하지 않으면 반복 실행해도 파일 변경이 0건이며 버전 파일도 덮어쓰지 않습니다
  (`fetched_at`은 실제 변경이 있을 때만 갱신).
- **매핑 화이트리스트**: 3개 스킬 라인과 밀접한 5개 references만 동기화하며,
  `environments`/`desktop-build`/`connection-and-recovery`는 명시적으로 제외합니다(§2-C 사유).
- 사용법과 캐시 디렉터리(기본 `~/.cache/artex_strike/rea-upstream`)는 스크립트 상단 주석과
  `skills/rea-version.json`의 `note` 필드를 참조하십시오.

## 6. 프롬프트 및 등록 조정

- `db/db.go` `builtinSkillVisibility`: 3개 바인딩 추가(§4). 기동 시 `seedBuiltinSkillVisibility`가
  자동 삽입합니다(`ON CONFLICT DO NOTHING`, 사용자의 비활성화 설정을 되살리지 않음).
- `agent/ops_tails.go` `skillRoutingGuidance`(`prompt_chain.go`에 등록된 `skill_routing` 하드 테일):
  바이너리 / 행위 분석 / 리버싱 후 검증 3개 라우팅 항목을 추가하고 「비-APK」 경계를 명시하여
  `binary-mobile-reversing`/`apk-reverse`와 겹치지 않게 합니다.
- planner 측 테일은 수정할 필요가 없습니다. 테이블에 바인딩되면 planner의 `skill_index` 블록
  (`server/assembly.go` `SkillIndexBlock`)이 바인딩된 스킬을 자동으로 나열합니다.

## 7. 라이선스 준수

rea는 MIT License입니다. 3개의 `SKILL.md`와 `*.zh.md` 상단에는 모두
「방법론은 morluto/rea(MIT)에서 번역 및 각색, 업스트림 커밋 `eac728f3…`」을 명시했으며,
업스트림 원문 미러 파일 헤더에는 출처/커밋/blob sha1을 포함했고, `skills/rea-version.json`에
`source`/`license`를 기록했습니다. 코드 복사가 없으며 2차 배포 라이선스 위험이 없습니다.

## 8. 품질 검증

- `db/rea_skill_integration_test.go`: norma 로딩, 가시성 바인딩, 출처 표기, 참고 문서/미러 완비 여부,
  버전 기록 파싱 및 미러 일치 여부 검증.
- `agent/rea_skill_routing_test.go`: 라우팅 테일에 3개 가이드와 시나리오 단서가 포함되고 rea 항목이
  모바일 스킬 경계와 공존하는지 검증.
- 기존 게이트 테스트(`TestEveryShippedSkillIsBoundOrExplicitlyOptOut` 등)가 이번 PR에서 추가된 디렉터리에
  자동 적용되므로, 새 스킬이 바인딩되지 않으면 즉시 실패합니다.
- 빌드 게이트: `go build ./...`, `go vet ./db ./agent`, `gofmt -l` 모두 통과(PR 설명 참조).

## 9. 향후 발전 계획

1. 3개 스킬의 실제 로딩률(스킬 사용 통계)을 관찰하고, 로딩률이 낮은 항목은 `skillRoutingGuidance`의
   트리거 키워드를 다듬습니다.
2. 업스트림 rea 업데이트 시 `--pin`으로 업그레이드하고 diff를 리뷰합니다(스크립트가 파일별 변경 내역 출력).
3. 현장에서 높은 빈도의 수요가 확인되면 §2-D의 headless 래퍼를 재검토합니다.
