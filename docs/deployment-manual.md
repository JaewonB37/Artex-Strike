# 배포 매뉴얼 (Linux 테스트 서버 / 프로덕션 서버 공용)

이 문서는 **실제 테스트를 거쳐 검증된** 배포 절차와 겪었던 시행착오를 기록합니다. 경로는 테스트 서버 `/opt/artex_strike` 기준으로 작성되었으며, 프로덕션 서버도 구조가 동일하므로 경로만 변경하면 됩니다.

## 0a. 폐쇄망(내부망) 서버 설치: LAN 로컬 저장소 레시피 (Kali 2026-10 실측, 전체 절차 2회 검증)

내부망 테스트 서버(Kali VM 등)에서 GitHub에 직접 연결해 대용량 파일을 다운로드하면 반드시 멈추게 됩니다. 해결 레시피: **Windows를 소스로 두고 Kali에서 로컬로 가져오기**.

```bash
# ── Windows 측 (Git Bash) ──
mkdir -p /c/Users/<you>/AppData/Local/Temp/r419 && cd /c/Users/<you>/AppData/Local/Temp/r419
gh release download v0.4.19 --repo JaewonB37/Artex_Offensive-ko --pattern "artex-strike-0.4.19-linux-amd64.zip" --pattern "install.sh" --pattern "SHA256SUMS" --clobber
# 로컬에서 SHA256 대조 (SHA256SUMS의 linux-amd64 행과 일치해야 다음 단계 진행)
sha256sum artex-strike-0.4.19-linux-amd64.zip

# install.sh에 로컬 소스 패치 적용 (⚠️ $REPO는 변수이므로 sed/replace 후 치환 횟수 확인 필수)
python - <<'PY'
import io
s = io.open("install.sh", encoding="utf-8").read()
old = 'https://github.com/$REPO/releases/download'
assert old in s, "anchor missing"
s = s.replace(old, 'http://<windows-lan-ip>:8124/v0.4.19')   # 버전 경로를 반드시 함께 연결
io.open("install.sh", "w", encoding="utf-8").write(s)
PY

# ⚠️ 이중 디렉터리 주의: 원래 URL은 .../download/$VERSION/$zip이므로 앞부분만 치환하면
# $VERSION이 한 단계 더 확장됨 → 실제 요청 경로는 <root>/v0.4.19/v0.4.19/<zip>. 로컬 소스에 동명의 이중 디렉터리 생성 필수:
mkdir -p v0.4.19/v0.4.19 && cp artex-strike-0.4.19-linux-amd64.zip SHA256SUMS v0.4.19/v0.4.19/

# 서버 기동 (이전 세션의 잔여 프로세스가 포트를 점유한 경우: netstat -ano | grep 8124로 PID 확인 후 모두 종료하고 재기동)
python -m http.server 8124 --bind 0.0.0.0 &
# 자체 점검 (세 경로 모두 200 반환 필요): zip / install.sh / v0.4.19/v0.4.19/zip

# ── Kali 측 ──
curl -sS -O http://<windows-lan-ip>:8124/install.sh && chmod +x install.sh
sudo ./install.sh --mode=binary
# Windows 측 LAN IP는 `ipconfig`로 확인 (VMware NAT 대역은 보통 x.x.x.1)
```

주의사항 체크리스트: ① `install.sh` 치환 앵커의 존재 여부를 반드시 assert로 검증할 것(과거 무음 실패 사례 존재); ② 이중 `$VERSION` 디렉터리 구조; ③ 8124 포트의 세션 간 잔여 프로세스; ④ Windows 측 `curl` 자체 점검 200 ≠ Kali 측 접근 가능 — Kali 로컬에서도 직접 `curl`로 확인 필요; ⑤ 설치 완료 후 `curl 127.0.0.1:8787/api/health` 및 `/api/version` 이중 검증.

## 0. 사전 준비

- 바이너리는 GitHub Release에서 제공됩니다(CI 빌드, 7개 asset):
  `artex-strike-<버전>-linux-amd64.zip` + `SHA256SUMS`.
- **SHA256 검증 필수**: 공식 `SHA256SUMS`의 해당 행이 OK로 확인된 경우에만 배포합니다.
- 다운로드는 GitHub API의 asset URL(`Accept: application/octet-stream`) 또는 302 리다이렉트를 따르는 `browser_download_url`을 사용합니다. **asset 이름에는 `v` 접두사가 붙지 않습니다**:
  tag는 `v0.4.19`, asset은 `artex-strike-0.4.19-linux-amd64.zip`입니다.

```bash
sha256sum artex-strike-0.4.19-linux-amd64.zip
grep 'linux-amd64' SHA256SUMS | sed 's/  */  /' | sha256sum -c -
# → artex-strike-0.4.19-linux-amd64.zip: OK
```

## 0.1 리스닝 주소 및 노출 범위

콘솔은 호스트에서 명령을 실행할 수 있으므로 **기본적으로 루프백에만 바인딩**(`127.0.0.1:8787`)되어 다른 호스트에서 접근할 수 없습니다.

```bash
ss -tlnp | grep 8787
# 기대 결과: 127.0.0.1:8787     (0.0.0.0:8787 / *:8787이 표시되면 외부 개방 상태)
```

- **바이너리 / `start.sh`**: `-addr` 기본값은 `127.0.0.1:8787`입니다. 명시적으로 `-addr 0.0.0.0:8787` 또는 `-addr :8787`을 전달하면 모든 인터페이스에 개방되며, 기동 로그에 WARN이 출력됩니다.
- **설치 스크립트**: `install.sh --listen=ADDR`. `IP:포트`, 포트 단독(`127.0.0.1:포트`와 동일), `[IPv6]:포트`를 지원하며 호스트명은 거부됩니다. `--listen=0.0.0.0:8787`은 모든 인터페이스 개방, `--listen=<LAN_IP>:8787`은 해당 NIC에만 바인딩합니다.
- **Docker (저장소 루트 `docker-compose.yml`)**: 호스트 측 기본값은 `${ARTEX_BIND_IP:-127.0.0.1}:8787:8787`이며, 컨테이너 내부는 여전히 `0.0.0.0:8787`(이미지 CMD)이므로 published port는 컨테이너 내부 바인딩의 영향을 받지 않습니다. 개방하려면 `ARTEX_BIND_IP=0.0.0.0 docker compose up -d`(권장하지 않음, 리버스 프록시 우선 권장).
- **Docker (`install.sh --mode=docker`로 생성된 compose)**: 생성 시점에 호스트 주소가 리터럴(예: `127.0.0.1:8787:8787`)로 확장되므로 `ARTEX_BIND_IP`가 **적용되지 않습니다**. 개방하려면 `install.sh --mode=docker --listen=0.0.0.0:<포트>`를 다시 실행하거나 `/opt/artex_strike/docker-compose.yml`을 직접 수정한 뒤 `docker compose up -d`를 실행해야 합니다.
- **바인딩 주소 기반 헬스 체크**: 설치 스크립트는 `PROBE_HOST`를 조합해 `curl "http://${PROBE_HOST}:${LISTEN_PORT}/api/health"`를 호출합니다. `--listen=<LAN_IP>:8787` 설정 시 해당 IP로 프로빙하므로 루프백 고정 프로빙으로 30회 실패 후 종료되는 문제가 발생하지 않습니다.
- **macOS**: launchd는 사용자 수준 에이전트이므로 **1024 미만의 특권 포트를 바인딩할 수 없습니다**(설치 스크립트가 경고 출력).
- **업그레이드 동작**: `install.sh`를 다시 실행하면 systemd unit / launchd plist / 생성된 compose 파일이 무조건 덮어쓰여지고 서비스가 재시작되며 리스닝 주소가 `127.0.0.1:8787`로 초기화됩니다. 기존 설치가 전체 인터페이스 개방 상태였을 경우 눈에 띄는 경고를 출력합니다. 기존 노출 범위를 유지하려면 반드시 `--listen=0.0.0.0:<포트>`를 명시해야 하며(저장소 compose 배포는 `ARTEX_BIND_IP=0.0.0.0` 사용 가능, 설치 스크립트가 생성한 compose는 `--listen`만 인식), 설치 스크립트가 이를 자동 상속하지 않습니다.
- **macOS 구형 plist 업그레이드 경로**: 구버전 launchd plist는 `-addr`를 전달하지 않으며, 앱 내 「원클릭 업데이트」 재시작 시 설치 스크립트를 거치지 않습니다. `start.sh`가 이러한 구형 plist를 감지하면 원격 콘솔이 조용히 끊기는 것을 방지하기 위해 기존 기본값 `-addr :8787`을 유지하고 경고를 출력합니다. `install.sh`를 재실행하면 plist에 `-addr 127.0.0.1:8787`(또는 명시적으로 지정한 주소)이 고정됩니다.
- **Windows/macOS override**: `docker-compose.windows.yml` / `docker-compose.macos.yml`에 8787 포트를 중복 선언하지 마세요. Compose의 `ports`는 키 덮어쓰기가 아니라 리스트 추가 병합이므로 중복 선언 시 동일 호스트 포트 바인딩 충돌이 발생합니다.
- `docker-compose.bench.yml`은 벤치마크 이미지용 의도적 예외(`network_mode: host` + 이미지 CMD)로, 위 호스트 포트 발행 제한을 받지 않습니다.

