param(
    [string]$Output = "dist\ProcBridge\procbridge.exe",
    [string]$Version = "0.1.0",
    [string]$AppName = "",
    [switch]$HideConsole,
    [switch]$SkipTests
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

$scriptRoot = Split-Path -Parent $PSCommandPath
$projRoot = [System.IO.Path]::GetFullPath((Join-Path $scriptRoot ".."))

if (-not $SkipTests.IsPresent) {
    & (Join-Path $scriptRoot "test.ps1")
}

$outputPath = if ([System.IO.Path]::IsPathRooted($Output)) {
    [System.IO.Path]::GetFullPath($Output)
} else {
    [System.IO.Path]::GetFullPath((Join-Path $projRoot $Output))
}
$outputDir = Split-Path -Parent $outputPath
New-Item -ItemType Directory -Path $outputDir -Force | Out-Null

$ldflags = @("-s", "-w", "-X main.Version=$Version")
if ($HideConsole.IsPresent) {
    $ldflags += "-H=windowsgui"
}
if (-not [string]::IsNullOrWhiteSpace($AppName)) {
    $ldflags += "-X github.com/XyUFlaW1eSs/LocalBridge/plugins/ProcBridge/internal/brand.BuildAppName=$AppName"
}

Push-Location $projRoot
try {
    $env:CGO_ENABLED = "0"
    & go build -buildvcs=false -trimpath -ldflags ($ldflags -join " ") -o $outputPath ./cmd/procbridge
    if ($LASTEXITCODE -ne 0) {
        throw "go build failed with exit code $LASTEXITCODE"
    }
} finally {
    Pop-Location
}

Write-Host "Built $outputPath (version=$Version, windowsgui=$($HideConsole.IsPresent))"
