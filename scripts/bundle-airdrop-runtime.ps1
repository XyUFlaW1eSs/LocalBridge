# Assembles and verifies a trimmed LocalBridge AirDrop sidecar plugin archive
# (`localbridge-plugin-airdrop-<RuntimeVersion>-win-x64.zip` + `.sha256`).
param(
    [string]$RuntimeVersion = '',
    [string]$SourceDir = '',
    [string]$UpstreamZip = '',
    [string]$UpstreamSetupExe = '',
    [string]$AppleIDOverrideDir = '',
    [string]$OutputDir = 'dist',
    [string]$UpstreamVersion = ''
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$scriptRoot = Split-Path -Parent $PSCommandPath
$repositoryRoot = [System.IO.Path]::GetFullPath((Join-Path $scriptRoot '..'))
$airdropScriptsDir = Join-Path $scriptRoot 'airdrop'

function Assert-SafeVersion([string]$Value, [string]$Label) {
    if ([string]::IsNullOrWhiteSpace($Value) -or $Value -ne $Value.Trim()) {
        throw "$Label must be a non-empty safe file-name component without surrounding whitespace."
    }
    if ($Value.Length -gt 64 -or $Value -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]*$' -or $Value.Contains('..')) {
        throw "$Label contains unsafe characters or path traversal. Use 1-64 letters, digits, dots, underscores, or hyphens."
    }
    if ([System.IO.Path]::IsPathRooted($Value) -or [System.IO.Path]::GetFileName($Value) -ne $Value) {
        throw "$Label must be a single file-name component, not a path."
    }
}

function Test-IsReparsePoint([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) { return $false }
    $item = Get-Item -LiteralPath $Path -Force -ErrorAction Stop
    return (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0)
}

