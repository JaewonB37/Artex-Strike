#!/bin/sh
# 컨테이너 진입점: 백그라운드로 특권 설치 도우미 hostd를 기동하고 최초 실행 시 백그라운드 도구 사전 설치를 수행한 뒤,
# 제어권을 start.sh(artex-strike 데몬)에 넘긴다.
#
# 이렇게 계층을 나눈 이유(v0.4.69, 「주 프로그램과 도구 환경 분리」 배포 설계 참고):
#   - 메인 이미지는 런타임 의존성과 핵심 도구만 포함해 경량을 유지한다(배포/풀 속도 향상).
#   - catalog 전체 90개 항목은 **최초 실행 시 백그라운드 사전 설치**하여 주 서비스를 차단하지 않으며,
#     이미지를 1~2GB 더 키우지 않아도 된다. 완료 후 마커 파일을 기록해 재시작 시 중복 실행하지 않는다.
#   - 「시스템 → 호스트 환경」 페이지에서 언제든 확인/추가 설치할 수 있다(상주 hostd 사용).
# 환경 변수:
#   ARTEX_PREINSTALL_TOOLS=0     최초 실행 사전 설치 비활성화
#   ARTEX_PREINSTALL_TOOLS=1     기본값: 최초 실행 시 백그라운드 사전 설치
#   ARTEX_PREINSTALL_TOOLS=force 강제 재실행(바이너리 업그레이드 후 도구를 다시 점검할 때 사용)
set -u

HOSTD_SOCK="/run/artex_strike/hostd.sock"
# 마커를 data 볼륨이 아닌 **컨테이너 레이어**에 둔다: 사전 설치된 도구는 컨테이너 쓰기 가능 레이어에 저장되므로,
# 이미지 업그레이드로 컨테이너를 재생성했을 때 「도구는 사라졌는데 마커만 남아」 사전 설치가 영구히 건너뛰어지고
# 도구가 조용히 사라지는 문제를 막는다. 마커가 컨테이너 생명주기를 따르므로 재생성 시 다시 실행된다
# (사전 설치 자체는 멱등: 이미 설치된 항목은 하나씩 건너뛰며 확인 비용만 발생).
PREINSTALL_MARK="/app/.tools-preinstall-done"
PREINSTALL_LOG="/app/data/tools-preinstall.log"
mkdir -p "$(dirname "$HOSTD_SOCK")" /app/data

# ── 비 root 실행(허니팟 대응 강화 프로파일 docker-compose.hardened.yml)──────────────
# hostd(런타임 원클릭 도구 설치)와 최초 사전 설치는 모두 root가 필요하다(/usr/local/bin 등 쓰기).
# 비 root일 때는 건너뛰고 안내 메시지를 출력한다 — 강화 프로파일은 이미 ARTEX_PREINSTALL_TOOLS=0으로
# 사전 설치를 비활성화했으며 이미지 내장 도구를 기준으로 사용한다.
if [ "$(id -u)" != "0" ]; then
  echo "[entrypoint] 비 root 실행(허니팟 대응 강화 프로파일): hostd/런타임 도구 설치 불가, 이미지 내장 도구를 사용한다."
  exec /app/start.sh "$@"
fi

# ── 사내/프록시 루트 CA 자동 등록(./certs/*.crt 또는 *.pem 마운트 시) ──
# 사내 SSL 검사 프록시 환경에서 Go/Python/Node/curl이 모두 동일한 CA 번들을 신뢰하도록 한다.
if [ -d /app/certs ]; then
  ca_updated=0
  for cert in /app/certs/*.crt /app/certs/*.pem; do
    [ -f "$cert" ] || continue
    base="$(basename "$cert")"
    dst="/usr/local/share/ca-certificates/${base%.*}.crt"
    if cp "$cert" "$dst"; then
      ca_updated=1
    fi
  done
  if [ "$ca_updated" -eq 1 ] && command -v update-ca-certificates >/dev/null 2>&1; then
    update-ca-certificates >/dev/null 2>&1 && echo "[entrypoint] 사용자 루트 CA 인증서를 신뢰 저장소에 등록했습니다" || echo "[entrypoint] warn: update-ca-certificates 실행 실패"
  fi
fi
if [ -f /etc/ssl/certs/ca-certificates.crt ]; then
  export SSL_CERT_FILE="${SSL_CERT_FILE:-/etc/ssl/certs/ca-certificates.crt}"
  export REQUESTS_CA_BUNDLE="${REQUESTS_CA_BUNDLE:-/etc/ssl/certs/ca-certificates.crt}"
  export NODE_EXTRA_CA_CERTS="${NODE_EXTRA_CA_CERTS:-/etc/ssl/certs/ca-certificates.crt}"
fi

# ── hostd: unix socket 상주, 「호스트 환경」 페이지의 원클릭 설치/재설치 지원 ──
if [ -x /app/artex-strike-hostd ]; then
  if [ ! -S "$HOSTD_SOCK" ]; then
    /app/artex-strike-hostd -socket "$HOSTD_SOCK" >>/app/data/hostd.log 2>&1 &
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      [ -S "$HOSTD_SOCK" ] && break
      sleep 0.3
    done
    if [ -S "$HOSTD_SOCK" ]; then
      echo "[entrypoint] hostd 준비 완료 → $HOSTD_SOCK (호스트 환경 페이지에서 원클릭 도구 설치 가능)"
    else
      echo "[entrypoint] warn: hostd 준비되지 않음 (페이지 원클릭 설치 불가, 나머지 기능 정상)"
    fi
  fi

  # ── 최초 실행 시 백그라운드로 catalog 전체 도구 사전 설치(멱등; 실패 항목은 호스트 환경 페이지에서 재시도 가능)──
  mode="${ARTEX_PREINSTALL_TOOLS:-1}"
  if [ "$mode" != "0" ]; then
    if [ "$mode" = "force" ] || [ ! -f "$PREINSTALL_MARK" ]; then
      (
        echo "[preinstall] $(date '+%F %T') catalog 사전 설치 시작 (백그라운드, 주 서비스에 영향 없음)" >>"$PREINSTALL_LOG"
        if /app/artex-strike-hostd -install-all >>"$PREINSTALL_LOG" 2>&1; then
          echo "[preinstall] $(date '+%F %T') 완료 (실패 항목은 위 [fail] 줄 참조)" >>"$PREINSTALL_LOG"
          touch "$PREINSTALL_MARK"
        else
          echo "[preinstall] $(date '+%F %T') 실패 항목이 있어 완료 마커를 기록하지 않음 (다음 시작 시 재시도, 호스트 환경 페이지에서도 재설치 가능)" >>"$PREINSTALL_LOG"
        fi
      ) &
      echo "[entrypoint] 백그라운드 도구 사전 설치 시작됨 → data/tools-preinstall.log (호스트 환경 페이지에서 진행 상황 확인 가능)"
    fi
  fi
else
  echo "[entrypoint] warn: /app/artex-strike-hostd를 찾을 수 없음 (페이지 원클릭 설치 불가)"
fi

# exec로 start.sh가 PID 1을 대체하게 하여 docker stop의 SIGTERM이 artex-strike에 직접 전달되도록 한다.
exec /app/start.sh "$@"
