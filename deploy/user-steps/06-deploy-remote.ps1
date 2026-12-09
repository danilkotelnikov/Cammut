# Step 6: Build the Cammut Enterprise Console + Routing + Compute UI
# and deploy a cross-compiled Linux binary to a target VM over SSH.
#
# Usage:
#   powershell -ExecutionPolicy Bypass -File ".\deploy\user-steps\06-deploy-remote.ps1" -HostAlias my-vm -DryRun
#   powershell -ExecutionPolicy Bypass -File ".\deploy\user-steps\06-deploy-remote.ps1" -HostAlias my-vm -Arch amd64
param(
    [Parameter(Mandatory = $false)][string]$HostAlias = $env:CAMMUT_SSH_HOST,
    [ValidateSet("amd64", "arm64", "ppc64le")][string]$Arch = "amd64",
    [switch]$DryRun
)
$ErrorActionPreference = "Stop"

if (-not $DryRun -and [string]::IsNullOrWhiteSpace($HostAlias)) {
    throw "Provide -HostAlias <ssh-host> (or set CAMMUT_SSH_HOST), or pass -DryRun to test the cross-build locally."
}

$repoRoot = Resolve-Path (Join-Path $PSScriptRoot "..\..")
$webDir   = Join-Path $repoRoot "web"
$outBin   = Join-Path $env:TEMP "cammut-linux-$Arch"
$stamp    = Get-Date -Format "yyyyMMdd-HHmmss"

Write-Host "[1/4] Building Cammut Console production bundle (web -> internal/web/dist)..."
Push-Location $webDir
try {
    npm run build
    if ($LASTEXITCODE -ne 0) { throw "Frontend build failed" }
} finally {
    Pop-Location
}

Write-Host "[2/4] Cross-compiling Cammut for linux/$Arch (CGO_ENABLED=0)..."
Push-Location $repoRoot
try {
    $env:CGO_ENABLED = "0"
    $env:GOOS = "linux"
    $env:GOARCH = $Arch
    go build -trimpath -ldflags="-s -w" -o $outBin ./cmd/cammut
    if ($LASTEXITCODE -ne 0) { throw "Go linux/$Arch build failed" }
} finally {
    Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue
    Remove-Item Env:GOOS -ErrorAction SilentlyContinue
    Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
    Pop-Location
}

$hash = (Get-FileHash -Path $outBin -Algorithm SHA256).Hash.ToLowerInvariant()
$sizeMB = [Math]::Round((Get-Item $outBin).Length / 1MB, 2)
Write-Host "      Built $outBin ($sizeMB MB, sha256=$hash)"

if ($DryRun) {
    Remove-Item $outBin -Force -ErrorAction SilentlyContinue
    Write-Host "[DryRun] Build verified cleanly. Omit -DryRun and supply -HostAlias <vm> to upload and restart cammut.service."
    exit 0
}

Write-Host "[3/4] Uploading binary to ${HostAlias}:/tmp/cammut.new ..."
scp $outBin "${HostAlias}:/tmp/cammut.new"
if ($LASTEXITCODE -ne 0) { throw "scp upload to $HostAlias failed" }
Remove-Item $outBin -Force -ErrorAction SilentlyContinue

Write-Host "[4/4] Backing up /usr/local/bin/cammut, installing update, and restarting cammut.service ..."
$remoteScript = "set -euo pipefail; mkdir -p /var/backups; cp -a /usr/local/bin/cammut /var/backups/cammut-pre-$stamp; install -m 0755 /tmp/cammut.new /usr/local/bin/cammut; rm -f /tmp/cammut.new; systemctl restart cammut; sleep 2; systemctl is-active cammut; sha256sum /usr/local/bin/cammut"
ssh $HostAlias $remoteScript
if ($LASTEXITCODE -ne 0) { throw "Remote install or service restart failed on $HostAlias" }

Write-Host "Done! Open your configured CAMMUT_SITE_ORIGIN console to manage LLM -> Routing and Compute."