## 0b. 구 명칭 버전(ARTEX ≤ v0.4.18)에서 Artex Strike으로 업그레이드

v0.4.19부터 배포 asset 이름이 `artex-strike-<버전>-<os>-<arch>.zip`으로 변경되었습니다(구버전은 `artex-...`).
**구버전 내장 업데이터는 기존 asset 이름을 찾으므로 v0.4.19+로 원클릭 업데이트할 수 없습니다.** 먼저 새 설치 패키지로 한 번 재설치해야 합니다(멱등성 보장: `config.json` / `jwt.key` / `data/` / 데이터베이스는 유지하고 프로그램만 교체):

```bash
curl -fsSL https://raw.githubusercontent.com/JaewonB37/Artex_Offensive-ko/main/install.sh -o install.sh
sudo bash install.sh --mode=binary --version=v0.4.19
```

설치 후 새 서비스만 실행 중인지 확인합니다(기존 서버에 `artex.service`가 남아 있다면 동일 데이터베이스 경합을 막기 위해 중지해야 합니다):

```bash
systemctl disable --now artex 2>/dev/null || true
systemctl status artex-strike --no-pager
```

v0.4.19로 업그레이드한 이후부터는 웹 화면의 「원클릭 업데이트」를 계속 사용할 수 있습니다. 다운로드에 실패할 경우 먼저 `settings.install_proxy`가 가리키는 프록시가 정상 작동하는지 확인하고(다운로드에만 영향, GitHub API 확인은 직결 가능), 사용할 수 없다면 비우거나 정상 프록시로 변경 후 다시 시도하세요.

「업데이트 경로」와 「설치/대상 트래픽」을 분리해야 하는 경우, 「시스템 → 설정 → 버전 및 업데이트」의 **업데이트 전용 프록시**를 사용하세요(Docker 배포에서는 `ARTEX_UPDATE_PROXY` 환경 변수도 사용 가능). 이 설정은 버전 확인, 전체 패키지 다운로드 및 hostd 연동 업그레이드에만 적용되며, 해석 순서는 `update_proxy` → `ARTEX_UPDATE_PROXY` → 설치 프록시 → 전역 프록시 → 직결입니다. 비워 두면 기존 폴백 체인이 유지되며 대상 트래픽 출구에는 영향을 주지 않습니다. 화면의 「테스트」 버튼은 실제로 GitHub Release에 1회 요청을 보냅니다(타임아웃 20초, 고정 주소). 업데이트 진행 중 페이지를 새로고침하면 진행 상태가 자동으로 다시 연결되며, 설정 페이지를 다시 열어도 마지막 업데이트 결과(성공/실패/미완료)를 확인할 수 있습니다.

## 0c. Windows 배포 (Docker Desktop, 2026-11-12 실기기 실측)

Windows에서는 **네이티브 exe를 제공하지 않습니다**(특권 도우미 hostd / apt 도구 체인 / start.sh 데몬이 모두 Linux 체계). 권장 방식은 Docker Desktop(WSL2 백엔드)으로 Linux 컨테이너를 실행하는 것이며, 대안으로 WSL2에 Debian 12를 설치하고 `install.sh`를 실행하는 방법도 있습니다(Linux 서버와 동일한 경험, WSL2에서 systemd 활성화 필요).

### 실측 통과 항목 (v0.4.64, Docker Desktop 29.x / WSL2)

- `docker compose -f docker-compose.yml -f docker-compose.windows.yml up -d`
  두 컨테이너 모두 healthy, `/api/health` 200, 버전 행 `ARTEX 0.4.64`;
- 컨테이너 내 도구 체인: nmap 7.93 / sqlmap 1.7 / nuclei 3.11 / ffuf / SecLists;
- 보고서 파이프라인: docx → LibreOffice → PDF → pdftoppm → PNG 전체 통과;
- FOFA MCP: uv 최초 실행 시 venv 자동 생성 및 의존성 설치 후 stdio 핸드셰이크 성공;
- `auth/init` 관리자 초기화 → 로그인 200.

### windows override를 반드시 사용해야 하는 이유 (I/O 실측 데이터)

메인 compose의 `./data:/app/data` bind mount는 Windows에서 NTFS ↔ WSL2 I/O 채널을 거치며, 4KB 소형 파일 500개 벤치마크 기준 **쓰기 약 108배, 읽기 약 328배 느립니다**. Artex Strike의 트래픽 기록(요청별 디스크 저장), 증거 첨부 파일, 작업 워크스페이스는 모두 소형 파일 집약적이므로, 반드시 override를 사용해 named volume(WSL2 ext4에 위치, 컨테이너 레이어와 동일한 성능, 실측 쓰기 0.01s vs NTFS 1.05s)으로 전환해야 합니다.

### 리버스 연결 수신기(reverse shell / OOB) Windows 설정법

- 컨테이너 내 direct 모드는 UDP dial 기본 라우팅으로 LHOST를 해석하므로 **컨테이너 대역 IP**(172.x)를 얻게 되어 외부 대상이 접속할 수 없습니다 — 이는 컨테이너 네트워크의 본질이며 버그가 아닙니다.
- 올바른 설정법: 「리스너 / C2」 페이지에서 출구 형태를 **manual**로 설정하고 주소에 Windows 호스트의 LAN IP(`ipconfig`)를 입력합니다. override에 4444-4450 포트가 사전 매핑되어 있어 리스닝 포트와 1:1 대응(리스닝 4444 → 호스트 4444)됩니다. 추가 포트는 override의 `ports:`에서 증감하고 Windows 방화벽에서 해당 포트를 허용하세요.
- LAN 내 다른 머신이 대상인 경우에도 동일하게 호스트 IP를 사용하며, 같은 컨테이너 네트워크 내 대상만 direct를 사용할 수 있습니다.

### 운영 핵심 사항

- 백업: `powershell -ExecutionPolicy Bypass -File scripts\backup-windows.ps1`
  (엔지니어링 리뷰 PJ-002 시정 조치: **pgdata와 artex-strike-data 두 볼륨을 동시에 백업** — 기존 명령은 앱 데이터 볼륨만 묶어 데이터베이스가 백업 범위에서 완전히 누락되었음. 이 스크립트는 컨테이너 내 `pg_dump` 덤프 + 볼륨 패키징 + `SHA256SUMS` 자체 검증을 수행하며, `-Keep 7`로 최근 7개 유지). 복구: artex-strike 앱 컨테이너 중지 → `docker exec -i <프로젝트>-postgres-1 psql -U artex_strike -d artex_strike < backups\backup-<타임스탬프>\db.sql`로 데이터베이스 복원, `docker run --rm -v <프로젝트>_artex-strike-data:/data -v "%cd%\backups\backup-<타임스탬프>:/backup" alpine sh -c "cd /data && tar xzf /backup/artex-strike-data.tgz --strip-components=0"`로 데이터 볼륨 복원.
- Docker Desktop 리소스: 설정 → Resources에서 메모리 8G 이상 할당. Windows 재부팅 후 Docker Desktop 및 컨테이너 자동 시작(`restart: unless-stopped`).
- 업그레이드: `.env`의 `ARTEX_TAG` 수정 후 `docker compose -f ... -f ... pull && up -d`.
- `skills/`는 bind mount 유지(소량의 읽기 전용 파일이라 NTFS 읽기 손실 감수 가능) — skill 수정 시 이미지 재빌드 불필요.

## 0e. macOS Docker 배포 (Docker Desktop / OrbStack, v0.4.72부터)

macOS에서 Docker 컨테이너 형태로 실행할 때 공식 `docker-compose.yml`로 바로 `up -d` 해도 메인 서비스는 동작하지만, macOS 고유의 세 가지 제약(bind mount I/O, 리버스 연결 포트, 디렉터리 권한)이 있으므로 macOS override 사용을 권장합니다:

```bash
docker compose -f docker-compose.yml -f docker-compose.macos.yml up -d
```

