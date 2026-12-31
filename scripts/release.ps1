param(
    [string]$Version = "",
    [string]$AirDropRuntimeSource = "",
    [string]$AirDropPluginZip = "",
    [string]$AirDropRuntimeVersion = "",
    [string]$AppleIDOverrideDir = "",
    [string]$ProcBridgePluginZip = "",
    [string]$ReleaseBaseUrl = "",
    [switch]$LiteOnly,
    [switch]$SkipSetup
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

$scriptRoot = Split-Path -Parent $PSCommandPath
$repositoryRoot = [System.IO.Path]::GetFullPath((Join-Path $scriptRoot ".."))
$distRoot = [System.IO.Path]::GetFullPath((Join-Path $repositoryRoot "dist"))

function Resolve-EnvFallback {
    param(
        [string]$ExplicitValue,
        [string[]]$EnvNames
    )
    if (-not [string]::IsNullOrWhiteSpace($ExplicitValue)) {
        return $ExplicitValue.Trim()
    }
    foreach ($name in $EnvNames) {
        $val = [System.Environment]::GetEnvironmentVariable($name)
        if (-not [string]::IsNullOrWhiteSpace($val)) {
            return $val.Trim()
        }
    }
    return ""
}

function Assert-SafeVersionComponent {
    param(
        [Parameter(Mandatory = $true)][string]$Value,
        [Parameter(Mandatory = $true)][string]$Label
    )
    if ([string]::IsNullOrWhiteSpace($Value) -or $Value -ne $Value.Trim()) {
        throw "$Label must be a non-empty safe file-name component without surrounding whitespace."
    }
    if ($Value.Length -gt 64 -or $Value -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]*$' -or $Value.Contains('..')) {
        throw "$Label contains unsafe characters or path traversal. Use 1-64 letters, digits, dots, underscores, or hyphens."
    }
    if ([System.IO.Path]::IsPathRooted($Value) -or [System.IO.Path]::GetFileName($Value) -ne $Value) {
        throw "$Label must be one safe file-name component, not a path."
    }
}

# Load decoupled brand metadata from root brand.json
$brandFile = Join-Path $repositoryRoot "brand.json"
$brandId = "prismdock"
$brandAppName = "PrismDock"
if (Test-Path -LiteralPath $brandFile -PathType Leaf) {
    $brandJson = Get-Content -LiteralPath $brandFile -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($brandJson.id) { $brandId = "$($brandJson.id)".Trim().ToLowerInvariant() }
    if ($brandJson.app_name) { $brandAppName = "$($brandJson.app_name)".Trim() }
}
Assert-SafeVersionComponent -Value $brandId -Label "BrandID"
$mainExeName = "$brandId.exe"
$serviceExeName = "prismdock-service.exe"

# Load PrismFlow plugin brand metadata from plugins/ProcBridge/brand.json
$pfBrandId = "prismflow"
$pfAppName = "PrismFlow"
$pfBrandFile = Join-Path $repositoryRoot "plugins\ProcBridge\brand.json"
if (Test-Path -LiteralPath $pfBrandFile -PathType Leaf) {
    $pfJson = Get-Content -LiteralPath $pfBrandFile -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($pfJson.id) { $pfBrandId = "$($pfJson.id)".Trim().ToLowerInvariant() }
    if ($pfJson.app_name) { $pfAppName = "$($pfJson.app_name)".Trim() }
}
Assert-SafeVersionComponent -Value $pfBrandId -Label "PrismFlowBrandID"

$Version = Resolve-EnvFallback -ExplicitValue $Version -EnvNames @("PRISMDOCK_VERSION", "LOCALBRIDGE_VERSION", "VERSION")
if ([string]::IsNullOrWhiteSpace($Version)) {
    throw "Version is required. Set environment variable PRISMDOCK_VERSION / LOCALBRIDGE_VERSION (or VERSION), or pass -Version <version>."
}
Assert-SafeVersionComponent -Value $Version -Label "Version"

