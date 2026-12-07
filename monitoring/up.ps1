param(
  [string]$Secret = $env:SFU_ROOM_SECRET,
  [switch]$SkipDocker
)
$ErrorActionPreference = "Stop"
if (-not $Secret -or $Secret.Length -lt 16 -or $Secret -match '[<>]') {
  throw "Set SFU_ROOM_SECRET to the real secret the SFU runs with (16+ characters, no angle brackets), or pass -Secret."
}
$root = Split-Path $PSScriptRoot -Parent
$exe = Join-Path $root "bin\roomtoken.exe"
Push-Location $root
try { go build -o bin\roomtoken.exe ./cmd/roomtoken } finally { Pop-Location }
$env:SFU_ROOM_SECRET = $Secret
$token = (& $exe -role metrics -ttl 24h).Trim()
Set-Content -NoNewline -Encoding ascii (Join-Path $PSScriptRoot "metrics-token.txt") $token
Write-Host "metrics token written to monitoring\metrics-token.txt (valid 24 hours)"
if (-not $SkipDocker) {
  Push-Location $PSScriptRoot
  try { docker compose up -d; docker compose restart prometheus } finally { Pop-Location }
  Write-Host "Prometheus: http://localhost:9090/targets   Grafana: http://localhost:3000"
}
