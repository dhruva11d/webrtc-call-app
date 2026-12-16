# Builds the call server on this PC and installs it on the cloud VM. Run it again to ship a new version.
# Example: .\deploy\cloud\deploy.ps1 -Server ubuntu@203.0.113.10 -Domain mycalls.duckdns.org -Key C:\keys\oracle.key
param(
  [Parameter(Mandatory)][string]$Server,
  [Parameter(Mandatory)][ValidatePattern('^[A-Za-z0-9.-]+$')][string]$Domain,
  [Parameter(Mandatory)][string]$Key,
  # Web pages hosted elsewhere (for example Vercel) that may open the events socket: https://a.vercel.app,https://b.example
  [ValidatePattern('^(https://[A-Za-z0-9.-]+(,https://[A-Za-z0-9.-]+)*)?$')][string]$WebOrigin = '',
  # "on" or "off" turns group calls on or off; left out, the server keeps what it has (off at first).
  [ValidateSet('', 'on', 'off')][string]$GroupCalls = '',
  # TCP port for media on networks that block UDP (7881), "0" to turn it off; left out, the server keeps what it has.
  [ValidatePattern('^\d{0,5}$')][string]$TcpMediaPort = '',
  # "on" or "off": encrypt new calls end to end when every app in them can; left out, the server keeps what it has.
  [ValidateSet('', 'on', 'off')][string]$E2EE = '',
  # arm64 for the Ampere A1 shape, amd64 for the E2.1.Micro shape.
  [ValidateSet("arm64", "amd64")][string]$Arch = "arm64"
)
$ErrorActionPreference = "Stop"
$root = Split-Path (Split-Path $PSScriptRoot -Parent) -Parent
$out = Join-Path $root "bin\cloud\call-upload"
if (-not (Test-Path $Key)) { throw "SSH key not found: $Key" }

Remove-Item -Recurse -Force $out -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force $out | Out-Null
Push-Location $root
try {
  $env:GOOS = "linux"; $env:GOARCH = $Arch; $env:CGO_ENABLED = "0"
  go build -o "$out\api" ./cmd/api
  if ($LASTEXITCODE -ne 0) { throw "go build failed" }
} finally {
  Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue
  Pop-Location
}
Copy-Item "$PSScriptRoot\setup.sh", "$PSScriptRoot\call-app.service", "$PSScriptRoot\Caddyfile" $out

ssh -i $Key $Server 'rm -rf call-upload'
if ($LASTEXITCODE -ne 0) { throw "cannot reach $Server over SSH" }
scp -i $Key -r $out "${Server}:"
if ($LASTEXITCODE -ne 0) { throw "upload failed" }

# Sent straight from db\, so that no second copy of the key is left on this PC.
$firebase = Join-Path $root "db\firebase-key.json"
if (Test-Path $firebase) {
  scp -i $Key $firebase "${Server}:call-upload/firebase-key.json"
  if ($LASTEXITCODE -ne 0) { throw "upload of the Firebase key failed" }
} else {
  Write-Warning "no db\firebase-key.json: the server will ring only phones that have the app open"
}

# Windows line endings would stop bash.
ssh -i $Key $Server ('sed -i ''s/\r$//'' call-upload/setup.sh call-upload/call-app.service call-upload/Caddyfile && sudo bash call-upload/setup.sh ' + $Domain + ' ''' + $WebOrigin + ''' ''' + $GroupCalls + ''' ''' + $TcpMediaPort + ''' ''' + $E2EE + '''')
if ($LASTEXITCODE -ne 0) { throw "setup on the server failed: read the lines above" }
Write-Host ""
Write-Host "Server: https://$Domain"