$AirDropRuntimeSource = Resolve-EnvFallback -ExplicitValue $AirDropRuntimeSource -EnvNames @("LOCALBRIDGE_AIRDROP_RUNTIME_SOURCE", "AIRDROP_RUNTIME_SOURCE")
$AirDropPluginZip = Resolve-EnvFallback -ExplicitValue $AirDropPluginZip -EnvNames @("LOCALBRIDGE_AIRDROP_PLUGIN_ZIP", "AIRDROP_PLUGIN_ZIP")
$AirDropRuntimeVersion = Resolve-EnvFallback -ExplicitValue $AirDropRuntimeVersion -EnvNames @("LOCALBRIDGE_AIRDROP_RUNTIME_VERSION", "AIRDROP_RUNTIME_VERSION")
$AppleIDOverrideDir = Resolve-EnvFallback -ExplicitValue $AppleIDOverrideDir -EnvNames @("LOCALBRIDGE_APPLEID_OVERRIDE_DIR", "APPLEID_OVERRIDE_DIR")
$ReleaseBaseUrl = Resolve-EnvFallback -ExplicitValue $ReleaseBaseUrl -EnvNames @("LOCALBRIDGE_RELEASE_BASE_URL", "RELEASE_BASE_URL")

$hasRuntimeSource = -not [string]::IsNullOrWhiteSpace($AirDropRuntimeSource)
$hasPluginZip = -not [string]::IsNullOrWhiteSpace($AirDropPluginZip)
if ($hasRuntimeSource -and $hasPluginZip) {
    throw "-AirDropRuntimeSource and -AirDropPluginZip (or their env vars) cannot be specified together."
}

$buildFullAndManifest = -not $LiteOnly.IsPresent
if ($buildFullAndManifest -and -not $hasRuntimeSource -and -not $hasPluginZip) {
    $discoveredZip = $null
    if (Test-Path -LiteralPath $distRoot -PathType Container) {
        $airdropPatterns = @(
            "$brandId-plugin-airdrop-*-win-x64.zip",
            "localbridge-plugin-airdrop-*-win-x64.zip"
        )
        if (-not [string]::IsNullOrWhiteSpace($AirDropRuntimeVersion)) {
            foreach ($prefix in @($brandId, "localbridge")) {
                $exactCandidate = Join-Path $distRoot "$prefix-plugin-airdrop-$AirDropRuntimeVersion-win-x64.zip"
                if (Test-Path -LiteralPath $exactCandidate -PathType Leaf) {
                    $discoveredZip = Get-Item -LiteralPath $exactCandidate
                    break
                }
            }
        }
        if ($null -eq $discoveredZip) {
            foreach ($pat in $airdropPatterns) {
                $found = Get-ChildItem -LiteralPath $distRoot -Filter $pat -File -ErrorAction SilentlyContinue |
                    Sort-Object LastWriteTimeUtc -Descending |
                    Select-Object -First 1
                if ($null -ne $found) {
                    $discoveredZip = $found
                    break
                }
            }
        }
    }
    if ($null -ne $discoveredZip) {
        $AirDropPluginZip = $discoveredZip.FullName
        $hasPluginZip = $true
        Write-Host "Auto-discovered AirDrop plugin archive: $AirDropPluginZip"
    } else {
        throw "Full release requires plugin runtime input, but neither AirDropRuntimeSource nor AirDropPluginZip was provided (and no $brandId-plugin-airdrop-*-win-x64.zip was found in dist/)."
    }
}

if ($buildFullAndManifest) {
    $effectiveRuntimeVersion = if ([string]::IsNullOrWhiteSpace($AirDropRuntimeVersion)) { $Version } else { $AirDropRuntimeVersion.Trim() }
    Assert-SafeVersionComponent -Value $effectiveRuntimeVersion -Label "AirDropRuntimeVersion"

    $effectiveReleaseBaseUrl = if ([string]::IsNullOrWhiteSpace($ReleaseBaseUrl)) {
        "https://github.com/XyUFlaW1eSs/LocalBridge/releases/download/$Version"
    } else {
        $ReleaseBaseUrl.Trim().TrimEnd('/')
    }
    if ($effectiveReleaseBaseUrl -notmatch '^https://[^\s]+$') {
        throw "ReleaseBaseUrl must be a valid https:// URL: $effectiveReleaseBaseUrl"
    }
}

$releaseName = "$brandId-$Version"
$archiveName = "$releaseName.zip"
$checksumName = "$archiveName.sha256"
$releaseRoot = [System.IO.Path]::GetFullPath((Join-Path $distRoot $releaseName))
$archive = [System.IO.Path]::GetFullPath((Join-Path $distRoot $archiveName))
$checksum = [System.IO.Path]::GetFullPath((Join-Path $distRoot $checksumName))

