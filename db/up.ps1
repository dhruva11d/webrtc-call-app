# Starts the Postgres container for call-app and applies the migrations.
# The first run creates db\.env with a random password. That file is ignored by git: never share it.
$ErrorActionPreference = "Stop"
function New-RandomHex {
  $bytes = New-Object byte[] 32
  [System.Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($bytes)
  -join ($bytes | ForEach-Object { $_.ToString("x2") })
}
$envFile = Join-Path $PSScriptRoot ".env"
if (-not (Test-Path $envFile)) {
  $pw = New-RandomHex
  $lines = "POSTGRES_PASSWORD=$pw", "CALL_DATABASE_URL=postgres://calllab:$pw@127.0.0.1:54329/calllab?sslmode=disable"
  [System.IO.File]::WriteAllLines($envFile, [string[]]$lines)
  Write-Host "created db\.env with a new random password"
}
if (-not (Select-String -Path $envFile -Pattern "^CALL_JWT_SECRET=" -Quiet)) {
  [System.IO.File]::AppendAllLines($envFile, [string[]]@("CALL_JWT_SECRET=$(New-RandomHex)"))
  Write-Host "added a token signing key to db\.env"
}
if (-not (Select-String -Path $envFile -Pattern "^SFU_ROOM_SECRET=" -Quiet)) {
  [System.IO.File]::AppendAllLines($envFile, [string[]]@("SFU_ROOM_SECRET=$(New-RandomHex)"))
  Write-Host "added a media ticket key to db\.env"
}
Push-Location $PSScriptRoot
try {
  docker compose up -d --wait
  if ($LASTEXITCODE -ne 0) { throw "docker compose failed: is Docker Desktop running?" }
} finally { Pop-Location }
Push-Location (Split-Path $PSScriptRoot -Parent)
try {
  go run ./cmd/migrate
  if ($LASTEXITCODE -ne 0) { throw "migration failed" }
} finally { Pop-Location }
