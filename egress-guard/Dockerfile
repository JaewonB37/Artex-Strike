# egress-guard: DNS 기반 아웃바운드 허용 목록(Artex Strike 포팅판, 원본: BaaRai-ARTEX egress-guard).
# 호스트 네트워크 네임스페이스에서 실행되며(network_mode: host, docker-compose.egress-guard.yml 참조),
# NET_ADMIN 권한으로 호스트의 DOCKER-USER 체인 + ipset을 관리한다. "평가 대상 + 주요 도구 사이트"에서
# 해석된 IP만 외부로 나갈 수 있고, 나머지 목적지는 모두 차단한다(enforce 모드).
# 원본 저장소와의 차이: 본 이미지는 SIGUSR1 핫 리로드(entrypoint.sh)를 추가하여,
# 작업 범위 변경 후 scripts/egress_guard_sync.sh가 트리거하면 컨테이너 전체 재시작 없이 반영한다.
# Linux + Docker 환경에서만 동작한다(Windows/macOS Docker Desktop의 host 네트워크 모델에서는 미지원).
# 베이스 이미지는 원본 저장소와 동일하다(alpine 3.20 계열, 재현성을 위해 digest 고정).
FROM alpine:3.20@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc
RUN apk add --no-cache dnsmasq iptables ipset iproute2 bash tini
COPY entrypoint.sh /usr/local/bin/egress-guard
RUN chmod +x /usr/local/bin/egress-guard
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/egress-guard"]