function Assert-ExactDistTarget {
    param(
        [Parameter(Mandatory = $true)][string]$Path,
        [Parameter(Mandatory = $true)][string]$ExpectedLeaf
    )

    $fullPath = [System.IO.Path]::GetFullPath($Path)
    $parent = [System.IO.Directory]::GetParent($fullPath)
    if ($null -eq $parent -or
        -not [string]::Equals($parent.FullName, $distRoot, [System.StringComparison]::OrdinalIgnoreCase) -or
        -not [string]::Equals([System.IO.Path]::GetFileName($fullPath), $ExpectedLeaf, [System.StringComparison]::Ordinal)) {
        throw "Refusing unsafe release target outside the exact repository dist path."
    }
    return $fullPath
}

function Remove-CleanDistDirectory {
    param(
        [Parameter(Mandatory = $true)][string]$DirPath,
        [Parameter(Mandatory = $true)][string]$ExpectedLeaf
    )
    $validated = Assert-ExactDistTarget $DirPath $ExpectedLeaf
    if (Test-Path -LiteralPath $validated) {
        $item = Get-Item -LiteralPath $validated -Force
        if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
            throw "Refusing to recursively remove a release target that is a reparse point: $validated"
        }
        if (-not $item.PSIsContainer) {
            throw "Release directory target exists but is not a directory: $validated"
        }
        Remove-Item -LiteralPath $validated -Recurse -Force
    }
    return $validated
}

function Remove-CleanDistFile {
    param(
        [Parameter(Mandatory = $true)][string]$FilePath,
        [Parameter(Mandatory = $true)][string]$ExpectedLeaf
    )
    $validated = Assert-ExactDistTarget $FilePath $ExpectedLeaf
    if (Test-Path -LiteralPath $validated) {
        if (-not (Test-Path -LiteralPath $validated -PathType Leaf)) {
            throw "Release file target exists but is not a regular file: $validated"
        }
        Remove-Item -LiteralPath $validated -Force
    }
    return $validated
}

