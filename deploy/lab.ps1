<#
.SYNOPSIS
Runs the local Aegis lab. Everything in it is synthetic and listens on 127.0.0.1 only.

.DESCRIPTION
  up         build and start the lab, then print the addresses
  demo       a denied close, an allowed read, an MCP read and a close that waits for a reviewer
  close      ask for one close and wait for a reviewer: close INC-1044 12
  isolation  show what an agent's network can and cannot reach
  verify     export the evidence and check it offline
  load       measure a steady mix of reads and denials for ten minutes, or: load -Seconds 60
  status     show the services and the last independent verification
  down       stop the lab and keep its data
  reset      stop the lab and delete its data and secrets

Works in Windows PowerShell 5.1 and in PowerShell 7. Needs Docker with Compose.
#>
[CmdletBinding()]
param(
    [Parameter(Position = 0)]
    [ValidateSet('up', 'demo', 'close', 'isolation', 'verify', 'load', 'status', 'down', 'reset')]
    [string]$Command = 'status',
    [Parameter(Position = 1)][ValidatePattern('^INC-[0-9]{1,10}$')][string]$Incident = 'INC-1043',
    [Parameter(Position = 2)][ValidateRange(1, 2147483647)][int]$Version = 3,
    [ValidateRange(1, 86400)][int]$Seconds = 600,
    # Secrets stay outside the checkout.
    [string]$SecretsDir = (Join-Path $HOME '.aegis-lab'),
    # Skips the question before a reset.
    [switch]$Force
)

$ErrorActionPreference = 'Stop'
$onWindows = [Environment]::OSVersion.Platform -eq 'Win32NT'
$compose = @('compose', '--file', (Join-Path $PSScriptRoot 'compose.yaml'), '--file', (Join-Path $PSScriptRoot 'compose.lab.yaml'))
$env:AEGIS_SECRETS_DIR = $SecretsDir

function Invoke-Docker {
    # Docker reports progress on standard error, which is not a failure.
    $ErrorActionPreference = 'Continue'
    & docker @args
    if ($LASTEXITCODE -ne 0) { throw "docker $($args[0]) failed with exit code $LASTEXITCODE" }
}

function Invoke-Compose { Invoke-Docker @compose @args }

function Invoke-Agent([string]$Name) { Invoke-Compose run --rm --no-deps $Name @args }

# Runs one short container that may write to a folder of the lab.
function Invoke-Tool([string]$Image, [string]$Folder) {
    $user = @()
    if (-not $onWindows) { $user = @('--user', "$(& id -u):$(& id -g)") }
    Invoke-Docker run --rm --network none --read-only --cap-drop ALL --security-opt no-new-privileges:true @user `
        --volume "${Folder}:/out" $Image @args
}

function Assert-Running {
    if (-not (Invoke-Compose ps --status running --quiet aegis)) { throw 'The lab is not running. Start it with: deploy/lab.ps1 up' }
}

function Start-Lab {
    if (-not (Test-Path -LiteralPath $SecretsDir)) {
        New-Item -ItemType Directory -Path $SecretsDir | Out-Null
        if (-not $onWindows) { & chmod 700 $SecretsDir }
    }
    foreach ($name in 'agents', 'evidence') {
        $folder = Join-Path $SecretsDir $name
        if (-not (Test-Path -LiteralPath $folder)) { New-Item -ItemType Directory -Path $folder | Out-Null }
    }
    Invoke-Compose build aegis tickets
    Invoke-Tool aegis:local $SecretsDir init --out /out
    Invoke-Tool aegis-lab:local $SecretsDir certs --dir /out --evidence-host aegis-evidence
    if (-not $onWindows) {
        # The containers run as another user. Only the owner can enter the
        # folder itself, so no other account on this machine can read them.
        & chmod 0777 (Join-Path $SecretsDir 'agents')
        & sh -c 'chmod a+r "$1"/*.*  "$1"/*_password' lab $SecretsDir
    }
    Invoke-Compose up --detach --wait --wait-timeout 180
    Invoke-Compose run --rm --no-deps provision
    if (-not $onWindows) { & chmod a+r (Join-Path $SecretsDir 'agents/resolver.token') }
    Write-Host ''
    Write-Host 'Aegis          http://127.0.0.1:8081   choose "Lab Operator" or another account at the sign-in'
    Write-Host 'Ticket service http://127.0.0.1:8090   what really happened at the target'
    Write-Host 'Next           deploy/lab.ps1 demo'
}

function Show-Demo {
    Assert-Running
    Write-Host "`n1. triage-bot tries to close an incident. The policy denies it."
    Invoke-Agent triage --tool incident.close --incident INC-1042 --version 7
    Write-Host "`n2. triage-bot reads the incident. The policy allows it."
    Invoke-Agent triage --tool incident.get --incident INC-1042
    Write-Host "`n3. The official MCP client reads it through /mcp with its own access token."
    Invoke-Agent reader --incident INC-1042
    Write-Host "`n4. resolver-bot asks to close $Incident. A person decides."
    Request-Close
}

