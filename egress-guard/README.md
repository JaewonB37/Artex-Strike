# egress-guard — 아웃바운드 트래픽 화이트리스트 (Artex Strike 이식판)

DNS 기반 아웃바운드 화이트리스트로, Artex Strike 플랫폼에 "민감 정보 유출 방지"를 위한 마지막 하드 게이트를 제공한다.
트래픽은 **평가할 대상 + 자주 쓰는 도구 사이트**로만 허용하며, 나머지 목적지는 모두 차단한다. 위험한 스크립트가 시스템에
섞여 들어가더라도(예: 악성 PoC가 키를 외부로 유출하려는 경우) 대상이 화이트리스트에 없으면 데이터가 밖으로 나갈 수 없다.

> **Linux + Docker에서만 동작한다.** Windows/macOS의 Docker Desktop은 host 네트워크 모드 +
> NET_ADMIN으로 호스트 방화벽을 관리할 수 없으므로, 해당 플랫폼에서는 "자동 저하"가 아니라 "사용 불가" 상태다.
> 자세한 내용은 [배포 문서](../docs/egress-guard-deployment-and-ops.md)를 참고한다.

업스트림 저장소 BaaRai-ARTEX의 egress-guard(entrypoint.sh / selftest.sh / report.sh /
도메인 및 CIDR 목록 + 204줄 dnsmasq+ipset 핵심 로직)에서 이식했으며, Artex Strike에 맞게 다음과 같이 조정했다.

1. **SIGUSR1 핫 리로드**(추가): `scripts/egress_guard_sync.sh`가 작업 범위 목록을 갱신한 뒤
   guard 컨테이너에 SIGUSR1을 보내면(tini를 통해 entrypoint로 전달) 컨테이너를 재시작하지 않고도 화이트리스트를 다시 적재한다.
2. **pidfile**: dnsmasq PID를 `/run/egress-guard/dnsmasq.pid`에 기록해 동기화 스크립트와
   compose healthcheck에서 사용한다.
3. **작업 범위 연동**: `lists/scope-domains.txt` / `lists/scope-cidrs.txt`는 동기화 스크립트가
   PostgreSQL의 `task_scope` 테이블에서 자동 생성한다. 어떤 사이트를 평가하든 해당 도메인/CIDR이 자동으로 화이트리스트에 추가된다.
4. **base-domains.txt**: 자주 쓰는 도구 사이트를 유지하고 Artex Strike 자체 의존성(GitHub 업데이트 소스 및 미러,
   LLM 공급자, 취약점 인텔리전스 소스, nuclei-templates 다운로드 소스, 알림 채널 도메인 등)을 보충하며 항목별로 용도를 주석 처리한다.

## 동작 원리

1. Artex Strike 컨테이너의 DNS가 이 서비스의 dnsmasq를 가리킨다(compose의 `dns: 172.31.250.1`).
   다른 DNS 서버(dnsx, bbot, `dig @8.8.8.8`)로 향하는 질의도 iptables로 리다이렉트된다.
2. `lists/base-domains.txt` 또는 `lists/scope-domains.txt` 접미사에 일치하는 도메인은 해석된
   IP가 `artex_allow` ipset에 추가된다(마지막 질의로부터 6시간 후 만료).
3. 호스트 `DOCKER-USER` 체인: 보호 대상 네트워크의 신규 아웃바운드 연결은 목적지가 `artex_allow` 또는
   `lists/scope-cidrs.txt`에 있을 때만 허용한다. 나머지는 모두 커널 로그(`ARTEX-EGRESS-*`)에 기록하며,
   enforce 모드에서는 즉시 REJECT한다.

## 모드 (`EGRESS_MODE`, `docker-compose.egress-guard.yml` 참고)

| 모드 | 효과 |
|---|---|
| `monitor`(기본값) | **관찰만 수행** — "차단될 뻔한" 트래픽을 기록하되 실제로는 막지 않는다 |
| `enforce` | 화이트리스트를 실제로 적용하고 나머지 아웃바운드를 거부한다 |
| `off` | 방화벽 규칙을 설치하지 않고 DNS만 제공한다 |