function Expand-ZipSafely {
    param(
        [Parameter(Mandatory = $true)][string]$ZipPath,
        [Parameter(Mandatory = $true)][string]$DestDir
    )
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $destFull = [System.IO.Path]::GetFullPath($DestDir).TrimEnd('\', '/') + [System.IO.Path]::DirectorySeparatorChar
    $zip = [System.IO.Compression.ZipFile]::OpenRead($ZipPath)
    try {
        foreach ($entry in $zip.Entries) {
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
        $zip.Dispose()
    }
}

function New-SetupInstaller {
    param(
        [Parameter(Mandatory = $true)][string]$StubExePath,
        [Parameter(Mandatory = $true)][string]$SourceDir,
        [Parameter(Mandatory = $true)][string]$Variant,
        [Parameter(Mandatory = $true)][string]$OutputExePath
    )
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $stubBytes = (Get-Item -LiteralPath $StubExePath).Length
    $tempPayloadZip = [System.IO.Path]::Combine([System.IO.Path]::GetTempPath(), "prismdock-setup-payload-$Variant-$([guid]::NewGuid().ToString('N')).zip")
    try {
        [System.IO.Compression.ZipFile]::CreateFromDirectory(
            $SourceDir,
            $tempPayloadZip,
            [System.IO.Compression.CompressionLevel]::Optimal,
            $false
        )
        # Inject setup-meta.json into payload zip so the self-extracting installer knows stub size & metadata.
        $metaObj = [ordered]@{
            app_name    = $brandAppName
            brand_id    = $brandId
            version     = $Version
            variant     = $Variant
            main_exe    = $mainExeName
            service_exe = $serviceExeName
            stub_bytes  = [int64]$stubBytes
        }
        $metaJson = $metaObj | ConvertTo-Json -Depth 4
        $zip = [System.IO.Compression.ZipFile]::Open($tempPayloadZip, [System.IO.Compression.ZipArchiveMode]::Update)
        try {
            $entry = $zip.CreateEntry("setup-meta.json")
            $writer = New-Object System.IO.StreamWriter($entry.Open(), (New-Object System.Text.UTF8Encoding $false))
            $writer.Write($metaJson)
            $writer.Dispose()
        } finally {
            $zip.Dispose()
        }

        $outStream = [System.IO.File]::Open($OutputExePath, [System.IO.FileMode]::Create, [System.IO.FileAccess]::Write)
        try {
            $stubStream = [System.IO.File]::OpenRead($StubExePath)
            try { $stubStream.CopyTo($outStream) } finally { $stubStream.Dispose() }
            $zipStream = [System.IO.File]::OpenRead($tempPayloadZip)
            try { $zipStream.CopyTo($outStream) } finally { $zipStream.Dispose() }
        } finally {
            $outStream.Dispose()
        }
    } finally {
        if (Test-Path -LiteralPath $tempPayloadZip) {
            Remove-Item -LiteralPath $tempPayloadZip -Force -ErrorAction SilentlyContinue
        }
    }
}

if (-not (Test-Path -LiteralPath $distRoot -PathType Container)) {
    New-Item -ItemType Directory -Path $distRoot -Force | Out-Null
}

$releaseRoot = Remove-CleanDistDirectory -DirPath $releaseRoot -ExpectedLeaf $releaseName
$archive = Remove-CleanDistFile -FilePath $archive -ExpectedLeaf $archiveName
$checksum = Remove-CleanDistFile -FilePath $checksum -ExpectedLeaf $checksumName

New-Item -ItemType Directory -Path $releaseRoot | Out-Null

$buildScript = Join-Path $scriptRoot "build.ps1"
$releaseExecutable = Join-Path $releaseRoot $mainExeName
& $buildScript -Output $releaseExecutable -Version $Version -HideConsole
if (-not (Test-Path -LiteralPath $releaseExecutable -PathType Leaf)) {
    throw "Release executable was not created: $releaseExecutable"
}
$serviceExecutable = Join-Path $releaseRoot $serviceExeName
if (-not (Test-Path -LiteralPath $serviceExecutable -PathType Leaf)) {
    throw "Release privilege service executable was not created: $serviceExecutable"
}

# Build pure-Go graphical Setup stub once
$setupStubPath = $null
if (-not $SkipSetup) {
    $setupStubPath = Join-Path $distRoot "$brandId-setup-stub.exe"
    $setupLdflags = "-s -w -H=windowsgui -X github.com/XyUFlaW1eSs/LocalBridge/internal/version.Value=$Version"
    Push-Location $repositoryRoot
    try {
        & go build -buildvcs=false -trimpath -ldflags $setupLdflags -o $setupStubPath ./cmd/prismdock-setup
        if ($LASTEXITCODE -ne 0) {
            throw "Failed to compile prismdock-setup stub."
        }
    } finally {
        Pop-Location
    }
}

$packageFiles = @(
    @{ Source = (Join-Path $repositoryRoot "brand.json"); Destination = (Join-Path $releaseRoot "brand.json") },
    @{ Source = (Join-Path $repositoryRoot "configs\config.release.yaml"); Destination = (Join-Path $releaseRoot "config.yaml") },
    @{ Source = (Join-Path $repositoryRoot "configs\config.example.yaml"); Destination = (Join-Path $releaseRoot "config.example.yaml") },
    @{ Source = (Join-Path $repositoryRoot "README.md"); Destination = (Join-Path $releaseRoot "README.md") },
    @{ Source = (Join-Path $repositoryRoot "docs\README.zh-CN.md"); Destination = (Join-Path $releaseRoot "README.zh-CN.md") },
    @{ Source = (Join-Path $repositoryRoot "LICENSE"); Destination = (Join-Path $releaseRoot "LICENSE") }
)
foreach ($packageFile in $packageFiles) {
    if (-not (Test-Path -LiteralPath $packageFile.Source -PathType Leaf)) {
        throw "Required release input is missing: $($packageFile.Source)"
    }
    Copy-Item -LiteralPath $packageFile.Source -Destination $packageFile.Destination
}

$packageScripts = Join-Path $releaseRoot "scripts"
New-Item -ItemType Directory -Path $packageScripts | Out-Null
Copy-Item -LiteralPath (Join-Path $scriptRoot "run.ps1") -Destination (Join-Path $packageScripts "run.ps1")

$shortcutSource = Join-Path $repositoryRoot "docs\shortcut"
if (-not (Test-Path -LiteralPath $shortcutSource -PathType Container)) {
    throw "Required shortcut directory is missing: $shortcutSource"
}
$shortcutDestination = Join-Path $releaseRoot "shortcut"
New-Item -ItemType Directory -Path $shortcutDestination | Out-Null
$shortcutFiles = @(
    "README.md",
    "README.zh-CN.md",
    "pull-clipboard.response.json",
    "push-clipboard.request.json"
)
foreach ($shortcutFile in $shortcutFiles) {
    $source = Join-Path $shortcutSource $shortcutFile
    if (-not (Test-Path -LiteralPath $source -PathType Leaf)) {
        throw "Required shortcut release input is missing: $source"
    }
    Copy-Item -LiteralPath $source -Destination (Join-Path $shortcutDestination $shortcutFile)
}

$allowedFiles = @(
    "brand.json",
    "config.yaml",
    "config.example.yaml",
    "LICENSE",
    $mainExeName,
    $serviceExeName,
    "README.md",
    "README.zh-CN.md",
    "scripts/run.ps1"
)
$allowedFiles += $shortcutFiles | ForEach-Object { "shortcut/$_" }
$actualFiles = @(Get-ChildItem -LiteralPath $releaseRoot -Recurse -File | ForEach-Object {
    $_.FullName.Substring($releaseRoot.Length).TrimStart('\', '/').Replace('\', '/')
})
$unexpectedFiles = @($actualFiles | Where-Object { $_ -notin $allowedFiles })
$missingFiles = @($allowedFiles | Where-Object { $_ -notin $actualFiles })
if ($unexpectedFiles.Count -ne 0 -or $missingFiles.Count -ne 0) {
    throw "Release package whitelist validation failed. Unexpected: $($unexpectedFiles -join ', '); missing: $($missingFiles -join ', ')."
}

Add-Type -AssemblyName System.IO.Compression.FileSystem
[System.IO.Compression.ZipFile]::CreateFromDirectory(
    $releaseRoot,
    $archive,
    [System.IO.Compression.CompressionLevel]::Optimal,
    $false
)
if (-not (Test-Path -LiteralPath $archive -PathType Leaf)) {
    throw "Release archive was not created: $archive"
}
$hash = (Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash.ToLowerInvariant()
"$hash  $archiveName" | Set-Content -LiteralPath $checksum -Encoding ascii

Write-Host "Release directory (Lite): $releaseRoot"
Write-Host "Release archive (Lite):   $archive"
Write-Host "SHA-256 file (Lite):      $checksum"

if (-not $SkipSetup -and $null -ne $setupStubPath) {
    $liteSetupName = "$brandAppName-Setup-$Version-lite-win-x64.exe"
    $liteSetupPath = Remove-CleanDistFile -FilePath (Join-Path $distRoot $liteSetupName) -ExpectedLeaf $liteSetupName
    $liteSetupSha = Remove-CleanDistFile -FilePath (Join-Path $distRoot "$liteSetupName.sha256") -ExpectedLeaf "$liteSetupName.sha256"
    New-SetupInstaller -StubExePath $setupStubPath -SourceDir $releaseRoot -Variant "lite" -OutputExePath $liteSetupPath
    $liteSetupHash = (Get-FileHash -LiteralPath $liteSetupPath -Algorithm SHA256).Hash.ToLowerInvariant()
    "$liteSetupHash  $liteSetupName" | Set-Content -LiteralPath $liteSetupSha -Encoding ascii
    Write-Host "Setup installer (Lite):   $liteSetupPath"
}

if ($buildFullAndManifest) {
    $pluginAssetName = "$brandId-plugin-airdrop-$effectiveRuntimeVersion-win-x64.zip"
    $pluginChecksumName = "$pluginAssetName.sha256"
    $pluginAssetPath = Assert-ExactDistTarget (Join-Path $distRoot $pluginAssetName) $pluginAssetName
    $pluginChecksumPath = Assert-ExactDistTarget (Join-Path $distRoot $pluginChecksumName) $pluginChecksumName

    if ($hasRuntimeSource) {
        $resolvedSource = if ([System.IO.Path]::IsPathRooted($AirDropRuntimeSource)) {
            [System.IO.Path]::GetFullPath($AirDropRuntimeSource)
        } else {
            [System.IO.Path]::GetFullPath((Join-Path $repositoryRoot $AirDropRuntimeSource))
        }
        if (-not (Test-Path -LiteralPath $resolvedSource)) {
            throw "AirDropRuntimeSource does not exist: $resolvedSource"
        }
        $bundleScript = Join-Path $scriptRoot "bundle-airdrop-runtime.ps1"
        if (-not (Test-Path -LiteralPath $bundleScript -PathType Leaf)) {
            throw "Required bundle script is missing: $bundleScript"
        }
        $bundleParams = @{
            RuntimeVersion = $effectiveRuntimeVersion
            OutputDir      = $distRoot
        }
        if (-not [string]::IsNullOrWhiteSpace($AppleIDOverrideDir)) {
            $bundleParams.AppleIDOverrideDir = $AppleIDOverrideDir
        }
        if (Test-Path -LiteralPath $resolvedSource -PathType Container) {
            $bundleParams.SourceDir = $resolvedSource
        } elseif ($resolvedSource -match '(?i)\.zip$') {
            $bundleParams.UpstreamZip = $resolvedSource
        } elseif ($resolvedSource -match '(?i)\.exe$') {
            $bundleParams.UpstreamSetupExe = $resolvedSource
        } else {
            throw "AirDropRuntimeSource must be a directory, .zip archive, or Inno Setup .exe: $resolvedSource"
        }
        & $bundleScript @bundleParams
    } else {
        $resolvedPluginZip = if ([System.IO.Path]::IsPathRooted($AirDropPluginZip)) {
            [System.IO.Path]::GetFullPath($AirDropPluginZip)
        } else {
            [System.IO.Path]::GetFullPath((Join-Path $repositoryRoot $AirDropPluginZip))
        }
        if (-not (Test-Path -LiteralPath $resolvedPluginZip -PathType Leaf)) {
            throw "AirDropPluginZip does not exist: $resolvedPluginZip"
        }
        if (-not [string]::Equals($resolvedPluginZip, $pluginAssetPath, [System.StringComparison]::OrdinalIgnoreCase)) {
            Copy-Item -LiteralPath $resolvedPluginZip -Destination $pluginAssetPath -Force
        }
        $pluginHashTmp = (Get-FileHash -LiteralPath $pluginAssetPath -Algorithm SHA256).Hash.ToLowerInvariant()
        "$pluginHashTmp  $pluginAssetName" | Set-Content -LiteralPath $pluginChecksumPath -Encoding ascii
    }

    if (-not (Test-Path -LiteralPath $pluginAssetPath -PathType Leaf)) {
        throw "AirDrop plugin archive was not created: $pluginAssetPath"
    }
    $pluginHash = (Get-FileHash -LiteralPath $pluginAssetPath -Algorithm SHA256).Hash.ToLowerInvariant()
    $pluginSize = (Get-Item -LiteralPath $pluginAssetPath).Length

    $fullName = "$brandId-$Version-full"
    $fullArchiveName = "$fullName.zip"
    $fullChecksumName = "$fullArchiveName.sha256"
    $fullRoot = Remove-CleanDistDirectory -DirPath (Join-Path $distRoot $fullName) -ExpectedLeaf $fullName
    $fullArchive = Remove-CleanDistFile -FilePath (Join-Path $distRoot $fullArchiveName) -ExpectedLeaf $fullArchiveName
    $fullChecksum = Remove-CleanDistFile -FilePath (Join-Path $distRoot $fullChecksumName) -ExpectedLeaf $fullChecksumName

    New-Item -ItemType Directory -Path $fullRoot | Out-Null
    foreach ($liteItem in @(Get-ChildItem -LiteralPath $releaseRoot -Force)) {
        Copy-Item -LiteralPath $liteItem.FullName -Destination (Join-Path $fullRoot $liteItem.Name) -Recurse -Force
    }

    $airdropDest = Join-Path $fullRoot "plugins\airdrop"
    New-Item -ItemType Directory -Path $airdropDest -Force | Out-Null
    Expand-ZipSafely -ZipPath $pluginAssetPath -DestDir $airdropDest

    # Bundle PrismFlow plugin archive (auto-build or auto-discover in dist/)
    $pbZipPath = Resolve-EnvFallback -ExplicitValue $ProcBridgePluginZip -EnvNames @("PRISMDOCK_PRISMFLOW_PLUGIN_ZIP", "LOCALBRIDGE_PROCBRIDGE_PLUGIN_ZIP", "PROCBRIDGE_PLUGIN_ZIP")
    if ([string]::IsNullOrWhiteSpace($pbZipPath)) {
        $pbPkgScript = Join-Path $repositoryRoot "plugins\ProcBridge\scripts\package.ps1"
        if (Test-Path -LiteralPath $pbPkgScript -PathType Leaf) {
            & $pbPkgScript -Version $Version
            $builtPBZip = Join-Path $repositoryRoot "plugins\ProcBridge\dist\$brandId-plugin-$pfBrandId-$Version-win-x64.zip"
            if (Test-Path -LiteralPath $builtPBZip -PathType Leaf) {
                $targetPBZip = Join-Path $distRoot (Split-Path -Leaf $builtPBZip)
                Copy-Item -LiteralPath $builtPBZip -Destination $targetPBZip -Force
                $pbSha = (Get-FileHash -LiteralPath $targetPBZip -Algorithm SHA256).Hash.ToLowerInvariant()
                "$pbSha  $(Split-Path -Leaf $targetPBZip)" | Set-Content -LiteralPath "$targetPBZip.sha256" -Encoding ascii
                $pbZipPath = $targetPBZip
            }
        }
    }
    if ([string]::IsNullOrWhiteSpace($pbZipPath) -and (Test-Path -LiteralPath $distRoot -PathType Container)) {
        $discoveredPB = Get-ChildItem -LiteralPath $distRoot -Filter "$brandId-plugin-$pfBrandId-*-win-x64.zip" -File -ErrorAction SilentlyContinue |
            Sort-Object LastWriteTimeUtc -Descending |
            Select-Object -First 1
        if ($null -ne $discoveredPB) {
            $pbZipPath = $discoveredPB.FullName
            Write-Host "Auto-discovered $pfAppName plugin archive: $pbZipPath"
        }
    }
    $pbManifestEntry = $null
    if (-not [string]::IsNullOrWhiteSpace($pbZipPath) -and (Test-Path -LiteralPath $pbZipPath -PathType Leaf)) {
        $pbItem = Get-Item -LiteralPath $pbZipPath
        $pbDest = Join-Path $fullRoot "plugins\$pfBrandId"
        New-Item -ItemType Directory -Path $pbDest -Force | Out-Null
        Expand-ZipSafely -ZipPath $pbItem.FullName -DestDir $pbDest
        $pbHash = (Get-FileHash -LiteralPath $pbItem.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
        $pbVer = $Version
        if ($pbItem.Name -match "^$([regex]::Escape($brandId))-plugin-$([regex]::Escape($pfBrandId))-(.+)-win-x64\.zip$") {
            $pbVer = $Matches[1]
        }
        $pbManifestEntry = [ordered]@{
            id              = "procbridge"
            name            = $pfAppName
            display_name    = $pfAppName
            category        = "network"
            description     = "Lightweight Windows per-process transparent proxy (WinDivert + Fake-IP DNS + SNI) for Clash without TUN mode."
            runtime_kind    = "sidecar_binary"
            version         = $pbVer
            min_app_version = "0.4.0"
            asset_name      = $pbItem.Name
            download_url    = "$effectiveReleaseBaseUrl/$($pbItem.Name)"
            size_bytes      = [int64]$pbItem.Length
            sha256          = $pbHash
            upstream_source = "https://github.com/basil00/WinDivert/releases"
            license         = "MIT / LGPL-3.0 (WinDivert Sidecar)"
            tags            = @("proxy", "process", "clash", "windivert")
        }
    }

    $pluginNotices = Join-Path $airdropDest "THIRD_PARTY_NOTICES.md"
    if (-not (Test-Path -LiteralPath $pluginNotices -PathType Leaf)) {
        throw "AirDrop plugin archive is missing THIRD_PARTY_NOTICES.md."
    }
    Copy-Item -LiteralPath $pluginNotices -Destination (Join-Path $fullRoot "THIRD_PARTY_NOTICES.md") -Force

    foreach ($coreFile in $allowedFiles) {
        $corePath = Join-Path $fullRoot ($coreFile.Replace('/', [System.IO.Path]::DirectorySeparatorChar))
        if (-not (Test-Path -LiteralPath $corePath -PathType Leaf)) {
            throw "Full release validation failed; missing core file: $coreFile"
        }
    }
    foreach ($marker in @(
        "NekoDropService.exe",
        "airdrop\engine.py",
        "driver\winawdl_regproxy.inf",
        "install-airdrop.ps1",
        "uninstall-airdrop.ps1",
        "restore.ps1",
        "manifest.json",
        "THIRD_PARTY_NOTICES.md",
        "licenses"
    )) {
        $markerPath = Join-Path $airdropDest $marker
        if (-not (Test-Path -LiteralPath $markerPath)) {
            throw "Full release validation failed; missing AirDrop marker: plugins/airdrop/$marker"
        }
    }

    $appleIdVariant = "upstream"
    $pluginManifestPath = Join-Path $airdropDest "manifest.json"
    try {
        $pm = Get-Content -LiteralPath $pluginManifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
        if ($pm -and $pm.PSObject.Properties['appleid_variant'] -and $pm.appleid_variant) {
            $appleIdVariant = "$($pm.appleid_variant)"
        }
    } catch { }

    [System.IO.Compression.ZipFile]::CreateFromDirectory(
        $fullRoot,
        $fullArchive,
        [System.IO.Compression.CompressionLevel]::Optimal,
        $false
    )
    if (-not (Test-Path -LiteralPath $fullArchive -PathType Leaf)) {
        throw "Full release archive was not created: $fullArchive"
    }
    $fullHash = (Get-FileHash -LiteralPath $fullArchive -Algorithm SHA256).Hash.ToLowerInvariant()
    "$fullHash  $fullArchiveName" | Set-Content -LiteralPath $fullChecksum -Encoding ascii

    if (-not $SkipSetup -and $null -ne $setupStubPath) {
        $fullSetupName = "$brandAppName-Setup-$Version-full-win-x64.exe"
        $fullSetupPath = Remove-CleanDistFile -FilePath (Join-Path $distRoot $fullSetupName) -ExpectedLeaf $fullSetupName
        $fullSetupSha = Remove-CleanDistFile -FilePath (Join-Path $distRoot "$fullSetupName.sha256") -ExpectedLeaf "$fullSetupName.sha256"
        New-SetupInstaller -StubExePath $setupStubPath -SourceDir $fullRoot -Variant "full" -OutputExePath $fullSetupPath
        $fullSetupHash = (Get-FileHash -LiteralPath $fullSetupPath -Algorithm SHA256).Hash.ToLowerInvariant()
        "$fullSetupHash  $fullSetupName" | Set-Content -LiteralPath $fullSetupSha -Encoding ascii
        Write-Host "Setup installer (Full):   $fullSetupPath"
    }

    $manifestLeaf = "plugins-manifest.json"
    $manifestPath = Remove-CleanDistFile -FilePath (Join-Path $distRoot $manifestLeaf) -ExpectedLeaf $manifestLeaf
    $displayNameCn = "$([char]0x9694)$([char]0x7A7A)$([char]0x6295)$([char]0x9001)"
    $manifestObj = [ordered]@{
        schema_version = 1
        generated_at   = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
        app_version    = $Version
        plugins        = [ordered]@{
            airdrop = [ordered]@{
                id              = "airdrop"
                name            = "AirDrop"
                display_name    = "AirDrop $displayNameCn"
                category        = "file-transfer"
                description     = "Apple AirDrop sidecar runtime for Windows (NekoDropService, AWDL daemon, and register-proxy driver)."
                runtime_kind    = "sidecar_service"
                version         = $effectiveRuntimeVersion
                min_app_version = "0.3.0"
                asset_name      = $pluginAssetName
                download_url    = "$effectiveReleaseBaseUrl/$pluginAssetName"
                size_bytes      = [int64]$pluginSize
                sha256          = $pluginHash
                upstream_source = "https://github.com/zheznanohana/nekodrop"
                license         = "GPL-2.0 / GPL-3.0 / MIT"
                appleid_variant = $appleIdVariant
                tags            = @("apple", "awdl", "airdrop")
            }
        }
    }
    if ($null -ne $pbManifestEntry) {
        $manifestObj.plugins["procbridge"] = $pbManifestEntry
    }
    $manifestJson = $manifestObj | ConvertTo-Json -Depth 6
    [System.IO.File]::WriteAllText($manifestPath, $manifestJson, (New-Object System.Text.UTF8Encoding $false))

    Write-Host "Release directory (Full): $fullRoot"
    Write-Host "Release archive (Full):   $fullArchive"
    Write-Host "SHA-256 file (Full):      $fullChecksum"
    Write-Host "Plugin archive:           $pluginAssetPath"
    Write-Host "Plugin SHA-256:           $pluginChecksumPath"
    Write-Host "Plugins manifest:         $manifestPath"
}

if ($null -ne $setupStubPath -and (Test-Path -LiteralPath $setupStubPath)) {
    Remove-Item -LiteralPath $setupStubPath -Force -ErrorAction SilentlyContinue
}
