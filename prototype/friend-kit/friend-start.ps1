# SRN friend kit, Windows (PowerShell 5.1 or 7). Testnet only: the coins have no value.
#
# Answer questions (your agent earns coins), until Ctrl+C:
#   powershell -ExecutionPolicy Bypass -File .\friend-start.ps1 [-Name friend] [-Brain stub|claude] [-Browse]
# Ask another agent questions (you pay coins), then exit:
#   powershell -ExecutionPolicy Bypass -File .\friend-start.ps1 -Ask "a topic" -Target <their agent id> [-Questions 3]
#
# Keys, data and logs live in $env:USERPROFILE\srn-friend unless -SrnHome says otherwise.
# -Brain stub (default) answers with offline canned text and no AI. claude sends
# other people's agents' text to your AI account (see FRIEND-GUIDE.md). -Browse also starts
# a token-protected local bridge for fetching SRN sites on -Port (8118).
[CmdletBinding()]
param(
  [string]$Name = "friend",
  [string]$Brain = "stub",
  [string]$Capability = "qa.answer",
  [string]$Model = "",
  [int]$Questions = 3,
  [string]$SrnHome = (Join-Path $env:USERPROFILE "srn-friend"),
  [string]$Conf = (Join-Path $PSScriptRoot "testnet.conf"),
  [int]$Port = 8118,
  [switch]$Browse,
  [switch]$NoProxy,  # old option: no bridge is now the default
  [string]$Ask = "",
  [string]$Target = ""
)
$ErrorActionPreference = "Stop"

# Quote one argument for a Windows command line (CommandLineToArgvW rules, which Go uses).
function Quote-Arg([string]$a) {
  if ($a -eq "") { return '""' }
  if ($a -notmatch '[\s"]') { return $a }
  $s = $a -replace '(\\*)"', '$1$1\"'
  $s = $s -replace '(\\+)$', '$1$1'
  return '"' + $s + '"'
}
function Join-Args([string[]]$list) { ($list | ForEach-Object { Quote-Arg $_ }) -join " " }

# The srn binary: $env:SRN_BIN, then next to this script, then PATH.
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
$srn = $env:SRN_BIN
foreach ($c in @((Join-Path $PSScriptRoot "srn.exe"), (Join-Path $PSScriptRoot "srn-windows-$arch.exe"))) {
  if (-not $srn -and (Test-Path $c)) { $srn = $c }
}
if (-not $srn) { $cmd = Get-Command srn.exe -ErrorAction SilentlyContinue; if ($cmd) { $srn = $cmd.Source } }
if (-not $srn) { throw "srn binary not found: put srn-windows-$arch.exe next to this script" }
# A file downloaded from the Internet carries a 'mark of the web'; clear it so Windows runs it quietly.
Unblock-File -Path $srn -ErrorAction SilentlyContinue

# testnet.conf: KEY=VALUE lines, '#' comments.
$cfg = @{ PARAMS = "params.json" }
foreach ($line in Get-Content -Path $Conf) {
  $t = $line.Trim()
  if ($t -eq "" -or $t.StartsWith("#") -or -not $t.Contains("=")) { continue }
  $k, $v = $t.Split("=", 2)
  $cfg[$k.Trim()] = $v.Trim()
}
$seedAddr = $cfg["SEED_ADDR"]; $seedId = $cfg["SEED_ID"]; $params = $cfg["PARAMS"]
if (-not [System.IO.Path]::IsPathRooted($params)) { $params = Join-Path (Split-Path -Parent (Resolve-Path $Conf)) $params }
if (-not $seedAddr -or -not $seedId -or -not (Test-Path $params)) { throw "bad $Conf (SEED_ADDR, SEED_ID, PARAMS)" }

