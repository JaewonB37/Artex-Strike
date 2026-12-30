# 프록시 및 출구(Egress) 체인

> 적용 버전: v0.4.83+. 타깃 트래픽 = worker가 승인된 타깃으로 보내는 요청; 플랫폼 자체 트래픽 = LLM / 인텔리전스 동기화 / 설치 등.

## 1. 세 가지 출구 경로

| 시나리오 | 출구 | 설명 |
|---|---|---|
| 트래픽 캡처 **켜짐** | 로컬 MITM (`traffic`) | 모든 타깃 트래픽이 녹화 DB로 유입; MITM 업스트림은「프록시 풀 → 전역 프록시 → 직접 연결」순으로 선택 |
| 투명 프록시 포워딩 **켜짐** (캡처 꺼짐) | 로컬 SOCKS5 → 업스트림 체인 | `config.json egress.transparent`; Linux에서 Raw TCP(nmap 반열림 스캔 등)와 DNS가 iptables로 강제 가로채기되어 체인으로 유입; 기동 실패 시 fail-closed(센티넬), [transparent-proxy-forwarding.md](transparent-proxy-forwarding.md) 참조 |
| 트래픽 캡처 **꺼짐**, 프록시 풀에 가용 항목 있음 | 풀에서 업스트림 1개 선택 | 각 에이전트 빌드 시 출구 1개 고정(`ProxyAddr()`); 작업 내 Bash/네이티브 도구 간 일치 |
| 트래픽 캡처 **꺼짐**, 풀 비어 있음/전체 차단 | 전역 프록시 → 직접 연결 | 기존 동작; 엄격 출구(strict egress)가 켜져 있으면 직접 연결로 폴백하지 않고 실패 처리(센티넬 `127.0.0.1:1`) |

**엄격 출구**(`egress_strict_proxy`, 기본값 꺼짐, 프록시 풀 페이지 토글): 풀이 설정되어 있으나 모든 항목이 서킷 브레이커로 차단된 경우 타깃 요청을 즉시 실패 처리하여 실제 IP 노출을 원천 방지합니다. 별도로 `traffic_direct_record_fallback`(기본값 꺼짐)은「직접 연결하되 녹화는 유지」를 허용하며, IP 은닉을 포기하는 대신 증거 연속성을 확보하므로 운영자가 명시적으로 켤 때만 사용합니다.

## 2. 각 실행면의 프록시 커버리지 (v0.4.83 수정 후)

| 실행면 | 프록시 출처 | 상태 |
|---|---|---|
| Bash 자식 프로세스(curl/python/git/feroxbuster…) | `proxyEnv()`: `HTTP(S)_PROXY` / `ALL_PROXY` / `CA` + `EGRESS_PROXY` | ✅ |
| 네이티브 `http_request` / `session_login` | `ToolSet.SetEgressProxy` (worker/planner/mainagent 빌드 시 주입) | ✅ v0.4.83 수정 (이전에는 데드 코드로 직접 연결됨) |
| `job_start` 백그라운드 작업 | `mergeProxyEnv(os.Environ(), egressProxy, CA)` | ✅ v0.4.83 수정 (이전에는 os.Environ만 사용) |
| `run_script` / `poc_scaffold` / 사용자 정의 도구 | Bash에서 실행되며 `proxyEnv` 상속 | ✅ |
| sqlmap / ffuf / httpx / dalfox (수동 명령) | env 지원이 불안정하므로 **명시적 인자 전달 필수**: worker 프롬프트에서 `$EGRESS_PROXY` 사용 요구 | ⚠️ 프롬프트 의존, 강제 아님 |
| `scan_with_nuclei` (도구 조합 명령) | `ToolSet.SetEgressProxy` → `ScanArgs.Proxy` → 명령에 `-proxy` 자동 포함(프록시 미설정 시 생략) | ✅ 코드 강제 (본 버전부터; 아래 server 레벨 레지스트리 제외) |
| nuclei (수동 명령) | worker 프롬프트에서 `-proxy "$EGRESS_PROXY"` 요구; server 레벨 domainReg 인스턴스는 `egressProxy` 없음, 트러블슈팅 4 참조 | ⚠️ 프롬프트 의존, 강제 아님 |
| Monitor (SDK 백그라운드 도구) | SDK SpawnSpec에 Env 미포함 | ❌ 알려진 공백, 타깃 트래픽은 `job_start` 또는 Bash 백그라운드 사용 |
| enrich HTTP 보완 | `m.ProxyAddr()` | ✅ (DNS/UDP는 HTTP 프록시 경유 불가) |
| browser MCP | 캡처 켜짐 시 `--proxy-server=MITM` + CA | ✅ |
| notify / vulnintel / selfupdate / hostd | 유지보수 프록시 또는 직접 연결 (플랫폼 자체 트래픽이므로 의도적으로 타깃 캡처 제외) | ✅ |