function Resolve-SafeDirectoryPath([string]$RawPath, [string]$Label, [switch]$AllowCreate) {
    if ([string]::IsNullOrWhiteSpace($RawPath)) {
        throw "$Label must not be empty."
    }
    if ($RawPath.IndexOf([char]0) -ge 0) {
        throw "$Label contains null bytes."
    }
    $resolved = if ([System.IO.Path]::IsPathRooted($RawPath)) {
        [System.IO.Path]::GetFullPath($RawPath)
    } else {
        [System.IO.Path]::GetFullPath((Join-Path $repositoryRoot $RawPath))
    }
    $trimmed = $resolved.TrimEnd('\', '/')
    if ($trimmed.Length -le 3 -or $trimmed -match '^[A-Za-z]:$') {
        throw "$Label must not be a drive root: $resolved"
    }
    if (Test-Path -LiteralPath $resolved) {
        if (Test-IsReparsePoint $resolved) {
            throw "$Label must not be a reparse point: $resolved"
        }
        if (-not (Test-Path -LiteralPath $resolved -PathType Container)) {
            throw "$Label exists but is not a directory: $resolved"
        }
    } elseif ($AllowCreate) {
        New-Item -ItemType Directory -Path $resolved -Force | Out-Null
    } else {
        throw "$Label directory does not exist: $resolved"
    }
    return $resolved
}

function Resolve-SafeFilePath([string]$RawPath, [string]$Label) {
    if ([string]::IsNullOrWhiteSpace($RawPath)) {
        throw "$Label must not be empty."
    }
    $resolved = if ([System.IO.Path]::IsPathRooted($RawPath)) {
        [System.IO.Path]::GetFullPath($RawPath)
    } else {
        [System.IO.Path]::GetFullPath((Join-Path $repositoryRoot $RawPath))
    }
    if (-not (Test-Path -LiteralPath $resolved -PathType Leaf)) {
        throw "$Label file does not exist: $resolved"
    }
    if (Test-IsReparsePoint $resolved) {
        throw "$Label must not be a reparse point: $resolved"
    }
    return $resolved
}

function Expand-ZipSafely([string]$ZipPath, [string]$DestDir) {
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $destFull = [System.IO.Path]::GetFullPath($DestDir).TrimEnd('\', '/') + [System.IO.Path]::DirectorySeparatorChar
    $archive = [System.IO.Compression.ZipFile]::OpenRead($ZipPath)
    try {
        foreach ($entry in $archive.Entries) {
            $rel = $entry.FullName.Replace('/', [System.IO.Path]::DirectorySeparatorChar).Replace('\', [System.IO.Path]::DirectorySeparatorChar)
            if ([string]::IsNullOrWhiteSpace($rel)) { continue }
            $target = [System.IO.Path]::GetFullPath((Join-Path $DestDir $rel))
            if (-not $target.StartsWith($destFull, [System.StringComparison]::OrdinalIgnoreCase)) {
                throw "Zip-Slip path traversal rejected in '$ZipPath': $($entry.FullName)"
            }
            if ($entry.FullName.EndsWith('/') -or $entry.FullName.EndsWith('\')) {
                if (-not (Test-Path -LiteralPath $target)) {
                    New-Item -ItemType Directory -Path $target -Force | Out-Null
                }
            } else {
                $parent = Split-Path -Parent $target
                if ($parent -and -not (Test-Path -LiteralPath $parent)) {
                    New-Item -ItemType Directory -Path $parent -Force | Out-Null
                }
                [System.IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $target, $true)
            }
        }
    } finally {
        $archive.Dispose()
    }
}

function Find-RuntimeRoot([string]$SearchRoot) {
    foreach ($candidate in @(
        $SearchRoot,
        (Join-Path $SearchRoot 'app'),
        (Join-Path $SearchRoot 'tmp\nekodrop-stage')
    )) {
        if (Test-Path -LiteralPath (Join-Path $candidate 'NekoDropService.exe') -PathType Leaf) {
            return $candidate
        }
    }
    $hit = Get-ChildItem -LiteralPath $SearchRoot -Filter 'NekoDropService.exe' -File -Recurse -ErrorAction SilentlyContinue |
        Select-Object -First 1
    if ($hit) {
        return $hit.DirectoryName
    }
    throw "Could not locate NekoDropService.exe inside extracted upstream package at '$SearchRoot'."
}

function Copy-TreeClean([string]$FromDir, [string]$ToDir) {
    @(Get-ChildItem -LiteralPath $FromDir -Force) | ForEach-Object {
        if (($_.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
            throw "Refusing reparse point inside source tree: $($_.FullName)"
        }
        if ($_.PSIsContainer) {
            if ($_.Name -eq '__pycache__') { return }
            $subDest = Join-Path $ToDir $_.Name
            if (-not (Test-Path -LiteralPath $subDest)) {
                New-Item -ItemType Directory -Path $subDest -Force | Out-Null
            }
            Copy-TreeClean -FromDir $_.FullName -ToDir $subDest
        } else {
            if ($_.Name -like '*.pyc' -or $_.Name -like '*.bak' -or $_.Name -like '*.old') { return }
            Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $ToDir $_.Name) -Force
        }
    }
}

Assert-SafeVersion $RuntimeVersion 'RuntimeVersion'
if (-not [string]::IsNullOrWhiteSpace($UpstreamVersion)) {
    Assert-SafeVersion $UpstreamVersion 'UpstreamVersion'
}

$sourceModes = @(@(
    (-not [string]::IsNullOrWhiteSpace($SourceDir)),
    (-not [string]::IsNullOrWhiteSpace($UpstreamZip)),
    (-not [string]::IsNullOrWhiteSpace($UpstreamSetupExe))
) | Where-Object { $_ })
if ($sourceModes.Count -ne 1) {
    throw 'Specify exactly one of -SourceDir, -UpstreamZip, or -UpstreamSetupExe.'
}

foreach ($requiredScript in 'install-airdrop.ps1', 'uninstall-airdrop.ps1', 'restore-wifi.cmd', 'uninstall-airdrop.cmd') {
    $p = Join-Path $airdropScriptsDir $requiredScript
    if (-not (Test-Path -LiteralPath $p -PathType Leaf)) {
        throw "Required LocalBridge AirDrop script missing: $p"
    }
}

$resolvedOutputDir = Resolve-SafeDirectoryPath -RawPath $OutputDir -Label 'OutputDir' -AllowCreate
$hostBrandId = 'prismdock'
$hostBrandFile = Join-Path $repositoryRoot 'brand.json'
if (Test-Path -LiteralPath $hostBrandFile -PathType Leaf) {
    $hb = Get-Content -LiteralPath $hostBrandFile -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($hb.id) { $hostBrandId = "$($hb.id)".Trim().ToLowerInvariant() }
}
$archiveName = "$hostBrandId-plugin-airdrop-$RuntimeVersion-win-x64.zip"
$archivePath = [System.IO.Path]::GetFullPath((Join-Path $resolvedOutputDir $archiveName))
$checksumPath = "$archivePath.sha256"

$workRoot = Join-Path ([System.IO.Path]::GetTempPath()) ('lb-bundle-airdrop-' + [guid]::NewGuid().ToString('N'))
$extractRoot = Join-Path $workRoot 'extract'
$stageRoot = Join-Path $workRoot 'stage'
New-Item -ItemType Directory -Path $extractRoot, $stageRoot -Force | Out-Null

try {
    $resolvedSourceRoot = ''
    if (-not [string]::IsNullOrWhiteSpace($SourceDir)) {
        $resolvedSourceRoot = Resolve-SafeDirectoryPath -RawPath $SourceDir -Label 'SourceDir'
    } elseif (-not [string]::IsNullOrWhiteSpace($UpstreamZip)) {
        $zipFile = Resolve-SafeFilePath -RawPath $UpstreamZip -Label 'UpstreamZip'
        Write-Host "Extracting upstream ZIP: $zipFile"
        Expand-ZipSafely -ZipPath $zipFile -DestDir $extractRoot
        $resolvedSourceRoot = Find-RuntimeRoot $extractRoot
    } else {
        $setupFile = Resolve-SafeFilePath -RawPath $UpstreamSetupExe -Label 'UpstreamSetupExe'
        $innoextract = Get-Command innoextract -ErrorAction SilentlyContinue
        if (-not $innoextract) {
            $innoextract = Get-Command innoextract.exe -ErrorAction SilentlyContinue
        }
        if (-not $innoextract) {
            throw 'innoextract is required to unpack -UpstreamSetupExe. Install innoextract or pass -SourceDir / -UpstreamZip.'
        }
        Write-Host "Extracting upstream Inno Setup installer: $setupFile"
        & $innoextract.Source -e -s -d $extractRoot $setupFile
        if ($LASTEXITCODE -ne 0) {
            throw "innoextract failed with exit code $LASTEXITCODE."
        }
        $resolvedSourceRoot = Find-RuntimeRoot $extractRoot
    }

    Write-Host "Staging runtime from: $resolvedSourceRoot"
    Copy-TreeClean -FromDir $resolvedSourceRoot -ToDir $stageRoot

    # Trim NekoDrop client-only bloat and unrelated share backends.
    $rootRemovePatterns = @(
        'nekodrop.exe',
        'nekodrop.dll',
        'nekodrop.deps.json',
        'nekodrop.runtimeconfig.json',
        'nekodrop-shell.*',
        'nekodrop-flclash-link.*',
        'unins000.*',
        'Presentation*.dll',
        'WindowsBase.dll',
        'wpfgfx_*.dll',
        'D3DCompiler_*.dll',
        'DirectWriteForwarder.dll',
        'System.Windows.Forms*.dll',
        'QRCoder.dll',
        'install.ps1',
        'uninstall.ps1',
        'report.ps1',
        'report.cmd',
        'restore.cmd',
        '.localbridge-managed.json',
        '.localbridge-downloaded'
    )
    foreach ($pat in $rootRemovePatterns) {
        @(Get-ChildItem -LiteralPath $stageRoot -Filter $pat -Force -ErrorAction SilentlyContinue) |
            ForEach-Object { Remove-Item -LiteralPath $_.FullName -Recurse -Force }
    }

    foreach ($dirToDrop in 'quickshare', 'huaweishare') {
        $p = Join-Path $stageRoot $dirToDrop
        if (Test-Path -LiteralPath $p) {
            Remove-Item -LiteralPath $p -Recurse -Force
        }
    }

    # Remove nekodrop-shell.msix and relocate signing tools from shell\ to tools\signtool\ if present.
    $shellDir = Join-Path $stageRoot 'shell'
    if (Test-Path -LiteralPath $shellDir -PathType Container) {
        $msixPath = Join-Path $shellDir 'nekodrop-shell.msix'
        if (Test-Path -LiteralPath $msixPath) {
            Remove-Item -LiteralPath $msixPath -Force
        }
        $remainingShellFiles = @(Get-ChildItem -LiteralPath $shellDir -Force -ErrorAction SilentlyContinue)
        if ($remainingShellFiles.Count -gt 0) {
            $signtoolDest = Join-Path $stageRoot 'tools\signtool'
            New-Item -ItemType Directory -Path $signtoolDest -Force | Out-Null
            foreach ($item in $remainingShellFiles) {
                Move-Item -LiteralPath $item.FullName -Destination (Join-Path $signtoolDest $item.Name) -Force
            }
        }
        if (Test-Path -LiteralPath $shellDir) {
            Remove-Item -LiteralPath $shellDir -Recurse -Force
        }
    }

    # Remove stale signing certificates copied from an already-installed machine.
    foreach ($cerName in 'nekodrop-signing.cer', 'localbridge-airdrop-signing.cer') {
        $cerPath = Join-Path $stageRoot "driver\$cerName"
        if (Test-Path -LiteralPath $cerPath) {
            Remove-Item -LiteralPath $cerPath -Force
        }
    }

    # Remove extra .NET locale satellite directories (*.resources.dll).
    foreach ($dir in @(Get-ChildItem -LiteralPath $stageRoot -Directory -Force)) {
        if (@(Get-ChildItem -LiteralPath $dir.FullName -Filter '*.resources.dll' -File -ErrorAction SilentlyContinue).Count -gt 0) {
            Remove-Item -LiteralPath $dir.FullName -Recurse -Force
        }
    }

    # Apply optional Apple ID override overlay.
    $appleIdVariant = 'upstream'
    if (-not [string]::IsNullOrWhiteSpace($AppleIDOverrideDir)) {
        $overrideRoot = Resolve-SafeDirectoryPath -RawPath $AppleIDOverrideDir -Label 'AppleIDOverrideDir'
        $nestedAppleId = Join-Path $overrideRoot 'appleid'
        $targetAppleId = Join-Path $stageRoot 'appleid'
        if (-not (Test-Path -LiteralPath $targetAppleId)) {
            New-Item -ItemType Directory -Path $targetAppleId -Force | Out-Null
        }
        if (Test-Path -LiteralPath $nestedAppleId -PathType Container) {
            Copy-TreeClean -FromDir $nestedAppleId -ToDir $targetAppleId
        } else {
            Copy-TreeClean -FromDir $overrideRoot -ToDir $targetAppleId
        }
        $appleIdVariant = 'localbridge-patched'
    }

    # Copy LocalBridge lifecycle & recovery scripts into bundle root.
    foreach ($scriptName in 'install-airdrop.ps1', 'uninstall-airdrop.ps1', 'restore-wifi.cmd', 'uninstall-airdrop.cmd') {
        Copy-Item -LiteralPath (Join-Path $airdropScriptsDir $scriptName) -Destination (Join-Path $stageRoot $scriptName) -Force
    }

    $generatedAt = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
    $manifest = [ordered]@{
        schema_version   = 1
        id               = 'airdrop'
        name             = 'AirDrop'
        display_name     = "AirDrop $([char]0x9694)$([char]0x7A7A)$([char]0x6295)$([char]0x9001)"
        version          = $RuntimeVersion
        upstream_version = $UpstreamVersion
        upstream_source  = 'https://github.com/zheznanohana/nekodrop'
        license          = 'GPL-2.0 / GPL-3.0 / MIT'
        appleid_variant  = $appleIdVariant
        source           = 'bundled'
        generated_at     = $generatedAt
    }
    $manifestJson = $manifest | ConvertTo-Json -Depth 4
    [System.IO.File]::WriteAllText((Join-Path $stageRoot 'manifest.json'), $manifestJson, (New-Object System.Text.UTF8Encoding $false))

    $upstreamDisplay = if ([string]::IsNullOrWhiteSpace($UpstreamVersion)) { 'upstream' } else { $UpstreamVersion }
    $licenseFiles = @()
    $licensesDir = Join-Path $stageRoot 'licenses'
    if (Test-Path -LiteralPath $licensesDir -PathType Container) {
        $licenseFiles = @(Get-ChildItem -LiteralPath $licensesDir -File | Sort-Object Name | ForEach-Object { "- ``licenses/$($_.Name)``" })
    }
    $noticesLines = @(
        '# Third-Party Notices (LocalBridge AirDrop Runtime)',
        '',
        "This directory contains the AirDrop sidecar runtime packaged for LocalBridge (runtime version ``$RuntimeVersion``, Apple ID variant ``$appleIdVariant``).",
        '',
        '## Upstream Project',
        '- **nekodrop** (' + $upstreamDisplay + '): https://github.com/zheznanohana/nekodrop (GPL-2.0)',
        '',
        '## Included Open-Source Components & Firmware Licenses',
        '- **awdld** (winawdl AWDL daemon): GPL-3.0',
        '- **winawdl / airdrop-engine**: MIT',
        '- **ForbiddenItlwm / devourer**: GPL-2.0',
        '- **mt76 / mt7925-connac3**: BSD-3-Clause / BSD-3-Clause-Clear',
        '- **Wintun** & vendor Wi-Fi firmware redistributables: see individual license texts in ``licenses/``.',
        ''
    )
    if ($licenseFiles.Count -gt 0) {
        $noticesLines += '## License Files Included in `licenses/`'
        $noticesLines += $licenseFiles
        $noticesLines += ''
    }
    [System.IO.File]::WriteAllText((Join-Path $stageRoot 'THIRD_PARTY_NOTICES.md'), ($noticesLines -join "`r`n"), (New-Object System.Text.UTF8Encoding $false))

    # Validate required runtime markers.
    $requiredMarkers = @(
        'NekoDropService.exe',
        'airdrop\engine.py',
        'driver\winawdl_regproxy.inf',
        'install-airdrop.ps1',
        'uninstall-airdrop.ps1',
        'restore.ps1',
        'manifest.json',
        'THIRD_PARTY_NOTICES.md',
        'licenses'
    )
    foreach ($marker in $requiredMarkers) {
        $markerPath = Join-Path $stageRoot $marker
        if (-not (Test-Path -LiteralPath $markerPath)) {
            throw "Required runtime marker missing from assembled bundle: $marker"
        }
    }

    # Run self-tests before archiving.
    $isWindowsHost = ([System.Environment]::OSVersion.Platform -eq [System.PlatformID]::Win32NT)
    if ($isWindowsHost) {
        $svcExe = Join-Path $stageRoot 'NekoDropService.exe'
        Write-Host 'Running NekoDropService.exe --selftest...'
        & $svcExe --selftest
        if ($LASTEXITCODE -ne 0) {
            throw "NekoDropService.exe --selftest failed with exit code $LASTEXITCODE."
        }
    }

    $psExe = if (Get-Command powershell.exe -ErrorAction SilentlyContinue) { 'powershell.exe' } else { 'pwsh' }
    foreach ($testScript in 'install-airdrop.ps1', 'uninstall-airdrop.ps1', 'restore.ps1') {
        $scriptPath = Join-Path $stageRoot $testScript
        Write-Host "Running $testScript -SelfTest..."
        & $psExe -NoProfile -ExecutionPolicy Bypass -File $scriptPath -SelfTest
        if ($LASTEXITCODE -ne 0) {
            throw "$testScript -SelfTest failed with exit code $LASTEXITCODE."
        }
    }

    if (Test-Path -LiteralPath $archivePath) { Remove-Item -LiteralPath $archivePath -Force }
    if (Test-Path -LiteralPath $checksumPath) { Remove-Item -LiteralPath $checksumPath -Force }

    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [System.IO.Compression.ZipFile]::CreateFromDirectory(
        $stageRoot,
        $archivePath,
        [System.IO.Compression.CompressionLevel]::Optimal,
        $false
    )
    if (-not (Test-Path -LiteralPath $archivePath -PathType Leaf)) {
        throw "Plugin archive was not created: $archivePath"
    }

    $hash = (Get-FileHash -LiteralPath $archivePath -Algorithm SHA256).Hash.ToLowerInvariant()
    "$hash  $archiveName" | Set-Content -LiteralPath $checksumPath -Encoding ascii
    $sizeBytes = (Get-Item -LiteralPath $archivePath).Length

    Write-Host "Plugin archive:  $archivePath"
    Write-Host "SHA-256 file:    $checksumPath"
    Write-Host "Size (bytes):    $sizeBytes"
    Write-Host "SHA-256:         $hash"
    Write-Host "AppleID variant: $appleIdVariant"
} finally {
    if (Test-Path -LiteralPath $workRoot) {
        Remove-Item -LiteralPath $workRoot -Recurse -Force -ErrorAction SilentlyContinue
    }
}
