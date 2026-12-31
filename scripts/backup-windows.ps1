# backup-windows.ps1 — Artex Strike Windows Docker 백업: pgdata + artex-strike-data 이중 볼륨 + sha256 자체 검증.
#
# 엔지니어링 감사 PJ-002 시정: 기존 Windows 백업 명령은 artex-strike-data(애플리케이션 데이터 볼륨)만 압축하고,
# PostgreSQL 데이터 볼륨(pgdata, 모든 작업/발견 사항/설정의 실제 저장소)은 백업 범위에서 완전히 빠져 있었다.
# 이 스크립트는 두 볼륨을 모두 백업하고 SHA256SUMS 목록 생성 + 즉시 재검증을 수행한다.
#
# 사용법(compose 프로젝트 루트, 즉 docker-compose.yml이 있는 디렉터리에서 실행):
#   powershell -ExecutionPolicy Bypass -File scripts\backup-windows.ps1                # 기본값 .\backups
#   powershell ... .\scripts\backup-windows.ps1 -Out D:\artex-strike-backups -Keep 7
#
# 복원: 먼저 artex-strike 애플리케이션 컨테이너를 중지하고(postgres는 유지 가능), 짝이 되는 restore 절차를 사용한다
# (docs/deployment-manual.md §Windows Docker 백업 및 복원 참고).
param(
    [string]$Project = "artex-strike",     # compose 프로젝트명(기본 디렉터리명; docker compose -p)
    [string]$Out = "",
    [int]$Keep = 0                  # 최근 N개 유지, 0=모두 유지
)
$ErrorActionPreference = "Stop"

if ($Out -eq "") { $Out = Join-Path (Get-Location) "backups" }
$TS = Get-Date -Format "yyyyMMdd-HHmmss"
$BK = Join-Path $Out "backup-$TS"
New-Item -ItemType Directory -Force -Path $BK | Out-Null

function Fail($msg) { Write-Host "[backup-win] 오류: $msg" -ForegroundColor Red; exit 1 }

docker version --format '{{.Server.Version}}' 2>&1 | Out-Null
if ($LASTEXITCODE -ne 0) { Fail "Docker Desktop/엔진이 실행 중이 아닙니다" }

# 볼륨명 = <프로젝트명>_<볼륨명>(compose 자동 접두사); docker compose ls의 프로젝트명과 일치한다.
$PgVol = "${Project}_pgdata"
$DataVol = "${Project}_artex-strike-data"
foreach ($v in @($PgVol, $DataVol)) {
    docker volume inspect $v 2>$null | Out-Null
    if ($LASTEXITCODE -ne 0) {
        Write-Host "[backup-win] 경고: 볼륨 $v가 존재하지 않아 건너뜁니다"
    }
}

# ---- 1) pgdata 볼륨(데이터베이스 실제 저장소) --------------------------------
# 볼륨 직접 복사 대신 컨테이너 내 pg_dump를 사용한다: 실행 중인 pgdata 디렉터리를 핫 카피하면 WAL 반쓰기 상태와
# 충돌할 수 있으며, dump 산출물은 PG 메이저 버전 간 호환성도 더 높다. 컨테이너명은 compose 규약인 <프로젝트>-postgres-1을 따른다.
$PgContainer = "${Project}-postgres-1"
$running = (docker inspect -f '{{.State.Running}}' $PgContainer 2>$null)
if (-not $running -or $running.Trim() -ne "true") {
    Fail "postgres 컨테이너 $PgContainer가 실행 중이 아닙니다. 먼저 docker compose start postgres 후 백업하세요(pgdata 볼륨 직접 복사 금지)"
}
# 컨테이너 내부 POSTGRES_USER는 해당 env 값을 따른다(기본값 artex-strike).
$PgUser = (docker exec $PgContainer printenv POSTGRES_USER 2>$null)
if (-not $PgUser) { $PgUser = "artex-strike" }
$dbFile = Join-Path $BK "db.sql"
cmd /c "docker exec $PgContainer pg_dump -U $PgUser artex-strike" | Out-File -Encoding utf8 $dbFile
if ($LASTEXITCODE -ne 0) { Fail "pg_dump 실패(컨테이너 $PgContainer)" }
if ((Get-Item $dbFile).Length -lt 1KB) { Fail "db.sql 크기가 너무 작습니다(내보내기 실패?)" }
$tables = (Select-String -Path $dbFile -Pattern "^CREATE TABLE" -AllMatches).Count
if ($tables -lt 1) { Fail "dump에 CREATE TABLE이 없습니다(빈 DB가 내보내졌나요?)" }
Write-Host "[backup-win] DB 내보내기 OK($tables개 테이블)"

# ---- 2) artex-strike-data 볼륨(애플리케이션 데이터) ----------------------------------
docker run --rm -v "${DataVol}:/data" -v "${BK}:/backup" alpine sh -c "tar czf /backup/artex-strike-data.tgz -C /data . "
if ($LASTEXITCODE -ne 0) { Fail "artex-strike-data 볼륨 압축 실패" }
$entries = docker run --rm -v "${DataVol}:/data" alpine sh -c "find /data -type f | wc -l"
Write-Host "[backup-win] artex-strike-data.tgz: $entries개 파일"

# ---- 3) sha256 목록 + 재검증 -------------------------------------------------
Get-ChildItem $BK -File | ForEach-Object {
    $h = (Get-FileHash $_.FullName -Algorithm SHA256).Hash.ToLower()
    "$h  $($_.Name)" | Out-File (Join-Path $BK "SHA256SUMS") -Append -Encoding ascii
}
# 재검증
Get-Content (Join-Path $BK "SHA256SUMS") | ForEach-Object {
    $parts = $_ -split "\s+", 2
    $name = $parts[1].Trim()
    $want = $parts[0]
    $got = (Get-FileHash (Join-Path $BK $name) -Algorithm SHA256).Hash.ToLower()
    if ($got -ne $want) { Fail "sha256 자체 검증 실패: $name" }
}
Write-Host "[backup-win] SHA256SUMS 생성 및 재검증 통과"

# ---- 4) 보관 정책 ------------------------------------------------------------
if ($Keep -gt 0) {
    $old = Get-ChildItem $Out -Directory -Filter "backup-*" | Sort-Object Name
    if ($old.Count -gt $Keep) {
        $old | Select-Object -First ($old.Count - $Keep) | ForEach-Object {
            Remove-Item -Recurse -Force $_.FullName
            Write-Host "[backup-win] 오래된 백업 정리: $($_.FullName)"
        }
    }
}

Write-Host "[backup-win] 백업 완료: $BK"
