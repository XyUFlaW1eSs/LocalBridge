# Uninstalls the LocalBridge AirDrop sidecar service, driver, certificate, firewall rules,
# and optionally deletes the runtime directory after restoring Windows Wi-Fi.
# -SelfTest runs non-elevated validation checks without modifying system state.
param(
    [string]$TargetDir = $PSScriptRoot,
    [switch]$DeleteFiles,
    [switch]$Force,
    [switch]$SelfTest
)

$ErrorActionPreference = 'Continue'

# Reset PSModulePath when Windows PowerShell 5.1 is launched from PowerShell 7 or LocalSystem
# so Microsoft.PowerShell.Security loads cleanly and Cert:\LocalMachine is accessible.
if ($PSVersionTable.PSEdition -eq 'Desktop') {
    $modulePaths = @()
    $myDocs = [Environment]::GetFolderPath('MyDocuments')
    if (-not [string]::IsNullOrWhiteSpace($myDocs)) {
        $modulePaths += (Join-Path $myDocs 'WindowsPowerShell\Modules')
    }
    if (-not [string]::IsNullOrWhiteSpace($env:ProgramFiles)) {
        $modulePaths += (Join-Path $env:ProgramFiles 'WindowsPowerShell\Modules')
    }
    if (-not [string]::IsNullOrWhiteSpace($PSHOME)) {
        $modulePaths += (Join-Path $PSHOME 'Modules')
    }
    $env:PSModulePath = $modulePaths -join ';'
}

$ServiceName = 'NekoDropService'
$CertSubject = 'CN=LocalBridge AirDrop driver (signed on this PC)'
$FirewallGroup = 'LocalBridge AirDrop'
$ManagedMarkerName = '.localbridge-managed.json'
$ProxyInfNames = @('winawdl_regproxy.inf', 'nekodrop_winusb.inf', 'nekodrop-wlan.inf')

function Test-IsReparsePoint([string]$Path) {
    if ([string]::IsNullOrWhiteSpace($Path)) { return $false }
    if (-not (Test-Path -LiteralPath $Path)) { return $false }
    try {
        $item = Get-Item -LiteralPath $Path -Force -ErrorAction Stop
        return (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0)
    } catch {
        return $true
    }
}

function Test-SafeTargetPath {
    param(
        [string]$Path,
        [scriptblock]$ReparseChecker = $null
    )

    if ([string]::IsNullOrWhiteSpace($Path)) {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = 'TargetDir must not be empty.' }
    }
    if ($Path.IndexOf([char]0) -ge 0) {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = 'TargetDir contains null bytes.' }
    }
    $trimmed = $Path.Trim()
    if ($trimmed.StartsWith('\\') -or $trimmed.StartsWith('//')) {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = 'UNC or device namespace paths are not allowed.' }
    }
    if ($trimmed -notmatch '^[A-Za-z]:\\') {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = 'TargetDir must be an absolute local drive path.' }
    }
    $segments = $trimmed -split '[\\/]+'
    foreach ($seg in $segments) {
        if ($seg -eq '..' -or $seg -eq '.') {
            return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = 'TargetDir must not contain relative traversal segments.' }
        }
    }
    try {
        $full = [IO.Path]::GetFullPath($trimmed).TrimEnd('\')
    } catch {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = "Invalid TargetDir: $($_.Exception.Message)" }
    }
    if ($full.Length -le 3 -or $full -match '^[A-Za-z]:$') {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = 'Drive root directories are not allowed.' }
    }

    if (-not $ReparseChecker) {
        $ReparseChecker = { param($p) Test-IsReparsePoint $p }
    }
    $probe = $full
    while ($probe -and $probe.Length -gt 3) {
        if (& $ReparseChecker $probe) {
            return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = "Refusing reparse point in path: $probe" }
        }
        $parent = Split-Path -Parent $probe
        if (-not $parent -or [string]::Equals($parent, $probe, [StringComparison]::OrdinalIgnoreCase)) { break }
        $probe = $parent.TrimEnd('\')
    }

    return [pscustomobject]@{ Valid = $true; FullPath = $full; Reason = '' }
}

