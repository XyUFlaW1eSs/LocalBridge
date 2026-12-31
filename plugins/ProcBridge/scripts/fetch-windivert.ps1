param(
    [string]$Version = "2.2.2-A",
    [string]$DownloadUrl = "https://github.com/basil00/WinDivert/releases/download/v2.2.2/WinDivert-2.2.2-A.zip",
    [string]$ExpectedSha256 = "63cb41763bb4b20f600b6de04e991a9c2be73279e317d4d82f237b150c5f3f15",
    [switch]$SkipSha256Check
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

$scriptRoot = Split-Path -Parent $PSCommandPath
$projRoot = [System.IO.Path]::GetFullPath((Join-Path $scriptRoot ".."))
$driverDir = Join-Path $projRoot "driver"
New-Item -ItemType Directory -Path $driverDir -Force | Out-Null

$dllDest = Join-Path $driverDir "WinDivert.dll"
$sysDest = Join-Path $driverDir "WinDivert64.sys"
if ((Test-Path -LiteralPath $dllDest -PathType Leaf) -and (Test-Path -LiteralPath $sysDest -PathType Leaf)) {
    Write-Host "WinDivert driver already present in $driverDir"
    exit 0
}

if ($DownloadUrl -notmatch '^https://') {
    throw "DownloadUrl must use https://"
}

$tmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("procbridge-windivert-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $tmpDir -Force | Out-Null
try {
    $zipPath = Join-Path $tmpDir "WinDivert.zip"
    Write-Host "Downloading official WinDivert $Version from $DownloadUrl ..."
    [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
    Invoke-WebRequest -Uri $DownloadUrl -OutFile $zipPath -UseBasicParsing

    $actualHash = (Get-FileHash -LiteralPath $zipPath -Algorithm SHA256).Hash.ToLowerInvariant()
    Write-Host "Downloaded WinDivert SHA-256: $actualHash"
    if (-not $SkipSha256Check.IsPresent -and -not [string]::IsNullOrWhiteSpace($ExpectedSha256)) {
        if ($actualHash -ne $ExpectedSha256.ToLowerInvariant()) {
            Write-Warning "WinDivert SHA-256 differs from pinned value ($ExpectedSha256). Verify upstream release before using -SkipSha256Check."
            throw "SHA-256 mismatch for WinDivert archive: got $actualHash"
        }
    }

    $extractDir = Join-Path $tmpDir "extract"
    Expand-Archive -LiteralPath $zipPath -DestinationPath $extractDir -Force

    $dllSrc = @(Get-ChildItem -Path $extractDir -Recurse -Filter "WinDivert.dll" | Where-Object { $_.FullName -match 'x64' }) | Select-Object -First 1
    $sysSrc = @(Get-ChildItem -Path $extractDir -Recurse -Filter "WinDivert64.sys" | Where-Object { $_.FullName -match 'x64' }) | Select-Object -First 1
    if ($null -eq $dllSrc -or $null -eq $sysSrc) {
        throw "Could not locate x64 WinDivert.dll and WinDivert64.sys inside downloaded archive."
    }

    Copy-Item -LiteralPath $dllSrc.FullName -Destination $dllDest -Force
    Copy-Item -LiteralPath $sysSrc.FullName -Destination $sysDest -Force

    $licSrc = @(Get-ChildItem -Path $extractDir -Recurse -Filter "LICENSE*") | Select-Object -First 1
    if ($null -ne $licSrc) {
        Copy-Item -LiteralPath $licSrc.FullName -Destination (Join-Path $driverDir "WINDIVERT_LICENSE.txt") -Force
    }
    Write-Host "Extracted WinDivert x64 driver to $driverDir"
} finally {
    Remove-Item -LiteralPath $tmpDir -Recurse -Force -ErrorAction SilentlyContinue
}
