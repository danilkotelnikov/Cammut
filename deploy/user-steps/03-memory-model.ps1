# Step 3: switch the model, provider, and auth method that reads new notes for Hindsight, then re-queue failed notes.
# Run in PowerShell (interactive menu if -Provider is omitted):
#   powershell -ExecutionPolicy Bypass -File ".\deploy\user-steps\03-memory-model.ps1"
# Examples:
#   ... -Provider agy -Model gemini-3.8-flash-medium          (uses your Antigravity subscription quota via 05-agy-bridge.ps1)
#   ... -Provider vertex -Model gemini-3.5-flash-lite         (Google Cloud OAuth via gcloud + Vertex AI service account)
#   ... -Provider gemini -Model gemini-3.5-flash-lite         (Google AI Studio API key, hidden prompt)
#   ... -Provider anthropic -Model claude-haiku-5-5           (Anthropic API key, hidden prompt)
#   ... -Provider openrouter -Model openai/gpt-4o-mini        (OpenRouter API key, hidden prompt)
#   ... -ListModels                                           (list live models available under your agy subscription)
param(
    [ValidateSet('', 'agy', 'vertex', 'gemini', 'anthropic', 'openai', 'openrouter', 'deepseek', 'groq', 'custom')][string]$Provider = '',
    [string]$Model = '',
    [string]$BaseUrl = '',
    [int]$BridgePort = 18889,
    [string]$GcpProject = 'antigravity-workspace-510304',
    [string]$GcpRegion = 'global',
    [string]$VdsHost = $env:CAMMUT_DEV_HOST,
    [string]$SshKey = $env:CAMMUT_DEV_KEY,
    [switch]$DryRun,
    [switch]$CheckKey,
    [switch]$ListModels
)
$ErrorActionPreference = 'Stop'

if ($ListModels) {
    agy.exe models
    return
}

$defaults = @{
    agy        = 'gemini-3.8-flash-medium'
    vertex     = 'gemini-3.5-flash-lite'
    gemini     = 'gemini-3.5-flash-lite'
    anthropic  = 'claude-haiku-5-5'
    openai     = 'gpt-4o-mini'
    openrouter = 'openai/gpt-4o-mini'
    deepseek   = 'deepseek-chat'
    groq       = 'openai/gpt-oss-20b'
    custom     = ''
}

if (-not $Provider) {
    Write-Host ''
    Write-Host 'Choose Hindsight LLM provider and auth method:'
    Write-Host '  [1] agy         - Antigravity subscription quota (default: gemini-3.8-flash-medium, zero GCP/API billing)'
    Write-Host '  [2] vertex      - Google Cloud Vertex AI via Google OAuth (gcloud auth login + service account)'
    Write-Host '  [3] gemini      - Google AI Studio API key (default: gemini-3.5-flash-lite)'
    Write-Host '  [4] anthropic   - Anthropic API key (default: claude-haiku-5-5)'
    Write-Host '  [5] openai      - OpenAI API key (default: gpt-4o-mini)'
    Write-Host '  [6] openrouter  - OpenRouter API key (default: openai/gpt-4o-mini)'
    Write-Host '  [7] deepseek    - DeepSeek API key (default: deepseek-chat)'
    Write-Host '  [8] groq        - Groq API key (default: openai/gpt-oss-20b)'
    Write-Host '  [9] custom      - Any OpenAI-compatible base URL, model, and API key'
    $pick = Read-Host 'Enter 1-9 [1]'
    if (-not $pick) { $pick = '1' }
    $map = @{ '1'='agy'; '2'='vertex'; '3'='gemini'; '4'='anthropic'; '5'='openai'; '6'='openrouter'; '7'='deepseek'; '8'='groq'; '9'='custom' }
    if (-not $map.ContainsKey($pick)) { throw "Unknown selection: $pick" }
    $Provider = $map[$pick]
    if (-not $Model) {
        $def = $defaults[$Provider]
        $m = Read-Host "Model ID [$def]"
        $Model = if ($m) { $m } else { $def }
    }
    if ($Provider -eq 'custom' -and -not $BaseUrl) {
        $BaseUrl = Read-Host 'Base URL (https://.../v1)'
    }
}

if (-not $Model) { $Model = $defaults[$Provider] }
if (-not $Model) { throw 'Specify -Model <model-id>' }
if ($CheckKey -and $Provider -in @('vertex', 'agy')) { throw '-CheckKey is for external API keys; for agy/vertex the switch canary itself verifies and rolls back' }

