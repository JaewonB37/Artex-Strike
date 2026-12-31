#!/usr/bin/env pwsh
# devtest.ps1 — 전체 테스트(실제 PostgreSQL) 원클릭 실행: Docker로 PG 기동 → 새 artex_strike_ci DB 생성 →
# ARTEX_TEST_PG_DSN=... go test -p 1 ./... -count=1.
#
# 왜 새 DB가 필요한가: 테스트에 고정 이름 fixture(유니크 키)가 있어 공유 DB에서 반복 실행하면 키 충돌로 거짓 실패가 발생한다.
# 왜 -p 1인가: 패키지 간 병렬 실행 시 데드락이 발생한다(AGENTS.md §1).
#
# 사용법:
#   .\scripts\devtest.ps1                      # 전체(기본값: artex_strike_ci 새로 생성)
#   .\scripts\devtest.ps1 -Run TestGraphOverview -Packages ./agent/
#   .\scripts\devtest.ps1 -SkipFresh           # 기존 DB 재사용(빠른 반복용, 거짓 실패 가능)
param(
    [switch]$SkipFresh,
    [string[]]$Packages = @("./..."),
    [string]$Run = ""
)
# 주의: Windows PowerShell 5.1에서는 네이티브 명령이 stderr에 출력하면 NativeCommandError가 되며,
# ErrorActionPreference=Stop과 결합되면 즉시 중단된다(docker/psql이 stderr로 정상 안내를 출력하는 것은 흔하다).
# 따라서 네이티브 호출은 예외 대신 $LASTEXITCODE로 성패를 판정한다.
$ErrorActionPreference = "Continue"
Set-Location (Join-Path $PSScriptRoot "..")

$Container = "artex-strike-devtest-pg"
$Port = 15432
$Dsn = "postgres://artex_strike:artex_striketest@127.0.0.1:$Port/artex_strike_ci?sslmode=disable"

function Fail($msg) { Write-Host "[devtest] $msg" -ForegroundColor Red; exit 1 }

# 1) Docker 사용 가능 여부 확인
docker version --format '{{.Server.Version}}' 2>&1 | Out-Null
if ($LASTEXITCODE -ne 0) {
    Fail "Docker를 사용할 수 없습니다(로컬 Docker Desktop/daemon 실행 필요). 수동으로 DB를 띄운 뒤 ARTEX_TEST_PG_DSN을 설정해 go test를 실행할 수도 있습니다."
}

# 2) 컨테이너: 없으면 생성, 존재하지만 중지 상태면 시작, 실행 중이면 재사용
$state = (docker inspect -f '{{.State.Running}}' $Container 2>$null)
if ($LASTEXITCODE -ne 0 -or -not $state) {
    Write-Host "[devtest] 컨테이너 $Container 생성 (postgres:16-alpine :$Port)"
    docker run -d --name $Container -e POSTGRES_PASSWORD=artex_striketest -e POSTGRES_USER=artex_strike `
        -e POSTGRES_DB=artex_strike_ci -p "${Port}:5432" postgres:16-alpine | Out-Null
    if ($LASTEXITCODE -ne 0) { Fail "docker run 실패" }
}
elseif ($state.Trim() -ne "true") {
    Write-Host "[devtest] 기존 컨테이너 $Container 시작"
    docker start $Container | Out-Null
    if ($LASTEXITCODE -ne 0) { Fail "docker start 실패" }
}

# 3) PG 준비 대기(sleep 추측 대신 유한 폴링 사용)
$ready = $false
for ($i = 0; $i -lt 30; $i++) {
    docker exec $Container pg_isready -U artex_strike -d postgres 2>&1 | Out-Null
    if ($LASTEXITCODE -eq 0) { $ready = $true; break }
    Start-Sleep -Seconds 2
}
if (-not $ready) { Fail "PG가 30회 폴링 후에도 준비되지 않았다(docker logs $Container 로 원인 확인)" }

# 4) 새 DB 생성(기본값) — 잔여 연결을 먼저 끊어야 DROP이 점유로 막히지 않는다
if (-not $SkipFresh) {
    Write-Host "[devtest] artex_strike_ci 재생성(새 DB)"
    docker exec $Container psql -U artex_strike -d postgres -q -c `
        "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname='artex_strike_ci'" | Out-Null
    docker exec $Container psql -U artex_strike -d postgres -q -c "DROP DATABASE IF EXISTS artex_strike_ci" | Out-Null
    docker exec $Container psql -U artex_strike -d postgres -q -c "CREATE DATABASE artex_strike_ci OWNER artex_strike" | Out-Null
    if ($LASTEXITCODE -ne 0) { Fail "artex_strike_ci 재생성 실패" }
}

# 5) 테스트 실행
$env:ARTEX_TEST_PG_DSN = $Dsn
$goArgs = @("test", "-p", "1") + $Packages + @("-count=1")
if ($Run) { $goArgs += @("-run", $Run) }
Write-Host "[devtest] go $($goArgs -join ' ')  (DSN=artex_strike_ci@127.0.0.1:$Port)"
& go @goArgs
exit $LASTEXITCODE
