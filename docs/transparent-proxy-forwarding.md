# 투명 프록시 포워딩 (아웃바운드 신원 은닉 핵심)

> 적용 버전: v0.4.126+ (본 기능은 PR을 통해 병합됨). 설계는 ARTEX-CC의
> `traffic/socks5.go`(RFC 1928 SOCKS5, 722줄 / 21개 함수)와 `traffic/transparent.go`
> (SO_ORIGINAL_DST 투명 포워딩, 419줄 / 13개 함수)에서 포팅되었습니다. 원 저장소 코드는
> 완성되어 있었으나 호출부(caller)가 없었습니다. 본 기능은 해당 설계를 참고하여 Artex Strike egress
> 경로에 맞게 재구현하고 배선했습니다(단순 복사가 아니라 네이밍, 로그, 설정을 Artex Strike 관례에
> 맞추었으며 원격 DNS 해석과 업스트림 체인을 추가했습니다).

## 1. 해결하려는 문제

Artex Strike의 기존 `EGRESS_PROXY` 메커니즘은 「프록시를 인식하는」 HTTP 계열 트래픽만 제어할 수 있었습니다.

| 트래픽 유형 | 기존 동작 | 본 기능 적용 후 |
|---|---|---|
| HTTP(S) 도구 트래픽 (curl / sqlmap / nuclei -proxy 등) | EGRESS_PROXY(HTTP 프록시) 경유 | 로컬 SOCKS5 → 업스트림 체인 (socks5h 원격 해석) |
| Raw TCP 소켓 (nmap `-sS` 하프오픈 등, 프록시 환경변수 미참조) | **타깃에 직접 연결, 실제 IP 노출** | Linux: iptables REDIRECT 강제 가로채기 → 투명 TCP → 업스트림 체인 |
| DNS 쿼리 (시스템 리졸버 / nmap `-sL` 등, 53/udp 사용) | **로컬 해석, DNS 핑거프린트 노출** | Linux: 53/udp REDIRECT → DNS 포워더 → 체인 경유 TCP DNS 원격 해석 |

**연결 지점(배선)**: `config.json`의 `egress.transparent` 섹션(아래 참조). 활성화 시 동작은 다음과 같습니다.

- `server/manager.go`가 기동 시 `egress.NewTransparent(...).Open()`, 종료 시 `Close()`
  (iptables 규칙 정리 포함)를 호출합니다.
- `Manager.ProxyAddr()`는 트래픽 캡처가 꺼져 있을 때 로컬 SOCKS5(`socks5://127.0.0.1:1080`)를 반환하며,
  `agent/worker.go`의 `proxyEnv`가 이를 Bash 환경에 주입합니다: `ALL_PROXY=socks5h://…`,
  `EGRESS_PROXY=socks5://…` (`HTTP(S)_PROXY`는 설정하지 않음 — curl이 socks 주소를 HTTP
  프록시로 잘못 취급해 깨지기 때문).
- 작업 출구 리시트(`GET /api/tasks/{id}/egress`)에 출구 유형 `transparent_proxy`가 추가되어
  `ProxyAddr()`의 투명 프록시 분기와 1:1로 일치하도록 테스트로 고정되어 있습니다.

**fail-closed**: `egress.transparent.enabled=true`이지만 체인 기동에 실패한 경우(업스트림 비어 있음 /
리스닝 포트 충돌 / iptables 적용 실패), `ProxyAddr()`는 엄격 출구 센티넬(`http://127.0.0.1:1`)을
반환하여 타깃 요청이 반드시 실패하도록 만듭니다. 절대 직접 연결로 폴백하지 않습니다.

## 2. 아키텍처