- `docker-compose.macos.yml`: data 볼륨을 named volume으로 전환(macOS의 bind mount는 VirtioFS/gRPC-FUSE를 거쳐 소형 파일 I/O가 한 자릿수 이상 느림 — 트래픽/증거는 소형 파일 집약적)하고 리버스 연결 포트 4444-4450을 사전 매핑합니다.
- 리버스 연결 수신기: 컨테이너 내 direct 모드의 LHOST는 컨테이너 대역 IP이므로 외부 대상이 접속할 수 없습니다. 「리스너 / C2」 페이지에서 출구 형태를 **manual**로 설정하고 `ipconfig getifaddr en0`으로 확인한 호스트 LAN IP를 입력하며, 리스닝 포트와 매핑 포트를 1:1로 맞춥니다.
- macOS **네이티브 바이너리** 형태(비 Docker)는 §0d를 참고하세요.

## 0d. macOS 배포 (사전 컴파일 패키지 직접 실행, v0.4.66부터)

macOS는 Linux와 동일한 Unix 계열이므로 메인 서비스(순수 Go 단일 바이너리)와 `start.sh` 데몬 스크립트를 바로 사용할 수 있습니다. 차이점은 주변 의존성과 도구 체인뿐이며 필요에 따라 직접 설치하면 됩니다:

- **의존성**: `brew install postgresql@16 poppler libreoffice`(문서 렌더링 및 증거 미리보기), `brew services start postgresql@16`; Node ≥ 20 및 `uv`(MCP 2종용)는 필요 시 설치.
- **침투 테스트 도구**: `brew install nmap sqlmap nuclei ffuf` 등을 필요에 따라 설치합니다. 없는 도구는 「호스트 환경」 페이지에 누락으로 정확히 표시되며, 에이전트는 없는 도구를 우회해 사용 가능한 도구를 활용합니다. 특권 스캔(`masscan`/`nmap -sS`)은 Linux와 마찬가지로 root/sudo 권한이 필요합니다.
- **미지원 항목**: `artex-strike-hostd` 일괄 도구 설치(apt 체계) 및 「원클릭 전체 설치」 버튼. 나머지 기능(엔진/인텔리전스/보고서/MCP/원클릭 업데이트)은 모두 정상 동작합니다.
- **실행**: Release의 `artex-strike-<버전>-darwin-<아키텍처>.zip` 압축 해제 → `cp config.example.json config.json` 후 데이터베이스 연결 정보 입력 → `./start.sh`. 웹 화면의 원클릭 업데이트도 macOS에서 정상 동작합니다(플랫폼에 맞춰 darwin 패키지 자동 매칭).
- Gatekeeper 주의: 브라우저에서 직접 받아 압축을 푼 바이너리는 quarantine 속성이 붙어 차단될 수 있으므로 `xattr -d com.apple.quarantine artex-strike`으로 제거하세요. `curl`/`git`으로 다운로드해 압축을 풀면 이 문제가 발생하지 않습니다.

## 1. 백업 (생략 불가)

> 엔지니어링 리뷰 PJ-002/PJ-003 시정 조치: 백업은 `scripts/backup.sh`로 일원화되었습니다. PostgreSQL + 데이터 디렉터리 전체 하위 디렉터리 + `config.json`/`jwt.key`를 모두 포함합니다(구버전 매뉴얼은 `traffic`/`tasks`만 묶고 DB 이름을 `artex`로 하드코딩했으며 체크섬 목록도 없었음). 스크립트에 파이프라인 실패 전파(`pipefail`), 덤프 비어 있지 않음 및 테이블 생성 수 검증, `SHA256SUMS` 목록 생성 및 재읽기 자체 검증이 내장되어 있으며, 어느 한 단계라도 실패하면 0이 아닌 코드로 종료합니다. 업그레이드 절차에서 백업에 의존할 때는 반드시 종료 코드가 0인지 확인해야 합니다.

```bash
# peer 인증 (로컬 postgres 슈퍼유저 환경):
sudo scripts/backup.sh --as-postgres artex_strike --data-dir /opt/artex_strike/data --config-dir /opt/artex_strike
# 또는 DSN 환경 (/opt/artex_strike/config.json의 database 설정과 동일):
scripts/backup.sh --dsn 'postgres://artex_strike:PW@127.0.0.1:5432/artex_strike?sslmode=disable'
# Docker 형태 (호스트에 pg_dump 클라이언트가 없는 경우): --docker-exec로 컨테이너 내부 실행
scripts/backup.sh --docker-exec artex-strike-postgres-1 --db artex_strike --db-user artex_strike
```

산출물 (기본 경로 `/var/backups/artex_strike/backup-<타임스탬프>/`):

| 파일 | 내용 |
|---|---|
| `db.sql.gz` | PostgreSQL 전체 DB 덤프 (테이블 생성 수 검증 포함) |
| `data-<하위디렉터리>.tar.gz` | 데이터 디렉터리의 모든 1차 하위 디렉터리 (`traffic`/`tasks`/`sessions`/`uploads`/…) |
| `config.json` / `jwt.key` | 설정 및 세션 서명 키 (**`jwt.key` 분실 = 모든 세션 토큰 무효화**) |
| `SHA256SUMS` | 체크섬 목록 (스크립트가 재읽기 자체 검증 완료) |

⚠️ 백업 디렉터리에는 데이터베이스 비밀번호(`config.json`)와 세션 키(`jwt.key`)가 포함되어 있어 권한이 `700`으로 제한됩니다. 외부 반출 전 이 두 파일을 제거하거나 전체를 암호화하세요.

**보관 정책**: `--keep 7` 옵션으로 최근 7개만 유지합니다.

### 1b. 복구 (백업과 쌍으로 사용)

```bash
systemctl stop artex-strike artex-strike-hostd
scripts/restore.sh --backup /var/backups/artex_strike/backup-<타임스탬프> --as-postgres artex_strike --yes
systemctl start artex-strike artex-strike-hostd
```

`restore.sh`는 먼저 전체 디렉터리에 대해 `sha256sum -c` 검증을 수행하며(통과하지 못하면 단 1바이트도 건드리지 않음), 그 후 DB DROP+재생성, 데이터 디렉터리 및 설정 복원을 진행합니다. **메이저 업그레이드마다 복구 모의 훈련을 1회 수행하는 것을 권장합니다**: 임시 DB(`--dsn`으로 scratch DB 지정)에 백업을 복원하고 작업/취약점 수를 샘플 확인하여 백업이 실제로 유효한지 검증하세요.

## 2. 서비스 중지 → 바이너리 교체 → 서비스 시작

### ⚠️ 작업 실행 중 배포 = 진행 중인 의도(Intent) 강제 중단

`systemctl stop artex-strike`을 실행하면 실행 중인 모든 worker run이 취소되어 `blocked: context canceled`로 기록되며 **진행 내용이 모두 유실됩니다**(이미 기록된 팩트(fact)는 남지만 해당 단계의 탐색은 사라짐). 2026-10-21 실측에서 연속 2개 버전 배포 시 작업 4의 의도 8개가 전부 중단되었습니다.

**배포 전 실행 중인 작업 확인**:

```bash
sudo -n -u postgres psql -d artex_strike -tA -F'|' -c \
  "SELECT id, status, left(name,30) FROM tasks WHERE status NOT IN ('done','failed','timeout');"
```

실행 중인 작업이 있을 때의 두 가지 선택지:

- **완료될 때까지 대기** (권장, 변경이 급하지 않을 때)
- **우아한 일시 중지(Graceful Pause) 선행** (worker가 성과를 기록한 뒤 중지):
  ```bash
  curl -s -X POST "$API/api/tasks/<id>/control" -H "Authorization: Bearer $TOKEN" \
       -H 'Content-Type: application/json' -d '{"paused":true}'
  ```
  `paused` 상태로 전환된 것을 확인한 뒤 stop 합니다.

**이미 중단된 경우**, 공식 API로 `blocked` 상태의 의도를 `open`으로 복구하면 worker가 다시 가져갑니다:

```bash
curl -s -X POST "$API/api/tasks/<id>/intents/rerun-blocked" \
     -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{}'
# → {"id":"4","queued":false,"reopened":8}
```

### 실제 교체 절차

