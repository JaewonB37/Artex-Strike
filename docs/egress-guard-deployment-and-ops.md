# egress-guard 배포 및 운영 (아웃바운드 트래픽 화이트리스트)

> 컴포넌트 포지셔닝: **민감 정보 유출을 막는 최후의 하드 게이트(B4 승인 백스톱)**. 트래픽은 「평가 대상
> 타깃 + 주요 도구 사이트」로만 허용되며, 그 외 모든 목적지는 차단됩니다. 설령 위험한 스크립트가 시스템에
> 유입되더라도 목적지가 화이트리스트에 없으면 데이터를 외부로 빼낼 수 없습니다.
>
> 소스 코드: `egress-guard/` (BaaRai-ARTEX egress-guard에서 포팅, dnsmasq + ipset 도메인 화이트리스트,
> 전체 구현은 `egress-guard/entrypoint.sh` 참조 — 핵심 204줄 + 이번 포팅 버전에서 SIGUSR1 핫 리로드 추가).

## 1. 적용 범위: Linux + Docker 전용

egress-guard는 두 가지 Linux 호스트 기능에 의존하므로 **Windows/macOS의 Docker Desktop에서는 모두 지원되지 않습니다**:

1. `network_mode: host` — 컨테이너가 호스트의 네트워크 네임스페이스를 직접 사용해야 dnsmasq가 docker
   브리지 게이트웨이 주소에 바인딩할 수 있고, iptables가 호스트의 `DOCKER-USER` 체인을 관리할 수 있습니다.
2. `cap_add: NET_ADMIN/NET_RAW` — 호스트의 iptables/ipset을 수정하기 위해 필요합니다.

따라서 Windows/macOS에서는 **본 컴포넌트를 사용할 수 없으며 자동으로 폴백(다운그레이드)되지도 않습니다**:
`docker-compose.egress-guard.yml`은 windows/macos 변형을 제공하지 않으므로 `docker-compose.windows.yml` /
`docker-compose.macos.yml`과 **중첩하여 사용하지 마십시오**. 비-Linux 환경에서 동등한 유출 방지 기능이
필요한 경우 감사(audit) 기능이 있는 원격 출구 프록시로 대체하십시오(§4 연계 관계 참조). 강제로 중첩할 경우
egress-guard 컨테이너는 NET_ADMIN 효과를 얻지 못해 시작에 실패하거나 조용히 차단하지 않을 수 있습니다
(fail-closed는 Linux 호스트 환경에서만 보장됩니다).

## 2. 아키텍처

```
                    ┌──────────────────────── 호스트 (Linux) ─────────────────────────┐
 artex-strike-guard 네트워크│                                                                 │
 172.31.250.0/24    │   ┌──────────┐      ┌───────────┐      ┌──────────────────────┐  │
                    │   │ postgres │◄────►│   artex-strike   │      │  egress-guard (host) │  │
                    │   └──────────┘ 내부망└────┬──────┘      │ dnsmasq 게이트웨이.1  │  │
                    │  (동일 서브넷, guard 미필터)│ DNS → 172.31.250.1 ───────────────►│  │
                    │                          │ 아웃바운드 → 브리지 → DOCKER-USER ──►│  │
                    └──────────────────────────┼──────────────────────────────────────┘
                                               │ artex_allow/artex_scope 일치 → 허용
                                               │ 그 외 → monitor 로그 기록 / enforce REJECT
```

- 전용 브리지 네트워크 `artex-strike-guard`는 고정 서브넷 `172.31.250.0/24`, 게이트웨이 `172.31.250.1`을 사용합니다
  (서브넷을 사전에 알아야 iptables/DNAT/dnsmasq 규칙을 고정으로 작성할 수 있습니다).
- `artex-strike`의 DNS는 `172.31.250.1`(= egress-guard의 dnsmasq)을 가리킵니다. 다른 DNS 서버로 향하는
  쿼리(dnsx, `dig @8.8.8.8` 등)는 iptables DNAT로 다시 리다이렉트되므로 DNS가 하드코딩된 도구도 우회할 수 없습니다.
- 화이트리스트 접미사에 일치하는 도메인은 해석된 IP가 `artex_allow` ipset에 등록됩니다(마지막 쿼리로부터 6시간 후 만료).
  `lists/scope-cidrs.txt`의 CIDR은 `artex_scope`에 등록됩니다.
