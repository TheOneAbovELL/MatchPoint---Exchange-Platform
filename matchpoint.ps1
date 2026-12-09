<#
.SYNOPSIS
  One entry point for running MatchPoint on Windows.

.DESCRIPTION
  Uses Docker Compose inside WSL when the WSL user can reach Docker, and
  otherwise runs the same components as native processes inside WSL.

  start            build if needed and start everything
  stop             stop (data is kept)
  status           show what is running
  logs <service>   engine | api | web | postgres | redis
  restart-engine   restart only the matching engine (recovery demonstration)
  demo             create demo users and run the scripted walk-through
  test             run every test suite and write evidence to docs/testing
  bench            run the benchmarks
  reset -Yes       DELETE all data (accounts, orders, engine log)

.EXAMPLE
  .\matchpoint.ps1 start
  .\matchpoint.ps1 start -Mode native
#>
[CmdletBinding()]
param(
    [Parameter(Position = 0)][string]$Command = 'help',
    [Parameter(Position = 1)][string]$Service,
    [ValidateSet('auto', 'docker', 'native')][string]$Mode = 'auto',
    [string]$Distro = 'Ubuntu',
    [switch]$Yes
)

$ErrorActionPreference = 'Stop'
$root = $PSScriptRoot
$wslRoot = (wsl.exe -d $Distro -- wslpath -a ($root -replace '\\', '/')).Trim()

function Invoke-Linux([string]$Line) {
    wsl.exe -d $Distro --cd $wslRoot -- bash -c $Line
    if ($LASTEXITCODE -ne 0) { throw "command failed in WSL: $Line" }
}

function Get-RunMode {
    if ($Mode -ne 'auto') { return $Mode }
    # A stack that is already running decides: acting on the other one would
    # restart or stop something that is not there.
    wsl.exe -d $Distro --cd $wslRoot -- bash infrastructure/scripts/native.sh is-running
    if ($LASTEXITCODE -eq 0) { return 'native' }
    wsl.exe -d $Distro -- bash -c 'docker info >/dev/null 2>&1'
    if ($LASTEXITCODE -eq 0) { return 'docker' }
    return 'native'
}

function Build-Web {
    Push-Location "$root\apps\web"
    try {
        if (-not (Test-Path node_modules)) {
            npm ci --no-audit --no-fund
            if ($LASTEXITCODE -ne 0) { throw 'npm ci failed' }
        }
        npm run build
        if ($LASTEXITCODE -ne 0) { throw 'web build failed' }
    }
    finally { Pop-Location }
}

function Get-Setting([string]$Name, [string]$Default) {
    if (Test-Path "$root\.env") {
        $line = Get-Content "$root\.env" | Where-Object { $_ -like "$Name=*" } | Select-Object -First 1
        if ($line) { return $line.Substring($Name.Length + 1) }
    }
    return $Default
}

function Wait-Url([string]$Url, [int]$Seconds) {
    $until = (Get-Date).AddSeconds($Seconds)
    while ((Get-Date) -lt $until) {
        try {
            Invoke-WebRequest -Uri $Url -UseBasicParsing -TimeoutSec 3 | Out-Null
            return
        }
        catch { Start-Sleep -Seconds 1 }
    }
    throw "timed out waiting for $Url"
}