```bash
sudo -n systemctl stop artex-strike

SRC=/tmp/artex-strike-upload/unpack/artex-strike-<버전>-linux-amd64
D=/opt/artex_strike

# 바이너리: .new로 먼저 복사한 뒤 mv -f로 교체하여 ETXTBSY(실행 중인 바이너리 쓰기 불가) 방지
sudo -n cp "$SRC/artex_strike" "$D/.artex-strike.new"
sudo -n chmod +x "$D/.artex-strike.new"
sudo -n mv -f "$D/.artex-strike.new" "$D/artex_strike"

sudo -n cp "$SRC/artex-strike-hostd" /usr/local/bin/.artex-strike-hostd.new
sudo -n chmod +x /usr/local/bin/.artex-strike-hostd.new
sudo -n mv -f /usr/local/bin/.artex-strike-hostd.new /usr/local/bin/artex-strike-hostd

# 유지보수 도구 (v0.4.13+ 패키지 동봉 배포):
sudo -n install -m 0755 "$SRC/artex-strike-maint" "$D/artex-strike-maint"

# ★ skills는 반드시 '병합' 구문 사용: cp -r "$SRC"/skills/. "$D"/skills/
#   cp -r "$SRC"/skills "$D"/ 로 쓰면 대상 skills 디렉터리가 이미 존재할 때 GNU cp 동작상
#   모든 하위 skill이 채워지지 않을 수 있음 — 실제로 api-recon이 누락된 사례가 있었으며,
#   DB의 에이전트 3개가 모두 이를 바인딩하고 있어 worker/auto/pentest가 조용히 해당 능력을 쓰지 못했음.
sudo -n mkdir -p "$D/skills"
sudo -n cp -r "$SRC"/skills/. "$D"/skills/

sudo -n cp "$SRC/start.sh" "$D/start.sh"
sudo -n chmod +x "$D/start.sh"
echo "<버전>" | sudo -n tee "$D/.version" >/dev/null
sudo -n chown -R artex-strike:artex-strike "$D"

sudo -n systemctl start artex-strike
sleep 7
sudo -n journalctl -u artex-strike --since '30 seconds ago' --no-pager | grep -Ei 'listening|panic'
```

**배포 후 필수 확인**:

```bash
sudo -n ls /opt/artex_strike/skills/          # skill 개수가 release와 일치해야 함
sudo -n cat /opt/artex_strike/.version
```

## 3. 알려진 환경 특성

- **서비스 프로세스에 `HTTP_PROXY` / `HTTPS_PROXY`가 설정되어 있음**(systemd `Environment=`).
  Go의 `http.DefaultTransport.Clone()`은 이 프록시를 상속하므로 「직결」을 원하면 반드시 **명시적으로 `transport.Proxy = nil`**을 지정해야 합니다. 이 프로젝트에서는 이미 세 곳에서 이 규약을 따르고 있습니다: `agent/provider.go`(LLM), `traffic/traffic.go`(대상 트래픽), `server/proxypool_api.go`.
- **아웃바운드 프록시(내부망 주소, 배포 환경 참고)는 일부 사이트에 연결되지 않음**(실측상 `cisa.gov` / `services.nvd.nist.gov`에서 「CONNECT 200 이후 TLS 핸드셰이크 EOF」 발생, 반면 GitHub는 정상). 이 두 소스는 직결 시 정상 연결됩니다.
- 테스트 서버에서 GitHub로의 연결은 간헐적으로 실패합니다. 로컬 PC에서는 Clash 프록시(`socks5h://127.0.0.1:7897`)를 통해 GitHub에 접속해야 합니다.

## 3a. 내장 HTTPS 및 인증서 관리 (opt-in)

**기본 동작: 순수 HTTP**

- 신규 설치와 기존 업그레이드 모두 **HTTPS를 자동으로 활성화하지 않습니다**(`tls_mode` 기본값 = `off`). 마이그레이션 플래그를 기록하지 않고 인증서도 생성하지 않으며 기존 리스닝/업스트림 동작을 변경하지 않습니다. Windows Docker Desktop, 타 서버 리버스 프록시, 스크립트 및 헬스 체크가 그대로 유지됩니다.
- HTTPS가 필요한 경우 「시스템 → 설정 → HTTPS 및 인증서」에서 명시적으로 활성화합니다:
  - 내부망/테스트: 「**HTTPS 활성화 (자체 서명)**」 클릭 → 즉시 자체 서명 인증서 생성 및 `tls_mode=selfsigned` 기록, 안내에 따라 서비스 재시작;
  - 기존 도메인 인증서 보유 시: 「인증서 가져오기」 선택 후 PEM 붙여넣기 → 「검증 및 가져오기」 클릭;
  - 공인 IP/도메인: 「ACME 자동 발급」 선택 후 입력 → 「발급 / 즉시 갱신」 클릭.
- API로 직접 호출할 수도 있습니다: `PUT /api/tls/settings`(`{"mode":"selfsigned"}`) 또는 `POST /api/tls/selfsigned`. 둘 다 명시적 활성화 방식이며 클릭/호출하지 않으면 활성화되지 않습니다.

**활성화 후 동일 포트 동작**

- HTTPS와 평문 HTTP가 동일한 포트를 공유합니다(기본적으로 `-addr` 유지, 예: `127.0.0.1:8787`):
  원격 평문 요청은 `https://동일host:포트`로 301 리다이렉트되며, **로컬 루프백 평문 요청은 그대로 통과**합니다(동일 서버 nginx 업스트림, `start.sh`/`start.bat`의 `http://127.0.0.1:8787` 및 헬스 체크 호환).
- 리버스 프록시가 로컬 루프백에서 업스트림으로 붙는 것이 **아닌** 경우(nginx가 다른 머신/컨테이너에 있거나 Docker published port 사용 시), HTTPS 활성화 후 `proxy_pass`를 `https://`로 변경하고 업스트림 인증서 검증을 끄거나 모드를 `off`로 되돌리세요. 브라우저가 301에 걸려 설정 페이지에 임시로 들어갈 수 없다면 `-tls=off` 기동 인자로 일시적으로 평문을 복구할 수 있습니다(해당 프로세스에만 임시 적용, DB에는 기록되지 않음).
- 자체 서명 인증서 최초 접속 시 CA 신뢰 등록 필요: 설정 페이지 「로컬 CA 다운로드」 → OS/브라우저 신뢰 저장소에 가져오기. `curl -k https://127.0.0.1:8787/api/health`로 자체 점검도 가능합니다.
- 자체 서명 SAN에는 호스트명, `127.0.0.1`, `::1` 및 모든 NIC IP가 자동 포함되며 설정 페이지에서 추가할 수 있습니다.

**인증서 가져오기**

- 「인증서 가져오기 (기존 도메인 인증서)」에서 전체 PEM 체인(서버 → 중간 인증서) + 암호화되지 않은 개인 키를 붙여넣습니다.
- 검증 항목: 인증서/개인 키 일치 여부, 만료/미발효 여부, 크기 ≤1 MiB, CA 인증서 및 `serverAuth` 미포함 인증서 거부. 리프 인증서만 있고 중간 인증서가 누락된 경우 사용은 허용하되 상태 페이지에 경고를 표시합니다.
- 인증서와 개인 키는 `<data>/tls/{cert.pem,key.pem}`에 저장되며 개인 키 권한은 `0600`입니다. API는 개인 키를 절대 반환하지 않습니다. 인증서 교체는 핫 리로드되어 재시작이 불필요하며, 모드/리스닝 주소 변경 시에는 「서비스 재시작하여 적용」을 클릭해야 합니다.

**Let's Encrypt 전환 (공인 IP 또는 도메인)**

1. 설정 페이지에서 「ACME 자동 발급」을 선택하고 IP/도메인(줄당 하나) + 이메일을 입력합니다. 테스트 시에는 먼저 staging을 체크하세요.
2. 검증 방식: HTTP-01(공인 80 포트 접근 가능 필요) 또는 TLS-ALPN-01(443 포트 필요). 패널 리스닝 포트는 챌린지 포트와 같을 수 없습니다(TLS-ALPN-01 + 패널 443 조합은 저장 시 거부됨).
3. 프로그램이 먼저 로컬 방화벽을 조회합니다(`artex-strike-hostd` 경유): 80/443이 이미 허용되어 있으면 건드리지 않고, 허용되지 않은 경우에만 임시 추가한 뒤 발급 종료 즉시 회수합니다(최대 10분). hostd 재시작 시 잔여 임대를 인계받아 정리합니다.
4. **클라우드 보안 그룹은 로컬에서 제어할 수 없으므로** 직접 80/443 포트를 열어야 합니다. 그렇지 않으면 ACME 타임아웃이 발생합니다.
5. IP 인증서는 약 6일간 유효하며 만료 절반 시점에 자동 갱신됩니다. 동일 식별자 조합은 7일당 최대 5개로 제한됩니다.
6. 최초 인증서가 없을 때는 먼저 자체 서명 인증서로 패널을 띄우고 백그라운드에서 발급을 진행합니다. 실패 시 기존 인증서를 유지하고 오류를 설정 페이지에 표시합니다.

**hostd 업그레이드 (중요)**

방화벽 임시 허용 기능을 사용하려면 hostd 유닛에 `CAP_NET_ADMIN`, `AF_NETLINK` 및 `StateDirectory=artex-strike-hostd`가 포함되어야 합니다. 공개판에는 내부판의 `/unit/ensure` 자동 패치가 없으므로 **`install.sh`를 한 번 다시 실행해야 합니다**(hostd 유닛을 덮어쓰고 도우미를 재시작함). 업그레이드 전에도 ACME 발급 자체는 가능하지만 임시 방화벽 허용을 건너뛰므로 80/443이 방화벽에 막혀 있다면 발급에 실패합니다.

