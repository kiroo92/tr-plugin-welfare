#Requires -Version 7.4
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$buildGoos = $env:GOOS
$buildGoarch = $env:GOARCH
$buildCgo = $env:CGO_ENABLED
$buildTmp = $env:TMP
$buildTemp = $env:TEMP
Push-Location $PSScriptRoot
try {
    go test ./...
    go vet ./...
    pnpm --dir web install --frozen-lockfile
    pnpm --dir web test
    pnpm --dir web build
    $env:CGO_ENABLED = '0'
    foreach ($platform in @('linux/amd64', 'linux/arm64', 'darwin/amd64', 'darwin/arm64', 'windows/amd64')) {
        $env:GOOS, $env:GOARCH = $platform.Split('/')
        $binaryDirectory = Join-Path $PSScriptRoot "dist/$platform/bin"
        New-Item -ItemType Directory -Path $binaryDirectory -Force | Out-Null
        $binaryName = if ($env:GOOS -eq 'windows') { 'plugin.exe' } else { 'plugin' }
        Write-Host "Building $platform"
        go build -trimpath -ldflags='-s -w' -o (Join-Path $binaryDirectory $binaryName) ./cmd/plugin
    }
    $env:GOOS = $buildGoos
    $env:GOARCH = $buildGoarch
    $packageTemp = Join-Path $PSScriptRoot 'dist/tmp'
    New-Item -ItemType Directory -Path $packageTemp -Force | Out-Null
    $env:TMP = $packageTemp
    $env:TEMP = $packageTemp
    go tool trplugin pack --manifest plugin.json --frontend dist/frontend --bin-dir dist --out release
    $packageManifest = Get-Content -LiteralPath plugin.json -Raw | ConvertFrom-Json
    $packageFiles = @(Get-ChildItem -LiteralPath release -Filter "$($packageManifest.id)-$($packageManifest.version)-*.tar.gz" | ForEach-Object FullName)
    go tool trplugin validate @packageFiles
} finally {
    $env:GOOS = $buildGoos
    $env:GOARCH = $buildGoarch
    $env:CGO_ENABLED = $buildCgo
    $env:TMP = $buildTmp
    $env:TEMP = $buildTemp
    Pop-Location
}
