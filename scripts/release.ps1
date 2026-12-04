param([string]$Version = "")

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

$scriptRoot = Split-Path -Parent $PSCommandPath
$repositoryRoot = [System.IO.Path]::GetFullPath((Join-Path $scriptRoot ".."))
$distRoot = [System.IO.Path]::GetFullPath((Join-Path $repositoryRoot "dist"))

if ([string]::IsNullOrWhiteSpace($Version) -or $Version -ne $Version.Trim()) {
    throw "Version must be a non-empty safe file-name component without surrounding whitespace."
}
if ($Version.Length -gt 64 -or $Version -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]*$' -or $Version.Contains('..')) {
    throw "Version contains unsafe characters or path traversal. Use 1-64 letters, digits, dots, underscores, or hyphens."
}
if ([System.IO.Path]::IsPathRooted($Version) -or [System.IO.Path]::GetFileName($Version) -ne $Version) {
    throw "Version must be one safe file-name component, not a path."
}

$releaseName = "localbridge-$Version"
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

$releaseRoot = Assert-ExactDistTarget $releaseRoot $releaseName
$archive = Assert-ExactDistTarget $archive $archiveName
$checksum = Assert-ExactDistTarget $checksum $checksumName

if (-not (Test-Path -LiteralPath $distRoot -PathType Container)) {
    New-Item -ItemType Directory -Path $distRoot -Force | Out-Null
}

if (Test-Path -LiteralPath $releaseRoot) {
    $releaseItem = Get-Item -LiteralPath $releaseRoot -Force
    if (($releaseItem.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
        throw "Refusing to recursively remove a release target that is a reparse point: $releaseRoot"
    }
    if (-not $releaseItem.PSIsContainer) {
        throw "Release directory target exists but is not a directory: $releaseRoot"
    }
    $releaseRoot = Assert-ExactDistTarget $releaseRoot $releaseName
    Remove-Item -LiteralPath $releaseRoot -Recurse -Force
}
foreach ($fileTarget in @(
    @{ Path = $archive; Leaf = $archiveName },
    @{ Path = $checksum; Leaf = $checksumName }
)) {
    if (Test-Path -LiteralPath $fileTarget.Path) {
        $validatedFile = Assert-ExactDistTarget $fileTarget.Path $fileTarget.Leaf
        if (-not (Test-Path -LiteralPath $validatedFile -PathType Leaf)) {
            throw "Release file target exists but is not a regular file: $validatedFile"
        }
        Remove-Item -LiteralPath $validatedFile -Force
    }
}

New-Item -ItemType Directory -Path $releaseRoot | Out-Null

$buildScript = Join-Path $scriptRoot "build.ps1"
$releaseExecutable = Join-Path $releaseRoot "localbridge.exe"
& $buildScript -Output $releaseExecutable -Version $Version -HideConsole
if (-not (Test-Path -LiteralPath $releaseExecutable -PathType Leaf)) {
    throw "Release executable was not created: $releaseExecutable"
}

$packageFiles = @(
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
    "config.yaml",
    "config.example.yaml",
    "LICENSE",
    "localbridge.exe",
    "README.md",
    "README.zh-CN.md",
    "scripts/run.ps1"
)
$allowedFiles += $shortcutFiles | ForEach-Object { "shortcut/$_" }
$actualFiles = Get-ChildItem -LiteralPath $releaseRoot -Recurse -File | ForEach-Object {
    $_.FullName.Substring($releaseRoot.Length).TrimStart('\', '/').Replace('\', '/')
}
$unexpectedFiles = @($actualFiles | Where-Object { $_ -notin $allowedFiles })
$missingFiles = @($allowedFiles | Where-Object { $_ -notin $actualFiles })
if ($unexpectedFiles.Count -ne 0 -or $missingFiles.Count -ne 0) {
    throw "Release package whitelist validation failed. Unexpected: $($unexpectedFiles -join ', '); missing: $($missingFiles -join ', ')."
}

Compress-Archive -Path (Join-Path $releaseRoot "*") -DestinationPath $archive -Force
if (-not (Test-Path -LiteralPath $archive -PathType Leaf)) {
    throw "Release archive was not created: $archive"
}
$hash = (Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash.ToLowerInvariant()
"$hash  $archiveName" | Set-Content -LiteralPath $checksum -Encoding ascii

Write-Host "Release directory: $releaseRoot"
Write-Host "Release archive:   $archive"
Write-Host "SHA-256 file:      $checksum"
