# Runs the call server (accounts, calls and media) so two phones can reach it through Tailscale.
# Start the database first (db\up.ps1). The first time, use PowerShell as Administrator: it adds
# firewall rules that admit Tailscale addresses only.
param([switch]$DryRun)
$ErrorActionPreference = "Stop"

$ts = (Get-Command tailscale -ErrorAction SilentlyContinue).Source
if (-not $ts) { $ts = "C:\Program Files\Tailscale\tailscale.exe" }
if (-not (Test-Path $ts)) { throw "Tailscale is not installed. Install it from https://tailscale.com/download and sign in first." }
$ip = (& $ts ip -4 2>$null | Select-Object -First 1)
if (-not $ip) { throw "Tailscale has no IPv4 address: open the Tailscale tray icon and sign in." }

$root = Split-Path $PSScriptRoot -Parent
Set-Location $root
go build -o bin\api.exe ./cmd/api
if ($LASTEXITCODE -ne 0) { throw "go build failed" }

Write-Host ""
Write-Host "Call server for phones: http://${ip}:8099"
Write-Host ""
if ($DryRun) { Write-Host "dry run: nothing opened, server not started"; return }

$rules = @(
  @{ Name = "call-app api tailscale TCP 8099"; Proto = "TCP"; Port = 8099 },
  @{ Name = "call-app media tailscale UDP 50000-50100"; Proto = "UDP"; Port = "50000-50100" }
)
foreach ($r in $rules) {
  # netsh, because Get-NetFirewallRule is denied without Administrator and would make the rule look missing.
  netsh advfirewall firewall show rule name="$($r.Name)" | Out-Null
  if ($LASTEXITCODE -ne 0) {
    try {
      New-NetFirewallRule -DisplayName $r.Name -Direction Inbound -Action Allow -Protocol $r.Proto `
        -LocalPort $r.Port -RemoteAddress "100.64.0.0/10" -Profile Any -ErrorAction Stop | Out-Null
      Write-Host "firewall: allowed $($r.Proto) $($r.Port) from Tailscale addresses only"
    } catch { throw "Cannot add the firewall rule: run this PowerShell window as Administrator once." }
  }
}
$busy = Get-NetTCPConnection -LocalPort 8099 -State Listen -ErrorAction SilentlyContinue
if ($busy) { throw "Port 8099 is in use by process id $($busy[0].OwningProcess). Stop it first: Stop-Process -Id $($busy[0].OwningProcess)" }
& "$root\bin\api.exe" -addr "${ip}:8099" -udp-port 50000 -viewer-udp-ports 50001-50100
