# GeoPulse task runner for Windows (mirrors the Makefile).
# Usage:  .\scripts\dev.ps1 <dev|down|run|checker|agent|test|build|version|genkey|tidy|init>
param([Parameter(Position = 0)][string]$Task = "help")

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
Set-Location $Root
$Checker = Join-Path $Root "workers\api-checker"
$Venv = Join-Path $Checker ".venv"
$VenvPy = Join-Path $Venv "Scripts\python.exe"
$Render = Join-Path $Root "workers\render"

function Read-EnvValue([string]$Name) {
    if (-not (Test-Path .env)) { return "" }
    foreach ($line in Get-Content .env) {
        if ($line -match "^\s*$Name\s*=\s*(.*)$") { return $Matches[1].Trim().Trim('"').Trim("'") }
    }
    return ""
}

# The version lives in the VERSION file (Go embeds it; see version.go). Go can't
# read the git commit under `go run` or in Docker, so it's passed at link time.
$Version = (Get-Content (Join-Path $Root "VERSION") -TotalCount 1).Trim()
function Get-Commit {
    $ErrorActionPreference = "Continue"
    if (-not (Get-Command git -ErrorAction SilentlyContinue)) { return "" }
    $c = git rev-parse --short=7 HEAD 2>$null
    if ($LASTEXITCODE -ne 0) { return "" }
    return "$c".Trim()
}
function Get-GoLdflags {
    $ErrorActionPreference = "Continue"
    $commit = Get-Commit
    # Never empty: Windows PowerShell drops an empty argument after -ldflags.
    $built = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
    $flags = "-X geopulse.Built=$built -X geopulse.Commit=$commit"
    if (-not $commit) { return $flags }
    if (git status --porcelain --untracked-files=no 2>$null) { $flags += " -X geopulse.Modified=true" }
    return $flags
}
$env:GEOPULSE_VERSION = $Version        # read by the api-checker and docker compose
$env:GEOPULSE_COMMIT = Get-Commit       # docker compose build arg

function Initialize-CheckerVenv {
    if (-not (Test-Path $VenvPy)) {
        Write-Host "Creating Python venv for the api-checker..."
        py -3.12 -m venv $Venv 2>$null
        if (-not (Test-Path $VenvPy)) { python -m venv $Venv }
    }
    & $VenvPy -m pip install -q -r (Join-Path $Checker "requirements-dev.txt")
}

function Initialize-RenderWorker {
    if (-not (Test-Path (Join-Path $Render "node_modules\playwright-core"))) {
        Write-Host "Installing the render worker (playwright-core, no browser download)..."
        Push-Location $Render
        try { npm ci --no-audit --no-fund } finally { Pop-Location }
    }
}

function Find-Browser {
    # The render worker drives an installed Edge or Chrome; nothing is downloaded.
    foreach ($c in @(
            @("msedge", "${env:ProgramFiles(x86)}\Microsoft\Edge\Application\msedge.exe"),
            @("msedge", "$env:ProgramFiles\Microsoft\Edge\Application\msedge.exe"),
            @("chrome", "$env:ProgramFiles\Google\Chrome\Application\chrome.exe"))) {
        if (Test-Path $c[1]) { return $c[0] }
    }
    return ""
}

