# Starts the media server (SFU) for the call app with the same ticket key as the control API, and a
# limit of two publishers per room. The key comes from db\.env and is never printed.
$ErrorActionPreference = "Stop"
$root = Split-Path $PSScriptRoot -Parent
$line = Select-String -Path (Join-Path $root "db\.env") -Pattern "^SFU_ROOM_SECRET=(.+)$" | Select-Object -First 1
if (-not $line) { throw "SFU_ROOM_SECRET is not in db\.env: run db\up.ps1 first" }
$env:SFU_ROOM_SECRET = $line.Matches[0].Groups[1].Value
Push-Location $root
try { go run ./cmd/sfu -room-capacity 2 @args }
finally { $env:SFU_ROOM_SECRET = $null; Pop-Location }
