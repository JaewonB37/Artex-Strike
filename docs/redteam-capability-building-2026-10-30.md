# 레드팀 역량 구축: 킬체인 감사, 경쟁 제품 비교 및 로드맵

> 2026-10-30. 배경: ARTEX를 「취약점 발견 agent」에서 **완전한 레드팀 작전 플랫폼**으로
> 업그레이드 — 공격 전개, 권한 유지, 포스트 익스플로잇, 데이터 수집 4개 방향에 집중.
> 본 문서는 이번 전담 감사의 결론 + 경쟁 제품 비교 + 로드맵으로, 구두 계획을 대체한다.

## 1. 킬체인 역량 매트릭스 (현황 감사)

고전적 킬체인 단계별 점검 (도구 = `hosttools` 호스트 도구, agent = 플랫폼 도메인 도구,
skill = 방법론 패키지):

| 킬체인 단계 | 보유 역량 | 격차 (이번 회차 보완 항목 ✅신규 표기) |
|---|---|---|
| 정찰 Recon | nmap/masscan/httpx/subfinder/dnsx/katana/whatweb + `api-recon` skill + 자산 그래프 | 충분 |
| 무기화 Weaponization | `search_vulns`/`get_poc`(NVD+KEV+GHSA+PoC)/`scan_with_nuclei` + nuclei 템플릿 라이브러리 | 충분 (인텔리전스 계층은 독보적 강점) |
| 초기 침투 Initial Access | sqlmap/dalfox/hydra/약한 자격 증명 + `vuln-hunting` 7개 차원 + 취약점 검증 폐루프 | 충분 |
| **실행 및 거점 확보 Execution** | Bash/nc/ssh + **역연결 리스너 `listener_start`/`sessions` ✅신규** (리버스 셸/OOB 수신 및 증거 보존) | ✅ 보완 완료 (기존 stub 삭제) |
| **권한 상승 PrivEsc** | linpeas ✅신규 / pspy ✅신규 / `search_vulns` 커널 CVE | ✅ 기본 보완 완료 (GTFOBins DB 참조를 skill에 통합) |
| **권한 유지 Persistence** | 방법론 가이드 (`redteam-ops` ✅신규: ssh key/cron/systemd/webshell/자격 증명 계열) | ✅ 방법론 보완 완료. 실행은 Bash 담당 (올바른 경계 — 권한 유지 동작은 본래 일반 명령이어야 함) |
| **자격 증명 탈취 Credential Access** | impacket(secretsdump)/john/hashcat/gitleaks + `auth_request`(자격 증명 재사용) + 자산 `auth` 필드 | responder ✅신규. 메모리 자격 증명 덤프는 Bash+도구로 수행 |
| **측면 이동 Lateral** | netexec/evil-winrm ✅신규/impacket/ssh + chisel/ligolo-ng ✅신규/sshuttle ✅신규/proxychains4 ✅신규 + `net_context`(역연결 주소) | ✅ 주력 구성요소 보완 완료 |
| **데이터 수집 Collection** | find/tar 계열 Bash 명령 + workspace | 방법론 가이드를 skill에 통합 ✅ |
| **데이터 유출 Exfiltration** | MITM 프록시 전체 흔적 기록 + notify(OOB) + listener ✅ + C2 출구 설정 ✅신규 (direct/ssh 릴레이/manual) | ✅ 보완 완료 |
| C2/세션 관리 | listener 세션 기록 ✅ | **대화형 C2는 의도적으로 미구현** (아래 참조) |

결론: 이번 보완을 통해 킬체인 **전 단계에 플랫폼 수준의 지원이 마련**되었다. 남은 과제는
「유무」가 아닌 「깊이」이며 — skill 방법론과 실전 반복을 통해 해결한다.

## 2. C2 출구 아키텍처 (이번 회차 신규, 선택 기능)

레드팀 역연결의 첫 번째 현실 문제: **대상이 어디로 연결해야 하는가**. 3가지 네트워크 형태:

| 형태 | 설정 | 동작 |
|---|---|---|
| 로컬에 공인 IP 있음 / 대상과 동일 내부망 | `mode=direct` (기본값, 무설정) | LHOST가 로컬 NIC 주소 자동 획득 (기본 라우트 소스 주소 또는 지정 NIC) |
| 로컬 공인 IP 없음 + 공인 중계 서버 (관리형 터널) | `mode=ssh` + `c2_relay_ssh=user@host:22` (+비밀번호 또는 개인키 경로) | 플랫폼이 SSH 리버스 터널 자동 구축(`ssh -R 중계 동일 포트→로컬 리스닝 포트`), 단절 시 지수 백오프 재연결, 리스너 중지 시 자동 해제. LHOST = 중계 서버 공인 주소 |
| 로컬 공인 IP 없음 + 수동 포워딩 기설정 | `mode=manual` + `c2_relay_host=<중계 공인 주소>` | 플랫폼은 역연결 정보에 중계 주소 표시만 담당 |

- 설정 진입점: 시스템 설정 API `GET/PUT /api/c2/config` (비밀번호 마스킹 반환).
- **agent에 투명함**: `listener_start`가 `connect_back={lhost,lport,via}`를 반환 —
  페이로드의 역연결 주소는 **이 값을 기준**으로 하며, agent가 네트워크 형태를 직접 판단할 필요 없음.
- 포트 1:1 매핑(중계 포트 = 로컬 리스닝 포트): 규칙이 단순해 수동 점검 시 매핑표 대조 불필요.
- 모두 선택 사항: 미설정 = `direct`, 기존 버전과 동일하게 동작.

