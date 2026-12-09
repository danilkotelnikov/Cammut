# Cammut 1.0.0 User-Friendly Windows Installer (Localhost or Custom Domain VM).
# Installs the exact same generalized, obfuscated cammut.exe and cammut-upstreams.exe binaries.
#
# Interactive usage:
#   powershell -ExecutionPolicy Bypass -File .\install.ps1
#
# Non-interactive usage:
#   powershell -ExecutionPolicy Bypass -File .\install.ps1 -Mode localhost -AdminUser operator -NonInteractive
#   powershell -ExecutionPolicy Bypass -File .\install.ps1 -Mode domain -Domain cammut.example.org -TlsEmail ops@example.org -AdminUser operator -NonInteractive
param(
    [ValidateSet("", "localhost", "domain")][string]$Mode = "",
    [string]$Domain = "",
    [string]$TlsEmail = "",
    [string]$DataDir = (Join-Path $env:LOCALAPPDATA "Cammut"),
    [string]$BinDir = (Join-Path $env:LOCALAPPDATA "Programs\Cammut"),
    [string]$FromDir = "",
    [string]$Repo = "",
    [string]$Version = "1.0.0",
    [string]$AdminUser = "",
    [string]$TokenLabel = "default-agent",
    [switch]$NonInteractive
)
$ErrorActionPreference = "Stop"

$DefaultRepo = "danilkotelnikov/Cammut" # privacy-scan: allow
if ([string]::IsNullOrWhiteSpace($Repo)) {
    $Repo = if (-not [string]::IsNullOrWhiteSpace($env:CAMMUT_RELEASE_REPO)) { $env:CAMMUT_RELEASE_REPO } else { $DefaultRepo }
}
if (-not [string]::IsNullOrWhiteSpace($env:CAMMUT_VERSION) -and $Version -eq "1.0.0") {
    $Version = $env:CAMMUT_VERSION
}

$tmpWork = ""
try {
    if (-not $FromDir) {
        if ($PSScriptRoot -and (Test-Path (Join-Path $PSScriptRoot "cammut.exe"))) {
            $FromDir = $PSScriptRoot
        } elseif ($PSScriptRoot -and (Test-Path (Join-Path $PSScriptRoot "bin\cammut.exe"))) {
            $FromDir = (Join-Path $PSScriptRoot "bin")
        } elseif (-not [string]::IsNullOrWhiteSpace($Repo)) {
            $tmpWork = Join-Path ([System.IO.Path]::GetTempPath()) ("cammut-install-" + [Guid]::NewGuid().ToString("N"))
            New-Item -ItemType Directory -Force -Path $tmpWork | Out-Null
            $archive = "cammut-$Version-windows-amd64.zip"
            $zipPath = Join-Path $tmpWork $archive
            $sumsPath = Join-Path $tmpWork "SHA256SUMS.txt"
            Write-Host "[1/3] Downloading $archive and SHA256SUMS.txt from $Repo ..."
            Invoke-WebRequest -UseBasicParsing -Uri "https://github.com/$Repo/releases/download/v$Version/$archive" -OutFile $zipPath
            Invoke-WebRequest -UseBasicParsing -Uri "https://github.com/$Repo/releases/download/v$Version/SHA256SUMS.txt" -OutFile $sumsPath
            $expectedLine = Get-Content $sumsPath | Where-Object { $_ -match "^([0-9a-fA-F]{64})\s+$([Regex]::Escape($archive))$" } | Select-Object -First 1
            if (-not $expectedLine) {
                throw "Checksum entry for $archive not found in SHA256SUMS.txt"
            }
            $expectedSha = ($expectedLine -split '\s+')[0].ToLowerInvariant()
            $actualSha = (Get-FileHash -Algorithm SHA256 -LiteralPath $zipPath).Hash.ToLowerInvariant()
            if ($actualSha -ne $expectedSha) {
                throw "SHA-256 mismatch for $archive (expected $expectedSha, got $actualSha)"
            }
            Expand-Archive -LiteralPath $zipPath -DestinationPath $tmpWork -Force
            $foundExe = Get-ChildItem -Path $tmpWork -Recurse -Filter "cammut.exe" | Select-Object -First 1
            if (-not $foundExe) {
                throw "cammut.exe not found in downloaded archive $archive"
            }
            $FromDir = $foundExe.DirectoryName
        } else {
            throw "cammut.exe not found next to install.ps1; pass -FromDir <folder>."
        }
    }

    if (-not $NonInteractive -and [string]::IsNullOrWhiteSpace($Mode)) {
        Write-Host "=== Cammut $Version Installer ==="
        $choice = Read-Host "Select hosting mode -- [1] Localhost (http://127.0.0.1:7421) or [2] Custom Domain VM (HTTPS) [1]"
        if ($choice -eq "2" -or $choice -match "^(domain|vm)$") {
            $Mode = "domain"
            if ([string]::IsNullOrWhiteSpace($Domain)) {
                $Domain = Read-Host "Enter your custom domain (for example cammut.example.org)"
            }
            if ([string]::IsNullOrWhiteSpace($TlsEmail)) {
                $TlsEmail = Read-Host "Optional ACME TLS notification email for Caddy (leave blank for default)"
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
    if (-not [string]::IsNullOrWhiteSpace($TlsEmail)) {
        $setupArgs += @("-tls-email", $TlsEmail)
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
    if (Test-Path (Join-Path $DataDir "initial-credentials.txt")) {
        Write-Host "Initial credentials: $(Join-Path $DataDir 'initial-credentials.txt')"
    }
    Write-Host "Start Cammut with:  $(Join-Path $DataDir 'start-cammut.cmd')"
} finally {
    if ($tmpWork -and (Test-Path $tmpWork)) {
        Remove-Item -LiteralPath $tmpWork -Recurse -Force -ErrorAction SilentlyContinue
    }
}