- 호스트의 `DOCKER-USER` 체인이 `artex-strike-guard` 서브넷의 **신규** 아웃바운드 연결을 판정합니다. 목적지 IP가
  ipset에 있으면 허용하고, 그렇지 않으면 monitor 모드에서는 커널 로그(접두사 `ARTEX-EGRESS-*`)를 기록하며
  enforce 모드에서는 REJECT 처리합니다.
- 서브넷 내부 통신(artex-strike→postgres)은 영향을 받지 않습니다(규칙은 서브넷을 벗어나는 트래픽에만 매칭됨).

## 3. 활성화 및 자가 점검 (컨테이너 기동 후 selftest로 화이트리스트 동작 검증)

```bash
# 1) 컨테이너 기동 (최초 실행 시 guard 이미지 빌드; Linux 호스트, docker compose v2+)
cp .env.example .env          # 최소한 POSTGRES_PASSWORD 변경
docker compose -f docker-compose.yml -f docker-compose.egress-guard.yml up -d --build

# 2) egress-guard가 healthy 상태가 될 때까지 대기 (healthcheck가 dnsmasq pidfile 확인)
docker compose -f docker-compose.yml -f docker-compose.egress-guard.yml ps
#    기대 결과: egress-guard 상태가 healthy

# 3) 자가 점검 1: 컨테이너 내부 selftest (호스트 방화벽을 건드리지 않고 이미지 및 핵심 로직 검증)
docker build -t artex-strike-egress-guard:local ./egress-guard
docker run --rm --cap-add NET_ADMIN --cap-add NET_RAW \
  -e SELFTEST_SUBNET=172.31.250.0/24 -e SELFTEST_GATEWAY=172.31.250.1 \
  -v "$PWD/egress-guard/selftest.sh:/selftest.sh:ro" \
  --entrypoint bash artex-strike-egress-guard:local /selftest.sh
#    기대 결과: 10개 항목 PASS, fail=0 (stale IP 제거 / 체인 규칙 적용 / enforce REJECT / DNS DNAT /
#              fail-closed DROP 유지 / 0이 아닌 종료 코드 등)

# 4) 자가 점검 2: 실제 호스트에 규칙이 적용되었는지 확인
sudo iptables -S DOCKER-USER | grep -E 'ARTEX-EGRESS|bootstrap-deny'   # 점프 규칙 존재, bootstrap 없음
sudo iptables -t nat -S PREROUTING | grep ARTEX-DNS                      # DNS 리다이렉트 존재
sudo ipset list artex_scope                                             # 작업 범위 CIDR 주입 확인

# 5) 자가 점검 3: artex-strike 컨테이너에서 DNS가 guard를 경유하는지, 화이트리스트 외 도메인은 해석되지만 차단되는지 확인
docker compose -f docker-compose.yml -f docker-compose.egress-guard.yml exec artex-strike \
  sh -c 'nslookup github.com 172.31.250.1 && nslookup example.com 172.31.250.1'
#    두 도메인 모두 해석되어야 합니다 (dnsmasq가 업스트림 DNS 해석을 프록시). enforce 모드에서는
#    curl -m 5 https://example.com 은 REJECT 되어야 하고, curl https://github.com 은 성공해야 합니다.
```

> 참고: `start.sh`는 artex-strike 바이너리의 컨테이너 내부 데몬 스크립트로 docker 컨텍스트를 보유하지 않으므로
> guard 자가 점검을 연결할 수 없습니다. 자가 점검은 위 절차에 따라 호스트에서 실행하십시오(`start.sh` 기본 동작은 변경하지 않음).

## 4. 출구 프록시와의 연계 관계

**egress-guard는 「어디로 갈 수 있는가」를 제어하고, 출구 프록시는 「어디로 나가는가」를 제어합니다.** 두 컴포넌트는 직교하며 중첩해 사용할 수 있습니다.

| 구분 | egress-guard | 출구 프록시 (프록시 풀 / mihomo / SSH 점프 호스트 / 녹화 MITM) |
|---|---|---|
| 다루는 문제 | 목적지 IP가 화이트리스트에 있는가 | 어떤 출구 신원과 경로로 나갈 것인가 |
| 실행 위치 | 호스트 DOCKER-USER 체인 (컨테이너 외부) | 컨테이너 내부 (녹화 MITM / mihomo 로컬 노드) 또는 컨테이너 외부 (원격 프록시) |
| 보호 성격 | 기본 거부 (enforce 모드 시) | 기본 출구 선택 (엄격 출구 활성화 시 실패하면 즉시 차단) |