switch ($Task) {
    "dev"    { docker compose up --build }
    "down"   { docker compose down }
    "run"    { go run -ldflags (Get-GoLdflags) ./cmd/server }
    "checker" {
        # Runs the api-checker locally on 127.0.0.1:8090 (for `run` without Docker).
        Initialize-CheckerVenv
        $env:GEOPULSE_CHECKER_TOKEN = Read-EnvValue "GEOPULSE_CHECKER_TOKEN"
        Push-Location $Checker
        try { & $VenvPy -m uvicorn app.main:app --host 127.0.0.1 --port 8090 --no-access-log }
        finally { Pop-Location }
    }
    "agent" {
        # Runs a region agent on 127.0.0.1:8081 (region "local"). Set
        # GEOPULSE_LOCAL_AGENT_URL=http://127.0.0.1:8081 in .env so `run` registers it.
        Initialize-RenderWorker
        $channel = Find-Browser
        if (-not $channel) { Write-Warning "Edge/Chrome not found - render checks will be off."; $env:GEOPULSE_RENDER_CMD = "off" }
        $env:GEOPULSE_RENDER_CHANNEL = $channel
        $env:GEOPULSE_AGENT_ADDR = "127.0.0.1:8081"
        $env:GEOPULSE_AGENT_REGION = "auto"  # region follows this PC's IP country (VPN testing)
        # Lets a job ask for a visible browser window (media stays blocked).
        $env:GEOPULSE_AGENT_ALLOW_HEADED = "1"
        go run -ldflags (Get-GoLdflags) ./cmd/agent
    }
    "test"   {
        go test ./...
        Initialize-RenderWorker
        Push-Location $Render
        try { node --test } finally { Pop-Location }
        Initialize-CheckerVenv
        Push-Location $Checker
        try { & $VenvPy -m pytest -q } finally { Pop-Location }
    }
    "build"  {
        $env:CGO_ENABLED = "0"
        $flags = "-s -w " + (Get-GoLdflags)
        go build -trimpath -ldflags="$flags" -o bin/geopulse-server.exe ./cmd/server
        go build -trimpath -ldflags="$flags" -o bin/geopulse-agent.exe ./cmd/agent
        Write-Host "Built GeoView $Version into bin\"
    }
    "version" { go run -ldflags (Get-GoLdflags) ./cmd/server version }
    "genkey" { go run ./cmd/server genkey }
    "tidy"   { go mod tidy }
    "init"   {
        # Creates .env with fresh secrets, or adds any secrets an existing .env is missing.
        if (-not (Test-Path .env)) {
            $key = (go run ./cmd/server genkey).Trim()
            $tok = (go run ./cmd/server genkey).Trim()
            $agent = (go run ./cmd/server genkey).Trim()
            (Get-Content .env.example) `
                -replace '^GEOPULSE_MASTER_KEY=$', "GEOPULSE_MASTER_KEY=$key" `
                -replace '^GEOPULSE_CHECKER_TOKEN=$', "GEOPULSE_CHECKER_TOKEN=$tok" `
                -replace '^GEOPULSE_AGENT_SECRET=$', "GEOPULSE_AGENT_SECRET=$agent" `
                -replace '^# GEOPULSE_LOCAL_AGENT_URL=', 'GEOPULSE_LOCAL_AGENT_URL=' |
                Set-Content -Encoding utf8 .env
            Write-Host "Created .env. Set GEOPULSE_ADMIN_PASSWORD (10+ chars, with a number and a special character) before first start."
            return
        }
        $added = @()
        if (-not (Read-EnvValue "GEOPULSE_CHECKER_TOKEN")) {
            $tok = (go run ./cmd/server genkey).Trim()
            Add-Content -Encoding utf8 .env "`n# Added by dev.ps1 init (phase 2)`nGEOPULSE_CHECKER_TOKEN=$tok"
            $added += "GEOPULSE_CHECKER_TOKEN"
        }
        if (-not (Read-EnvValue "GEOPULSE_AGENT_SECRET")) {
            $sec = (go run ./cmd/server genkey).Trim()
            Add-Content -Encoding utf8 .env "`n# Added by dev.ps1 init (phase 4): HMAC secret shared with region agents`nGEOPULSE_AGENT_SECRET=$sec`n# The agent started with .\scripts\dev.ps1 agent (Docker Compose overrides this)`nGEOPULSE_LOCAL_AGENT_URL=http://127.0.0.1:8081"
            $added += "GEOPULSE_AGENT_SECRET", "GEOPULSE_LOCAL_AGENT_URL"
        }
        if ($added) { Write-Host ("Added to your existing .env: " + ($added -join ", ")) }
        else { Write-Host ".env already has everything - leaving it alone." }
    }
    default  { Write-Host "Tasks: dev, down, run, checker, agent, test, build, version, genkey, tidy, init" }
}
