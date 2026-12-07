# Cross-compile the SFU for the VM. Pass -Arch arm64 for Oracle Ampere (A1) or amd64 for the AMD micro shape.
param([ValidateSet("arm64","amd64")][string]$Arch = "arm64")
$ErrorActionPreference = "Stop"
$root = Split-Path $PSScriptRoot -Parent
$out = Join-Path $root "deploy\upload"
Remove-Item -Recurse -Force $out -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force "$out\deploy" | Out-Null
Push-Location $root
try {
  $env:GOOS = "linux"; $env:GOARCH = $Arch; $env:CGO_ENABLED = "0"
  go build -o "$out\sfu" ./cmd/sfu
  go build -o "$out\roomtoken" ./cmd/roomtoken
} finally { Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue; Pop-Location }
Copy-Item -Recurse (Join-Path $root "web") "$out\web"
Copy-Item "$root\deploy\Caddyfile", "$root\deploy\sfu.service", "$root\deploy\setup.sh" "$out\deploy\"
Write-Host "ready: $out  (copy with: scp -r `"$out`" ubuntu@<ip>:~/sfu-upload)"
