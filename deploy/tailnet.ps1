# Runs the SFU so a phone on mobile data can reach it through Tailscale.
# Usage (PowerShell as Administrator, first time only, to add firewall rules):
#   .\deploy\tailnet.ps1 -Secret "<your own made-up secret, 16+ chars>"
param(
  [string]$Secret = $env:SFU_ROOM_SECRET,
  [string]$Room = "demo",
  [string]$User = "phone",
  [string[]]$CallUsers = @("dhruva", "friend"),
  [switch]$DryRun
)
$ErrorActionPreference = "Stop"
if (-not $Secret -or $Secret.Length -lt 16 -or $Secret -match '[<>]') {
  throw "Pass -Secret with a secret you make up yourself: 16+ characters, no angle brackets."
}
$ts = (Get-Command tailscale -ErrorAction SilentlyContinue).Source
if (-not $ts) { $ts = "C:\Program Files\Tailscale\tailscale.exe" }
if (-not (Test-Path $ts)) { throw "Tailscale is not installed. Install it from https://tailscale.com/download and sign in first." }
$ip = (& $ts ip -4 2>$null | Select-Object -First 1)
if (-not $ip) { throw "Tailscale has no IPv4 address: open the Tailscale tray icon and sign in." }

$root = Split-Path $PSScriptRoot -Parent
Push-Location $root
try { go build -o bin\sfu.exe ./cmd/sfu; go build -o bin\roomtoken.exe ./cmd/roomtoken } finally { Pop-Location }

$env:SFU_ROOM_SECRET = $Secret
$pub = (& "$root\bin\roomtoken.exe" -role pub -room $Room -user $User -ttl 24h).Trim()
$sub = (& "$root\bin\roomtoken.exe" -role sub -room $Room -ttl 24h).Trim()
$calls = [ordered]@{}
foreach ($u in $CallUsers) { $calls[$u] = (& "$root\bin\roomtoken.exe" -role call -room $Room -user $u -ttl 24h).Trim() }

Write-Host ""
Write-Host "PC Tailscale address : $ip"
Write-Host "Phone app, server    : http://${ip}:8090"
Write-Host "Phone app, room/user : $Room / $User"
Write-Host "Phone app, token     : $pub"
Write-Host ""
Write-Host "Call tab: server http://${ip}:8090 , room $Room . Type the name EXACTLY as shown (lowercase) with its token:"
foreach ($u in $calls.Keys) { Write-Host "  name $u  token $($calls[$u])" }
Write-Host ""
Write-Host "Watch on the PC     : http://127.0.0.1:8090/simulcast-grid.html?room=$Room&token=$sub"
Write-Host "(tokens last 24 hours and are credentials: do not paste them anywhere public)"
Write-Host ""
if ($DryRun) { Write-Host "dry run: nothing opened, server not started"; return }

$rules = @(
  @{ Name = "webrtc-lab sfu tailscale TCP 8090"; Proto = "TCP"; Port = 8090 },
  @{ Name = "webrtc-lab sfu tailscale UDP 50000-50100"; Proto = "UDP"; Port = "50000-50100" }
)
foreach ($r in $rules) {
  netsh advfirewall firewall show rule name="$($r.Name)" | Out-Null
  if ($LASTEXITCODE -ne 0) {
    try {
      New-NetFirewallRule -DisplayName $r.Name -Direction Inbound -Action Allow -Protocol $r.Proto `
        -LocalPort $r.Port -RemoteAddress "100.64.0.0/10" -Profile Any -ErrorAction Stop | Out-Null
      Write-Host "firewall: allowed $($r.Proto) $($r.Port) from Tailscale addresses only"
    } catch { throw "Cannot add the firewall rule: run this PowerShell window as Administrator once." }
  }
}
$busy = Get-NetTCPConnection -LocalPort 8090 -State Listen -ErrorAction SilentlyContinue
if ($busy) { throw "Port 8090 is already in use by process id $($busy[0].OwningProcess) (an older SFU window?). Stop it first: Stop-Process -Id $($busy[0].OwningProcess)" }
& "$root\bin\sfu.exe" -addr 0.0.0.0:8090 -udp-port 50000 -viewer-udp-ports 50001-50100
