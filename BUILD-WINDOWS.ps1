$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'
$env:CGO_ENABLED = '0'
go build -trimpath -ldflags '-s -w -buildid=' -o XTAK-VEIL-Maps-Downloader.exe .
if ($LASTEXITCODE -ne 0) { throw 'Go build failed' }
Get-FileHash -Algorithm SHA256 .\XTAK-VEIL-Maps-Downloader.exe