- **프록시가 컨테이너 내부에 있는 경우**(녹화 MITM, mihomo 로컬 노드, `127.0.0.1` 업스트림): 프록시가 타깃 도메인을
  해석 → 컨테이너 DNS 경유 → dnsmasq → IP가 ipset에 등록 → 프록시가 해당 IP에 연결할 때 guard가 허용합니다.
  **최종 목적지에 대해 guard가 완전히 동작**하며 가장 엄격한 조합입니다.
- **프록시가 컨테이너 외부에 있는 경우**(원격 HTTP/SOCKS 업스트림): guard는 「프록시 IP로 가는 연결」만 볼 수 있습니다.
  프록시의 도메인/IP를 `base-domains.txt`에 추가하면 연결은 성립하지만, **타깃 도메인은 원격 프록시 측에서 해석되므로
  guard가 판정할 수 없습니다**. 이 경우 유출 방지는 원격 프록시 자체의 화이트리스트/감사에 의존하며, guard는
  「알려진 프록시 출구만 허용」하고 우회 직접 연결을 막는 역할로 축소됩니다(enforce + `EGRESS_FILTER_GATEWAY=1`을
  사용하면 서브넷→게이트웨이 방향의 비-DNS 우회까지 차단 가능 — `egress-guard/README.md`의 알려진 한계 참조).
- **OAST 주의**: `base-domains.txt`에 포함된 interactsh 도메인(oast.*)과 GitHub gist는 임의 데이터 수신기이므로
  그 자체로 유출 통로가 될 수 있습니다. OAST를 사용하지 않으면 해당 항목을 삭제하고, gist도 실제로 내려받을 필요가
  있을 때만 유지하십시오.

## 5. 화이트리스트 갱신 절차

두 개의 목록 파일이 존재합니다: `egress-guard/lists/base-domains.txt`(수동 관리하는 주요 도구 사이트)와
`scope-domains.txt` / `scope-cidrs.txt`(자동 생성되는 작업 범위).

- **작업 범위 (자동)**: `scripts/egress_guard_sync.sh`가 PostgreSQL의 `task_scope` 테이블
  (kind=root_domain/subdomain → 도메인, ip/cidr → CIDR, company → 해당 회사 자산 환산)에서
  삭제/아카이브되지 않았고 상태가 created/running/paused/timeout인 작업만 읽어 목록을 작성한 뒤 guard에
  **SIGUSR1 핫 리로드**를 보냅니다(변경 사항이 없으면 동작하지 않음, 멱등). 새 작업이나 새 범위를 즉시
  반영하려면 한 번 실행하십시오:

  ```bash
  ./scripts/egress_guard_sync.sh
  ```

  자동 연동(권장): crontab으로 5분마다 실행하면 새 작업 범위가 다음 주기에 자동으로 화이트리스트에 추가됩니다.

  ```cron
  # crontab -e (root 또는 adm 그룹 사용자, 저장소 루트 디렉터리 기준)
  */5 * * * * cd /opt/artex_strike && ./scripts/egress_guard_sync.sh >> /var/log/egress-sync.log 2>&1
  ```

  참조하는 테이블: `task_scope`(컬럼 `kind/domain/net/company_id`) + `tasks`(`deleted_at/archived_at/status` 필터)
  + `assets`(company 범위 환산 시 `root_domain/domain/ip` 사용).
- **주요 도구 사이트 (수동)**: `egress-guard/lists/base-domains.txt`를 수정(항목마다 용도 주석 작성)한 뒤
  `./scripts/egress_guard_sync.sh`를 실행하거나 `docker compose ... restart egress-guard`로 재시작합니다.
- **보정(캘리브레이션)**: `sudo egress-guard/report.sh`(또는 `"48 hours ago"`)로 차단 기록과 화이트리스트 외
  해석된 도메인을 확인하여 `base-domains` 추가/삭제를 결정합니다.