**롤백 / HTTPS 끄기 (기본 상태로 복귀)**

- 설정 페이지 「인증서 모드」에서 「끄기 (HTTP 전용)」 선택 → 「서비스 재시작하여 적용」 클릭(패널 접속 가능 시).
- 페이지에 접속할 수 없는 경우:
  - 기동 인자에 `-tls=off` 추가(systemd: unit의 `ExecStart` 수정, Docker: compose `command` 수정) 후 재시작해 평문 복구 → 로그인 확인 후 화면에서 `off`로 전환하고 해당 인자 제거.
  - 또는 DB 직접 수정: `UPDATE settings SET value='off' WHERE key='tls_mode';` 실행 후 재시작.
- 인증서 파일 완전 삭제: 서비스 중지 후 `<설치 디렉터리>/data/tls/`(개인 키 포함)를 삭제하고 재시작합니다. 자동으로 다시 활성화되지 않으며, 화면에서 다시 「HTTPS 활성화 (자체 서명)」를 누르면 새로 생성됩니다.

**트러블슈팅**

- `journalctl -u ${SERVICE} -n 100 | grep tls`: 인증서 준비/ACME 오류 확인.
- `journalctl -u ${SERVICE}-hostd -n 100 | grep firewall`: 방화벽 허용/회수 기록 확인.
- `curl -k https://127.0.0.1:8787/api/tls/status`(로그인 토큰 필요): 현재 인증서, SAN, ACME 상태 및 최근 오류 조회.
- 리버스 프록시 환경: 리버스 프록시에서 TLS를 종료하는 경우 모드를 `off`로 설정하세요. `X-Forwarded-Proto: https`를 지원합니다(HSTS는 TLS 종료 및 설정 페이지 활성화 시에만 전송되며 자체 서명 시 기본 꺼짐).

## 4. 로그인 자격 증명

- 사용자명은 `ARTEX` 고정입니다(v0.4.19 이전 구 설치본은 호환성 유지를 위해 `ARTEX` 로그인도 허용). 비밀번호는 bcrypt 해시로 `settings` 테이블의 `auth.password_hash`에 저장됩니다.
- **비밀번호 초기화**: 해당 행을 삭제 → `POST /api/auth/init`(body `{"password":"..."}`) → 토큰 반환. `init`은 `InsertSettingIfAbsent`를 사용해 한 번만 설정할 수 있도록 보장합니다.
- 비밀번호 변경은 `POST /api/auth/change-password`를 사용합니다(**기존 비밀번호** + 유효한 토큰 필요).

## 5. 전체 초기화 (처음부터 다시 시작할 때)

백업 완료 후 실행:

```bash
sudo -n systemctl stop artex-strike
sudo -n -u postgres psql -d artex_strike -v ON_ERROR_STOP=1 <<'SQL'
BEGIN;
-- ★ 테이블별 DELETE 사용, **TRUNCATE ... CASCADE 절대 사용 금지**
--   CASCADE는 외래 키를 따라 '보존 대상 테이블'까지 역방향으로 비워버림:
--   실측상 task_scope가 companies를 참조해 CASCADE가 companies/company_scope를 날렸고,
--   agent_triggers도 함께 삭제됨 — reporter의 report_finding 트리거가 사라지면
--   취약점 보고 시 보고서 에이전트가 자동 트리거되지 않아 트래픽 증거 검증도 누락됨.
--   순서: 참조되는 테이블 먼저, 참조하는 테이블 나중에 삭제.
DELETE FROM finding_traffic_bindings;
DELETE FROM traffic_evidence_snapshots;
DELETE FROM finding_retests;
DELETE FROM findings;
DELETE FROM activity;
DELETE FROM server_logs;
DELETE FROM llm_records;
DELETE FROM llm_usage;
DELETE FROM tool_usage;
DELETE FROM skill_usage;
DELETE FROM conversation_activities;
DELETE FROM side_question_requests;
DELETE FROM side_question_sessions;
DELETE FROM conversations;
DELETE FROM main_sessions;
DELETE FROM notification_events;
DELETE FROM notification_deliveries;
DELETE FROM intercept_pending;
DELETE FROM task_archives;
DELETE FROM scheduler_state;
DELETE FROM task_relations;
DELETE FROM task_asset_links;
DELETE FROM task_scope;
DELETE FROM task_constraints;
DELETE FROM task_intercept_rules;
DELETE FROM task_llm_profiles;
DELETE FROM exploration_anchors;
DELETE FROM exploration_edges;
DELETE FROM exploration_nodes;
DELETE FROM explorations;
DELETE FROM tasks;
DELETE FROM assets;
DELETE FROM settings WHERE key = 'auth.password_hash';
COMMIT;
SQL

for d in tasks sessions transcripts traffic evidence; do
  sudo -n rm -rf "/opt/artex_strike/data/$d"/* 2>/dev/null || true
  sudo -n mkdir -p "/opt/artex_strike/data/$d"
  sudo -n chown artex-strike:artex-strike "/opt/artex_strike/data/$d"
done
sudo -n systemctl start artex-strike
```

**초기화 후 보존 테이블 필수 확인** (CASCADE 사고 탐지 수단):

```bash
sudo -n -u postgres psql -d artex_strike -tA -c "
SELECT 'companies',count(*) FROM companies
UNION ALL SELECT 'company_scope',count(*) FROM company_scope
UNION ALL SELECT 'agent_triggers',count(*) FROM agent_triggers
UNION ALL SELECT 'agents',count(*) FROM agents
UNION ALL SELECT 'tools',count(*) FROM tools
UNION ALL SELECT 'settings',count(*) FROM settings"
```

`agent_triggers`는 반드시 **≥1**이어야 합니다(reporter의 `report_finding` 트리거).
`companies` / `company_scope`에 기존 값이 있었다면 초기화 후 복원하세요(백업에서 추출 가능).

**보존 대상** (삭제 시 시스템 동작 불가): `agents` / `agent_prompts` / `agent_triggers` / `agent_visibility` / `agent_skill_visibility` / `agent_prompt_vars` / `tools` / `settings` / `llm_profiles` / `llm_profile_health` / `intercept_rules` / `asset_intercept_rules` / `mcp_servers` / `notification_channels` / `task_templates` / `task_categories` / `companies` / `company_scope` / `vuln_*`.

`nuclei-templates`(934M)는 보존합니다 — 다시 다운로드하면 매우 오래 걸립니다.

## 6. 배포 후 자체 점검 체크리스트

```bash
TOK=$(curl -s -X POST http://127.0.0.1:8787/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"ARTEX","password":"<비밀번호>"}' | python3 -c "import json,sys;print(json.load(sys.stdin)['token'])")

curl -s http://127.0.0.1:8787/api/health
curl -s http://127.0.0.1:8787/api/settings -H "Authorization: Bearer $TOK" | head -c 200
```

- `agent_traffic_binding`이 `true`여야 합니다(트래픽 증거 자동 바인딩).
- `compaction_max_tokens` / `compaction_max_members`가 `0`으로 표시되는 것은 **정상**입니다 — `0`은 「코드 기본값 사용」(65536 tokens / 6 멤버)을 의미하며 미설정이 아닙니다.
- 브라우저에서 `/function/tasks`를 열었을 때 「작업 없음」 화면이 표시되어야 합니다.

> 아웃바운드 트래픽 화이트리스트(egress-guard, Linux+Docker 전용): 활성화 후 [egress-guard 배포 및 운영](./egress-guard-deployment-and-ops.md) 3절에 따라 컨테이너 내부 selftest 및 호스트 iptables 자체 점검을 실행해 화이트리스트가 실제로 적용되었는지 확인하세요.

## 7. 인터셉트 규칙 자체 점검 (2026-10-22 개편 이후)

인터셉트 규칙은 **v0.3.78**에서 계층이 재분류되었습니다. 내장 규칙은 더 이상 「무조건 deny」가 아니라 **명시적 금지**(모델 호출 없이 즉시 거부) / **에이전트 판단 위임**(모델 판정) / **수동 확인**(승인 대기)으로 나뉩니다. 신규 설치 DB는 이 상태여야 합니다.

```bash
TOK=$(curl -s -X POST http://127.0.0.1:8787/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"ARTEX","password":"<비밀번호>"}' | python3 -c "import json,sys;print(json.load(sys.stdin)['token'])")

# 규칙 총개수 및 세 가지 액션 분포 확인
curl -s http://127.0.0.1:8787/api/intercept/rules -H "Authorization: Bearer $TOK" \
  | python3 -c "
import json,sys
rs=json.load(sys.stdin)['rules']
from collections import Counter
c=Counter(r['action'] for r in rs if r['name'].startswith('[内置]'))
print('내장 규칙 총개수:', sum(c.values()))
print('액션 분포:', dict(c))
for r in sorted(rs, key=lambda x: -x['priority']):
    if r['name'].startswith('[内置]'):
        print(f\"  {r['action']:>5} | {r['name']}\")
"
```