$deploy = Join-Path $PSScriptRoot '..'
$ssh = Join-Path $env:SystemRoot 'System32\OpenSSH\ssh.exe'
$scp = Join-Path $env:SystemRoot 'System32\OpenSSH\scp.exe'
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
if (-not $SshKey) {
    foreach ($cand in @('.ssh\arcrouter', '.ssh\id_ed25519_vds')) {
        $p = Join-Path $env:USERPROFILE $cand
        if (Test-Path $p) { $SshKey = $p; break }
    }
}
if (-not $SshKey -or -not (Test-Path $SshKey)) { throw "SSH key not found: $SshKey" }
$opt = @('-i', $SshKey, '-o', 'IdentitiesOnly=yes', '-o', 'BatchMode=yes', '-o', 'ConnectTimeout=15')
if ($hostKeyAlias) { $opt += @('-o', "HostKeyAlias=$hostKeyAlias") }
if ($proxyCmd) { $opt += @('-o', $proxyCmd) }

if ($CheckKey) {
    $sec = Read-Host -AsSecureString "Paste the $Provider API key (hidden), then Enter"
    $plain = [Net.NetworkCredential]::new('', $sec).Password
    if ($Provider -eq 'gemini') {
        $url = "https://generativelanguage.googleapis.com/v1beta/models/${Model}:generateContent"
        $hdr = 'x-goog-api-key'
        $body = '{"contents":[{"parts":[{"text":"Reply with the word ok."}]}]}'
    } else {
        $url = 'https://api.anthropic.com/v1/messages'
        $hdr = 'x-api-key'
        $body = '{"model":"' + $Model + '","max_tokens":8,"messages":[{"role":"user","content":"Reply with the word ok."}]}'
    }
    $remote = @'
read -r K; K=$(printf %s "$K" | tr -d "[:cntrl:]")
printf 'header = "HDR: %s"\n' "$K" | curl -sS -K - -o /tmp/keycheck.json -w 'HTTP %{http_code}\n' -H 'content-type: application/json' -H 'anthropic-version: 2023-06-01' -d 'BODY' 'URL'
python3 -c "import json;d=json.load(open('/tmp/keycheck.json'));e=d.get('error') or {};print('error:', e.get('status') or e.get('type'), '-', str(e.get('message',''))[:300]) if e else print('ok: the provider answered')"
rm -f /tmp/keycheck.json
'@
    $remote = $remote.Replace('HDR', $hdr).Replace('BODY', $body).Replace('URL', $url).Replace("`r", '')
    $b64 = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($remote))
    $remote = "echo $b64 | base64 -d > /tmp/keycheck.sh && bash /tmp/keycheck.sh; rm -f /tmp/keycheck.sh"
    $plain | & $ssh @opt $VdsHost $remote
    $plain = $null; $sec.Dispose()
    return
}

Write-Host '1/3 Installing the switch tool on the VDS...'
& $scp @opt (Join-Path $deploy 'hindsight-llm') "${VdsHost}:/tmp/hindsight-llm"
if ($LASTEXITCODE) { throw 'copy to the VDS failed' }
$wrap = @'
install -m 0755 /tmp/hindsight-llm /usr/local/lib/hindsight-llm.py && rm /tmp/hindsight-llm
cat > /usr/local/bin/hindsight-llm <<'W'
#!/bin/sh
export HLLM_COMPOSE_DIR=/opt/memory HLLM_COMPOSE_FILES=compose.yaml HLLM_SHARED_ENV=/root/private/memory.env
export HLLM_BEARER_VAR=HINDSIGHT_API_TENANT_API_KEY HLLM_PROJECT=memory HLLM_CONTAINER=memory-hindsight-1
exec python3 /usr/local/lib/hindsight-llm.py "$@"
W
chmod 0755 /usr/local/bin/hindsight-llm && hindsight-llm show
'@
$b64 = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($wrap.Replace("`r", '')))
& $ssh @opt $VdsHost "echo $b64 | base64 -d | bash"
if ($LASTEXITCODE) { throw 'install on the VDS failed' }

$yes = if ($DryRun) { '' } else { ' --yes' }

if ($Provider -eq 'agy') {
    $tokenFile = Join-Path $env:USERPROFILE '.cammut\agy-bridge.token'
    if (-not (Test-Path $tokenFile)) {
        throw "Bridge token file not found ($tokenFile). First start deploy\user-steps\05-agy-bridge.ps1 in another PowerShell window."
    }
    try {
        $null = Invoke-RestMethod -Uri "http://127.0.0.1:${BridgePort}/healthz" -TimeoutSec 3
    } catch {
        throw "Local agy-llm-bridge is not reachable on http://127.0.0.1:${BridgePort}/healthz. Start deploy\user-steps\05-agy-bridge.ps1 first."
    }
    $tok = (Get-Content -Raw -Path $tokenFile).Trim()
    if ($BaseUrl) {
        $url = $BaseUrl
    } else {
        $gw = (& $ssh @opt $VdsHost "docker inspect -f '{{range .NetworkSettings.Networks}}{{.Gateway}} {{end}}' memory-hindsight-1" 2>$null).Trim().Split()[0]
        if (-not $gw) { $gw = 'host.docker.internal' }
        $url = "http://${gw}:${BridgePort}/v1"
    }
    Write-Host "2/3 Switching Hindsight to Antigravity CLI bridge ($Model via $url)..."
    $tok | & $ssh @opt $VdsHost "hindsight-llm set --preset agy --model $Model --base-url $url --allow-insecure-url --timeout 180 --key-stdin$yes"
    $rc = $LASTEXITCODE
    $tok = $null
    if ($rc) { throw "switch failed (exit $rc); hindsight-llm rolled back to the previous model" }
    if ($DryRun) { Write-Host 'Dry run done: nothing was changed.'; return }
    Write-Host '3/3 Re-queueing the notes that failed on the empty credit...'
    & $ssh @opt $VdsHost 'hindsight-llm resume --yes'
    return
}

