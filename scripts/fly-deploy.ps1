# Deploys the GeoPulse region agent to Fly.io: one app, one Machine per region.
# Run from anywhere; it works from the repository root.
#
#   .\scripts\fly-deploy.ps1                                   # default app and regions
#   .\scripts\fly-deploy.ps1 -App my-agents -Regions iad,lhr,sin
#
# Needs flyctl, signed in (fly auth login), and GEOPULSE_AGENT_SECRET in .env.
param(
    [string]$App = "geopulse-agents",
    [string[]]$Regions = @("iad", "sjc", "lhr", "fra", "sin", "nrt"),
    [string]$Org = ""
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
Set-Location $Root

# Allow -Regions "iad,lhr" as well as -Regions iad,lhr.
$Regions = @($Regions | ForEach-Object { $_ -split "," } | ForEach-Object { $_.Trim().ToLower() } | Where-Object { $_ })
if ($App -notmatch '^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$') { throw "App name must be lowercase letters, digits and dashes." }
foreach ($r in $Regions) { if ($r -notmatch '^[a-z]{3}$') { throw "Bad region code '$r' (three letters, e.g. lhr)." } }
if ($Regions.Count -eq 0) { throw "Give at least one region." }

$fly = Get-Command fly -ErrorAction SilentlyContinue
if (-not $fly) { $fly = Get-Command flyctl -ErrorAction SilentlyContinue }
if (-not $fly) { throw "flyctl not found. Install it: iwr https://fly.io/install.ps1 -useb | iex  (then open a new terminal)" }
$fly = $fly.Source

function Read-EnvValue([string]$Name) {
    if (-not (Test-Path .env)) { return "" }
    foreach ($line in Get-Content .env) {
        if ($line -match "^\s*$Name\s*=\s*(.*)$") { return $Matches[1].Trim().Trim('"').Trim("'") }
    }
    return ""
}
$secret = Read-EnvValue "GEOPULSE_AGENT_SECRET"
if ($secret.Length -lt 32) { throw "GEOPULSE_AGENT_SECRET is missing or shorter than 32 characters in .env. Run .\scripts\dev.ps1 init first." }

# From here on, failures are detected with $LASTEXITCODE. Windows PowerShell 5.1
# turns any stderr line from flyctl into an error record, which "Stop" would make
# fatal even for expected messages such as "Could not find App" on a first deploy.
$ErrorActionPreference = "Continue"

& $fly auth whoami | Out-Null
if ($LASTEXITCODE -ne 0) { throw "Not signed in to Fly.io. Run: fly auth login" }

# 1. Create the app the first time.
& $fly status --app $App 2>$null | Out-Null
if ($LASTEXITCODE -ne 0) {
    Write-Host "Creating Fly app $App..."
    $createArgs = @("apps", "create", $App)
    if ($Org) { $createArgs += @("--org", $Org) }
    & $fly @createArgs
    if ($LASTEXITCODE -ne 0) { throw "fly apps create failed (the name may be taken; try -App another-name)." }
}

# 2. The shared secret, staged so it applies with the deploy (never echoed).
Write-Host "Setting GEOPULSE_AGENT_SECRET on $App..."
# Written to flyctl's stdin as raw UTF-8 bytes, so it never appears on a command
# line, and no console encoding can prefix a byte-order mark (which Fly would read
# as part of the secret's name).
$psi = New-Object System.Diagnostics.ProcessStartInfo
$psi.FileName = $fly
$psi.Arguments = "secrets import --app $App --stage"
$psi.UseShellExecute = $false
$psi.RedirectStandardInput = $true
# .NET opens the child's stdin with the console input encoding and writes its BOM
# at once, so use UTF-8 without a BOM while starting flyctl.
$prevIn = [Console]::InputEncoding
[Console]::InputEncoding = New-Object System.Text.UTF8Encoding $false
try { $proc = [System.Diagnostics.Process]::Start($psi) } finally { [Console]::InputEncoding = $prevIn }
$bytes = (New-Object System.Text.UTF8Encoding $false).GetBytes("GEOPULSE_AGENT_SECRET=$secret`n")
$proc.StandardInput.BaseStream.Write($bytes, 0, $bytes.Length)
$proc.StandardInput.BaseStream.Flush()
# Close the raw stream, not the writer: closing the writer would add a BOM.
$proc.StandardInput.BaseStream.Close()
$proc.WaitForExit()
$LASTEXITCODE = $proc.ExitCode
if ($LASTEXITCODE -ne 0) { throw "Setting the secret failed." }

# 3. Build the image (on Fly's builders, no local Docker needed) and deploy.
Write-Host "Deploying (first build takes a few minutes)..."
$commit = ""
try { $commit = "$(git rev-parse --short=7 HEAD 2>$null)".Trim() } catch { }
& $fly deploy . --config deploy/fly.toml --dockerfile deploy/agent.Dockerfile --app $App `
    --build-arg "COMMIT=$commit" --primary-region $Regions[0] --ha=false --remote-only --yes
if ($LASTEXITCODE -ne 0) { throw "fly deploy failed." }

# 4. Exactly one Machine in each region.
Write-Host "Placing one Machine in each region: $($Regions -join ', ')..."
# Current flyctl applies the count to each listed region.
& $fly scale count 1 --region ($Regions -join ",") --app $App --yes
if ($LASTEXITCODE -ne 0) { throw "fly scale count failed (new Fly accounts are limited to 3 Machines; request more in the Fly dashboard)." }

Write-Host ""
Write-Host "Done. In GeoPulse open Admin -> Region agents -> Fly.io agents and enter:"
Write-Host "  App name: $App"
Write-Host "  Regions:  $($Regions -join ', ')"
Write-Host "Each agent is pinged once (this wakes it), then left to sleep until a check needs it."
