# 用本机已解压的 Go 1.18.1 编译重建版 mini-file
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
$go = "C:\Users\Y\Desktop\临时目录\agent\toolchain\go\bin\go.exe"
if (-not (Test-Path $go)) { $go = "go" }

$env:GOPATH  = "C:\Users\Y\Desktop\临时目录\agent\toolchain\gopath"
$env:GOCACHE = "C:\Users\Y\Desktop\临时目录\agent\toolchain\gocache"
$env:CGO_ENABLED = "0"

New-Item -ItemType Directory -Force -Path (Join-Path $root "dist") | Out-Null
Push-Location $root
try {
    & $go build -trimpath -ldflags "-s -w -X main.version=1.0" -o "dist\mini-file.exe" .
    if ($LASTEXITCODE -ne 0) { throw "build failed" }
    $f = Get-Item "dist\mini-file.exe"
    Write-Host ("built dist\mini-file.exe  {0:N0} bytes" -f $f.Length)
} finally {
    Pop-Location
}