**화이트리스트는 `enforce`에서만 아웃바운드를 제한한다.** 기본값 `monitor`는 보정용 연습 모드이므로 보호를 제공하지 않는다.
보정이 끝나면 compose override에서 `EGRESS_MODE=enforce`로 설정하고 서비스를 재시작한다. enforce 모드 기동은
**fail-closed**로 동작한다. 먼저 "전체 대역 아웃바운드 전면 거부"를 설치하고 화이트리스트가 완성된 뒤에야 해제한다. 어느 한 단계라도
실패하면 전면 거부 규칙을 유지한 채 0이 아닌 코드로 종료하며(Docker가 자동 재시작), guard가 정상적으로 기동될 때까지
Artex Strike 컨테이너는 DNS를 제외한 모든 아웃바운드 연결을 할 수 없다.

## 일상 운영

- **새 대상 평가**: 목록을 수동으로 수정할 필요가 없다. `scripts/egress_guard_sync.sh`를 실행하거나(또는 배포 문서의
  cron 주기 설정)하면 스크립트가 PostgreSQL `task_scope`에서 삭제되지 않은 모든 작업의 도메인/IP/CIDR 범위를 읽어
  `lists/`에 쓰고 핫 리로드한다.
- **보정**: `sudo egress-guard/report.sh`(`"48 hours ago"` 인자 지정 가능). 방화벽에 기록된 연결과
  화이트리스트 밖에서 해석된 도메인을 나열한다.
- **차단 전환**: `docker-compose.egress-guard.yml`에서 `EGRESS_MODE=enforce`로 변경한 뒤
  `docker compose -f docker-compose.yml -f docker-compose.egress-guard.yml up -d egress-guard`를 실행한다.
- 서비스를 중지하면 규칙이 제거된다. dnsmasq가 예기치 않게 종료되면 규칙은 유지된다(fail-closed).

## 알려진 한계 (업스트림 설계 상속)

- **IPv6 미필터링**: 화이트리스트는 IPv4 전용이다(ipset `hash:ip`/`hash:net`). compose 네트워크는 IPv4-only를 유지한다.
  IPv6를 켜려면 `ARTEX_SUBNET6`를 설정해야 하며, enforce 모드에서 ip6tables 전면 거부를 설치한다.
- **호스트/게이트웨이행 트래픽 우회**: 컨테이너→게이트웨이는 DOCKER-USER가 아니라 호스트 INPUT 체인을 탄다.
  게이트웨이 IP에서 포워드 프록시를 실행하지 말고, 필요하면 `EGRESS_FILTER_GATEWAY=1`을 설정해 enforce가 INPUT 규칙을
  추가하도록 한다(기본값 꺼짐, 호스트 INPUT 체인을 수정함).
- 허용된 목적지를 통한 유출(GitHub gist, OAST 서버, 공격자가 장악한 범위 내 호스트).
- DNS 질의에 데이터를 숨겨 유출(느림; `logs/dnsmasq.log`에서 확인 가능).
- CDN 공유 IP: 도메인 하나를 허용하면 같은 IP의 다른 사이트도 함께 허용된다.
- **출구 프록시와 화이트리스트의 관계**: egress-guard는 "어디로 갈 수 있는가"(목적지 IP 화이트리스트)를, 출구 프록시
  (sing-box/프록시 풀/SSH 점프)는 "어디서 나가는가"(출구 신원과 경로)를 제어한다. 프록시가 컨테이너 밖(원격)에 있으면
  guard는 "프록시 IP로 가는" 연결만 보게 되고 도메인 해석은 원격에서 일어나므로, 원격 프록시 자체에 화이트리스트/감사 기능이
  있어야 한다. 프록시가 컨테이너 안(녹화 MITM/sing-box 로컬 노드)에 있으면 업스트림에서 해석된 IP도 이 guard의 제약을 받는다.
  자세한 내용은 배포 문서를 참고한다.

## 파일 구성

```
entrypoint.sh           dnsmasq + ipset + iptables 핵심(USR1 핫 리로드 포함)
selftest.sh             컨테이너 내 자체 점검(실제 ipset/iptables 사용, 호스트 방화벽 미변경)
report.sh               보정 보고서(커널 로그 차단 기록 + 화이트리스트 외 해석 도메인)
test_entrypoint_shim.sh 오프라인 회귀 테스트(iptables/ipset/dnsmasq를 shim으로 대체)
Dockerfile              alpine 3.20 + dnsmasq/iptables/ipset
lists/base-domains.txt  자주 쓰는 도구 사이트 + Artex Strike 의존성(수동 관리)
lists/scope-domains.txt 평가 대상 도메인(scripts/egress_guard_sync.sh가 자동 생성)
lists/scope-cidrs.txt   평가 대상 CIDR(scripts/egress_guard_sync.sh가 자동 생성)
logs/                   dnsmasq 질의 로그(compose에서 호스트에 마운트)
```