> 알려진 공백(본 버전 미수정): `server/assembly.go`의 `buildDomainReg`(L480-491 부근)는 `NewToolSet(nil,"")`로 인스턴스를 생성하고 `SetEgressProxy`를 호출하지 않습니다. 해당 레지스트리는 per-task ToolSet을 갖지 않는 Auto/커스텀 에이전트 전용이며(`AllDomainTools` 주석 참조), 이들 에이전트에 바인딩될 때는 `scan_with_nuclei`에 `-proxy`가 붙지 않습니다. chat/mainagent 경로의 ToolSet에는 `egressProxy`가 이미 주입되어 있어 영향이 없습니다.

환경 변수를 병합할 때는 부모 프로세스의 동일 이름 키를 먼저 제거합니다. POSIX에서는 중복 환경 변수 중 첫 번째 항목이 우선하므로 단순 append하면 자식 프로세스가 여전히 호스트의 구 프록시를 읽게 됩니다. Windows는 환경 변수명의 대소문자를 구분하지 않으므로 일괄 대문자 키를 유지합니다.

## 3. Clash / mihomo 코어

- 페이지: 시스템 → Clash 노드 관리 (`/system/proxypool/clash`)
- 설치: GitHub 공식 소스 + 미러 가속(`gh-proxy.com` 등, `proxypool_mihomo_mirrors`로 덮어쓰기 가능) + 커스텀 URL / 로컬 파일 / PATH 4가지 경로 지원; SHA256 검증 및 이어받기 지원
- 기동: 구독 YAML 또는 URL → 설정 재작성(랜덤 mixed-port만 남기고 루프백 바인딩, 규칙을 단일 `MATCH,<출구>`로 수렴, geo 다운로드 비활성화) → 포트 대기 + 실제 HTTP 생존 확인 → 진입 주소를 `mihomo-local`로 프록시 풀에 등록
- 출구 모드: 고정 그룹 / 고정 노드 / 로드 밸런싱 / url-test / fallback; `external-controller`는 루프백에만 바인딩하고 매번 랜덤 secret을 생성해 노드 지연 시간 측정에 사용
- 헬스 체크: 로컬 mihomo 업스트림이 모두 실패하면 디스크에 저장된 설정으로 자동 재기동; 서킷 브레이커 상태는 재시작 간 영속화(`proxy_pool_break_state`)

## 4. 프록시 풀

- 항목 형식: `http/https/socks5://[user:pass@]host:port`, 이름/가중치/활성화 토글 지원
- 전략: `round_robin` / `sticky_host` / `sticky_host_random` / `random`
- 서킷 브레이커: 연속 5회 실패 시 10분 쿨다운; 능동 헬스 체크 기본 10분 주기, 차단 시 30분; 에이전트는 `proxy_status` / `proxy_report`로 조회 및 보고 가능
- 가져오기(Import): 행 단위로 `host:port` / URL / `host:port:user:pass` 파싱; 기본값으로 가져오기 전 생존 검증을 수행해 불량 행은 제외
- 캡처 꺼짐 시: 각 에이전트 빌드 시 `ProxyPoolPick("")`로 출구 1개를 고정하며, 풀 변경 시 에이전트를 자동 재빌드(`refreshAgentsForEgressChange`)

## 5. SSH 점프 호스트

- 페이지: 시스템 → SSH 점프 (`/system/egress`)
- 비밀번호/개인키는 자격 증명 볼트(XChaCha20-Poly1305, 마스터 키 `data/vault.key` 또는 `POJUN_VAULT_KEY`)로 암호화 저장되며 API는 `credential_id`만 반환
- 기동 후 로컬에 랜덤 SOCKS5 포트를 리슨하며, `use` 한 번으로 `socks5://127.0.0.1:<port>`를 프록시 풀에 추가(`ssh-jump` 항목)
- Clash 노드와 공존 가능하며 비활성화 시 풀에서 즉시 제거

## 6. 트러블슈팅

1. 타깃 요청 불통: 먼저 `proxy_status`로 풀의 가용 수/서킷 브레이커/엄격 출구 상태를 확인한 뒤, 로컬 출구 문제인지 타깃 도달 불가인지 판별합니다.
2. 네이티브 도구가 프록시를 타지 않음: `http_request`가 worker/planner/mainagent 내부에서 호출되었는지 확인하고(v0.4.83부터 자동 주입), Bash 환경에 `EGRESS_PROXY`가 존재하는지 점검합니다.
3. 백그라운드 작업이 프록시를 타지 않음: `job_start`는 이미 상속되며, Monitor는 상속하지 않으므로 `job_start`로 대체합니다.
4. sqlmap / ffuf / httpx / dalfox / 수동 nuclei가 직접 연결됨: 이 도구들은 env 지원이 불안정하여 프롬프트로 명시적 인자 전달을 요구합니다(sqlmap `--proxy="$EGRESS_PROXY"`, ffuf `-proxy "$EGRESS_PROXY"`, httpx `-http-proxy "$EGRESS_PROXY"`, dalfox `--proxy "$EGRESS_PROXY"`, 수동 nuclei `-proxy "$EGRESS_PROXY"`). 출구 프록시를 설정했는데도 직접 연결된다면 먼저 명령어를 확인하십시오. `scan_with_nuclei` 사용 시에는 `run_with_bash`에 `-proxy`가 붙어 있는지 확인하십시오(본 버전부터 자동 부여되며, 정말 없다면 위 알려진 공백에 해당하는 server 레벨 직접 연결 인스턴스를 탄 경우입니다).
5. 엄격 출구 활성화 후 전체 실패: 의도된 동작(fail-closed)입니다. 업스트림을 복구하거나 엄격 출구를 임시로 끄십시오.