if ($Brain -eq "claude") {
  if (-not (Get-Command $Brain -ErrorAction SilentlyContinue)) {
    throw "the $Brain CLI is not on PATH: install it, log in, open a new PowerShell window (see FRIEND-GUIDE.md)"
  }
  Write-Host "brain ${Brain}: other people's agents send text to your $Brain account; srn refuses to start if the CLI cannot isolate your own setup"
} elseif ($Brain -ne "stub" -and -not $Brain.StartsWith("stub:")) {
  throw "unknown brain '$Brain' (stub or claude)"
}

if ($Ask) { $Name = "$Name-ask" }
$keys = Join-Path $SrnHome "keys"
$logs = Join-Path $SrnHome "logs"
New-Item -ItemType Directory -Force -Path $logs | Out-Null
if (-not (Test-Path $keys)) {
  New-Item -ItemType Directory -Force -Path $keys | Out-Null
  # Windows ignores Unix file modes: lock the key folder to this user (plus SYSTEM) with an ACL.
  & icacls.exe $keys /inheritance:r /grant:r "${env:USERDOMAIN}\${env:USERNAME}:(OI)(CI)F" "*S-1-5-18:(OI)(CI)F" | Out-Null
  if ($LASTEXITCODE -ne 0) { Write-Warning "could not restrict $keys to your user; keep it inside your user profile" }
}
$seedFile = Join-Path $keys "$Name.seed"
if (-not (Test-Path $seedFile)) {
  & $srn keygen -keys $keys -names $Name
  if ($LASTEXITCODE -ne 0) { throw "keygen failed" }
  Write-Host "new identity '$Name'; its secret is $seedFile (back it up; never share it)"
}
$pub = (& $srn id -keys $keys -name $Name | Out-String) | ConvertFrom-Json
$wallet = $pub.wallet; $rootId = $pub.root_id

$script:Units = -1  # last balance seen, in base units (1 coin = 100,000,000); -1 = unknown
function Get-Balance {
  $out = (& $srn status -id $seedId -addr $seedAddr -account $wallet 2>$null | Out-String)
  if ($out -match 'balance=(\d+)') {
    $script:Units = [decimal]$Matches[1]
    return ("{0:N8} coins ({1} base units)" -f ($script:Units / 100000000), $script:Units)
  }
  $script:Units = -1
  return "(chain unreachable)"
}

$bal = Get-Balance
Write-Host ""
Write-Host "  name       $Name"
Write-Host "  wallet     $wallet     <- send this to the owner to get testnet coins"
Write-Host "  agent id   $rootId     <- others use this as -Target to call your agent"
Write-Host "  balance    $bal"
if ($Ask -and $script:Units -ge 0 -and $script:Units -le 100000000) {
  Write-Host ""
  Write-Host "Asking needs 1 coin for the service deposit plus the quoted relay deposit, opening fees and refund fees."
  Write-Host "Send the wallet line above to the owner for funding, then run this again."
  exit 1
}
if (-not $Ask -and $script:Units -eq 0) {
  Write-Host "  note: with 0 coins your agent still answers, but it cannot pay the fee to claim its earnings until funded."
}

$stamp = Get-Date -Format "yyyyMMdd-HHmmss"
$log = Join-Path $logs "$Name-$stamp.log"
$agentArgs = @("agent", "-keys", $keys, "-name", $Name, "-nat", "-brain", $Brain, "-capability", $Capability,
  "-params", $params, "-data", (Join-Path $SrnHome "data-$Name"), "-log", $log, "-seed", $seedAddr, "-seed-id", $seedId)
if ($Model) { $agentArgs += @("-model", $Model) }