**보안 경계**: 리스닝 포트는 1024-65535로 제한(저번대 포트 바인딩은 특권 필요, `hostd` 또는 외부 포워딩 경유).
시작/중지는 차단 규칙 `ask`(수동 승인) 경유. 세션 캡처 상한은 세션당 64KB(플러딩 방지).
대화형 셸은 구현하지 않음(Bash `nc`/`socat` 사용 — **자체 C2 프레임워크를 만들지 않으며**, Sliver/Mythic은
통합 대상임).

## 3. 경쟁 제품 비교 및 벤치마킹

조사 대상: NodeZero(상용 벤치마크), PentAGI, CAI, HexStrike, hackingbuddygpt,
Sliver/Mythic/Havoc(C2 프레임워크 참조군).

| 경쟁 제품 | 핵심 형태 | ARTEX에 주는 시사점 | 채택 현황 |
|---|---|---|---|
| **NodeZero** (Horizon3) | 자율 침투 SaaS. 내부망 측면 이동 및 **증명형 공격 체인**(exploit→권한 상승→측면 이동→영향 증명) 주력 | 당사의 이중 그래프+계보(lineage)가 「공격 체인 증명」을 천부적으로 지원 — 포스트 익스플로잇 매 단계마다 `record_fact`하면 보고서가 자동으로 완전한 체인으로 연결. 이는 아키텍처 수준 강점이므로 실전 시나리오를 지속 투입해야 함 | 레드팀 테스트베드 실전 검증 (§5) |
| **PentAGI** | 멀티 agent 샌드박스 완전 자동 침투 | 아키텍처 동형(planner/worker+그래프). ARTEX의 차별점은 인텔리전스 운영과 증거 체인이므로 차별화 유지 | — |
| **CAI** | 300+ 모델 플러그형 지원, CTF 벤치마크 | 모델 플러그형 지원은 이미 충족(3채널 라운드로빈 실측). CTF 시나리오는 skill 확장 방향으로 활용 가능 | — |
| **HexStrike** | MCP 도구 계층 (150+ 도구) | 당사의 `hostd`+도구 카탈로그와 동일 발상. **MCP 출구**(PM 목록 M25)는 구현 가치 높음 — 외부 agent가 ARTEX 구동 가능 | 로드맵 편입 |
| **Sliver/Mythic** | 다중 프로토콜 C2, 영속화 모듈, 다중 운영자 세션 협업 | **자체 C2 미구축**: 이 영역은 해당 프레임워크의 전문 분야이며, 자체 구축 시 보안 hazard만 초래. 플랫폼은 「수신+증거 보존」(listener)을 담당하고 심화 대화형 작업은 통합으로 처리 | listener 경계 확정 (§2) |
| **hackingbuddygpt** | 초경량 연구용 agent | — | — |

## 4. 이번 회차 구현 목록 (v0.3.87)

1. **역연결 리스너 정식 구현**: `listener/` 패키지(TCP accept 루프, 연결당 유한 캡처,
   우아한 종료), REST `GET/POST /api/listeners` + `GET/.../{name}` + `.../stop`,
   agent 도구 `listener_start`/`stop`/`sessions`, `ask` 규칙 복원(실제 도구 매칭),
   차단 화이트리스트 복원. 실기 테스트: 역연결 배너 캡처, 중복 이름 거부, 중지 후 포트 종료 확인.
2. **C2 출구 설정** (§2): direct/ssh/manual 3가지 형태 + SSH 리버스 터널 관리
   (단절 재연결) + 역연결 주소 해석 및 agent 도구 주입.
3. **hosttools 레드팀 보완**: socat/proxychains4/sshuttle/tcpdump(apt),
   evil-winrm/responder(Kali apt), ligolo-ng(nicocha30, 에셋명 실측) /
   pspy/linpeas(peass-ng, 에셋명 실측) — 포스트 익스플로잇 주력 도구 9종.
4. **`redteam-ops` skill**: 6단계 포스트 익스플로잇 방법론(거점 안정화→권한 상승→권한 유지→자격 증명→
   측면 이동→데이터 수집→마무리) + 증거 규율, 플랫폼 도구와 단계별 연계.
5. **목표 분해 월클락 버그 수정** (`goalsDecomposeTimeout`, Kali 실측에서 발견된 버그, CHANGELOG 참조).

## 5. 후속 로드맵 (레드팀 가치 순)

1. **공격 체인 자동 직렬 연결** (NodeZero 벤치마킹): planner todolist가 이미 직렬 체인을 지원 —
   「포스트 익스플로잇 체인」 의도 템플릿(셸 획득→권한 상승 열거→자격 증명→측면 이동)을 추가해 직렬 체인을 반자동 전개.
2. **Windows 포스트 익스플로잇 패키지**: impacket 풀세트 활용법을 skill에 통합(`secretsdump`/`ntlmrelay`),
   SharpHound 계열 수집기 통합(AD 그래프를 자산 그래프에 편입).
3. **C2 통합** (자체 구축 아님): sliver 클라이언트 설치 레시피 + agent 도구 브리지(`sliver <cmd>`는
   Bash 경유, 세션 상태는 탐색 그래프에 반영).
4. **MCP 출구** (M25): `hostd` 도구 카탈로그를 MCP server로 노출 — 외부 AI agent가
   ARTEX를 직접 구동.
5. **보고서 템플릿**: 레드팀 보고서 템플릿(공격 체인 서술 + 권한 유지 항목 정리 목록 + 수집 데이터 목록),
   docx 내보내기와 연동.
