# Step 5: start the local Antigravity (`agy`) OpenAI-compatible bridge on this PC and forward it to the memory VDS.
# Run in a dedicated PowerShell window while Hindsight uses `-Provider agy`:
#   powershell -ExecutionPolicy Bypass -File ".\deploy\user-steps\05-agy-bridge.ps1"
# Options:
#   -Model gemini-3.8-flash-medium   (default; any model listed by `agy.exe models`)
#   -Port 18889                      (loopback port on this PC and Docker-bridge port on the VDS)
#   -NoTunnel                        (start only the local bridge on 127.0.0.1:<Port> without SSH reverse tunnel)
param(
    [string]$Model = 'gemini-4-hydrogen-medium',
    [int]$Port = 18889,
    [int]$MaxConcurrent = 2,
    [string]$VdsHost = $env:CAMMUT_DEV_HOST,
    [string]$SshKey = $env:CAMMUT_DEV_KEY,
    [switch]$NoTunnel
)
$ErrorActionPreference = 'Stop'

$deploy = Join-Path $PSScriptRoot '..'
$bridgePy = Join-Path $deploy 'agy-llm-bridge.py'
$tokenDir = Join-Path $env:USERPROFILE '.cammut'
$tokenFile = Join-Path $tokenDir 'agy-bridge.token'

if (-not (Test-Path $tokenDir)) { New-Item -ItemType Directory -Path $tokenDir -Force | Out-Null }
if (-not (Test-Path $tokenFile)) {
    $bytes = New-Object byte[] 24
    [System.Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($bytes)
    $tok = 'agy-' + ([BitConverter]::ToString($bytes).Replace('-', '').ToLowerInvariant())
    [System.IO.File]::WriteAllText($tokenFile, $tok, [System.Text.UTF8Encoding]::new($false))
    Write-Host "Created bridge token file: $tokenFile (keep it private)"
}

$sshProc = $null
if (-not $NoTunnel) {
    $ssh = Join-Path $env:SystemRoot 'System32\OpenSSH\ssh.exe'
    $proxyCmd = $null
    $hostKeyAlias = $null
    $tun = Get-CimInstance Win32_Process -Filter "Name='ssh.exe'" | Where-Object { $_.CommandLine -match ':8888:' } | Select-Object -First 1
    if ($tun) {
        $cl = $tun.CommandLine
        if (-not $VdsHost -and $cl -match '(root@[\w.-]+)') { $VdsHost = $Matches[1] }
        if (-not $SshKey -and $cl -match '-i\s+"?([^"\s]+)"?') { $SshKey = $Matches[1] }
        if ($cl -match '-o\s+HostKeyAlias=([^\s]+)') { $hostKeyAlias = $Matches[1] }
        if ($cl -match '-o\s+"(ProxyCommand=(?:\\"|[^"])+)"') { $proxyCmd = $Matches[1] -replace '\\"', '"' }
        elseif ($cl -match '-o\s+(ProxyCommand=\S+)') { $proxyCmd = $Matches[1] }
    }
    if (-not $VdsHost) { throw 'No memory tunnel running: start it, or pass -VdsHost user@host' }
    if (-not $SshKey) { $SshKey = Join-Path $env:USERPROFILE '.ssh\id_ed25519' }
    if (-not (Test-Path $SshKey)) { throw "SSH key not found: $SshKey" }

    # Reverse-forward loopback :Port and expose ONLY on memory-hindsight-1's private Docker bridge gateway (never 0.0.0.0)
    $relay = @'
import socket, subprocess, sys, threading
port = int(sys.argv[1])
gw = subprocess.check_output(['docker', 'inspect', '-f', '{{range .NetworkSettings.Networks}}{{.Gateway}} {{end}}', 'memory-hindsight-1'], text=True).strip().split()[0]
s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind((gw, port))
s.listen(32)
print(f'VDS Docker-bridge relay listening on {gw}:{port} -> 127.0.0.1:{port}', flush=True)
def pipe(a, b):
    try:
        while True:
            d = a.recv(65536)
            if not d: break
            b.sendall(d)
    except OSError:
        pass
    finally:
        for x in (a, b):
            try: x.close()
            except OSError: pass
while True:
    c, _ = s.accept()
    try:
        u = socket.create_connection(('127.0.0.1', port), timeout=10)
    except OSError:
        c.close(); continue
    threading.Thread(target=pipe, args=(c, u), daemon=True).start()
    threading.Thread(target=pipe, args=(u, c), daemon=True).start()
'@
    $relayB64 = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($relay.Replace("`r", '')))
    $remoteCmd = "python3 -c `"import base64,sys;exec(base64.b64decode('$relayB64'))`" $Port"

    $sshArgs = @('-i', $SshKey, '-o', 'IdentitiesOnly=yes', '-o', 'BatchMode=yes', '-o', 'ExitOnForwardFailure=yes',
                 '-o', 'ServerAliveInterval=15', '-o', 'ServerAliveCountMax=3', '-o', 'ConnectTimeout=15',
                 '-R', "127.0.0.1:${Port}:127.0.0.1:${Port}")
    if ($hostKeyAlias) { $sshArgs += @('-o', "HostKeyAlias=$hostKeyAlias") }
    if ($proxyCmd) { $sshArgs += @('-o', $proxyCmd) }
    $sshArgs += @($VdsHost, $remoteCmd)
    Write-Host "Starting SSH reverse tunnel + VDS Docker-bridge relay (port $Port)..."
    $sshProc = Start-Process -FilePath $ssh -ArgumentList $sshArgs -NoNewWindow -PassThru
}

try {
    Write-Host "Starting agy-llm-bridge on http://127.0.0.1:$Port/v1 (default model: $Model)..."
    python -X utf8 -B $bridgePy --host 127.0.0.1 --port $Port --default-model $Model --max-concurrent $MaxConcurrent --token-file $tokenFile
} finally {
    if ($sshProc -and -not $sshProc.HasExited) {
        Stop-Process -Id $sshProc.Id -Force -ErrorAction SilentlyContinue
    }
}
