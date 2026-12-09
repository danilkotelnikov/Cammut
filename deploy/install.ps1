# Cammut 1.0.0 User-Friendly Windows Installer (Localhost or Custom Domain VM).
# Installs the exact same generalized, obfuscated cammut.exe and cammut-upstreams.exe binaries.
#
# Interactive usage:
#   powershell -ExecutionPolicy Bypass -File .\install.ps1
#
# Non-interactive usage:
#   powershell -ExecutionPolicy Bypass -File .\install.ps1 -Mode localhost -AdminUser operator -NonInteractive
#   powershell -ExecutionPolicy Bypass -File .\install.ps1 -Mode domain -Domain cammut.example.org -AdminUser operator -NonInteractive
param(
    [ValidateSet("", "localhost", "domain")][string]$Mode = "",
    [string]$Domain = "",
    [string]$DataDir = (Join-Path $env:LOCALAPPDATA "Cammut"),
    [string]$BinDir = (Join-Path $env:LOCALAPPDATA "Programs\Cammut"),
    [string]$FromDir = "",
    [string]$AdminUser = "",
    [string]$TokenLabel = "default-agent",
    [switch]$NonInteractive
)
$ErrorActionPreference = "Stop"

if (-not $FromDir) {
    if (Test-Path (Join-Path $PSScriptRoot "cammut.exe")) {
        $FromDir = $PSScriptRoot
    } elseif (Test-Path (Join-Path $PSScriptRoot "bin\cammut.exe")) {
        $FromDir = (Join-Path $PSScriptRoot "bin")
    } else {
        throw "cammut.exe not found next to install.ps1; pass -FromDir <folder>."
    }
}

if (-not $NonInteractive -and [string]::IsNullOrWhiteSpace($Mode)) {
    Write-Host "=== Cammut 1.0.0 Installer ==="
    $choice = Read-Host "Select hosting mode — [1] Localhost (http://127.0.0.1:7421) or [2] Custom Domain VM (HTTPS) [1]"
    if ($choice -eq "2" -or $choice -match "^(domain|vm)$") {
        $Mode = "domain"
        if ([string]::IsNullOrWhiteSpace($Domain)) {
            $Domain = Read-Host "Enter your custom domain (for example cammut.example.org)"
        }
    } else {
        $Mode = "localhost"
    }
    if ([string]::IsNullOrWhiteSpace($AdminUser)) {
        $AdminUser = Read-Host "Initial console admin username (leave blank to skip)"
    }
}
if ([string]::IsNullOrWhiteSpace($Mode)) {
    $Mode = if ([string]::IsNullOrWhiteSpace($Domain)) { "localhost" } else { "domain" }
}

New-Item -ItemType Directory -Force -Path $BinDir | Out-Null
New-Item -ItemType Directory -Force -Path $DataDir | Out-Null

Copy-Item (Join-Path $FromDir "cammut.exe") (Join-Path $BinDir "cammut.exe") -Force
if (Test-Path (Join-Path $FromDir "cammut-upstreams.exe")) {
    Copy-Item (Join-Path $FromDir "cammut-upstreams.exe") (Join-Path $BinDir "cammut-upstreams.exe") -Force
}

$setupArgs = @("setup", "-mode", $Mode, "-dir", $DataDir, "-bin-dir", $BinDir, "-non-interactive")
if (-not [string]::IsNullOrWhiteSpace($Domain)) {
    $setupArgs += @("-domain", $Domain)
}
if (-not [string]::IsNullOrWhiteSpace($AdminUser)) {
    $setupArgs += @("-admin-user", $AdminUser)
}
if (-not [string]::IsNullOrWhiteSpace($TokenLabel)) {
    $setupArgs += @("-token-label", $TokenLabel)
}

& (Join-Path $BinDir "cammut.exe") @setupArgs
if ($LASTEXITCODE -ne 0) {
    throw "cammut setup exited with code $LASTEXITCODE"
}

Write-Host ""
Write-Host "Installed binaries: $BinDir"
Write-Host "Start Cammut with:  $(Join-Path $DataDir 'start-cammut.cmd')"
