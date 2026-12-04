param(
    [string]$Executable = "",
    [string]$Config = ""
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

$scriptRoot = Split-Path -Parent $PSCommandPath
$baseRoot = [System.IO.Path]::GetFullPath((Join-Path $scriptRoot ".."))
$repositoryMode = (Test-Path -LiteralPath (Join-Path $baseRoot "go.mod") -PathType Leaf) -and
    (Test-Path -LiteralPath (Join-Path $baseRoot "scripts\build.ps1") -PathType Leaf)

function Resolve-StablePath {
    param([Parameter(Mandatory = $true)][string]$Path)

    if ([System.IO.Path]::IsPathRooted($Path)) {
        return [System.IO.Path]::GetFullPath($Path)
    }
    return [System.IO.Path]::GetFullPath((Join-Path $baseRoot $Path))
}

if ([string]::IsNullOrWhiteSpace($Executable)) {
    if ($repositoryMode) {
        $Executable = Join-Path $baseRoot "dist\localbridge.exe"
    } else {
        $Executable = Join-Path $baseRoot "localbridge.exe"
    }
} else {
    $Executable = Resolve-StablePath $Executable
}

if (-not (Test-Path -LiteralPath $Executable -PathType Leaf)) {
    $mode = if ($repositoryMode) { "repository" } else { "release package" }
    throw "LocalBridge executable was not found for $mode mode: $Executable"
}

if ([string]::IsNullOrWhiteSpace($Config)) {
    if ($repositoryMode) {
        $configCandidates = @(
            (Join-Path $baseRoot "configs\config.yaml"),
            (Join-Path $baseRoot "configs\config.dev.yaml"),
            (Join-Path $baseRoot "configs\config.example.yaml")
        )
    } else {
        $configCandidates = @(
            (Join-Path $baseRoot "config.yaml"),
            (Join-Path $baseRoot "config.example.yaml")
        )
    }

    foreach ($candidate in $configCandidates) {
        if (Test-Path -LiteralPath $candidate -PathType Leaf) {
            $Config = $candidate
            break
        }
    }
} else {
    $Config = Resolve-StablePath $Config
}

if ([string]::IsNullOrWhiteSpace($Config) -or -not (Test-Path -LiteralPath $Config -PathType Leaf)) {
    $mode = if ($repositoryMode) { "repository" } else { "release package" }
    throw "LocalBridge configuration was not found for $mode mode. Provide -Config with an existing file."
}

if ($repositoryMode) {
    Write-Host "Starting LocalBridge in the foreground. Logs are printed below. Press Ctrl+C to stop."
} else {
    Write-Host "Starting LocalBridge release GUI build (no console window)."
}
Write-Host "Executable: $Executable"
Write-Host "Config:     $Config"
Write-Host "Working dir: $baseRoot"

$applicationExitCode = 1
Push-Location $baseRoot
try {
    & $Executable -config $Config
    $applicationExitCode = $LASTEXITCODE
} finally {
    Pop-Location
}

exit $applicationExitCode
