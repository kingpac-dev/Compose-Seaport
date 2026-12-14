param(
  [switch]$BuildWeb = $true
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

if ($BuildWeb) {
  Push-Location "$root\web"
  npm run build
  if ($LASTEXITCODE -ne 0) { throw "web build failed" }
  Pop-Location
}

New-Item -ItemType Directory -Force -Path "$root\dist" | Out-Null

$targets = @(
  @{ GOOS = "linux"; GOARCH = "amd64"; EXT = "" },
  @{ GOOS = "linux"; GOARCH = "arm64"; EXT = "" },
  @{ GOOS = "windows"; GOARCH = "amd64"; EXT = ".exe" }
)

$mainPkgs = @(
  @{ Name = "seaport"; Path = "./cmd/seaport" },
  @{ Name = "seaport-agent"; Path = "./cmd/seaport-agent" },
  @{ Name = "seaport-builder"; Path = "./cmd/seaport-builder" },
  @{ Name = "seaport-upgrader"; Path = "./cmd/seaport-upgrader" }
)

foreach ($t in $targets) {
  $env:CGO_ENABLED = "0"
  $env:GOOS = $t.GOOS
  $env:GOARCH = $t.GOARCH
  foreach ($p in $mainPkgs) {
    $out = "$root\dist\$($p.Name)-$($t.GOOS)-$($t.GOARCH)$($t.EXT)"
    Write-Output "Building $out ..."
    go build -ldflags="-s -w" -o $out $p.Path
    if ($LASTEXITCODE -ne 0) { throw "failed building $out" }
  }
  Push-Location "$root\cmd\seaport-compose"
  $cout = "$root\dist\seaport-compose-$($t.GOOS)-$($t.GOARCH)$($t.EXT)"
  Write-Output "Building $cout ..."
  go build -ldflags="-s -w" -o $cout .
  $ec = $LASTEXITCODE
  Pop-Location
  if ($ec -ne 0) { throw "failed building $cout" }
}

Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue
Write-Output "All 15 static binaries built in $root\dist"
Get-ChildItem "$root\dist" | Format-Table Name, Length
