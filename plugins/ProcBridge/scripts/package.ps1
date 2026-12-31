param(
    [string]$Version = "v0.1.0",
    [switch]$CopyToRootDist,
    [switch]$SkipTests
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

$scriptRoot = Split-Path -Parent $PSCommandPath
$projRoot = [System.IO.Path]::GetFullPath((Join-Path $scriptRoot ".."))
$repoRoot = [System.IO.Path]::GetFullPath((Join-Path $projRoot "..\.."))
$distDir = Join-Path $projRoot "dist"
$stageDir = Join-Path $distDir "ProcBridge"
$tempStage = Join-Path $distDir "ProcBridge.stage"

if (Test-Path -LiteralPath $tempStage) {
    Remove-Item -LiteralPath $tempStage -Recurse -Force
}
New-Item -ItemType Directory -Path $tempStage -Force | Out-Null

$cleanVer = $Version.TrimStart('v')
$buildArgs = @{
    Output      = (Join-Path $tempStage "procbridge.exe")
    Version     = $cleanVer
    HideConsole = $true
}
if ($SkipTests.IsPresent) {
    $buildArgs.SkipTests = $true
}
& (Join-Path $scriptRoot "build.ps1") @buildArgs

Copy-Item -LiteralPath (Join-Path $projRoot "brand.json") -Destination (Join-Path $tempStage "brand.json") -Force
Copy-Item -LiteralPath (Join-Path $projRoot "config.example.json") -Destination (Join-Path $tempStage "config.example.json") -Force

$driverSrc = Join-Path $projRoot "driver"
if (Test-Path -LiteralPath $driverSrc -PathType Container) {
    $driverFiles = @(Get-ChildItem -LiteralPath $driverSrc -File)
    if ($driverFiles.Count -gt 0) {
        $driverDest = Join-Path $tempStage "driver"
        New-Item -ItemType Directory -Path $driverDest -Force | Out-Null
        foreach ($f in $driverFiles) {
            Copy-Item -LiteralPath $f.FullName -Destination (Join-Path $driverDest $f.Name) -Force
        }
    }
}

$docsSrc = Join-Path $projRoot "docs"
if (Test-Path -LiteralPath $docsSrc -PathType Container) {
    $docsDest = Join-Path $tempStage "docs"
    New-Item -ItemType Directory -Path $docsDest -Force | Out-Null
    Copy-Item -Path (Join-Path $docsSrc "*.md") -Destination $docsDest -Force -ErrorAction SilentlyContinue
}

# Smoke self-test on built executable
$selfTestOut = & (Join-Path $tempStage "procbridge.exe") -self-test
if ($LASTEXITCODE -ne 0) {
    throw "procbridge.exe -self-test failed with exit code $LASTEXITCODE"
}
Write-Host "Self-test output verified."

# Create LocalBridge plugin runtime ZIP + SHA-256
$pluginZipName = "localbridge-plugin-procbridge-$Version-win-x64.zip"
$pluginZipPath = Join-Path $distDir $pluginZipName
$pluginShaPath = "$pluginZipPath.sha256"
if (Test-Path -LiteralPath $pluginZipPath) {
    Remove-Item -LiteralPath $pluginZipPath -Force
}
Compress-Archive -Path (Join-Path $tempStage "*") -DestinationPath $pluginZipPath -CompressionLevel Optimal
$sha = (Get-FileHash -LiteralPath $pluginZipPath -Algorithm SHA256).Hash.ToLowerInvariant()
Set-Content -LiteralPath $pluginShaPath -Value "$sha  $pluginZipName" -Encoding ASCII

# Sync staged files into standalone dist\ProcBridge (skip locked driver files whose SHA-256 already matches)
New-Item -ItemType Directory -Path $stageDir -Force | Out-Null
Get-ChildItem -LiteralPath $tempStage -Recurse -File | ForEach-Object {
    $rel = $_.FullName.Substring($tempStage.Length).TrimStart('\', '/')
    $destPath = Join-Path $stageDir $rel
    $destParent = Split-Path -Parent $destPath
    if (-not (Test-Path -LiteralPath $destParent)) {
        New-Item -ItemType Directory -Path $destParent -Force | Out-Null
    }
    if ($rel -like "driver\*" -and (Test-Path -LiteralPath $destPath)) {
        $srcHash = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash
        $dstHash = (Get-FileHash -LiteralPath $destPath -Algorithm SHA256).Hash
        if ($srcHash -eq $dstHash) {
            return
        }
    }
    Copy-Item -LiteralPath $_.FullName -Destination $destPath -Force
}
Remove-Item -LiteralPath $tempStage -Recurse -Force

if ($CopyToRootDist.IsPresent) {
    $rootDist = Join-Path $repoRoot "dist"
    New-Item -ItemType Directory -Path $rootDist -Force | Out-Null
    Copy-Item -LiteralPath $pluginZipPath -Destination (Join-Path $rootDist $pluginZipName) -Force
    Copy-Item -LiteralPath $pluginShaPath -Destination (Join-Path $rootDist "$pluginZipName.sha256") -Force
}

Write-Host "Packaged standalone dir: $stageDir"
Write-Host "Packaged plugin archive: $pluginZipPath (SHA-256: $sha)"