function Request-Close {
    Write-Host '   Open http://127.0.0.1:8081/approvals as "Lab Reviewer" within five minutes.'
    Invoke-Agent resolver --tool incident.close --incident $Incident --version $Version
}

function Test-Isolation {
    Assert-Running
    $id = Invoke-Compose ps --quiet tickets
    $address = Invoke-Docker inspect --format '{{(index .NetworkSettings.Networks \"aegis-lab_targets\").IPAddress}}' $id
    if ($PSVersionTable.PSVersion.Major -ge 7) {
        $address = Invoke-Docker inspect --format '{{(index .NetworkSettings.Networks "aegis-lab_targets").IPAddress}}' $id
    }
    Write-Host "From an agent's network:"
    Invoke-Agent probe --expect connected --url http://aegis:8080
    # Aegis is there, but these listeners are not bound to this network.
    Invoke-Agent probe --expect refused --url http://aegis:8081 --url https://aegis:8443
    Invoke-Agent probe --expect unresolved --url https://tickets:8443 --url http://db:5432
    Invoke-Agent probe --expect 'timeout,unreachable' --url "https://${address}:8443"
}

function Test-Evidence {
    Assert-Running
    $folder = Join-Path $SecretsDir 'evidence'
    $name = 'ledger-' + [DateTime]::UtcNow.ToString('yyyyMMddTHHmmssZ') + '.jsonl'
    Copy-Item -LiteralPath (Join-Path $SecretsDir 'audit_verify.pub') -Destination $folder -Force
    $lines = Invoke-Compose run --rm --no-deps --no-TTY export
    [IO.File]::WriteAllText((Join-Path $folder $name), (($lines -join "`n") + "`n"))
    $arguments = @('verify', '--in', "/out/$name", '--key', '/out/audit_verify.pub', '--save-head', '/out/head.json')
    if (Test-Path -LiteralPath (Join-Path $folder 'head.json')) {
        Invoke-Tool aegis:local $folder @arguments --head /out/head.json
    }
    else {
        # Nothing is saved yet, so the first result cannot be better than
        # incomplete. The second run compares with the saved position.
        try { Invoke-Tool aegis:local $folder @arguments } catch { Write-Host 'Saved the first position. Checking against it:' }
        Invoke-Tool aegis:local $folder @arguments --head /out/head.json
    }
    Write-Host "Export: $(Join-Path $folder $name)"
}

function Remove-Lab {
    if (-not $Force) {
        $answer = Read-Host "Delete the lab's database, evidence and secrets in $SecretsDir? Type yes"
        if ($answer -ne 'yes') { Write-Host 'Nothing was deleted.'; return }
    }
    Invoke-Compose --profile tools down --volumes --remove-orphans
    # Delete only a folder that this script filled.
    if (Test-Path -LiteralPath (Join-Path $SecretsDir 'audit_signing.key')) {
        Remove-Item -LiteralPath $SecretsDir -Recurse -Force
    }
}

switch ($Command) {
    'up' { Start-Lab }
    'demo' { Show-Demo }
    'close' { Assert-Running; Request-Close }
    'isolation' { Test-Isolation }
    'verify' { Test-Evidence }
    'load' { Assert-Running; Invoke-Agent load --for "${Seconds}s" }
    'status' {
        Invoke-Compose ps --all
        Invoke-Compose logs --no-log-prefix --tail 1 verifier
    }
    'down' { Invoke-Compose --profile tools down --remove-orphans }
    'reset' { Remove-Lab }
}