**기대값** (신규 설치):

| 액션 | 개수 | 의미 |
|---|---|---|
| `deny` | 10 | 명시적 금지: 어떤 맥락에서도 되돌릴 수 없으며 합법적 침투 테스트 용도가 없음 |
| `judge` | 12 | 에이전트 판단 위임: 대상과 영향이 컨텍스트에 따라 달라짐 |
| `ask` | 0 | 수동 확인 (v0.3.86부터 listener 시작/중지 규칙 제거, 대상 도구가 구현된 적 없음. 기존 배포 인스턴스에 남은 해당 규칙은 무해하며 수동 삭제 가능) |

**항목별 대조 포인트**

- 모든 규칙의 `timeout_enabled`가 `true`여야 하며, `timeout_seconds` / `timeout_action`은 **각 규칙 고유 값**(판단형 90s/allow, 강제 금지형 30s/deny)이어야 합니다. v0.3.78 이전에는 이 필드가 적용되지 않아 UI에는 60s/deny로 표시되면서 실제로는 전역 180s/ask가 적용되었습니다.
- 「데이터 유출 파이프라인」 규칙은 **활성화**(`enabled=true`) 상태여야 합니다. 이전에는 구 패턴이 `curl 대상 | nc 자체_리스너` 같은 정상 리버스 연결을 오탐해 기본 비활성화되어 있었으나, 새 패턴은 「@파일 업로드」만 차단합니다.
- 「SQL DROP DATABASE / SCHEMA」와 「SQL DROP TABLE / INDEX / VIEW」는 **두 개의 독립된 규칙**이어야 합니다(구버전은 통합된 DROP 규칙 1개).

**런타임 동작 검증** (LLM profile 설정 필요, 미설정 시 판단형 규칙은 실패 정책으로 폴백):

규칙을 트리거하는 작업을 실행한 뒤 「시스템 → 인터셉트 승인 → 이력」에서 기록을 확인합니다:

- **명시적 금지** 명령 트리거(예: `mkfs.ext4 /dev/sda`) → 기록의 `decision_source`가 `rule`이고 사유가 규칙 자체 메시지이며 **`[模型]` 접두사가 없어야 함**(모델을 호출하지 않았음을 의미).
- **판단 위임** 명령 트리거(예: `rm -rf /var/www/html`) → 사유에 **`[模型]` 접두사가 포함**(모델 판정을 거쳤음을 의미)되고 `rule_id`가 매칭된 내장 규칙을 가리켜야 함.

플랫폼에는 「테스트 매칭」 API가 없으며(규칙은 실제 도구 호출 시에만 동작), 따라서 위와 같이 관찰해야 합니다.

> ⚠️ **기존 인스턴스 업그레이드 전 반드시 데이터베이스를 백업하세요.** 규칙 마이그레이션(`intercept_builtin_rule_actions_v1`)은 `intercept_rules` 테이블의 action/timeout/pattern 필드를 수정합니다. 「여전히 내장 기본값인」 행만 수정하며(action + timeout 3요소 + pattern으로 판별) **사용자가 직접 수정한 규칙은 건드리지 않지만**, 백업은 여전히 필수입니다.

## 8. v0.3.78 신규 설치 검증 기록 (2026-10-22)

릴리스 전 **실제 PostgreSQL 16**에서 v0.3.78 배포 바이너리로 신규 설치 리허설(빈 DB → schema → seed → 전체 마이그레이션 → 기동)을 1회 수행한 결과입니다:

```
ARTEX 0.3.78 backend listening on 127.0.0.1:18787 (data=data, workers=3)

내장 규칙 DB 반영 결과:
  deny  | 10    timeout_enabled=t  timeout=30s   action=deny
  judge | 12    timeout_enabled=t  timeout=90s   action=allow
  ask   |  1    timeout_enabled=t  timeout=180s  action=allow
```

배포 패키지 무결성도 확인 완료: `SHA256SUMS` 검증 통과(`linux-amd64 OK`), 압축 해제 후 `artex` / `artex-strike-hostd` / `skills/` / `start.sh` / `config.example.json` 모두 정상 구비, Linux에서 `artex -h` 정상 실행.

> ⚠️ **v0.3.77에는 알려진 결함이 있으므로 신규 설치에 사용하지 마세요**: 해당 버전의 규칙 마이그레이션에 인자 위치 오류(`timeout_seconds` 위치에 bool 전달)가 있어 신규 설치 시 seed 단계에서 바로 에러가 발생해 서비스가 기동되지 않습니다. **v0.3.78 이상**을 사용하세요.

## 9. v0.3.80 이후 버전 자체 점검: skill 및 미들웨어 도구

v0.3.80에서 `vuln-hunting` skill(능동 취약점 발굴 방법론)과 「미들웨어 프로토콜」 도구 분류가 추가되었습니다. 설치 후 아래 방법으로 실제 적용 여부를 확인할 수 있습니다.

### 9.1 모델이 skill을 실제로 인식하는지 확인

skill 파일은 `<설치 디렉터리>/skills/`에 있으며 **가시성 바인딩은 DB**에 저장됩니다. 둘 중 하나라도 어긋나면 모델이 해당 skill을 보지 못하지만, 웹 화면의 skill 목록은 DB 기준이므로 **파일 파싱 실패 여부가 드러나지 않습니다**.

```bash
# 1) 파일 존재 여부 확인
ls -la /opt/artex_strike/skills/

# 2) frontmatter 파싱 가능 여부 확인 (name과 description 모두 값이 있어야 함)
#    description이 없는 skill은 모델 입장에서 존재하지 않는 것과 같음
for f in /opt/artex_strike/skills/*/SKILL.md; do
  echo "=== $f"
  sed -n '1,5p' "$f"
done
```

**v0.3.80 이전의 버그 사례**: `skills/scopesentry/SKILL.md`의 frontmatter 종료 구분자가 `---` 대신 `## name:`으로 잘못 작성되어 norma가 frontmatter 경계를 찾지 못했고, YAML 블록 전체가 파싱되지 않아 해당 skill이 모델에게 한 번도 노출되지 않았습니다. v0.3.80에서 수정되었습니다.

### 9.2 미들웨어 프로토콜 도구

웹 화면 「시스템 → 호스트 환경」에 「**미들웨어 프로토콜**」 그룹과 15개 도구가 추가되어 있어야 합니다:

MQTT `gmqtt` / `paho-mqtt`; 메시지 큐 `pika` / `amqpstorm` / `confluent-kafka` / `kombu`; 데이터베이스 `pymongo` / `pymysql` / `psycopg2-binary` / `redis`; SOAP `zeep`; GitLab `python-gitlab`; 네트워크 장비 `netmiko` / `napalm`; SIEM `splunk-sdk`.

**설치 시 주의**: 이들은 **순수 라이브러리**(CLI 진입점 없음)이므로 플랫폼은 `python3 -m pip install --break-system-packages`로 설치합니다(`pipx`가 아님 — `pipx`는 순수 라이브러리를 설치할 수 없어 `"No apps associated with package ..."` 오류 발생). 설치 후 검증:

```bash
python3 -c "import gmqtt, pika, pymongo, zeep, netmiko; print('ok')"
```

### 9.3 최근 고위험 패스트레인(Fastlane)

취약점 인텔리전스 동기화는 이제 두 트랙으로 동작합니다: **메인 동기화**(전체 카탈로그)와 **패스트레인**(발행일 기준 최근 7일, CVSS ≥ 9.0 또는 CISA KEV만 수집). 패스트레인은 독립 커서를 사용하며 기본 주기는 30분입니다.

```bash
# 패스트레인 커서 및 적재량 확인
sudo -u postgres psql -d artex_strike -tAc "
SELECT source, total_synced, left(coalesce(cursor,''),30), coalesce(last_error,'')
  FROM vuln_sync_state"
```

`nvd_fastlane` 행의 `total_synced`가 증가하고 있으면 패스트레인이 정상 작동 중입니다. `nvd rate limited`가 보이면 NVD 속도 제한에 걸린 것입니다. 두 트랙이 할당량을 공유하며 플랫폼이 게이트로 조율하지만, 그래도 초과한다면 `NVD_API_KEY`를 설정하세요(제한이 30초당 5회에서 50회로 상향됨).

## 10. 트러블슈팅: 웹페이지가 열리지 않는데 「서비스 상태 정상」으로 표시되는 경우

