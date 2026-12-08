# Runs the call server for phones plugged in by USB, and for emulators. Each device's 127.0.0.1:8099
# is forwarded to this PC, which is the app's default address, so Android Studio's Run button works.
# Run it again after unplugging a phone. Start the database first (db\up.ps1).
$ErrorActionPreference = "Stop"

$devices = adb devices | Select-Object -Skip 1 | Where-Object { $_ -match '\sdevice$' } | ForEach-Object { ($_ -split '\s+')[0] }
if (-not $devices) { throw "No device: plug in a phone with USB debugging on, or start an emulator." }
foreach ($d in $devices) {
  adb -s $d reverse tcp:8099 tcp:8099 | Out-Null
  if ($LASTEXITCODE -ne 0) { throw "Could not forward the port on $d" }
  Write-Host "forwarded 127.0.0.1:8099 on $d"
}

$busy = Get-NetTCPConnection -LocalPort 8099 -State Listen -ErrorAction SilentlyContinue
if ($busy) { throw "A server already runs on port 8099 (process id $($busy[0].OwningProcess)). The forwarding above is done." }

$root = Split-Path $PSScriptRoot -Parent
Set-Location $root
go build -o bin\api.exe ./cmd/api
if ($LASTEXITCODE -ne 0) { throw "go build failed" }
& "$root\bin\api.exe" -addr 127.0.0.1:8099 -udp-port 50000 -viewer-udp-ports 50001-50100