```
도구 프록시 트래픽 (curl/ALL_PROXY/sqlmap)
      │ CONNECT(도메인)
      ▼
로컬 SOCKS5 서버   127.0.0.1:1080   socks5.go (루프백 전용, socks5h 시맨틱)
      │
Raw TCP (nmap 하프오픈 등)
      │ iptables -t nat OUTPUT -j ARTEX_TPROXY → REDIRECT
      ▼
투명 TCP 리스너    127.0.0.1:1081   tproxy_*.go (SO_ORIGINAL_DST로 원본 목적지 복원)
      │
DNS 쿼리 (53/udp)
      │ REDIRECT
      ▼
DNS 포워더         127.0.0.1:1053   dnsproxy.go (UDP→TCP DNS 패킷 전달)
      │
      ▼
업스트림 체인 chain.go —— socks5://[user:pass@]host:port
   (mihomo 로컬 mixed-port 또는 외부 SOCKS5; 도메인은 ATYP=0x03으로 원격 해석)
      │
      ▼
사용자 프록시 풀 출구 (mihomo 노드 / 외부 socks5 서버)
```

루프 방지 3중 설계(중요):

1. `ARTEX_TPROXY` 체인의 첫 번째 규칙 `-d 127.0.0.0/8 -j RETURN`: 플랫폼 자체 및 업스트림 체인
   다이얼링(업스트림이 루프백 mihomo인 경우)이 영향을 받지 않도록 합니다.
2. 업스트림이 리터럴 IP인 경우 `-d <업스트림IP> -j RETURN`을 자동 생성하여 체인 다이얼링이 자기 자신으로
   되돌아오지 않게 합니다.
3. 최후 방어선: 투명 리스너의 `Drop` 루프 감지 — `SO_ORIGINAL_DST`로 복원한 목적지가 업스트림 또는
   리스너 자신이면 즉시 폐기합니다(규칙 설정이 누락되어도 루프가 생기지 않음).

## 3. 설정 (`config.json` → `egress.transparent`)

```jsonc
"egress": {
  "transparent": {
    "enabled": false,                 // 전체 활성화 스위치
    "listen_socks5": "127.0.0.1:1080",// 로컬 SOCKS5 (도구 프록시 트래픽 진입점)
    "listen_tcp": "127.0.0.1:1081",   // 투명 TCP REDIRECT 수신 (Linux 전용)
    "listen_dns": "127.0.0.1:1053",   // DNS 포워딩 UDP 리스너
    "upstream": "mihomo",             // 업스트림 체인: "mihomo"(현재 mixed-port 사용)
                                      // 또는 socks5://[user:pass@]host:port(외부 socks5)
    "remote_dns": "1.1.1.1:53",       // 원격 DNS (host:port, 도메인 입력 가능)
    "netns": "",                      // 선택: iptables를 적용할 netns 이름 (§5 참조)
    "apply_iptables": false,          // 플랫폼이 REDIRECT 규칙을 자동 적용/정리할지 여부
    "exclude_cidrs": ["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"]
                                      // REDIRECT 예외 대역 (내부망 타깃은 직접 연결)
  }
}
```

- `upstream: "mihomo"`는 기동 시 `socks5://127.0.0.1:<현재 mixed-port>`로 해석됩니다.
  mihomo가 실행 중이지 않으면 기동에 실패합니다(fail-closed). 먼저 「시스템 → Clash 노드 관리」에서 코어를 시작하십시오.
- `apply_iptables`의 기본값은 **false**(보수적 설정)입니다. 이 상태에서는 리스너만 띄우고 방화벽은 건드리지
  않으며, 기동 로그에 raw socket이 강제 가로채기되지 않음이 안내됩니다. `true`로 설정하면 플랫폼이 규칙을
  자동 적용하고 종료 시 정리합니다(root 또는 `CAP_NET_ADMIN` 권한 필요).
- 기본적으로 RFC1918 사설망은 예외 처리됩니다(일반적인 인가 테스트 대상이 내부망에 있어 강제 가로채기 시 L2 직접 연결이
  깨질 수 있음). 「전체 강제 가로채기」가 필요하면 `"exclude_cidrs": []`를 명시적으로 지정하십시오.

## 4. iptables 규칙 및 수동 배포

