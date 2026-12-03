param(
    [string]$Output = "dist\localbridge.exe",
    [string]$Version = "dev",
    [ValidateSet("amd64", "arm64", "386")]
    [string]$Arch = "amd64",
    [switch]$HideConsole,
    [switch]$SkipTests,
    [switch]$WriteChecksum
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

$scriptRoot = Split-Path -Parent $PSCommandPath
$repositoryRoot = [System.IO.Path]::GetFullPath((Join-Path $scriptRoot ".."))
$testScript = Join-Path $scriptRoot "test.ps1"

if ([string]::IsNullOrWhiteSpace($Output)) {
    throw "Output path must not be empty."
}
if ($Output.EndsWith("\") -or $Output.EndsWith("/")) {
    throw "Output path must specify a file path, not a directory: $Output"
}

if ([System.IO.Path]::IsPathRooted($Output)) {
    $outputPath = [System.IO.Path]::GetFullPath($Output)
} else {
    $outputPath = [System.IO.Path]::GetFullPath((Join-Path $repositoryRoot $Output))
}

if (Test-Path -LiteralPath $outputPath -PathType Container) {
    throw "Output path points to an existing directory: $outputPath"
}

$outputDirectory = Split-Path -Parent $outputPath
if ([string]::IsNullOrWhiteSpace($outputDirectory)) {
    throw "Unable to determine parent directory for output path: $outputPath"
}
if (Test-Path -LiteralPath $outputDirectory -PathType Leaf) {
    throw "Output parent path exists as a file: $outputDirectory"
}
if (-not (Test-Path -LiteralPath $outputDirectory -PathType Container)) {
    New-Item -ItemType Directory -Path $outputDirectory -Force | Out-Null
}

$effectiveVersion = "dev"
if (-not [string]::IsNullOrWhiteSpace($Version)) {
    if ($Version -match '[\s"''`]') {
        throw "Version must not contain whitespace or quote characters: $Version"
    }
    $effectiveVersion = $Version
}

function Invoke-NativeCommand {
    param(
        [Parameter(Mandatory = $true)][string]$Description,
        [Parameter(Mandatory = $true)][scriptblock]$Command
    )

    $global:LASTEXITCODE = 0
    & $Command
    if ($LASTEXITCODE -ne 0) {
        throw "$Description failed with exit code $LASTEXITCODE."
    }
}

$previousEnv = @{
    "CGO_ENABLED" = [System.Environment]::GetEnvironmentVariable("CGO_ENABLED", "Process")
    "GOOS"        = [System.Environment]::GetEnvironmentVariable("GOOS", "Process")
    "GOARCH"      = [System.Environment]::GetEnvironmentVariable("GOARCH", "Process")
}

Push-Location $repositoryRoot
try {
    if (-not $SkipTests) {
        if (-not (Test-Path -LiteralPath $testScript -PathType Leaf)) {
            throw "Required test script is missing: $testScript"
        }
        & $testScript
        Invoke-NativeCommand "go vet" { & go vet ./... }
    }

    $ldflagsParts = @("-s", "-w")
    if ($HideConsole) {
        $ldflagsParts += "-H=windowsgui"
    }
    if ($effectiveVersion -ne "dev") {
        $ldflagsParts += "-X github.com/XyUFlaW1eSs/LocalBridge/internal/version.Value=$effectiveVersion"
    }
    $ldflags = $ldflagsParts -join " "

    [System.Environment]::SetEnvironmentVariable("CGO_ENABLED", "0", "Process")
    [System.Environment]::SetEnvironmentVariable("GOOS", "windows", "Process")
    [System.Environment]::SetEnvironmentVariable("GOARCH", $Arch, "Process")

    Invoke-NativeCommand "go build" {
        & go build -buildvcs=false -trimpath -ldflags $ldflags -o $outputPath ./cmd/localbridge
    }
} finally {
    foreach ($entry in $previousEnv.GetEnumerator()) {
        if ($null -eq $entry.Value) {
            Remove-Item -LiteralPath "Env:$($entry.Key)" -ErrorAction SilentlyContinue
        } else {
            [System.Environment]::SetEnvironmentVariable($entry.Key, $entry.Value, "Process")
        }
    }
    Pop-Location
}

if (-not (Test-Path -LiteralPath $outputPath -PathType Leaf)) {
    throw "Packaged executable was not created: $outputPath"
}

$fileInfo = Get-Item -LiteralPath $outputPath
if ($fileInfo.Length -le 0) {
    throw "Packaged executable is empty: $outputPath"
}

$sizeBytes = $fileInfo.Length
$sizeMB = "{0:N2}" -f ($sizeBytes / 1MB)
$sha256 = (Get-FileHash -LiteralPath $outputPath -Algorithm SHA256).Hash.ToLowerInvariant()

$checksumPath = $null
if ($WriteChecksum) {
    $checksumPath = "$outputPath.sha256"
    "$sha256  $($fileInfo.Name)" | Set-Content -LiteralPath $checksumPath -Encoding ascii
}

if (-not $HideConsole -and $Arch -eq "amd64") {
    Invoke-NativeCommand "packaged executable -version check" {
        & $outputPath -version
    }
}

Write-Host "Output:   $outputPath"
Write-Host "Size:     $sizeBytes bytes ($sizeMB MB)"
Write-Host "Arch:     windows/$Arch"
Write-Host "Version:  $effectiveVersion"
Write-Host "SHA-256:  $sha256"
if ($null -ne $checksumPath) {
    Write-Host "Checksum: $checksumPath"
}