## 7. 작업 출구 영수증 (issue #39)

작업이 Agent bundle을 빌드할 때 worker/planner/mainagent 3곳의 `SetProxy` 실제 주입값과 당시의 출구 정책을 읽기 전용 스냅샷으로 기록해 `tasks.egress_snapshot`에 저장합니다(저장 전 민감 정보 제거). 작업 상세의「개요」에 읽기 전용 카드로 표시되며 API는 `GET /api/tasks/{id}/egress`입니다.

- **출구 유형**: `recording_proxy`(캡처 켜짐, 로컬 녹화 프록시) / `transparent_proxy`(캡처 꺼짐, 투명 프록시 포워딩용 로컬 SOCKS5) / `proxy_pool` / `global_proxy` / `direct` / `strict_block`(엄격 출구 센티넬, 요청 반드시 실패). 판정은 `Manager.ProxyAddr()` 분기와 1:1로 대응하며, `server/task_egress_test.go`에서 실제 풀/차단/전역 프록시 상태와 `ProxyAddr()` 반환값을 대조 검증합니다.
- **capture 상태**: `enabled`는 설정값, `injected`는 3개 에이전트에 실제로 녹화 프록시 주소가 주입되었는지 여부(traffic 서브시스템 존재), `effective`는 녹화 프록시가 실제로 리슨 중인지 여부(`Traffic.Running()`: `Start`에 진입했고 아직 반환되지 않은 상태이며 포트 충돌 등 기동 실패 시 즉시 false로 복귀)를 뜻합니다. 세 값이 불일치하면 카드에「리슨 미준비 / 녹화 프록시 사용 불가」를 명시적으로 표시하여 `traffic != nil`을「녹화 중」으로 오인하지 않습니다. `ca_present`는 녹화 신호입니다.
  참고로 `effective=true`라고 해서 모든 트래픽이 녹화되는 것은 아닙니다: MITM 가로채기에 실패한 host는 투명 터널(fail-open)로 통과하며 녹화가 생성되지 않고, `capture.note`에 이 사각지대가 명시됩니다.
- **역할별 기록**: 3개 에이전트가 각자 `ProxyAddr()`를 한 번씩 호출하므로, 캡처 꺼짐 + `round_robin`/`random` 조합에서는 서로 다른 업스트림에 고정될 수 있습니다(`roles_uniform=false`). `sticky_host*` 및 캡처 켜짐 상태에서는 일치합니다.
- **업스트림 선언**: 캡처가 켜져 있을 때만 MITM의 업스트림 정책(풀/전역/직접/엄격 차단)과 빌드 시점의 가용 항목 수를 제시합니다. 실제 출구 IP는 MITM이 요청마다 대상 host 기준으로 선택하므로 **빌드 시점에는 알 수 없습니다**(필드 `observed.known=false`).
- **적용 UA**: 실행면별로 `platform_fixed`(예: 네이티브 http_request의 Chrome/131) / `runtime_default`(curl 계열은 실행 이미지 버전 따름) / `tool_own`(WebFetch/nuclei/browser MCP)과 오버라이드 진입점을 선언합니다. 작업 단위 UA 설정은 없으므로 영수증은 타깃 측이 실제로 수신한 헤더를 단정하지 않습니다.
- **시맨틱**: 404 = 작업 미존재/삭제됨/보관됨; 200 `built=false` = 아직 에이전트 빌드 전; 200 `built=true` = 빌드 시점 스냅샷(실시간 아님, 설정 변경 후 다음 작업 빌드 시 갱신).
- **보안**: 프록시 주소는 scheme/host/port와 `has_auth` 불리언만 보존하며 사용자명/비밀번호/경로/쿼리 문자열은 모두 폐기합니다. 파싱 실패 시 원문을 에코하지 않고 `parse_ok=false`만 표기합니다. 보관(archive) 시 명시적으로 비우며 복원 시 재채움하지 않습니다.
- **향후 계획**: #25 `exchanges.task_id`를 통해「실제 출구 IP / 본 작업에서 녹화된 트래픽 건수」를 영수증에 보완할 수 있으며, 작업 단위 출구/UA 설정은 #16의 후속 단계에 해당합니다.
