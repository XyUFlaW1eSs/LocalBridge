$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

$scriptRoot = Split-Path -Parent $PSCommandPath
$projRoot = [System.IO.Path]::GetFullPath((Join-Path $scriptRoot ".."))

Push-Location $projRoot
try {
    $env:CGO_ENABLED = "0"
    $unformatted = @(gofmt -l .)
    if ($unformatted.Count -gt 0) {
        throw "Unformatted Go files:`n$($unformatted -join "`n")"
    }
    & go vet ./...
    if ($LASTEXITCODE -ne 0) { throw "go vet failed with exit code $LASTEXITCODE" }

    & go test -count=1 ./...
    if ($LASTEXITCODE -ne 0) { throw "go test failed with exit code $LASTEXITCODE" }
    Write-Host "ProcBridge tests and vet passed."
} finally {
    Pop-Location
}
