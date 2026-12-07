# Sets a new password for one user. There is no email, so this is how you help someone who forgot theirs.
# The password is asked for without showing it and handed to the program through the environment.
# Usage, from anywhere:  powershell -ExecutionPolicy Bypass -File deploy\resetpw.ps1 -User ravi
param([Parameter(Mandatory = $true)][string]$User)
$ErrorActionPreference = "Stop"

function Read-PlainSecret($prompt) {
  $secure = Read-Host $prompt -AsSecureString
  $bstr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($secure)
  try { [Runtime.InteropServices.Marshal]::PtrToStringBSTR($bstr) }
  finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($bstr) }
}

if (-not $env:CALL_NEW_PASSWORD) {
  $first = Read-PlainSecret "New password for $User"
  if ($first -ne (Read-PlainSecret "Repeat it")) { throw "the two entries differ: nothing was changed" }
  $env:CALL_NEW_PASSWORD = $first
}
Push-Location (Split-Path $PSScriptRoot -Parent)
try {
  go run ./cmd/resetpw $User
  if ($LASTEXITCODE -ne 0) { throw "the reset failed" }
} finally {
  Pop-Location
  Remove-Item Env:CALL_NEW_PASSWORD -ErrorAction SilentlyContinue
}
