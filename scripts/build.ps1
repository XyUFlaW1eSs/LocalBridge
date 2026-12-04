param(
    [string]$Output = "dist\localbridge.exe",
    [string]$Version = "dev"
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

$scriptRoot = Split-Path -Parent $PSCommandPath
$repositoryRoot = [System.IO.Path]::GetFullPath((Join-Path $scriptRoot ".."))
$testScript = Join-Path $scriptRoot "test.ps1"
$webRoot = Join-Path $repositoryRoot "web"
$webPackageJson = Join-Path $webRoot "package.json"

if ([string]::IsNullOrWhiteSpace($Output)) {
    throw "Build output must not be empty."
}

if ([System.IO.Path]::IsPathRooted($Output)) {
    $outputPath = [System.IO.Path]::GetFullPath($Output)
} else {
    $outputPath = [System.IO.Path]::GetFullPath((Join-Path $repositoryRoot $Output))
}

$outputDirectory = Split-Path -Parent $outputPath
if (-not (Test-Path -LiteralPath $outputDirectory -PathType Container)) {
    New-Item -ItemType Directory -Path $outputDirectory -Force | Out-Null
}

function Invoke-NativeCommand {
    param(
        [Parameter(Mandatory = $true)][string]$Description,
        [Parameter(Mandatory = $true)][scriptblock]$Command
    )

    & $Command
    if ($LASTEXITCODE -ne 0) {
        throw "$Description failed with exit code $LASTEXITCODE."
    }
}

Push-Location $repositoryRoot
try {
    if (Test-Path -LiteralPath $webPackageJson -PathType Leaf) {
        $npmCmd = Get-Command npm -ErrorAction SilentlyContinue
        if (-not $npmCmd) {
            throw "npm is required to build the web frontend in '$webRoot'."
        }

        $nodeModules = Join-Path $webRoot "node_modules"
        Push-Location $webRoot
        try {
            if (-not (Test-Path -LiteralPath $nodeModules -PathType Container)) {
                $lockFile = Join-Path $webRoot "package-lock.json"
                if (Test-Path -LiteralPath $lockFile -PathType Leaf) {
                    Invoke-NativeCommand "npm ci" { & npm ci }
                } else {
                    Invoke-NativeCommand "npm install" { & npm install }
                }
            }
            Invoke-NativeCommand "npm run build" { & npm run build }
        } finally {
            Pop-Location
        }
    }

    & $testScript

    Invoke-NativeCommand "go vet" { & go vet ./... }

    $ldflags = "-s -w"
    if (-not [string]::IsNullOrWhiteSpace($Version) -and $Version -ne "dev") {
        $ldflags = "$ldflags -X github.com/XyUFlaW1eSs/LocalBridge/internal/version.Value=$Version"
    }

    Invoke-NativeCommand "go build" {
        & go build -buildvcs=false -trimpath -ldflags $ldflags -o $outputPath ./cmd/localbridge
    }
} finally {
    Pop-Location
}

Write-Host "Built $outputPath"