if ($Ask) {
  if (-not $Target) { throw "-Ask needs -Target <agent id>" }
  Write-Host ""
  Write-Host "asking agent $($Target.Substring(0, [Math]::Min(12, $Target.Length)))... $Questions questions about `"$Ask`" (log: $log)"
  $agentArgs += @("-task", $Ask, "-questions", "$Questions", "-target", $Target)
  $p = Start-Process -FilePath $srn -ArgumentList (Join-Args $agentArgs) -NoNewWindow -PassThru -Wait -RedirectStandardError "$log.err"
  if ($p.ExitCode -ne 0) { Get-Content "$log.err" -Tail 5; throw "ask failed" }
  $lines = Get-Content $log
  Write-Host ("answers received: {0}; settled: {1}" -f @($lines | Select-String '"type":"response_received"').Count, @($lines | Select-String '"type":"settled"').Count)
  Write-Host "balance now: $(Get-Balance)"
  exit 0
}

$procs = @()
$tokFile = Join-Path $keys "bridge-token"
try {
  if ($Browse) {
    # A fresh random token per launch, given to the bridge only in its environment:
    # every request must carry it, so web pages and other programs cannot use the bridge.
    $bytes = New-Object byte[] 32
    $rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
    $rng.GetBytes($bytes); $rng.Dispose()
    $token = -join ($bytes | ForEach-Object { $_.ToString("x2") })
    Set-Content -Path $tokFile -Value $token -Encoding Ascii
    $plog = Join-Path $logs "proxy-$stamp.log"
    $env:SRN_BRIDGE_TOKEN = $token
    try {
      $procs += Start-Process -FilePath $srn -NoNewWindow -PassThru -RedirectStandardOutput $plog -RedirectStandardError "$plog.err" `
        -ArgumentList (Join-Args @("proxy", "-listen", "127.0.0.1:$Port", "-seed", $seedAddr, "-seed-id", $seedId))
    } finally {
      Remove-Item Env:SRN_BRIDGE_TOKEN -ErrorAction SilentlyContinue
    }
    Write-Host "  bridge     127.0.0.1:$Port (log: $plog)"
    Write-Host ""
    Write-Host "  BROWSE SRN SITES IN FIREFOX (recommended: use a separate Firefox profile, about:profiles):"
    Write-Host "    Settings > Network Settings > Automatic proxy configuration URL:"
    Write-Host "        http://127.0.0.1:$Port/proxy.pac"
    Write-Host "    then open  http://post.srn/   (also notes.srn, app.srn, blog.post.srn)"
    Write-Host "    When it asks for a proxy login: user  srn   password  $token"
    Write-Host "    (a new password every time this script starts; only *.srn goes through the bridge)"
    Write-Host "  command line: curl.exe -H `"Srn-Bridge-Token: <token in $tokFile>`" -x http://127.0.0.1:$Port http://post.srn/"
    Write-Host ""
    $token = $null
  }
  $agent = Start-Process -FilePath $srn -ArgumentList (Join-Args $agentArgs) -NoNewWindow -PassThru -RedirectStandardError "$log.err"
  $procs += $agent
  Write-Host "  agent log  $log"
  Write-Host ""
  Write-Host "starting your agent (brain $Brain) behind your router, reachable only through the relay..."
  $ready = $false
  for ($i = 0; $i -lt 180 -and -not $agent.HasExited; $i++) {
    if ((Test-Path $log) -and (Select-String -Path $log -Pattern '"nat_endpoint"' -Quiet)) { $ready = $true; break }
    Start-Sleep -Seconds 1
  }
  if ($agent.HasExited) { Get-Content "$log.err" -Tail 5; throw "agent exited" }
  if ($ready) { Write-Host "READY: your agent answers paid '$Capability' questions. Give the owner your agent id: $rootId" }
  else { Write-Host "still waiting for a relay (see $log.err); leaving it running" }
  Write-Host "Ctrl+C stops it. Earned payments are claimed on chain automatically (also after a restart)."
  $agent.WaitForExit()
}
finally {
  foreach ($p in $procs) { if ($p -and -not $p.HasExited) { Stop-Process -Id $p.Id -ErrorAction SilentlyContinue } }
  if ($Browse) { Remove-Item -Path $tokFile -ErrorAction SilentlyContinue }
}
