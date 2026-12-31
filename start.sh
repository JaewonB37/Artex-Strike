#!/bin/sh
# ARTEX 데몬 실행 스크립트 (Linux / macOS / Docker ENTRYPOINT)
#
# 사용법:
#   ./start.sh                       포그라운드 실행 (Ctrl-C로 중지)
#   nohup ./start.sh >artex-strike.log 2>&1 &   백그라운드 상주 실행
#   ./start.sh -addr 127.0.0.1:9000   추가 인자를 artex-strike에 그대로 전달
#
# 이 스크립트는 단 한 가지 일만 합니다: artex-strike을 실행하고, 종료 코드에 따라 재기동 여부를 결정합니다.
#
#   0      사용자 정상 종료      → 루프 종료
#   75     프로그램 재시작 요청  → 즉시 재실행 (웹에서 "원클릭 업데이트" 또는 "롤백" 클릭 시)
#   기타   비정상 종료           → 백오프 후 재실행 (1→2→4… 최대 60초)
#
# 다운로드, SHA256 검증, 바이너리 교체는 의도적으로 여기서 처리하지 않습니다.
# sh와 bat 두 버전을 유지해야 할 뿐 아니라 가장 오류가 나면 안 되는 구간이기 때문입니다.
# 실행 불가능한 바이너리로 교체되면 이 스크립트가 무한 재기동을 반복해 수동 복구가 필요해집니다.
# 따라서 검증/교체는 모두 Go(selfupdate 패키지)에서 artex-strike 기동 시 직접 처리하고 스크립트는 단순하게 유지합니다.
set -u

cd "$(dirname "$0")" || exit 1

BIN=./artex_strike
[ -x "$BIN" ] || { echo "[artex-strike] 실행 파일을 찾을 수 없습니다: $BIN" >&2; exit 1; }

# 구버전 macOS launchd plist는 -addr 없이 이 스크립트만 실행합니다.
# 새 바이너리의 기본값이 루프백으로 변경되어 그대로 두면 '원클릭 업데이트'(exit 75) 재시작 후
# 원격 콘솔 연결이 조용히 끊어집니다. 여기서 구버전 plist를 감지하면 기존 기본값 :8787을 유지하고
# 경고를 출력합니다. install.sh를 다시 실행하면 plist에 -addr가 추가되어 이 분기는 더 이상 실행되지 않습니다.
has_addr=0
for _a in "$@"; do
	case "$_a" in
		-addr|-addr=*) has_addr=1 ;;
	esac
done
if [ "$has_addr" -eq 0 ] && [ "$(uname -s 2>/dev/null)" = "Darwin" ]; then
	_plist="$HOME/Library/LaunchAgents/com.artex-strike.plist"
	if [ -f "$_plist" ] && ! grep -q -- "-addr" "$_plist"; then
		echo "[artex-strike] 구버전 launchd plist 감지 (-addr 미지정): 원격 콘솔 단절 방지를 위해 기존 기본값 -addr :8787을 유지합니다." >&2
		echo "[artex-strike] install.sh를 다시 실행하여 127.0.0.1:8787(또는 명시적 --listen=<주소>:<포트>)로 고정하는 것을 권장합니다." >&2
		set -- "$@" -addr :8787
	fi
fi

RESTART_CODE=75
MAX_DELAY=60
# 연속 크래시 몇 회 후 자동 재기동을 중단할지 설정합니다.
#
# 상한이 필요한 이유: 설정 오류(DB 비밀번호 불일치, 스키마 마이그레이션 실패, 포트 충돌 등)로 인한
# 크래시는 영구적이며, 무한 재시작 시 두 가지 문제가 발생합니다.
#   1) 동일한 오류 로그가 폭주하여 최초 원인이 묻힘
#   2) **systemctl status가 active (running)으로 표시됨** — 래퍼 스크립트인 start.sh가 살아 있어
#      artex-strike 본체가 계속 죽고 살아나도 운영자가 정상 상태로 오인하게 됨 (2026-10-22 실서버에서 발생).
#
# 자동 재기동을 포기하고 0이 아닌 코드로 종료하면 systemd의 Restart=always가 이어받아
# StartLimit 도달 시 유닛을 failed로 전환하며, 이때 비로소 status에 장애가 정확히 표시됩니다.
# '프로그램 재시작 요청'(75)은 사용자의 '원클릭 업데이트' 정상 흐름이므로 크래시 횟수에 포함하지 않습니다.
MAX_CRASHES=5
crashes=0

child=0
stopping=0

# 종료 시그널을 artex-strike 본체에 전달합니다.
#
# Docker 환경에서는 필수입니다: docker stop은 SIGTERM을 PID 1(이 스크립트)에만 보내고
# 자식 프로세스에는 보내지 않습니다. 전달하지 않으면 artex-strike이 우아한 종료(graceful shutdown)를
# 수행하지 못하고 10초 뒤 SIGKILL로 강제 종료되어 실행 중인 작업이 중단됩니다.
forward() {
	stopping=1
	if [ "$child" -ne 0 ]; then
		kill -TERM "$child" 2>/dev/null || true
	fi
}
trap forward INT TERM

delay=1
while :; do
	"$BIN" "$@" &
	child=$!

	# 시그널이 wait을 중단시켜 >128을 반환할 수 있습니다. 이때 자식 프로세스는 아직
	# 우아한 종료를 진행 중이므로, 실제 종료 코드를 얻으려면 한 번 더 wait해야 합니다.
	wait "$child"
	code=$?
	if [ "$code" -gt 128 ]; then
		wait "$child"
		code=$?
	fi
	child=0

	if [ "$stopping" -eq 1 ]; then
		echo "[artex-strike] 중지됨"
		exit 0
	fi

	case "$code" in
		0)
			echo "[artex-strike] 정상 종료"
			exit 0
			;;
		"$RESTART_CODE")
			# 업데이트/롤백 준비 완료: 재실행 시 artex-strike이 기동 단계에서 바이너리 교체를 완료함 (selfupdate.Bootstrap 참조).
			echo "[artex-strike] 재시작 요청 (새 버전 적용)…"
			delay=1
			crashes=0
			;;
		*)
			crashes=$((crashes + 1))
			if [ "$crashes" -ge "$MAX_CRASHES" ]; then
				echo "[artex-strike] 연속 ${crashes}회 비정상 종료되어 자동 재기동을 중단합니다 (종료 코드 $code)." >&2
				echo "[artex-strike] 대부분 설정 또는 환경 문제(DB 비밀번호 불일치, 포트 충돌, 의존성 누락 등)입니다." >&2
				echo "[artex-strike] 문제를 해결한 뒤 다음 명령을 실행하세요: sudo systemctl restart artex-strike" >&2
				exit "$code"
			fi
			echo "[artex-strike] 비정상 종료 (code=$code), ${delay}초 후 재시작 (${crashes}/${MAX_CRASHES}회)" >&2
			sleep "$delay"
			delay=$((delay * 2))
			[ "$delay" -gt "$MAX_DELAY" ] && delay=$MAX_DELAY
			;;
	esac
done