`apply_iptables=false`일 때 동등한 규칙을 수동으로 적용할 수 있습니다(또는 `egress` 패키지의
`buildRedirectRules` 생성 로직 참고, 단위 테스트로 검증됨). 기본 리스너 기준 규칙은 다음과 같습니다.

```bash
iptables -t nat -N ARTEX_TPROXY
iptables -t nat -A ARTEX_TPROXY -d 127.0.0.0/8 -j RETURN
# 예외 대역 (필요에 따라 조정)
iptables -t nat -A ARTEX_TPROXY -d 10.0.0.0/8 -j RETURN
iptables -t nat -A ARTEX_TPROXY -d 172.16.0.0/12 -j RETURN
iptables -t nat -A ARTEX_TPROXY -d 192.168.0.0/16 -j RETURN
# Raw TCP → 투명 리스너 (nmap 하프오픈도 우회 불가)
iptables -t nat -A ARTEX_TPROXY -p tcp -j REDIRECT --to-ports 1081
# DNS → 로컬 포워더 (체인 경유 TCP DNS 원격 해석)
iptables -t nat -A ARTEX_TPROXY -p udp --dport 53 -j REDIRECT --to-ports 1053
# OUTPUT 체인 1번 위치에 삽입 (Docker 등 자체 체인보다 우선)
iptables -t nat -I OUTPUT 1 -j ARTEX_TPROXY
```

정리:

```bash
iptables -t nat -D OUTPUT -j ARTEX_TPROXY
iptables -t nat -F ARTEX_TPROXY
iptables -t nat -X ARTEX_TPROXY
```

## 5. 선택적 하드닝: agent 프로세스를 「프록시만 통과 가능한」 netns에 격리

agent 프로세스를 독립된 네트워크 네임스페이스에 배치하면 REDIRECT 규칙이 해당 netns에만 적용되어
(`netns` 설정 항목 + `applyRedirectRules(rules, netns)`), 플랫폼 자체 프로세스는 영향을 받지 않습니다.

1. 투명 프록시의 세 리스너를 veth 피어 IP에 바인딩합니다(예: `listen_socks5` / `listen_tcp` /
   `listen_dns`를 모두 `10.99.0.1:<port>`로 변경).
2. netns를 생성합니다(스크립트는 `egress.netnsSetupScript`가 생성하며 veth 페어, 기본 라우트,
   `ip_forward` 설정 포함):

```bash
ip netns add artex-strike-agent
ip link add veth-po0 type veth peer name veth-po1
ip link set veth-po1 netns artex-strike-agent
ip addr add 10.99.0.1/24 dev veth-po0
ip netns exec artex-strike-agent ip addr add 10.99.0.2/24 dev veth-po1
ip link set veth-po0 up
ip netns exec artex-strike-agent ip link set veth-po1 up
ip netns exec artex-strike-agent ip link set lo up
ip netns exec artex-strike-agent ip route add default via 10.99.0.1
sysctl -w net.ipv4.ip_forward=1
```

3. `netns: "artex-strike-agent"` + `apply_iptables: true`로 설정하면 규칙이
   `ip netns exec artex-strike-agent iptables …`를 통해 해당 netns의 OUTPUT 체인에 적용됩니다.
4. agent 측 실행: `ip netns exec artex-strike-agent <cmd>…`. netns 내부의 어떤 프로세스도 raw TCP/DNS로
   프록시 체인을 우회할 수 없습니다.

## 6. 플랫폼 호환성

| 플랫폼 | SOCKS5 서버 | DNS 포워더 | 투명 TCP + iptables |
|---|---|---|---|
| Linux | ✅ | ✅ | ✅ (`apply_iptables`) |
| Windows / macOS | ✅ | ✅ | ❌ SOCKS5+DNS 모드로 폴백 (기동 로그에 명시; raw socket 강제 가로채기 불가) |