function Get-ExecutableFromServicePath([string]$RawPath) {
    if ([string]::IsNullOrWhiteSpace($RawPath)) { return '' }
    $s = $RawPath.Trim()
    if ($s.StartsWith('"')) {
        $endQuote = $s.IndexOf('"', 1)
        if ($endQuote -gt 1) {
            $exe = $s.Substring(1, $endQuote - 1).Trim()
        } else {
            $exe = $s.Trim('"').Trim()
        }
    } elseif ($s -match '^(?i)(.+?\.exe)(?:\s|$)') {
        $exe = $Matches[1].Trim()
    } else {
        $exe = ($s -split '\s+')[0].Trim()
    }
    if (-not $exe) { return '' }
    try {
        return [IO.Path]::GetFullPath($exe)
    } catch {
        return $exe
    }
}

function Test-IsManagedAirDropDir([string]$Dir) {
    if ([string]::IsNullOrWhiteSpace($Dir)) { return $false }
    if (Test-Path -LiteralPath (Join-Path $Dir $ManagedMarkerName) -PathType Leaf) { return $true }
    $slashed = $Dir.Replace('\', '/').TrimEnd('/').ToLowerInvariant()
    return $slashed.EndsWith('/plugins/airdrop')
}

function Test-UninstallServiceOwnership {
    param(
        [string]$ServiceBinaryPath,
        [string]$TargetDirPath,
        [switch]$ForceUninstall,
        [scriptblock]$FileExists = $null
    )

    if (-not $FileExists) {
        $FileExists = { param($p) Test-Path -LiteralPath $p -PathType Leaf }
    }

    $expectedExe = [IO.Path]::GetFullPath((Join-Path $TargetDirPath 'NekoDropService.exe'))
    $currentExe = Get-ExecutableFromServicePath $ServiceBinaryPath
    if (-not $currentExe) {
        return [pscustomobject]@{ Allowed = $true; External = $false; ExistingExe = ''; Reason = 'NekoDropService is not registered.' }
    }
    if ([string]::Equals($currentExe, $expectedExe, [StringComparison]::OrdinalIgnoreCase)) {
        return [pscustomobject]@{ Allowed = $true; External = $false; ExistingExe = $currentExe; Reason = 'NekoDropService belongs to TargetDir.' }
    }
    if (-not (& $FileExists $currentExe)) {
        return [pscustomobject]@{ Allowed = $true; External = $false; ExistingExe = $currentExe; Reason = 'Registered NekoDropService binary no longer exists.' }
    }
    $existingDir = Split-Path -Parent $currentExe
    if (Test-IsManagedAirDropDir $existingDir) {
        return [pscustomobject]@{ Allowed = $true; External = $false; ExistingExe = $currentExe; Reason = 'Registered NekoDropService belongs to another LocalBridge/PrismDock managed directory.' }
    }
    if ($ForceUninstall) {
        return [pscustomobject]@{ Allowed = $true; External = $true; ExistingExe = $currentExe; Reason = 'Force flag specified; proceeding with external NekoDropService removal.' }
    }
    return [pscustomobject]@{
        Allowed = $false
        External = $true
        ExistingExe = $currentExe
        Reason = "Refusing to uninstall external NekoDropService at '$currentExe' (outside '$TargetDirPath'). Pass -Force to override."
    }
}

function Get-RegisteredServiceBinaryPath([string]$Name) {
    $scExe = Join-Path $env:SystemRoot 'System32\sc.exe'
    $lines = @(& $scExe qc $Name 2>$null)
    if ($LASTEXITCODE -ne 0) { return '' }
    foreach ($line in $lines) {
        if ("$line" -match '^\s*BINARY_PATH_NAME\s*:\s*(.+)$') {
            return $Matches[1].Trim()
        }
    }
    return ''
}

function Test-AirDropRuntimeDir([string]$Path) {
    $check = Test-SafeTargetPath $Path
    if (-not $check.Valid) { return $false }
    $full = $check.FullPath
    if (-not (Test-Path -LiteralPath $full -PathType Container)) { return $false }

    $hasService = Test-Path -LiteralPath (Join-Path $full 'NekoDropService.exe') -PathType Leaf
    $hasEngine = Test-Path -LiteralPath (Join-Path $full 'airdrop\engine.py') -PathType Leaf
    $hasScript = (Test-Path -LiteralPath (Join-Path $full 'install-airdrop.ps1') -PathType Leaf) -or
                 (Test-Path -LiteralPath (Join-Path $full 'uninstall-airdrop.ps1') -PathType Leaf) -or
                 (Test-Path -LiteralPath (Join-Path $full 'restore.ps1') -PathType Leaf)
    $hasManaged = Test-Path -LiteralPath (Join-Path $full $ManagedMarkerName) -PathType Leaf

    if ($hasService -and ($hasEngine -or $hasScript -or $hasManaged)) { return $true }
    if ($hasEngine -and $hasScript) { return $true }
    return $false
}

function Remove-SafeRuntimeTree([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) { return }
    $item = Get-Item -LiteralPath $Path -Force -ErrorAction Stop
    if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
        throw "Refusing reparse point: $Path"
    }
    if (-not $item.PSIsContainer) {
        Remove-Item -LiteralPath $Path -Force -ErrorAction Stop
        return
    }
    $bad = @()
    foreach ($child in @(Get-ChildItem -LiteralPath $Path -Force -ErrorAction Stop)) {
        try {
            if (($child.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
                throw "Refusing reparse point: $($child.FullName)"
            }
            if ($child.PSIsContainer) {
                Remove-SafeRuntimeTree -Path $child.FullName
            } else {
                Remove-Item -LiteralPath $child.FullName -Force -ErrorAction Stop
            }
        } catch {
            $bad += "$($child.FullName): $($_.Exception.Message)"
        }
    }
    if ($bad.Count -eq 0) {
        try {
            Remove-Item -LiteralPath $Path -Force -ErrorAction Stop
        } catch {
            $bad += "$($Path): $($_.Exception.Message)"
        }
    }
    if ($bad.Count -gt 0) {
        throw ($bad -join '; ')
    }
}

function Stop-TargetProcesses([string]$RootDir) {
    $root = [IO.Path]::GetFullPath($RootDir).TrimEnd('\') + '\'
    $byPath = $root.Length -gt 4 -and ((Test-Path -LiteralPath (Join-Path $root 'NekoDropService.exe')) -or (Test-Path -LiteralPath (Join-Path $root 'python\python.exe')))
    $ours = @(Get-Process nekodrop-radio, nekodrop-radio-rtl, nekodrop-radio-rtw89, nekodrop-radio-mt, nekodrop-radio-mtk, awdld, NekoDropService -ErrorAction SilentlyContinue)
    $ours += @(Get-Process -ErrorAction SilentlyContinue | Where-Object {
        try { $byPath -and $_.Path -and $_.Path.StartsWith($root, [StringComparison]::OrdinalIgnoreCase) } catch { $false }
    })
    $ours += @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
        $byPath -and $_.ProcessId -ne $PID -and $_.CommandLine -and
        $_.CommandLine.IndexOf($root.TrimEnd('\'), [StringComparison]::OrdinalIgnoreCase) -ge 0
    } | ForEach-Object { Get-Process -Id $_.ProcessId -ErrorAction SilentlyContinue })
    $ours = @($ours | Where-Object { $_ -and [int]$_.Id -ne $PID } | Sort-Object Id -Unique)
    $ours | Stop-Process -Force -ErrorAction SilentlyContinue
    $ours | ForEach-Object { try { $_.WaitForExit(10000) | Out-Null } catch { } }
}

function Get-AirDropDriverPackages {
    $ours = @()
    $store = $null
    try { $store = [xml](pnputil /enum-drivers /format xml 2>$null | Out-String) } catch { }
    if ($store -and $store.PnpUtil -and $store.PnpUtil.Driver) {
        $ours = @($store.PnpUtil.Driver | Where-Object {
            ($ProxyInfNames -contains [IO.Path]::GetFileName("$($_.OriginalName)".Trim())) -and
            "$($_.ProviderName)".Trim() -eq 'winairdrop project'
        } | ForEach-Object { "$($_.DriverName)".Trim() })
    } else {
        $ours = @(Get-ChildItem -LiteralPath (Join-Path $env:windir 'INF') -Filter 'oem*.inf' -File -ErrorAction SilentlyContinue |
            Where-Object { -not ($_.Attributes -band [IO.FileAttributes]::ReparsePoint) } |
            Where-Object {
                $t = Get-Content -LiteralPath $_.FullName -Raw -ErrorAction SilentlyContinue
                $t -match '(?i)winawdl_regproxy|nekodrop_winusb|nekodrop-wlan' -and $t -match '(?i)winairdrop project'
            } | ForEach-Object { $_.Name })
    }
    return @($ours | Where-Object { $_ } | Select-Object -Unique)
}

# ----------------------------------------------------------------- SelfTest
if ($SelfTest) {
    $fail = @()
    $temps = @()
    try {
        $tempBase = Join-Path $env:TEMP ('lb-airdrop-uninstall-selftest-' + [guid]::NewGuid().ToString('N'))
        New-Item -ItemType Directory -Path $tempBase -Force | Out-Null
        $temps += $tempBase

        # 1. Path guards.
        foreach ($badPath in '', '   ', 'plugins\airdrop', '\\server\share\airdrop', 'C:\', 'D:\', 'C:\a\..\b') {
            if ((Test-SafeTargetPath $badPath).Valid) { $fail += "unsafe path accepted: '$badPath'" }
        }

        $runtimeDir = Join-Path $tempBase ('LocalBridge ' + [char]0x6D4B + [char]0x8BD5 + '\plugins\airdrop')
        New-Item -ItemType Directory -Path (Join-Path $runtimeDir 'airdrop') -Force | Out-Null
        New-Item -ItemType File -Path (Join-Path $runtimeDir 'NekoDropService.exe') -Force | Out-Null
        New-Item -ItemType File -Path (Join-Path $runtimeDir 'airdrop\engine.py') -Force | Out-Null
        New-Item -ItemType File -Path (Join-Path $runtimeDir 'install-airdrop.ps1') -Force | Out-Null
        New-Item -ItemType File -Path (Join-Path $runtimeDir 'restore.ps1') -Force | Out-Null

        if (-not (Test-AirDropRuntimeDir $runtimeDir)) { $fail += 'valid AirDrop runtime dir was not recognized' }

        $otherDir = Join-Path $tempBase 'unrelated-dir'
        New-Item -ItemType Directory -Path $otherDir -Force | Out-Null
        New-Item -ItemType File -Path (Join-Path $otherDir 'something.exe') -Force | Out-Null
        if (Test-AirDropRuntimeDir $otherDir) { $fail += 'unrelated directory was accepted as AirDrop runtime' }
        if (Test-AirDropRuntimeDir ([IO.Path]::GetPathRoot($env:SystemRoot))) { $fail += 'drive root was accepted as AirDrop runtime' }

        # 2. Junction/reparse point guard.
        $jTarget = Join-Path $tempBase 'junction-target'
        $jLink = Join-Path $tempBase 'junction-link'
        New-Item -ItemType Directory -Path $jTarget -Force | Out-Null
        New-Item -ItemType File -Path (Join-Path $jTarget 'keep.txt') -Force | Out-Null
        $null = & cmd.exe /c "mklink /J `"$jLink`" `"$jTarget`"" 2>&1
        if ($LASTEXITCODE -eq 0 -and (Test-Path -LiteralPath $jLink)) {
            if (Test-AirDropRuntimeDir $jLink) { $fail += 'reparse point accepted as AirDrop runtime' }
            $threw = $false
            try { Remove-SafeRuntimeTree $jLink } catch { $threw = $true }
            if (-not $threw) { $fail += 'Remove-SafeRuntimeTree did not refuse reparse point' }
            if (-not (Test-Path -LiteralPath (Join-Path $jTarget 'keep.txt'))) { $fail += 'Remove-SafeRuntimeTree deleted into junction target' }
        }

        # 3. Service ownership checks.
        $targetExe = Join-Path $runtimeDir 'NekoDropService.exe'
        $extExe = Join-Path $tempBase 'External\NekoDropService.exe'
        $missingExe = Join-Path $tempBase 'Missing\NekoDropService.exe'
        $fakeExists = { param($p) [string]::Equals($p, $targetExe, [StringComparison]::OrdinalIgnoreCase) -or [string]::Equals($p, $extExe, [StringComparison]::OrdinalIgnoreCase) }

        if (-not (Test-UninstallServiceOwnership -ServiceBinaryPath '' -TargetDirPath $runtimeDir -FileExists $fakeExists).Allowed) {
            $fail += 'absent service should allow uninstall'
        }
        if (-not (Test-UninstallServiceOwnership -ServiceBinaryPath "`"$targetExe`"" -TargetDirPath $runtimeDir -FileExists $fakeExists).Allowed) {
            $fail += 'owned service should allow uninstall'
        }
        if (-not (Test-UninstallServiceOwnership -ServiceBinaryPath "`"$missingExe`"" -TargetDirPath $runtimeDir -FileExists $fakeExists).Allowed) {
            $fail += 'stale missing external service should allow uninstall'
        }
        if ((Test-UninstallServiceOwnership -ServiceBinaryPath "`"$extExe`"" -TargetDirPath $runtimeDir -FileExists $fakeExists).Allowed) {
            $fail += 'external service must be refused without -Force'
        }
        if (-not (Test-UninstallServiceOwnership -ServiceBinaryPath "`"$extExe`"" -TargetDirPath $runtimeDir -ForceUninstall -FileExists $fakeExists).Allowed) {
            $fail += 'external service should be allowed with -Force'
        }
        $oldManagedExe = Join-Path $tempBase 'old-install\plugins\airdrop\NekoDropService.exe'
        $fakeExistsManaged = { param($p) [string]::Equals($p, $oldManagedExe, [StringComparison]::OrdinalIgnoreCase) }
        if (-not (Test-UninstallServiceOwnership -ServiceBinaryPath "`"$oldManagedExe`"" -TargetDirPath $runtimeDir -FileExists $fakeExistsManaged).Allowed) {
            $fail += 'managed plugins/airdrop service should allow uninstall without -Force'
        }

        # 4. Safe deletion of valid temp runtime tree.
        Remove-SafeRuntimeTree $runtimeDir
        if (Test-Path -LiteralPath $runtimeDir) { $fail += 'Remove-SafeRuntimeTree failed to remove valid test runtime dir' }

        # 5. AST parse check.
        [System.Management.Automation.Language.Token[]]$tokens = $null
        [System.Management.Automation.Language.ParseError[]]$errors = $null
        $ast = [System.Management.Automation.Language.Parser]::ParseFile($PSCommandPath, [ref]$tokens, [ref]$errors)
        if (-not $ast -or ($errors -and $errors.Count -gt 0)) {
            $fail += "AST parse error in $PSCommandPath"
        }
    } catch {
        $fail += $_.Exception.Message
    } finally {
        foreach ($t in $temps) {
            if ($t -and (Test-Path -LiteralPath $t)) {
                & cmd.exe /c "rmdir `"$t`" /s /q" 2>$null | Out-Null
                if (Test-Path -LiteralPath $t) {
                    Remove-Item -LiteralPath $t -Recurse -Force -ErrorAction SilentlyContinue
                }
            }
        }
    }

    if ($fail.Count -gt 0) {
        $fail | ForEach-Object { Write-Host "FAIL: $_" }
        exit 1
    }
    Write-Host 'uninstall-airdrop.ps1 self-test: path guards, service ownership, reparse-point safety, and AST parse passed'
    exit 0
}

# ----------------------------------------------------------------- Elevation
$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole(
    [Security.Principal.WindowsBuiltInRole]::Administrator
)
if (-not $isAdmin) {
    Write-Host 'uninstall-airdrop.ps1 requires administrator privileges.'
    exit 1
}

$LogDir = Join-Path $env:ProgramData 'LocalBridge'
New-Item -ItemType Directory -Path $LogDir -Force | Out-Null
if (Test-IsReparsePoint $LogDir) {
    Write-Error "Refusing reparse point log directory: $LogDir"
    exit 1
}
$LogPath = Join-Path $LogDir 'airdrop-uninstall.log'
$ErrorLogPath = Join-Path $LogDir 'airdrop-uninstall-error.txt'
Remove-Item -LiteralPath $ErrorLogPath -Force -ErrorAction SilentlyContinue

$targetCheck = Test-SafeTargetPath $TargetDir
if (-not $targetCheck.Valid) {
    $msg = "Invalid TargetDir '$TargetDir': $($targetCheck.Reason)"
    try { [IO.File]::WriteAllText($ErrorLogPath, $msg, (New-Object Text.UTF8Encoding $false)) } catch { }
    Write-Error $msg
    exit 1
}
$TargetDir = $targetCheck.FullPath

$existingBinPath = Get-RegisteredServiceBinaryPath $ServiceName
$ownership = Test-UninstallServiceOwnership -ServiceBinaryPath $existingBinPath -TargetDirPath $TargetDir -ForceUninstall:$Force
if (-not $ownership.Allowed) {
    try { [IO.File]::WriteAllText($ErrorLogPath, $ownership.Reason, (New-Object Text.UTF8Encoding $false)) } catch { }
    Write-Error $ownership.Reason
    exit 1
}

"LocalBridge AirDrop uninstall $(Get-Date -Format s), target=$TargetDir, deleteFiles=$DeleteFiles, force=$Force" |
    Set-Content -LiteralPath $LogPath -Encoding UTF8 -ErrorAction SilentlyContinue

$script:Failures = 0
$script:ErrorMessages = @()
function Invoke-UninstallStep([string]$Name, [scriptblock]$Action) {
    Write-Host $Name
    Add-Content -LiteralPath $LogPath -Value "=== $Name ===" -ErrorAction SilentlyContinue
    try {
        & $Action 2>&1 | ForEach-Object {
            $line = "$_"
            Write-Host "  $line"
            Add-Content -LiteralPath $LogPath -Value "  $line" -ErrorAction SilentlyContinue
        }
    } catch {
        $script:Failures++
        $errMsg = "FAILED: $Name - $($_.Exception.Message)"
        $script:ErrorMessages += $errMsg
        Write-Host "  $errMsg"
        Add-Content -LiteralPath $LogPath -Value "  $errMsg" -ErrorAction SilentlyContinue
    }
}

Invoke-UninstallStep '1. Restore Windows Wi-Fi via restore.ps1' {
    $restoreScript = @((Join-Path $TargetDir 'restore.ps1'), (Join-Path $PSScriptRoot 'restore.ps1')) |
        Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Select-Object -First 1
    if ($restoreScript) {
        & $restoreScript
    } else {
        if (Get-Service $ServiceName -ErrorAction SilentlyContinue) {
            Stop-Service $ServiceName -Force -ErrorAction SilentlyContinue
        }
        Stop-TargetProcesses $TargetDir
        $svcExe = Join-Path $TargetDir 'NekoDropService.exe'
        if (Test-Path -LiteralPath $svcExe -PathType Leaf) {
            & $svcExe --give-back
        } else {
            throw "Neither restore.ps1 nor NekoDropService.exe found in $TargetDir"
        }
    }
}

Invoke-UninstallStep "2. Stop and delete $ServiceName" {
    Stop-TargetProcesses $TargetDir
    if (Get-Service $ServiceName -ErrorAction SilentlyContinue) {
        Stop-Service $ServiceName -Force -ErrorAction SilentlyContinue
        $deadline = (Get-Date).AddSeconds(20)
        while ((Get-Service $ServiceName -ErrorAction SilentlyContinue).Status -ne 'Stopped' -and (Get-Date) -lt $deadline) {
            Start-Sleep -Milliseconds 300
        }
        & "$env:SystemRoot\System32\sc.exe" delete $ServiceName | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "sc.exe delete $ServiceName exited $LASTEXITCODE" }
    }
}

Invoke-UninstallStep '3. Remove AirDrop driver packages' {
    $pnputil = if (-not [Environment]::Is64BitProcess -and (Test-Path "$env:WINDIR\sysnative\pnputil.exe")) {
        "$env:WINDIR\sysnative\pnputil.exe"
    } elseif (Test-Path "$env:WINDIR\System32\pnputil.exe") {
        "$env:WINDIR\System32\pnputil.exe"
    } else {
        'pnputil.exe'
    }
    foreach ($pkg in (Get-AirDropDriverPackages)) {
        & $pnputil /delete-driver $pkg /uninstall /force | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "pnputil /delete-driver $pkg exited $LASTEXITCODE" }
    }
}

Invoke-UninstallStep '4. Remove LocalBridge AirDrop signing certificates' {
    foreach ($store in 'Root', 'TrustedPublisher') {
        Get-ChildItem "Cert:\LocalMachine\$store" -ErrorAction SilentlyContinue |
            Where-Object { $_.Subject -eq $CertSubject } |
            Remove-Item -ErrorAction Stop
    }
}

Invoke-UninstallStep "5. Remove firewall rules ($FirewallGroup)" {
    Get-NetFirewallRule -Group $FirewallGroup -ErrorAction SilentlyContinue | Remove-NetFirewallRule -ErrorAction Stop
}

Invoke-UninstallStep '6. Remove managed marker and restore normal directory permissions' {
    if (Test-Path -LiteralPath $TargetDir -PathType Container) {
        if (Test-IsReparsePoint $TargetDir) {
            throw "Refusing reparse point TargetDir: $TargetDir"
        }
        $markerPath = Join-Path $TargetDir $ManagedMarkerName
        if (Test-Path -LiteralPath $markerPath -PathType Leaf) {
            Remove-Item -LiteralPath $markerPath -Force -ErrorAction Stop
        }
        $signingCer = Join-Path $TargetDir 'driver\localbridge-airdrop-signing.cer'
        if (Test-Path -LiteralPath $signingCer -PathType Leaf) {
            Remove-Item -LiteralPath $signingCer -Force -ErrorAction SilentlyContinue
        }
        & icacls.exe $TargetDir /reset /T /C /Q | Out-Null
        if ($LASTEXITCODE -ne 0) {
            throw "icacls /reset failed on '$TargetDir' (exit $LASTEXITCODE)"
        }
    }
}

if ($DeleteFiles) {
    Invoke-UninstallStep "7. Delete AirDrop runtime directory ($TargetDir)" {
        if (Test-Path -LiteralPath $TargetDir) {
            if (-not (Test-AirDropRuntimeDir $TargetDir)) {
                throw "Refusing to delete unexpected directory that does not look like an AirDrop runtime: $TargetDir"
            }
            Stop-TargetProcesses $TargetDir
            Remove-SafeRuntimeTree -Path $TargetDir
        }
    }
}

if ($script:Failures -gt 0) {
    $summary = "AirDrop uninstall completed with $($script:Failures) failed step(s): " + ($script:ErrorMessages -join '; ')
    try { [IO.File]::WriteAllText($ErrorLogPath, $summary, (New-Object Text.UTF8Encoding $false)) } catch { }
    Write-Host $summary
    exit 1
}

Write-Host 'LocalBridge AirDrop runtime uninstalled successfully.'
exit 0