if ($Provider -eq 'vertex') {
    $ErrorActionPreference = 'Continue'
    $gcloud = Join-Path $env:LOCALAPPDATA 'Google\Cloud SDK\google-cloud-sdk\bin\gcloud.cmd'
    if (-not (Test-Path $gcloud)) { $gcloud = 'gcloud' }
    $sa = "cammut-hindsight@$GcpProject.iam.gserviceaccount.com"
    Write-Host "2/3 Google Cloud OAuth/Vertex AI: enabling Vertex AI and service account in $GcpProject..."
    & $gcloud services enable aiplatform.googleapis.com --project $GcpProject
    if ($LASTEXITCODE) { throw 'could not enable Vertex AI (sign in first with: gcloud auth login)' }
    & $gcloud iam service-accounts describe $sa --project $GcpProject *> $null
    if ($LASTEXITCODE) {
        & $gcloud iam service-accounts create cammut-hindsight --display-name 'Cammut memory (Hindsight)' --project $GcpProject
        if ($LASTEXITCODE) { throw 'could not create the service account' }
    }
    & $gcloud projects add-iam-policy-binding $GcpProject --member "serviceAccount:$sa" --role roles/aiplatform.user --condition None --quiet *> $null
    if ($LASTEXITCODE) { throw 'could not grant the Vertex AI User role' }
    $tmp = Join-Path $env:TEMP ("vsa-" + [guid]::NewGuid().ToString('N') + '.json')
    try {
        & $gcloud iam service-accounts keys create $tmp --iam-account $sa --project $GcpProject
        if ($LASTEXITCODE) { throw 'could not create the key' }
        & $scp @opt $tmp "${VdsHost}:/root/private/vertex-sa.json"
        if ($LASTEXITCODE) { throw 'copy of the service-account file to the VDS failed' }
    } finally {
        Remove-Item -Force -ErrorAction SilentlyContinue $tmp
    }
    & $ssh @opt $VdsHost 'chmod 600 /root/private/vertex-sa.json'
    Write-Host "   Switching to Vertex AI ($Model, region $GcpRegion)."
    & $ssh @opt $VdsHost "hindsight-llm set --preset vertexai --model $Model --vertex-project $GcpProject --vertex-region $GcpRegion --vertex-sa-file /root/private/vertex-sa.json$yes"
    if ($LASTEXITCODE) { throw "switch failed (exit $LASTEXITCODE); hindsight-llm rolled back to the previous model" }
    if ($DryRun) { Write-Host 'Dry run done: the Google Cloud parts are made, the memory model is unchanged.'; return }
    Write-Host '3/3 Re-queueing the notes that failed on the empty credit...'
    & $ssh @opt $VdsHost 'hindsight-llm resume --yes'
    return
}

Write-Host "2/3 Switching to $Provider ($Model)."
$sec = Read-Host -AsSecureString "Paste the $Provider API key (hidden), then Enter"
$plain = [Net.NetworkCredential]::new('', $sec).Password
if ($plain.Length -lt 8) { throw 'The key looks empty; nothing was changed' }
$extra = if ($Provider -eq 'custom') { "--provider openai --base-url $BaseUrl" } else { "--preset $Provider" }
$plain | & $ssh @opt $VdsHost "hindsight-llm set $extra --model $Model --key-stdin$yes"
$rc = $LASTEXITCODE
$plain = $null; $sec.Dispose()
if ($rc) { throw "switch failed (exit $rc); hindsight-llm rolled back to the previous model" }
if ($DryRun) { Write-Host 'Dry run done: nothing was changed.'; return }

Write-Host '3/3 Re-queueing the notes that failed on the empty credit...'
& $ssh @opt $VdsHost 'hindsight-llm resume --yes'
Write-Host 'Done. Run this a few minutes later to catch stragglers:'
Write-Host '  ssh to the VDS, then: hindsight-llm resume --yes'
