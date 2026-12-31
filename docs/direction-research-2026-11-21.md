# 방향성 조사: 플랫폼 최적화 기회 전경 (2026-11-21)

> 4갈래 웹 조사 교차 종합: ①경쟁 제품 벤치마킹(CAI·CSI/XBOW/Shannon/NodeZero/Pentera/Big Sleep/Strix 등 2025Q4-2026 동향) ②학술 및 평가 프런티어(Cybench/NYU CTF/AIxCC 결승/D-CIPHER/Excalibur/LATS/Voyager 등) ③역량 영역 격차(10개 영역 항목별 평가) ④제품화 및 생태계(시각화/보고서/통합/배포/DX).
> 중복 제거 기준선: `docs/competitor-analysis-2026-11.md`(CAI/PentestGPT/SWE-agent/bbot 메커니즘 계층 P0-P2 목록) 및 `docs/peer-tools-comparison-2026-11-06.md`에서 이미 다룬 결론은 반복하지 않으며, 기존 일정 풀(OPSEC P0/#24a/#23/#25/#22a/#16/#14/#48)과의 융합은 말미에 정리한다.

## 1. 교차 보고서 합의 (3갈래 이상이 독립적으로 지목한 동일 기회 = 최고 신뢰도)

### 1. 프로그래매틱 검증 오라클 (최대공약수, 신뢰도의 핵심 축)
- 경쟁 제품 측: XBOW 1,060건 보고서 중 41%가 완전 유효했던 핵심은 **validators** — 취약점 유형마다 「LLM 검사 + 프로그래매틱 단언」 이중 검증(XSS는 headless 브라우저로 JS 실제 실행을 단언).
- 학술 측: DARPA AIxCC 우승 채점의 핵심은 **PoV 실행 가능 증명**. Google OSS-Fuzz AI 보고서 확인률은 1.3%에 불과 — 오탐률은 업계 전체의 난제. 학술계 합의: 「침투 agent의 신뢰도는 모델이 아니라 harness(검증기/가드레일/컨텍스트 엔지니어링)에 달려 있다」.
- 당사 보유 현황: `evidence_check` 13개 인간 판독 가능 검증 + 독립 재현 강제. **부족한 것은 바로 「기계 검증 계층」**: 취약점 유형별 실행 가능 validator 템플릿으로 업그레이드(XSS 프로브 실행 단언 / SSRF OOB 적중 / RCE 출력 검증 / SQLi 인젝션 지점 완결), PoV 스크립트 통과 시에만 critical/high 보고서 등재 허용.
- 반영: `validators/` 패키지에 vulnclass별 단언기 등록(Playwright/`http_request`/OOB 리스너 재사용). `evidence_check` 점수를 「수동 항목 + 기계 검증 항목」 2단으로 구성. **작업량 M, 효과: 오탐률 핵심 저감 + 보고서 신뢰도 질적 도약.**

### 2. 경험 축적 (skill library / 무기창고)
- 학술: Voyager 스킬 라이브러리 패러다임(스킬 = 시맨틱 검색 가능한 호출형 코드). EnIGMA 어블레이션 「데모 궤적 +6.2 최대 이득 요인」.
- 경쟁 제품: XBOW traces 피드백 강화, CAI 23만 세션 궤적 데이터셋, NodeZero 결정적 플레이북 리플레이.
- 당사 보유 현황: activity 전량 기록 + 정적 방법론 skill 21개 + 테스트베드. **부족한 것은 바로 「성공 체인 → 재사용 가능한 자산」**: 작업 마무리 시 검증된 공격 체인을 파라미터화된 playbook(YAML: 전제 조건/단계/validator/적용 핑거프린트)으로 정제해 DB에 저장하고, 신규 작업 시 대상 핑거프린트로 검색해 주입.
- 반영: `playbooks/` 라이브러리 + planner 의도 배정 시 검색 주입 + 마무리 정제 훅. **작업량 M, 장기 복리 효과.**

### 3. 정량화 가능한 벤치마크 회귀 검증
- 학술: Cybench/NYU CTF/CAIBench/PentestEval 단계별 채점. 「flag-oracle 편법 가능 → 사전 오라클 없는 실타겟」 추세.
- 경쟁 제품: PentestGPT의 XBOW suite 86.5% 공개, CAIBench 메타 벤치마크.
- 당사 보유 현황: 로컬 테스트베드 + 동종 비교 #12 「CAIBench 스타일 회귀 평가」 후보(미구현).
- 반영: 이중 벤치마크 — 테스트베드 계층(ground-truth 취약점 목록 + 5대 지표 JSONL) + 공개 계층(XBOW validation suite 샘플링 / CTF 샘플링 점수 공개). 매 버전 1회 실행으로 회귀 방지. **작업량 S-M.**

### 4. MCP server화 (제품 계층 독자 영역이나 레버리지 최고)
- 업계 선례: Orca Security가 플랫폼 역량을 MCP server로 노출(Claude에서 직접 호출). Anthropic 공식적으로 해당 패턴 인정.
- 당사는 agent 플랫폼 + 셀프 호스팅 싱글 테넌트 — **「스스로가 타인의 도구가 되는 구조」에 천부적으로 적합**: `list_tasks`/`get_findings`/`run_recheck`/`agent_status`/`traffic_search`를 MCP server로 노출해 사용자가 Claude/Cursor에서 Artex Strike을 직접 지휘.
- 반영: Go MCP server(기존 라우팅 handler 의미론 재사용), MCP 프리셋 역마운트. **작업량 S-M, 확산 레버리지.**

## 2. 계층별 기회 전경

### 검증 및 신뢰 계층
| 기회 | 출처 | 효과 | 작업량 |
|---|---|---|---|
| 1. 프로그래매틱 validator 라이브러리 + PoV 강제 (합의 1 참조) | XBOW/AIxCC | 오탐률 질적 개선 | M |
| 2. 증거 원문 역검증 | 동종 비교 P0#2 (기조사) | 환각 방지 하드 게이트 | S |
| 3. 도구 출력 통합 절단 + 재열람 핸들 | 동종 비교 P0#1 (기조사, 토큰 최대 페인포인트) | worker input -25% | S |
| 4. 인젝션 필터 계층 (대상 응답 = 신뢰 불가 입력) | 동종 비교 P0#4 + 학술 WASP | 대상 측 하이재킹 방지 | S |
| 5. 위험 등급 다이얼(`safe`/`loud`/`invasive`) + 고위험 승인 큐 | 학술 HITL 등급화 + 동종 비교 P2 | 인가 경계 제어 가능 | S-M |

### 경험 및 지능 계층
| 기회 | 출처 | 효과 | 작업량 |
|---|---|---|---|
| 6. Playbook 무기창고 (합의 2 참조) | Voyager/XBOW | 작업 간 복리 축적 | M |
| 7. 변종 분석 의도군 (취약점 발견 → 동일 패턴 변종 의도 자동 배정) | Naptime/Big Sleep (동종 비교 P2 기등재) | 0day 진입 | S |
| 8. planner 점수에 TDA 4차원 추가(시야/증거 신뢰도/컨텍스트 부하/과거 성공률) | Excalibur (동종 비교 P1#9 기등재) | 난이도 인지 계획 | S |
| 9. 대상 가치 다중 신호 채점(외관/WAF/엔드포인트 수/기술 스택) | XBOW | 우선순위 최적화로 토큰 절감 | S |
| 10. MCTS 공격 경로 탐색 (다중 가설 분기+가지치기+롤백) | LATS/AEGIS | 막다른 길 감소 | L (장기) |

### 역량 영역 계층
| 기회 | 출처 | 효과 | 작업량 |
|---|---|---|---|
| 11. **클라우드/컨테이너 체인**: SSRF → 169.254 메타데이터 → 임시 자격 증명 → TruffleHog/클라우드 API 읽기 전용 열거 | 역량 영역 보고서 (S급 최고 ROI) | 클라우드 블루오션 개척 | S |
| 12. **공급망/JS 심화**: sourcemap 복원 + gitleaks 시크릿 스캔 + OSV 비교(`js_audit` 연동) | 역량 영역 보고서 | S급 증분 | S |
| 13. **API BOLA 이중 세션 diff**: 스키마 파싱 → 객체 ID 매트릭스 → 일반 vs 특권 세션 응답 diff | 역량 영역 보고서 + OWASP API Top 10 | 비즈니스 로직 사각지대 보완 | M |
| 14. **브라우저 공격 시맨틱 계층**: XSS 프로브 단언(페이로드 착지/CSP 적중) / CSRF PoC 생성 / 클릭재킹 탐지 | 역량 영역 보고서 + XBOW validators | 증거 품질 향상 | S-M |
| 15. **내부망 AD 「분석 제안」**: bloodhound-python 수집 → BH JSON → LLM 공격 경로 → 수동 확인 후 실행(자율 측면 이동 금지) | 역량 영역 + NodeZero | 점→면 확장 | M |
| 16. **exploit 데이터 통합**: CVE → PoC 인덱스 캐시 → 핑거프린트 매칭 → 가드 심사 + 샌드박스 사전 점검 | 역량 영역 보고서 | nuclei 외 PoC 라이브러리 | M |
| 17. MobSF 정적 스캔 피드백 (APK → 하드코딩 키/숨겨진 API → 웹 파이프라인) | 역량 영역 보고서 | 모바일 진입점 | S |

### 오케스트레이션 계층
| 기회 | 출처 | 효과 | 작업량 |
|---|---|---|---|
| 18. SimHash + 시각적 유사 자산 클러스터링 (다중 대상 중복 제거) | XBOW | 다중 대상 효율 + 은밀성 | S |
| 19. 결정적 공격 플레이북 + 정기 리플레이 + 수정 retest 폐루프 | NodeZero/Pentera | 일회성 → 지속 서비스 | M |
| 20. 다중 harness 블랙보드 오케스트레이션 (Artex Strike과 외부 agent 상호 보완) | CAI·CSI 논문 (19/33 vs 15/33) | +25% 해결률 근거 | L (장기) |

### 제품 계층
| 기회 | 출처 | 효과 | 작업량 |
|---|---|---|---|
| 21. **플랫폼 MCP server화** (합의 4 참조) | Orca/Anthropic 선례 | 확산 레버리지 | S-M |
| 22. **검증된 공격 경로 그래프**(실증 엣지 강조 + 실패 사유 접기 주석) + 의사결정 타임라인 리플레이 | Pentera/CAI `/graph` + 학술 로그 추출 검증(70-90% 정확도) | 투명성 셀링 포인트 | M |
| 23. SARIF 2.1 내보내기 + GitHub Action 게이트 | Shannon/DefectDojo | SDLC 연동 | S |
| 24. 재현 명령 표준 컴포넌트 (sqlmap 재테스트 블록을 전체 발견 유형으로 확대) | 사용자 필수 요구 + 업계 희소 | SRC 핵심 가치 | S |
| 25. 보고서 엔진 업그레이드: ATT&CK/OWASP/PTES 매핑 챕터 + findings 라이브러리 | Reconmap/PlexTrac | 납품 품질 | M |
| 26. Telegram/Feishu 봇(알림 + 화이트리스트 명령) + 작업 단위 webhook | 제품화 조사 | 원격 제어 | M |

## 3. 기존 일정 풀과의 융합

**기존 일정 풀 (유지)**: OPSEC P0(신원 Profile + tls-client + 도구 인자 가드 + 페이로드 위생) → #24a 다중 역할 자격 증명 풀 → #23 crypto-relay → #25 트래픽 TTL → #22a 시간창 스케줄링 → #16 작업 단위 출구 프록시 → #14 인텔리전스 소스 → #48 내보내기/가져오기.
**동종 비교 기등재 미구현 항목** (통합 정리): #3 의도 하드 예산, #2 증거 역검증, #1 출력 절단, #4 살균, #8 상태 머신, #9 TDA 점수, #12 회귀 평가 — 모두 본 목록의 대응 항목으로 통합하여 별도 나열하지 않음.

**융합 제안 (배치별)**:
- **v0.4.92 (검증 계층 스프린트)**: validator 라이브러리 초기판(XSS/SSRF/RCE 3종 우선) + 출력 절단 + 증거 역검증 + 의도 하드 예산 — 4개 모두 동종 비교 P0와 이번 합의 1의 교집합으로 일괄 마무리.
- **v0.4.93 (역량 영역 퀵윈)**: 클라우드/컨테이너 체인(#11) + sourcemap/시크릿 스캔(#12) + 브라우저 프로브(#14 초기판) — S급 3종.
- **v0.4.94 (경험 계층)**: playbook 무기창고(#6) + 변종 분석 의도군(#7) + SimHash 클러스터링(#18).
- **v0.4.95 (제품 계층)**: MCP server화(#21) + SARIF/CI(#23) + 재현 명령 표준 컴포넌트(#24).
- **지속**: 벤치마크 회귀(합의 3)를 매 버전 게이트로 운영, 테스트베드 ground-truth 선행.
- **장기**: AD 분석 제안(#15), exploit 인덱스(#16), 결정적 플레이북 리플레이(#19), TDA 점수(#8), MCTS(#10), 블랙보드 오케스트레이션(#20).

**명확히 하지 않는 항목 (다중 경로 합의)**: 퍼징 인프라 자체 구축, 무선/물리 보안, 피싱 자율 발송, 무거운 RBAC, Tauri 데스크톱 셸, Neo4j, LangGraph 기반 교체.

## 4. 원본 보고서 색인

4갈래 전체 조사 원문은 세션 기록 참조. 주요 외부 링크:
- 경쟁 제품: github.com/aliasrobotics/cai (CSI 논문 arXiv:2605.28334), xbow.com/blog/top-1-how-xbow-did-it, github.com/KeygraphHQ/shannon, horizon3.ai/nodezero, pentera.io, projectzero.google (Big Sleep), usestrix/strix, attackforge.com
- 학술: cybench.github.io, github.com/NYU-LLM-CTF/nyuctf_agents (D-CIPHER arXiv:2502.10931), arXiv:2505.17107 (CTFAgent), arXiv:2510.24317 (CAIBench), arXiv:2512.14233 (PentestEval), arXiv:2605.10834 (wild 평가), darpa.mil/news/2025/aixcc-results, arXiv:2305.16291 (Voyager), arXiv:2310.04406 (LATS), arXiv:2601.22720 (AEGIS), anthropic.com/research/effective-context-engineering-for-ai-agents
- 역량 영역: github.com/cdk-team/CDK, github.com/trufflesecurity/trufflehog, github.com/omar2535/GraphQLer, github.com/MobSF/Mobile-Security-Framework-MobSF, github.com/nomi-sec/PoC-in-GitHub, owasp.org/API-Security
- 제품화: orca.security (MCP server 선례), claude.com/blog (building-agents-that-reach-production-systems-with-mcp), docs.github.com/upload-sarif, defectdojo.com/integrations/sarif, github.com/reconmap/pentest-reports, pentestreports.com/templates