**증상**: `systemctl status artex-strike`은 `active (running)`으로 표시되는데 웹페이지가 열리지 않습니다.

**v0.3.81 이전의 실제 이슈**였으며(현재는 수정되었으나 진단 흐름은 여전히 유효합니다):

- systemd가 보고 있는 것은 래퍼 스크립트인 **`start.sh`**가 살아 있다는 사실(artex-strike 자식 프로세스 대기 중)이며, 실제로 죽은 것은 artex-strike 본체입니다. 그래서 상태는 running인데 **실제로는 완전히 중단**된 상태가 됩니다.
- 대표적 원인: DB 비밀번호와 `config.json` 불일치, schema 마이그레이션 실패, 포트 충돌. 이들은 모두 **영구적** 장애이므로 무한 재시도 크래시가 반복되며 최초 원인이 로그에 묻혀버립니다.

**v0.3.81부터**: `start.sh`가 연속 5회 비정상 종료되면 자동 재기동을 포기하고, systemd의 StartLimit에 의해 유닛이 `failed (start-limit-hit)` 상태로 전환됩니다. 따라서 이제는 **장애 상태가 사실대로 표시됩니다**.

**진단 절차**:

```bash
# 1) 실제 로그 확인 (status만 보지 말 것)
sudo journalctl -u artex-strike --no-pager -n 50 | grep -vE "collation|警告|描述|提示"

# 2) 크래시 횟수 및 자동 재기동 포기 메시지 확인
sudo journalctl -u artex-strike --no-pager | grep -E "异常退出|放弃自拉起" | tail -10

# 3) DB 비밀번호가 config.json과 일치하는지 확인 (★ 가장 흔한 원인)
sudo -u postgres psql -tAc "select rolpassword is not null from pg_authid where rolname='artex-strike'"
sudo python3 - <<'PY'
import json, subprocess
c = json.load(open('/opt/artex_strike/config.json'))['database']
env = {'PGPASSWORD': c['password'], 'PGHOST': c.get('host','127.0.0.1'),
       'PGPORT': str(c.get('port',5432)), 'PGUSER': c['user'],
       'PGDATABASE': c['dbname']}
r = subprocess.run(['psql','-tAc','select 1'], env=env, capture_output=True, text=True)
print('rc=', r.returncode, 'err=', r.stderr.strip()[:120])
PY

# 4) 포트 점유 여부 확인
ss -tlnp | grep -E ":8787|:8788"
```

**올바른 비밀번호 변경 방법** (DB 역할만 바꾸고 `config.json`을 안 바꾸거나 그 반대로 하지 말 것):

```bash
# 역할 비밀번호 변경 → config.json 동기화 (둘은 반드시 일치해야 함)
sudo -u postgres psql -c "ALTER ROLE artex-strike LOGIN PASSWORD '<새 비밀번호>'"
sudo python3 - <<'PY'
import json
p='/opt/artex_strike/config.json'
c=json.load(open(p)); c['database']['password']='<새 비밀번호>'
json.dump(c, open(p,'w'), indent=2)
PY
sudo chmod 600 /opt/artex_strike/config.json
sudo systemctl restart artex-strike
```

> `install.sh`는 **역할이 이미 존재할 때** 새로 생성한 비밀번호로 `ALTER ROLE`을 동기화하고(v0.3.79부터) 동일한 비밀번호를 `config.json`에 기록하므로 둘이 자연스럽게 일치합니다.

## 문서 증거 이미지 미리보기 변환 (v0.4.21부터)

작업 중 수집된 Word/Excel/PPT/PDF 문서를 자동으로 샘플링해 이미지로 변환하여, 작업 개요의 「증거 첨부」와 보고서에서 바로 확인할 수 있습니다(단순 다운로드 링크만 제공하지 않음).

- **의존성**: `libreoffice-writer libreoffice-calc libreoffice-impress`(Office → PDF) + `poppler-utils`(`pdftoppm` PDF → JPEG) + `imagemagick`(썸네일 폴백). `install.sh --with-tools`가 기본 일괄 설치하며 Docker 이미지에도 내장되어 있습니다. 기존 인스턴스는 「시스템 → 호스트 환경」 페이지에서 `libreoffice` / `poppler`를 추가 설치할 수 있습니다.
- **샘플링 규칙**: 문서당 최대 **앞 3페이지**, JPEG(긴 변 1600, 품질 82). PDF는 직접 렌더링하고 Office 문서는 LibreOffice로 PDF 변환 후 렌더링합니다. 미리보기는 sidecar 파일(`data/tasks/<id>/artifacts/previews/<artifact_id>/page-N.jpg`)로 저장되어 첨부 100개 한도를 차지하지 않으며, 작업당 미리보기 총량 100MB 상한으로 보호됩니다.
- **상태**: 첨부 목록의 `preview_state`는 `pending/ready/failed/skipped`이며, 실패 사유는 `preview_error`에 표시됩니다(의존성 누락 시 패키지 설치 안내). 프런트엔드에서 항목별로 「재생성」할 수 있습니다.
- **기존 작업 미리보기 보충**:

```bash
sudo -u artex-strike /opt/artex_strike/artex-strike-maint previews --config /opt/artex_strike/config.json --task 5
# 또는 전체 작업 (--force로 이미 ready인 항목도 재생성)
sudo -u artex-strike /opt/artex_strike/artex-strike-maint previews --config /opt/artex_strike/config.json --all
```

- **트러블슈팅**: `soffice --headless --convert-to pdf` 단건 타임아웃은 120초입니다. LibreOffice 변환은 전역 직렬화(profile 잠금 충돌 방지)되므로 대용량 문서가 대기열에 있을 때 `pending`으로 보이는 것은 정상입니다.

## 보고서 공문서 폰트 (v0.4.4부터, 무설정)

내보낸 Word 보고서는 GB/T 9704-2012 공문서 서식을 따릅니다(`仿宋_GB2312` 본문 3호 / `方正小标宋_GBK` 문서 제목 2호 / `楷体_GB2312` 2차 제목 / `黑体` 1차 제목, 고정 줄간격 28pt, 첫 줄 들여쓰기 2자, 페이지당 22행 그리드). 세 가지 공문서 폰트가 `go:embed`로 바이너리에 내장되어 있으며 내보내기 시 `.docx`에 임베딩됩니다(ECMA-376 odttf). 따라서 **수신 측 PC에 해당 폰트가 없어도 원본 그대로 렌더링**되며 서버 측 별도 설정이 필요 없습니다.

두 가지 주의사항:

1. 내장 폰트로 인해 바이너리 크기가 약 21MB 증가합니다(zip 압축 후 docx 증가분은 파일당 약 10MB).
2. PDF 내보내기(선택): 서버에 LibreOffice를 설치하면 오프라인 변환이 가능합니다 — `soffice --headless --convert-to pdf report.docx`. Linux 서버에서 PDF 내 폰트가 올바르게 출력되게 하려면 LibreOffice의 docx 임베드 폰트 지원이 불완전하므로 시스템에 폰트를 설치(`/usr/share/fonts/gongwen` + `fc-cache`)하는 것을 권장합니다:

   ```bash
   sudo mkdir -p /usr/share/fonts/gongwen
   # 저장소의 report/fonts/에서 복사 (또는 사용자가 제공한 공문서 폰트 패키지), ASCII 파일명 사용 가능
   sudo cp report/fonts/*.ttf /usr/share/fonts/gongwen/
   sudo fc-cache -fv /usr/share/fonts/gongwen
   fc-list | grep -E "仿宋_GB2312|楷体_GB2312|方正小标宋"
   ```

## 과거 데이터 보정 (artex-strike-maint, v0.4.13부터)

`artex-strike-maint`는 설치 패키지에 동봉 배포되는 오프라인 유지보수 도구(`/opt/artex_strike/artex-strike-maint`)로, 웹 로그인을 거치지 않고 업그레이드 후 기존 데이터를 보정하는 데 사용합니다:

```bash
# 1) 모든 작업 워크스페이스의 과거 이미지(첨부 기능 출시 전 캡처된 사진)를 증거 첨부로 추가 등록:
#    중복 제거, 작업당 최대 60장, artifacts 디렉터리 자체는 건너뜀.
sudo /opt/artex_strike/artex-strike-maint scan-artifacts --config /opt/artex_strike/config.json

# 2) 내장 에이전트 프롬프트를 현재 바이너리 버전으로 갱신 (reporter/retester 등은
#    first-insert로 시딩되어 업그레이드 시 자동 덮어쓰기되지 않음). 기본값은 차이만 보고:
sudo /opt/artex_strike/artex-strike-maint reset-prompts --config /opt/artex_strike/config.json
#    차이 확인 후 실제 반영 (해당 에이전트의 사용자 커스텀 편집을 덮어씀):
sudo /opt/artex_strike/artex-strike-maint reset-prompts --config /opt/artex_strike/config.json --force
```