- **enforce 전환**: `EGRESS_MODE=monitor` 보정 기간이 끝나면 `docker-compose.egress-guard.yml`에서
  `enforce`로 변경하고 `up -d egress-guard`를 실행합니다. enforce 기동은 fail-closed 방식입니다. 먼저
  「서브넷 아웃바운드 전면 거부」를 적용한 뒤 화이트리스트를 구성하며, 도중 실패하면 전면 거부를 유지한 채
  0이 아닌 종료 코드로 종료합니다.

## 6. 장애 대응

| 증상 | 점검 순서 |
|---|---|
| artex-strike 컨테이너 DNS 전체 불통 | 1) `docker compose ... ps`로 egress-guard가 healthy인지 확인; 2) `docker logs artex-strike-egress-guard`로 dnsmasq 리스닝 여부 및 `dnsmasq --test` 통과 여부 확인; 3) 호스트에서 `ss -lunp \| grep :53`으로 53/udp가 172.31.250.1에서 리스닝 중인지 확인; 4) UPSTREAM_DNS 연결 불가 — 내부망 환경이면 `.env`에 `UPSTREAM_DNS=<내부망DNS>` 설정 후 재시작. |
| artex-strike 아웃바운드 전체 차단 (enforce) | guard 기동 실패 시 bootstrap-deny가 유지됩니다(fail-closed 정상 동작): `sudo iptables -S DOCKER-USER \| grep bootstrap-deny` 확인; `docker logs artex-strike-egress-guard`의 FATAL 로그를 확인해 원인을 수정하면 guard가 자동 재시작되며 deny를 해제합니다. |
| 타깃 도메인 해석은 되지만 연결 불가 | 1) `sudo ipset list artex_allow`에 타깃 IP가 들어갔는지 확인; 2) IP 직접 연결 타깃은 `scope-cidrs.txt`에 있어야 함(`add_task_scope`로 범위 추가 후 동기화); 3) `sudo egress-guard/report.sh`로 커널 로그 `ARTEX-EGRESS-*` 차단 기록 확인. |
| 작업 범위가 화이트리스트에 반영되지 않음 | 1) `./scripts/egress_guard_sync.sh` 출력 확인(DB 조회 / 목록 작성 / 핫 리로드 3단계 각각 로그 출력); 2) psql 오류 시 postgres 컨테이너 실행 여부와 `ARTEX_DB_NAME` 확인; 3) 작업 상태가 created/running/paused/timeout이고 삭제/아카이브되지 않았는지 확인; 4) `egress-guard/lists/scope-*.txt` 갱신 여부와 guard의 USR1 수신 여부 확인(`docker logs`에 `SIGUSR1 received: reloading allowlist` 출력). |
| 핫 리로드 실패 | 동기화 스크립트가 `docker compose restart egress-guard`로 폴백합니다(컨테이너 전체 재시작 및 규칙 재구성). 로그에 `reload aborted: dnsmasq config test failed`가 보이면 대개 목록 파일에 잘못된 행이 있는 경우이므로 `lists/` 내 두 파일을 점검하십시오. |
| enforce 상태에서 새 도구 사이트 허용 | `base-domains.txt`에 추가 → 동기화 스크립트로 핫 리로드; 한 번에 반영되지 않으면 `restart egress-guard`. |
| guard가 반복 재시작됨 | `docker logs artex-strike-egress-guard` 확인: 주로 `ARTEX_SUBNET/ARTEX_GATEWAY`와 compose 네트워크 불일치(네트워크 대역을 수동 변경한 경우), 호스트에 DOCKER-USER 체인 부재(dockerd 미실행), iptables 백엔드 비호환(legacy/nft 혼용 — `IPTABLES_BIN`으로 재정의 가능, `entrypoint.sh` 상단 주석 참조). |

## 7. 알려진 제한 사항 (업스트림 설계 계승, `egress-guard/README.md` 참조)

IPv6는 필터링하지 않습니다(네트워크를 IPv4-only로 유지). 컨테이너→게이트웨이 트래픽은 INPUT 체인을 통해 우회할 수
있습니다(선택 옵션 `EGRESS_FILTER_GATEWAY=1`로 차단 가능). CDN 공유 IP로 인한 연쇄 허용이 발생할 수 있습니다.
허용된 목적지(gist / OAST / 범위 내 장악 호스트)를 경유한 데이터 유출은 본 컴포넌트로 막을 수 없습니다. 이는
화이트리스트 모델의 고유한 한계이므로, 심층 방어를 위해 승인 인터셉트 및 출구 프록시 감사와 함께 구성하십시오.