switch ($Command) {
    'start' {
        Invoke-Linux 'bash infrastructure/scripts/init-env.sh'
        $run = Get-RunMode
        if ($run -eq 'docker') {
            # Both modes use the same ports.
            wsl.exe -d $Distro --cd $wslRoot -- bash infrastructure/scripts/native.sh is-running
            if ($LASTEXITCODE -eq 0) { Invoke-Linux 'bash infrastructure/scripts/native.sh down' }
            # Without an attached session WSL would stop Docker within a minute.
            Start-Process -WindowStyle Hidden wsl.exe -ArgumentList @('-d', $Distro, '--cd', "`"$wslRoot`"", '--', 'bash', 'infrastructure/scripts/keepalive.sh', 'run')
            Invoke-Linux 'docker compose up -d --build --wait'
        }
        else {
            Write-Host 'Docker is not reachable from WSL; starting native mode.' -ForegroundColor Yellow
            Build-Web
            Invoke-Linux '[ -d "$HOME/.matchpoint/sysroot" ] || bash infrastructure/scripts/bootstrap-toolchain.sh'
            Invoke-Linux 'bash infrastructure/scripts/native.sh build'
            # A hidden WSL session supervises the services and keeps WSL awake.
            Start-Process -WindowStyle Hidden wsl.exe -ArgumentList @('-d', $Distro, '--cd', "`"$wslRoot`"", '--', 'bash', 'infrastructure/scripts/native.sh', 'run')
        }
        $web = Get-Setting 'WEB_PORT' '3000'
        $api = Get-Setting 'API_PORT' '8085'
        Wait-Url "http://localhost:$web/api/openapi.json" 120
        Write-Host "MatchPoint is ready ($run mode)." -ForegroundColor Green
        Write-Host "  Application        http://localhost:$web"
        Write-Host "  API                http://localhost:$api"
        Write-Host "  API documentation  http://localhost:$api/swagger"
        if ($run -eq 'docker') {
            Write-Host "  Prometheus         http://localhost:$(Get-Setting 'PROMETHEUS_PORT' '9090')"
            Write-Host "  Grafana            http://localhost:$(Get-Setting 'GRAFANA_PORT' '3001')  (admin / GRAFANA_PASSWORD in .env)"
        }
        Write-Host "  Administrator      $(Get-Setting 'ADMIN_EMAIL' '') (ADMIN_PASSWORD in .env)"
    }
    'stop' {
        if ((Get-RunMode) -eq 'docker') { Invoke-Linux 'docker compose down && bash infrastructure/scripts/keepalive.sh stop' }
        else { Invoke-Linux 'bash infrastructure/scripts/native.sh down' }
    }
    'status' {
        if ((Get-RunMode) -eq 'docker') { Invoke-Linux 'docker compose ps' }
        else { Invoke-Linux 'bash infrastructure/scripts/native.sh status' }
    }
    'logs' {
        if (-not $Service) { throw 'name a service: engine, api, web, postgres or redis' }
        if ($Service -notmatch '^[a-z]+$') { throw 'unknown service' }
        if ((Get-RunMode) -eq 'docker') { Invoke-Linux "docker compose logs --tail 200 $Service" }
        else { Invoke-Linux "bash infrastructure/scripts/native.sh logs $Service" }
    }
    'restart-engine' {
        if ((Get-RunMode) -eq 'docker') { Invoke-Linux 'docker compose restart engine && docker compose up -d --wait engine' }
        else { Invoke-Linux 'bash infrastructure/scripts/native.sh restart engine' }
        Write-Host 'Engine restarted. See System health > Last recovery.' -ForegroundColor Green
    }
    'demo' {
        node "$root\infrastructure\scripts\demo.mjs"
        if ($LASTEXITCODE -ne 0) { throw 'demo failed' }
    }
    'test' {
        python "$root\infrastructure\scripts\run-tests.py" --distro $Distro
        if ($LASTEXITCODE -ne 0) { throw 'tests failed (see docs/testing/TEST_RESULTS.md)' }
    }
    'bench' {
        Invoke-Linux 'bash infrastructure/scripts/bench.sh'
    }
    'reset' {
        if (-not $Yes) {
            throw 'reset DELETES every account, order, trade and the engine log. Re-run with -Yes to confirm.'
        }
        if ((Get-RunMode) -eq 'docker') { Invoke-Linux 'docker compose down --volumes && bash infrastructure/scripts/keepalive.sh stop' }
        else { Invoke-Linux 'bash infrastructure/scripts/native.sh reset --yes' }
    }
    default { Get-Help $PSCommandPath -Detailed }
}