> 기존 작업의 이미지에는 `finding_id`가 없으므로, 취약점 상세 페이지와 단일 취약점 Word 보고서에서는 「전용 이미지가 없을 때」 작업 수준 이미지를 폴백 표시하고 안내 문구를 붙입니다(동일 작업의 다른 자료 이미지가 섞일 수 있으므로 수동 검토 필요).

### 오프라인 신원 노출 스캔 (idscan, issue #40)

`idscan`은 트래픽 인덱스를 읽기 전용으로 스캔하여 내장/외부 단어 목록 기준으로 A(플랫폼 브랜드) / B(기능 및 도구명) / C(범용 클라이언트 기본값) 매칭을 집계하고 녹화 커버리지를 산출합니다. 전 과정이 무네트워크로 동작하며 `index.sqlite`에 쓰지 않고 PostgreSQL에도 의존하지 않으므로 과거 DB에 바로 실행할 수 있습니다:

```bash
# 기본 스캔 대상은 <config 디렉터리>/data/traffic/_index/index.sqlite; --db로 직접 지정 가능
sudo /opt/artex_strike/artex-strike-maint idscan --config /opt/artex_strike/config.json --out /tmp/idscan.json
# C 등급 노이즈 통계가 필요할 때 명시적으로 활성화 (기본값은 A,B만 활성화)
sudo /opt/artex_strike/artex-strike-maint idscan --config /opt/artex_strike/config.json --tiers A,B,C
# 회귀 게이트: A 매칭 또는 B 공출현 발견 시 종료 코드 3 반환
sudo /opt/artex_strike/artex-strike-maint idscan --config /opt/artex_strike/config.json --fail-on-findings
```

- 커버리지 기준: 분모는 녹화되어 평가 가능한 exchange(HEAD, 1xx, 204/205, 304, status=0 및 legacy 행 제외), 분자는 `req_len>0` 또는 `resp_len>0`입니다. 별도로 `scan_coverage`(실제 본문을 끝까지 읽은 비율)와 각종 잘림/누락 카운트를 제공합니다.
- 작업별 통계에는 외부 매핑이 필요합니다(트래픽 인덱스에 `task_id`가 없음): `--task-map '{"hosts":{"example.com":[12,34]}}'`.
- 단어 목록(`--wordlist`, 기본값은 id 기준 병합, `"mode":"replace"`로 전체 교체): `{"version":"idscan-1","terms":[{"id":"A-custom","list":"A","pattern":"acme","boundary":true}]}`.
- 화이트리스트(`--allowlist`, `term_id`와 `host` 중 최소 하나 입력, `reason` 필수): `{"rules":[{"term_id":"A-brand-artex-strike","host":"artex-strike.example.com","reason":"자체 도메인"}]}`.
- WAL 모드 DB를 읽기 전용으로 열 때 SQLite가 DB와 같은 디렉터리에 `-wal`/`-shm` 파일을 생성할 수 있으며 `index.sqlite`는 수정하지 않습니다. 데몬이 중지되어 있고 디렉터리에 쓰기 권한이 없다면 `index.sqlite`, `-wal`, `-shm`을 쓰기 가능한 임시 디렉터리로 복사한 뒤 `--db`로 지정하세요.
- 본문 읽기 기본 상한은 5 MiB(`--max-body-bytes`로 조정 가능)로 녹화 파이프라인의 5 MiB 임계치와 동일하므로 이미 저장된 본문을 추가로 자르지 않습니다.
- 알려진 사각지대: 5 MiB 이상의 요청/응답은 저장되지 않음(녹화 파이프라인 제한); legacy `.http` 데이터는 제외; 퍼센트 디코딩 및 NFKC 정규화를 수행하지 않으므로 인코딩/전각 변형은 매칭되지 않음.

## 원클릭 설치 포함 의존성 (`--with-tools`, v0.4.13부터)

시스템 저장소: `nmap`/`masscan`/`sqlmap`/`hydra`/`whatweb`/`nikto`/`gobuster`/`ffuf`/`john`/`netcat`/`dnsutils`/`whois`/`impacket`/`gitleaks`, **`imagemagick`(증거 콜라주/워터마크)**, **`libreoffice-writer`(docx→PDF)**, `nodejs`/`npm`;
GitHub Release: `nuclei`/`httpx`/`subfinder`/`naabu`/`dnsx`/`katana`/`tlsx`/`notify`/`interactsh`/`gitleaks`/`chisel`/`amass`/`dalfox`/`feroxbuster`;
추가 설치: SecLists, pip 도구, Playwright MCP + chromium, 그리고 **공문서 폰트**(`/usr/share/fonts/gongwen`, 저장소 raw에서 다운로드, 실패 시 경고만 출력).

### 호스트 도구 설치 소스

「시스템 → 호스트 환경 → 설치 소스」에서 APT와 PyPI별로 시스템 기본 소스, 텐센트 클라우드 미러 또는 칭화대 TUNA 미러를 선택할 수 있습니다. 저장 후 개별 설치와 원클릭 전체 설치의 신규 작업에 선택한 소스가 적용됩니다. 미러를 사용하면서도 네트워크 환경에 따라 설치 프록시를 별도로 설정할 수 있습니다.

- **APT**는 `/etc/apt/sources.list` 및 `/etc/apt/sources.list.d/`에서 지원되는 Debian, Ubuntu, Kali 공식 소스를 인식합니다. 해당 APT 작업에 한해 미러 주소만 치환하며, 기존 서명 검증, 배포판, 아키텍처 및 서드파티 저장소 항목은 그대로 사용합니다. 자체 미러, DNF 또는 Docker 이미지 내장 도구를 사용하는 경우 해당 배포 환경의 패키지 관리 방식을 유지합니다.
- **PyPI** 미러는 `pip` 및 `pipx` 설치 작업의 주 인덱스로 사용됩니다. 「시스템 기본값」을 선택하면 호스트 도우미의 기존 설정으로 복원됩니다.
- **Git** 수동 다운로드 옵션은 공개 GitHub 저장소 주소를 `gh-proxy.cn` 클론 주소로 변환합니다. 수동 클론 후에는 업스트림과 커밋을 대조해 검증하세요. 프로그램 업데이트와 원클릭 설치의 GitHub 다운로드는 설치 프록시 설정을 따릅니다.

## 데이터 디스크 증설 및 마이그레이션 (2026-11-02 Kali 실측)

루트 디스크 용량이 부족할 때 `data/`를 별도 디스크로 이전합니다(아래는 새 100G 디스크 `/dev/sdb` 기준, 다운타임 약 2~3분):

```bash
lsblk -o NAME,SIZE,FSTYPE,MOUNTPOINT            # 새 디스크에 파티션 및 마운트가 없는지 확인
sudo parted -s /dev/sdb mklabel gpt mkpart primary ext4 0% 100%
sudo mkfs.ext4 -L <name>-data /dev/sdb1
sudo systemctl stop artex-strike
sudo mkdir -p /mnt/newdata && sudo mount /dev/sdb1 /mnt/newdata
sudo rsync -aHAX /opt/artex_strike/data/ /mnt/newdata/
sudo mv /opt/artex_strike/data /opt/artex_strike/data.old && sudo mkdir -p /opt/artex_strike/data
sudo umount /mnt/newdata && sudo mount /dev/sdb1 /opt/artex_strike/data
sudo chown artex-strike:artex-strike /opt/artex_strike/data
UUID=$(sudo blkid -s UUID -o value /dev/sdb1)
echo "UUID=$UUID /opt/artex_strike/data ext4 defaults,nofail 0 2" | sudo tee -a /etc/fstab
sudo systemctl start artex-strike && df -h /opt/artex_strike/data
# 파일 개수가 마이그레이션 전과 일치함을 확인한 뒤 백업 삭제: sudo rm -rf /opt/artex_strike/data.old
```

`nofail`은 반드시 추가해야 합니다: 디스크 장애 시 시스템이 응급 모드(emergency mode)로 빠지지 않도록 합니다.

## 첨부 파일 403 / 이미지가 열리지 않는 문제 (v0.4.18부터)

첨부 파일은 서비스 실행 사용자(기본값 `artex-strike`)가 읽을 수 있어야 합니다. 과거 `artex-strike-maint`가 root 권한으로 추가 등록할 때 소유자가 root이고 권한이 `0600`인 파일을 생성해 `http.ServeFile`이 바로 403을 반환한 사례가 있습니다.
복구 명령:

```bash
sudo /opt/artex_strike/artex-strike-maint fix-permissions --config /opt/artex_strike/config.json
```

정상 권한: 디렉터리 `0750`, 파일 `0644`(디렉터리 자체가 작업 디렉터리 하위에 있어 외부에 노출되지 않음).