Linux 전용 로직은 모두 `egress/tproxy_linux.go`(`//go:build linux`)에 있으며, 나머지 플랫폼은
`tproxy_other.go` 스텁 구현으로 컴파일을 보장합니다. `go build ./...`는 Windows와 Linux 양쪽 플랫폼에서 검증됩니다.

## 7. 자가 테스트 (「프록시 종료 시 nmap/DNS 전면 실패」 검증)

전제 조건: Linux + root + 사용 가능한 mihomo 또는 외부 socks5 업스트림, `egress.transparent`가
§3에 따라 활성화됨(`apply_iptables: true`).

1. **프록시 체인 자체 검증**:
   ```bash
   curl -x socks5h://127.0.0.1:1080 https://api.ipify.org   # 출구 IP = 업스트림 노드 IP
   ```
2. **DNS 강제 원격 해석 검증** (호스트 시스템 리졸버가 직접 쿼리를 발생시키지 않음):
   ```bash
   # 터미널 A: tcpdump로 53/udp 직접 연결 감시 (1053으로 REDIRECT되는 트래픽만 보여야 함)
   tcpdump -n -i any udp port 53
   dig @127.0.0.1 -p 1053 example.com A     # 또는 그냥 dig example.com (REDIRECT가 가로챔)
   # 대조: IP가 변경되면 원격 해석이 정상 동작 중임을 의미
   dig +short myip.opendns.com @resolver1.opendns.com
   ```
3. **Raw TCP 강제 가로채기 검증**:
   ```bash
   nmap -sS -Pn -p 80 <외부 타깃>   # 결과가 정상 출력되며 모든 트래픽이 업스트림 노드를 경유
   tcpdump -n -i any 'tcp[tcpflags] & tcp-syn != 0 and not dst net 127.0.0.0/8'
   # 타깃 측에서 보이는 SYN 출발지 IP는 업스트림 노드 IP여야 함 (로컬 실제 IP가 아님)
   ```
4. **fail-closed 검증 (핵심 인수 항목)**:
   ```bash
   iptables -t nat -D OUTPUT -j ARTEX_TPROXY   # 강제 가로채기 해제 (또는 플랫폼 중지)
   nmap -sS -Pn -p 80 <외부 타깃>               # 기대: 모두 실패/타임아웃 (SYN이 타깃에 도달하지 않음)
   dig example.com                             # 기대: 해석 실패
   curl -x socks5h://127.0.0.1:1080 https://example.com  # 기대: 실패 (센티넬, 직접 연결 안 함)
   iptables -t nat -I OUTPUT 1 -j ARTEX_TPROXY # 복구
   ```
   강제 가로채기를 해제한 뒤에도 nmap/DNS가 직접 연결에 성공한다면 규칙 삽입 위치나 예외 대역 설정이 잘못된
   것이므로 `iptables -t nat -L OUTPUT -n -v`와 `ARTEX_TPROXY` 체인의 패킷 카운터를 점검하십시오.

## 8. 기존 출구 메커니즘과의 관계

- 트래픽 캡처(MITM)와 **공존**: 캡처가 켜져 있을 때 `ProxyAddr()`는 여전히 녹화 프록시를 반환하며(HTTP
  계열 트래픽은 정상 녹화), 투명 프록시는 사이드패스에서 raw socket/DNS를 강제 가로챕니다. 두 경로의 출구를
  동일한 mihomo 노드로 지정해 「타깃 측에서 보이는 출발지 IP」를 일치시키는 것을 권장합니다.
- 캡처가 꺼져 있을 때 `ProxyAddr()`의 우선순위: 캡처 켜짐 → **투명 프록시(본 기능)** → 프록시 풀
  → 전역 프록시 → 직접 연결. 투명 프록시가 켜지면 프록시 풀/전역 프록시는 업스트림 체인의 선택적 출구로만 동작합니다.
- 작업 출구 리시트에 `transparent_proxy` 유형이 추가되었으며(`server/task_egress.go`),
  `TestClassifyEgressRouteTransparentProxy` 테스트로 `ProxyAddr()`와 일치 여부를 검증합니다.
