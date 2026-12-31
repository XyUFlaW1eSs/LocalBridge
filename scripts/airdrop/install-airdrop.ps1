# Installs or repairs the LocalBridge AirDrop sidecar runtime in-place (or from -StageDir).
# -DryRun reports planned steps without modifying system state.
# -SelfTest runs non-elevated validation (path guards, Wi-Fi card catalog, service ownership, AST parse).
param(
    [string]$TargetDir = $PSScriptRoot,
    [string]$StageDir = '',
    [switch]$RepairOnly,
    [switch]$ForceTakeover,
    [switch]$DryRun,
    [switch]$SelfTest
)

$ErrorActionPreference = 'Stop'

# Reset PSModulePath when Windows PowerShell 5.1 is launched from PowerShell 7 or LocalSystem
# so Microsoft.PowerShell.Security loads cleanly and the Cert: provider works.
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
$TrustStores = @('Root', 'TrustedPublisher')
$FirewallGroup = 'LocalBridge AirDrop'
$ManagedMarkerName = '.localbridge-managed.json'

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

function Test-SafeInstallPath {
    param(
        [string]$Path,
        [switch]$AllowNonExistent,
        [scriptblock]$ReparseChecker = $null
    )

    if ([string]::IsNullOrWhiteSpace($Path)) {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = 'Path must not be empty.' }
    }
    if ($Path.IndexOf([char]0) -ge 0) {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = 'Path contains null bytes.' }
    }
    $trimmed = $Path.Trim()
    if ($trimmed.StartsWith('\\') -or $trimmed.StartsWith('//')) {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = 'UNC or device namespace paths are not allowed.' }
    }
    if ($trimmed -notmatch '^[A-Za-z]:\\') {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = 'Path must be an absolute local drive path (e.g. C:\path\to\airdrop).' }
    }
    $invalidChars = [IO.Path]::GetInvalidPathChars()
    if ($trimmed.IndexOfAny($invalidChars) -ge 0) {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = 'Path contains invalid characters.' }
    }
    $segments = $trimmed -split '[\\/]+'
    foreach ($seg in $segments) {
        if ($seg -eq '..' -or $seg -eq '.') {
            return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = 'Path must not contain relative traversal segments (. or ..).' }
        }
    }
    try {
        $full = [IO.Path]::GetFullPath($trimmed).TrimEnd('\')
    } catch {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = "Invalid path: $($_.Exception.Message)" }
    }
    if ($full.Length -le 3 -or $full -match '^[A-Za-z]:$') {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = 'Drive root directories are not allowed.' }
    }
    $root = ([IO.Path]::GetPathRoot($full)).TrimEnd('\')
    if ([string]::Equals($full, $root, [StringComparison]::OrdinalIgnoreCase)) {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = 'Drive root directories are not allowed.' }
    }

    if (-not $ReparseChecker) {
        $ReparseChecker = { param($p) Test-IsReparsePoint $p }
    }

    # Check the target path and existing subdirectories below the drive root for reparse points.
    $probe = $full
    while ($probe -and $probe.Length -gt 3) {
        if (& $ReparseChecker $probe) {
            return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = "Refusing reparse point or symbolic link in path: $probe" }
        }
        $parent = Split-Path -Parent $probe
        if (-not $parent -or [string]::Equals($parent, $probe, [StringComparison]::OrdinalIgnoreCase)) { break }
        $probe = $parent.TrimEnd('\')
    }

    if (-not $AllowNonExistent -and -not (Test-Path -LiteralPath $full -PathType Container)) {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = "Target directory does not exist: $full" }
    }
    if ((Test-Path -LiteralPath $full) -and -not (Test-Path -LiteralPath $full -PathType Container)) {
        return [pscustomobject]@{ Valid = $false; FullPath = ''; Reason = "Path exists but is not a directory: $full" }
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

function Test-ServiceOwnership {
    param(
        [string]$ServiceBinaryPath,
        [string]$TargetDirPath,
        [switch]$Takeover,
        [scriptblock]$FileExists = $null
    )

    if (-not $FileExists) {
        $FileExists = { param($p) Test-Path -LiteralPath $p -PathType Leaf }
    }

    $expectedExe = [IO.Path]::GetFullPath((Join-Path $TargetDirPath 'NekoDropService.exe'))
    $currentExe = Get-ExecutableFromServicePath $ServiceBinaryPath
    if (-not $currentExe) {
        return [pscustomobject]@{ Allowed = $true; Conflict = $false; ExistingExe = ''; Reason = 'No existing NekoDropService registered.' }
    }
    if ([string]::Equals($currentExe, $expectedExe, [StringComparison]::OrdinalIgnoreCase)) {
        return [pscustomobject]@{ Allowed = $true; Conflict = $false; ExistingExe = $currentExe; Reason = 'Existing NekoDropService already points to TargetDir.' }
    }
    if (-not (& $FileExists $currentExe)) {
        return [pscustomobject]@{ Allowed = $true; Conflict = $false; ExistingExe = $currentExe; Reason = 'Existing NekoDropService binary is missing (stale registration); safe to update.' }
    }
    $existingDir = Split-Path -Parent $currentExe
    if (Test-IsManagedAirDropDir $existingDir) {
        return [pscustomobject]@{ Allowed = $true; Conflict = $true; ExistingExe = $currentExe; Reason = 'Existing NekoDropService belongs to another LocalBridge/PrismDock managed directory; migrating to TargetDir.' }
    }
    if ($Takeover) {
        return [pscustomobject]@{ Allowed = $true; Conflict = $true; ExistingExe = $currentExe; Reason = 'ForceTakeover requested; taking over external NekoDropService.' }
    }
    return [pscustomobject]@{
        Allowed = $false
        Conflict = $true
        ExistingExe = $currentExe
        Reason = "External NekoDropService is already installed at '$currentExe' (outside '$TargetDirPath'). Stop or uninstall it first, or pass -ForceTakeover to switch the service."
    }
}

function Get-RegisteredServiceBinaryPath([string]$Name) {
    $scExe = Join-Path $env:SystemRoot 'System32\sc.exe'
    $prev = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $lines = @(& $scExe qc $Name 2>$null)
        if ($LASTEXITCODE -ne 0) { return '' }
        foreach ($line in $lines) {
            if ("$line" -match '^\s*BINARY_PATH_NAME\s*:\s*(.+)$') {
                return $Matches[1].Trim()
            }
        }
    } finally {
        $ErrorActionPreference = $prev
    }
    return ''
}

# ------------------------------------------------ Wi-Fi card classification
$SupportedIntelIds = @('43F0', 'A0F0', '02F0', '06F0', '34F0', '3DF0', '4DF0', '2723', '2725', '7A70', '7AF0', '51F0', '51F1', '54F0', '7F70', '7740', 'A840', '7E40', 'E440')
$WifiChips = @{
    '8086:2720' = @('intel-fw', 'Intel QnJ')
    '8086:2726' = @('intel-fw', 'Intel SnJ')
    '8086:2729' = @('intel-fw', 'Intel Ma (Meteor Lake CNVi)')
    '8086:272B' = @('intel-be-exp', 'Intel BE200 (Wi-Fi 7)')
    '8086:A840' = @('intel-be-exp', 'Intel BE201 (Wi-Fi 7, CNVi)')
    '8086:E440' = @('supported', 'Intel AX211 (Panther Lake GF)')
    '8086:E340' = @('intel-be', 'Intel Wi-Fi 7 (CNVi)')
    '8086:D340' = @('intel-be', 'Intel Wi-Fi 7 (CNVi)')
    '10EC:C852' = @('supported-rtl', 'Realtek RTL8852CE')
    '14C3:7902' = @('supported-mtk', 'MediaTek MT7902')
    '10EC:8852' = @('rtl', 'Realtek RTL8852AE')
    '10EC:A85A' = @('rtl', 'Realtek RTL8852AE')
    '10EC:B852' = @('supported-rtl', 'Realtek RTL8852BE')
    '10EC:B85B' = @('supported-rtl', 'Realtek RTL8852BE')
    '10EC:B851' = @('rtl', 'Realtek RTL8851BE')
    '10EC:8922' = @('supported-rtw89', 'Realtek RTL8922AE')
    '10EC:C822' = @('rtl', 'Realtek RTL8822CE')
    '10EC:B822' = @('rtl', 'Realtek RTL8822BE')
    '10EC:C821' = @('rtl', 'Realtek RTL8821CE')
    '10EC:D723' = @('rtl', 'Realtek RTL8723DE')
    '10EC:B723' = @('rtl', 'Realtek RTL8723BE')
    '14C3:7961' = @('supported-mtk', 'MediaTek MT7921')
    '14C3:0608' = @('supported-mtk', 'MediaTek MT7921 (AMD RZ608)')
    '14C3:7922' = @('supported-mtk', 'MediaTek MT7922')
    '14C3:0616' = @('supported-mtk', 'MediaTek MT7922 (AMD RZ616)')
    '14C3:7925' = @('supported-mt7925', 'MediaTek MT7925')
    '14C3:0717' = @('supported-mt7925', 'MediaTek MT7925 (AMD RZ717)')
    '14C3:7927' = @('supported-mt7927', 'MediaTek MT7927 (Wi-Fi 7)')
    '14C3:6639' = @('supported-mt7927', 'MediaTek MT7927 (Wi-Fi 7)')
    '14C3:0738' = @('supported-mt7927', 'MediaTek MT7927 (AMD RZ738)')
    '14C3:7663' = @('mtk', 'MediaTek MT7663')
    '14C3:7615' = @('mtk', 'MediaTek MT7615')
    '17CB:1101' = @('qcom', 'Qualcomm QCA6390')
    '17CB:1103' = @('qcom', 'Qualcomm WCN6855 (FastConnect 6800/6900)')
    '17CB:1107' = @('qcom', 'Qualcomm WCN7850 (FastConnect 7800)')
    '168C:003E' = @('qcom', 'Qualcomm Atheros QCA6174')
    '168C:0042' = @('qcom', 'Qualcomm Atheros QCA9377')
    '168C:0036' = @('qcom', 'Qualcomm Atheros QCA9565')
    '168C:0034' = @('qcom', 'Qualcomm Atheros AR9462')
    '168C:0032' = @('qcom', 'Qualcomm Atheros AR9485')
    '14E4:43A0' = @('bcm', 'Broadcom BCM4360')
    '14E4:43B1' = @('bcm', 'Broadcom BCM4352')
    '14E4:43A3' = @('bcm', 'Broadcom BCM4350')
    '14E4:43BA' = @('bcm', 'Broadcom BCM43602')
    '14E4:4464' = @('bcm', 'Broadcom BCM4364')
    '14E4:4331' = @('bcm', 'Broadcom BCM4331')
    '14E4:4353' = @('bcm', 'Broadcom BCM43224')
    '14E4:4357' = @('bcm', 'Broadcom BCM43225')
    '2357:0150' = @('supported-rtl-usb', 'TP-Link RTL8832CU (USB)')
}
$WifiKinds = @{
    'supported'         = @('supported by nekodrop', '')
    'supported-mtk'     = @('supported by nekodrop (5 GHz Wi-Fi beside AirDrop, or on-demand; built-in MediaTek backend)', 'Joins 5 GHz Wi-Fi beside AirDrop, or runs on demand while Windows keeps Wi-Fi.')
    'supported-mt7925'  = @('supported by nekodrop (5 GHz Wi-Fi beside AirDrop, or on-demand; built-in MediaTek MT7925 backend)', 'Joins 5 GHz Wi-Fi beside AirDrop, or runs on demand while Windows keeps Wi-Fi.')
    'supported-mt7927'  = @('supported by nekodrop (experimental, on-demand AirDrop; built-in MediaTek MT7927 backend)', 'Windows keeps Wi-Fi normally; nekodrop takes the card only during AirDrop transfers.')
    'supported-rtl'     = @('supported by nekodrop (on-demand AirDrop, built-in RTL8852BE/RTL8852CE backend)', 'Windows keeps Wi-Fi normally; nekodrop takes the card only during AirDrop transfers.')
    'supported-rtw89'   = @('supported by nekodrop (on-demand AirDrop, built-in RTL8922AE backend)', 'Windows keeps Wi-Fi normally; nekodrop takes the card only during AirDrop transfers.')
    'supported-rtl-usb' = @('supported by nekodrop (on-demand AirDrop, USB WinUSB backend)', 'Windows keeps Wi-Fi normally; nekodrop takes the adapter only during AirDrop transfers.')
    'intel-fw'          = @('not supported: its firmware is not shipped upstream', 'nekodrop runs the Intel cards whose firmware ForbiddenItlwm ships (API 68); this one has none there.')
    'intel-be-exp'      = @('supported by nekodrop (experimental, Concurrent Wi-Fi beside AirDrop or on-demand)', 'Joins Wi-Fi beside AirDrop or runs on demand while Windows keeps Wi-Fi.')
    'intel-be211'       = @('not supported: Intel BE211 uses an unported WH radio', 'The BE211 needs different firmware from the BE201 despite sharing PCI ID 8086:A840.')
    'intel-be'          = @('not supported: this Intel Wi-Fi 7 card is not ported yet', 'Among Intel Wi-Fi 7 cards nekodrop runs only the BE200 and BE201, both experimental.')
    'intel-other'       = @('not supported: an Intel device ID nekodrop does not know', 'Upstream firmware is required before this Intel device ID can be supported.')
    'rtl'               = @('not supported: Realtek', 'Among Realtek chips, built-in support covers RTL8852BE (10EC:B852/B85B), RTL8852CE (10EC:C852), and RTL8922AE (10EC:8922) only.')
    'mtk'               = @('not supported: MediaTek', 'Among MediaTek chips, built-in support covers MT7902, MT7921 (RZ608), MT7922 (RZ616), MT7925 (14C3:7925 / RZ717 14C3:0717), and MT7927 (14C3:7927 / 6639 / RZ738 14C3:0738, experimental) only.')
    'qcom'              = @('not supported: Qualcomm', 'No user-mode Windows driver exists for Qualcomm Wi-Fi yet.')
    'bcm'               = @('not supported: Broadcom', 'There is no open Windows driver path for Broadcom Wi-Fi.')
    'usb'               = @('not supported: USB adapter', 'Only TP-Link RTL8832CU (2357:0150) is supported over USB WinUSB.')
    'other'             = @('not supported: unrecognized wireless adapter', '')
}
$WifiVendors = @{
    '8086' = 'Intel'; '10EC' = 'Realtek'; '14C3' = 'MediaTek'; '17CB' = 'Qualcomm'; '168C' = 'Qualcomm Atheros'; '14E4' = 'Broadcom'
    '0BDA' = 'Realtek'; '0E8D' = 'MediaTek'; '148F' = 'MediaTek (Ralink)'; '0CF3' = 'Qualcomm Atheros'; '8087' = 'Intel'; '2357' = 'TP-Link'
}

function Test-UnportedBe211([string]$InstanceId, [string]$FriendlyName) {
    if ($InstanceId -match '^PCI\\VEN_8086&DEV_E440(?=&|\\|$)') {
        return ($InstanceId -notmatch '^PCI\\VEN_8086&DEV_E440&SUBSYS_00948086(?=&|\\|$)')
    }
    return ($FriendlyName -match '\bBE211\b' -and $InstanceId -match '^PCI\\VEN_8086&DEV_A840(?=&|\\|$)')
}

function Classify-WifiCard([string]$InstanceId, [string]$FriendlyName = '') {
    $id = "$InstanceId".ToUpper()
    $parts = $id -split '\\'
    $bus = $parts[0]
    $vendor = ''; $device = ''
    if ($id -match '^PCI\\VEN_([0-9A-F]{4})&DEV_([0-9A-F]{4})(?:&|\\|$)') { $vendor = $Matches[1]; $device = $Matches[2] }
    elseif ($id -match '^USB\\VID_([0-9A-F]{4})&PID_([0-9A-F]{4})(?:&|\\|$)') { $vendor = $Matches[1]; $device = $Matches[2] }
    $kind = 'other'; $chip = ''
    if ($bus -eq 'USB') {
        $key = $vendor + ':' + $device
        if ($vendor -and $WifiChips.ContainsKey($key) -and $WifiChips[$key][0] -like 'supported*') {
            $kind = $WifiChips[$key][0]; $chip = $WifiChips[$key][1]
        } else { $kind = 'usb' }
    } elseif ($bus -eq 'PCI' -and $vendor) {
        $key = $vendor + ':' + $device
        if ($vendor -eq '8086' -and $device -eq '7740' -and $FriendlyName -match '(?i)Wi-?Fi 7|\bBE2\d\d\b') {
            $kind = 'intel-be'; $chip = 'Intel Wi-Fi 7 (CNVi, 8086:7740)'
        } elseif ($id -match '^PCI\\VEN_8086&DEV_A840&SUBSYS_009[048C]8086(?=&|\\|$)') {
            $kind = 'supported'; $chip = 'Intel AX211 (Wi-Fi 6E, CNVi)'
        } elseif (Test-UnportedBe211 $id $FriendlyName) {
            $kind = 'intel-be211'; $chip = 'Intel BE211 (Wi-Fi 7, CNVi)'
        } elseif ($WifiChips.ContainsKey($key)) {
            $kind = $WifiChips[$key][0]; $chip = $WifiChips[$key][1]
        } elseif ($vendor -eq '8086' -and $SupportedIntelIds -contains $device) {
            $kind = 'supported'; $chip = 'Intel Wi-Fi 6/6E'
        } else {
            $byVendor = @{ '8086' = 'intel-other'; '10EC' = 'rtl'; '14C3' = 'mtk'; '17CB' = 'qcom'; '168C' = 'qcom'; '14E4' = 'bcm' }
            if ($byVendor.ContainsKey($vendor)) { $kind = $byVendor[$vendor] }
        }
    }
    $vendorName = if ($WifiVendors.ContainsKey($vendor)) { $WifiVendors[$vendor] } elseif ($vendor) { "vendor $vendor" } else { 'unknown vendor' }
    if (-not $chip) { $chip = if ($device) { "$vendorName $device (not in supported table)" } else { "$vendorName (not in supported table)" } }
    return [pscustomobject]@{
        Bus = $bus; Vendor = $vendorName; VendorId = $vendor; DeviceId = $device
        HardwareId = $(if ($parts.Count -gt 1) { $parts[1] } else { $id })
        Chip = $chip; Family = $chip; Kind = $kind; Status = $WifiKinds[$kind][0]; Note = $WifiKinds[$kind][1]
    }
}

function Test-KnownWifiId([string]$InstanceId) {
    $c = Classify-WifiCard $InstanceId
    if ($c.Bus -eq 'USB') { return ($c.Kind -like 'supported*') }
    if ($c.Bus -ne 'PCI') { return $false }
    return ($c.Kind -eq 'supported' -or $WifiChips.ContainsKey($c.VendorId + ':' + $c.DeviceId))
}

$SupportedCardPattern = '^(?:PCI\\(?:VEN_8086&DEV_(' + ($SupportedIntelIds -join '|') + ')|VEN_8086&DEV_272B|VEN_10EC&DEV_(C852|B852|B85B|8922)|VEN_14C3&DEV_(7902|7961|0608|7922|0616|7925|0717|7927|6639|0738))|USB\\VID_2357&PID_0150)(?=&|\\|$)'

function Test-UnportedCnviRadio($dev) {
    return ("$($dev.InstanceId)" -match '^PCI\\VEN_8086&DEV_7740(?=&|\\|$)' -and
            "$($dev.FriendlyName)" -match '(?i)Wi-?Fi 7|\bBE2\d\d\b')
}

function ConvertTo-AsciiText([string]$Text) {
    if ("$Text" -cmatch '^[\x20-\x7E]*$') { return "$Text" }
    return ''
}

function Format-CnviWifi7Message($dev) {
    $name = (ConvertTo-AsciiText "$($dev.FriendlyName)").Trim()
    return "This PC's Intel card ($name, PCI\VEN_8086&DEV_7740) carries a Wi-Fi 7 radio. On this ID AirDrop sidecar supports only the AX203 and AX211 radios; AirDrop cannot run on this card."
}

function Test-SupportedWifiCard($dev) {
    return ($dev.InstanceId -match $SupportedCardPattern -and -not (Test-UnportedCnviRadio $dev) -and
            -not (Test-UnportedBe211 $dev.InstanceId $dev.FriendlyName))
}

$Be211UnsupportedMessage = 'This PC has an Intel BE211 (PCI\VEN_8086&DEV_A840). It uses a WH radio and different firmware from the BE201; AirDrop sidecar does not support it.'
$NoSupportedCard = 'This PC has no Wi-Fi card supported for AirDrop (Intel AX201, AX200, AX203, AX210, AX211, AX411, 9560 on Qu, BE200/BE201 (experimental), Realtek RTL8852BE/RTL8852CE/RTL8922AE, MediaTek MT7902/MT7921/MT7922/MT7925/MT7927 (experimental), or TP-Link RTL8832CU USB); AirDrop cannot run here.'
$WifiNamePattern = 'Wi-?Fi|Wireless|802\.11|WLAN|RZ[67]\d\d|FastConnect|Killer.*(?:AX|BE|1[4567]\d\d)|\u65E0\u7EBF|\u7121\u7DDA'

function Select-WirelessDevices($Pnp, $Adapters) {
    $candidates = @()
    $skip = @{}
    foreach ($a in @($Adapters | Where-Object { $_ })) {
        if (-not $a.PnPDeviceID) { continue }
        if ($a.NdisPhysicalMedium -eq 8 -or "$($a.PhysicalMediaType)" -match 'Wireless\s*WAN') {
            $skip[$a.PnPDeviceID] = $true
        } elseif ($a.NdisPhysicalMedium -in 1, 9 -or "$($a.PhysicalMediaType)" -match '802\.11|Wireless\s*LAN') {
            $candidates += @($Pnp | Where-Object { $_.InstanceId -eq $a.PnPDeviceID })
        }
    }
    $candidates += @($Pnp | Where-Object { $_ -and (Test-KnownWifiId $_.InstanceId) })
    $candidates += @($Pnp | Where-Object { $_ -and $_.Class -eq 'Net' -and "$($_.FriendlyName)" -match $WifiNamePattern })
    $found = foreach ($d in $candidates) {
        if (-not $d -or "$($d.InstanceId)" -notmatch '^(PCI|USB)\\') { continue }
        $k = "$($d.InstanceId)".ToUpper()
        if ($skip.ContainsKey($k)) { continue }
        $skip[$k] = $true
        $d
    }
    return @($found | Where-Object { $_ } | Sort-Object { if ($_.InstanceId -match '^PCI\\') { 0 } else { 1 } } | Select-Object -First 5)
}

function Format-UnsupportedCardMessage($Devices) {
    $lines = @($NoSupportedCard)
    $devs = @($Devices | Where-Object { $_ })
    if ($devs.Count) {
        $lines += 'Wireless card(s) found on this PC:'
        foreach ($d in $devs) {
            $c = Classify-WifiCard $d.InstanceId $d.FriendlyName
            $id = if (-not $c.VendorId) { $c.Bus }
                  elseif ($c.Bus -eq 'USB') { "USB\VID_$($c.VendorId)&PID_$($c.DeviceId)" }
                  else { "$($c.VendorId):$($c.DeviceId), PCI\VEN_$($c.VendorId)&DEV_$($c.DeviceId)" }
            $id = ConvertTo-AsciiText $id
            $name = (ConvertTo-AsciiText $d.FriendlyName).Trim()
            if (-not $name) { $name = (ConvertTo-AsciiText $d.Name).Trim() }
            $label = if ($name) { "$name ($id)" } else { $id }
            $lines += "- $($label): $($c.Chip), $($c.Status)."
            if ($c.Note) {
                $lines += "  $($c.Note)"
            }
        }
    } else {
        $lines += 'No wireless card was found on this PC (a card turned off in the BIOS or by a hardware switch does not show up).'
    }
    return ($lines | ForEach-Object { ConvertTo-AsciiText $_ }) -join "`r`n"
}

function Test-NekoDropFirewallProgram([string]$program, [string]$installDir) {
    if ([string]::IsNullOrWhiteSpace($program) -or [string]::IsNullOrWhiteSpace($installDir)) { return $false }
    $expanded = [Environment]::ExpandEnvironmentVariables($program.Trim().Trim('"')).Replace('/', '\')
    $root = [Environment]::ExpandEnvironmentVariables($installDir.Trim().Trim('"')).Replace('/', '\').TrimEnd('\')
    if ($root.Length -le 3) { return $false }
    foreach ($rel in 'python\python.exe', 'awdld.exe', 'NekoDropService.exe', 'awdl\awdld.exe') {
        if ($expanded.Equals("$root\$rel", [StringComparison]::OrdinalIgnoreCase)) { return $true }
    }
    return $false
}

function Select-BlockingNekoDropFirewallRules($rules, [string]$installDir) {
    $hit = @()
    foreach ($r in @($rules)) {
        if (-not $r) { continue }
        if ("$($r.Action)" -ne 'Block') { continue }
        if (Test-NekoDropFirewallProgram "$($r.Program)" $installDir) { $hit += $r }
    }
    return $hit
}

function Stop-ProcessesInTarget([string]$RootDir) {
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
    return $ours
}

function Stop-ServiceAndTargetProcesses([string]$RootDir) {
    $existingSvc = Get-Service $ServiceName -ErrorAction SilentlyContinue
    if ($existingSvc) {
        if ($existingSvc.Status -eq 'Running') { $script:ServiceWasRunning = $true }
        Stop-Service $ServiceName -Force -ErrorAction SilentlyContinue
        $deadline = (Get-Date).AddSeconds(20)
        while ((Get-Service $ServiceName -ErrorAction SilentlyContinue).Status -ne 'Stopped' -and (Get-Date) -lt $deadline) {
            Start-Sleep -Milliseconds 300
        }
    }
    Stop-ProcessesInTarget $RootDir | Out-Null
}

function Invoke-SignTool([string]$Tool, [string[]]$Arguments) {
    $prev = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $output = @(& $Tool @Arguments 2>&1 | ForEach-Object { "$_" })
        return [pscustomobject]@{ Exit = $LASTEXITCODE; Output = ($output -join ' ').Trim() }
    } finally {
        $ErrorActionPreference = $prev
    }
}

function Set-DirectoryHardenedAcl([string]$Path, [switch]$AdminsAndSystemOnly) {
    if (Test-IsReparsePoint $Path) {
        throw "Refusing to set ACL on reparse point: $Path"
    }
    & icacls.exe $Path /setowner "*S-1-5-32-544" | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "icacls /setowner failed on '$Path' (exit $LASTEXITCODE)" }
    if ($AdminsAndSystemOnly) {
        & icacls.exe $Path /inheritance:r /grant:r "*S-1-5-18:(OI)(CI)F" "*S-1-5-32-544:(OI)(CI)F" | Out-Null
    } else {
        & icacls.exe $Path /inheritance:r /grant:r "*S-1-5-18:(OI)(CI)F" "*S-1-5-32-544:(OI)(CI)F" "*S-1-5-32-545:(OI)(CI)RX" "*S-1-15-2-1:(OI)(CI)RX" "*S-1-15-2-2:(OI)(CI)RX" | Out-Null
    }
    if ($LASTEXITCODE -ne 0) { throw "icacls /grant failed on '$Path' (exit $LASTEXITCODE)" }
}

function Move-LockedExecutablesAside([string]$Dir) {
    if (-not (Test-Path -LiteralPath $Dir -PathType Container)) { return }
    if (-not ('LocalBridge.MoveLater' -as [type])) {
        Add-Type -Namespace LocalBridge -Name MoveLater -MemberDefinition @'
[DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
public static extern bool MoveFileEx(string from, string to, int flags);
'@
    }
    Get-ChildItem -LiteralPath $Dir -Recurse -Filter '*.old' -Force -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -match '\.\d{14}\.old$' } |
        ForEach-Object { Remove-Item -LiteralPath $_.FullName -Force -ErrorAction SilentlyContinue }

    Get-ChildItem -LiteralPath $Dir -Recurse -Filter '*.exe' -Force -ErrorAction SilentlyContinue | ForEach-Object {
        try {
            $fs = [IO.File]::Open($_.FullName, 'Open', 'ReadWrite', 'None')
            $fs.Close()
        } catch {
            $aside = "$($_.FullName).$((Get-Date).ToString('yyyyMMddHHmmss')).old"
            try {
                Move-Item -LiteralPath $_.FullName -Destination $aside -Force -ErrorAction Stop
                [LocalBridge.MoveLater]::MoveFileEx($aside, $null, 4) | Out-Null
                "    $($_.Name) is locked by a running process: moved aside, removed after next reboot"
            } catch {
                "    $($_.Name) is locked and could not be moved aside: $($_.Exception.Message)"
            }
        }
    }
}

function Copy-StageDirectory([string]$FromDir, [string]$ToDir) {
    $fromRoot = [IO.Path]::GetFullPath($FromDir).TrimEnd('\')
    $toRoot = [IO.Path]::GetFullPath($ToDir).TrimEnd('\')
    if ([string]::Equals($fromRoot, $toRoot, [StringComparison]::OrdinalIgnoreCase)) {
        throw "StageDir and TargetDir must not be the same path: $toRoot"
    }
    $fromPrefix = $fromRoot + '\'
    $toPrefix = $toRoot + '\'
    if ($toPrefix.StartsWith($fromPrefix, [StringComparison]::OrdinalIgnoreCase) -or
        $fromPrefix.StartsWith($toPrefix, [StringComparison]::OrdinalIgnoreCase)) {
        throw "StageDir and TargetDir must not overlap: '$fromRoot' vs '$toRoot'"
    }

    if (-not (Test-Path -LiteralPath $toRoot)) {
        New-Item -ItemType Directory -Path $toRoot -Force | Out-Null
    }
    if (Test-IsReparsePoint $toRoot) {
        throw "Refusing reparse point target: $toRoot"
    }

    Set-DirectoryHardenedAcl -Path $toRoot
    Move-LockedExecutablesAside -Dir $toRoot

    for ($try = 1; ; $try++) {
        try {
            Get-ChildItem -LiteralPath $fromRoot -Force | ForEach-Object {
                $destItem = Join-Path $toRoot $_.Name
                Copy-Item -LiteralPath $_.FullName -Destination $destItem -Recurse -Force
            }
            break
        } catch {
            $held = Stop-ProcessesInTarget $toRoot
            if ($try -ge 5) {
                $who = ($held | ForEach-Object { "$($_.ProcessName) ($($_.Id))" }) -join ', '
                throw ("Could not sync stage into '$toRoot' after $try tries: $($_.Exception.Message)" +
                    $(if ($who) { " Still running: $who." } else { '' }))
            }
            Start-Sleep -Seconds 2
        }
    }

    # Re-apply hardened ACL recursively after syncing new files.
    Set-DirectoryHardenedAcl -Path $toRoot

    # Remove StageDir cleanly after sync succeeds.
    if (Test-Path -LiteralPath $fromRoot) {
        if (Test-IsReparsePoint $fromRoot) {
            throw "Refusing to remove reparse point StageDir: $fromRoot"
        }
        Remove-Item -LiteralPath $fromRoot -Recurse -Force -ErrorAction Stop
    }
}

function Write-ManagedMarker([string]$Dir) {
    $runtimeVersion = ''
    $appleIdVariant = ''
    $manifestPath = Join-Path $Dir 'manifest.json'
    if (Test-Path -LiteralPath $manifestPath -PathType Leaf) {
        try {
            $m = Get-Content -LiteralPath $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
            if ($m -and $m.PSObject.Properties['version'] -and $m.version) { $runtimeVersion = "$($m.version)" }
            if ($m -and $m.PSObject.Properties['appleid_variant'] -and $m.appleid_variant) { $appleIdVariant = "$($m.appleid_variant)" }
        } catch { }
    }
    $marker = [ordered]@{
        schema_version  = 1
        managed_by      = 'localbridge'
        plugin_id       = 'airdrop'
        service_name    = $ServiceName
        runtime_version = $runtimeVersion
        appleid_variant = $appleIdVariant
        cert_subject    = $CertSubject
        firewall_group  = $FirewallGroup
        installed_at    = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
    }
    $json = $marker | ConvertTo-Json -Depth 4
    [IO.File]::WriteAllText((Join-Path $Dir $ManagedMarkerName), $json, (New-Object Text.UTF8Encoding $false))
}

# ----------------------------------------------------------------- SelfTest
if ($SelfTest) {
    $fail = @()
    $temps = @()
    try {
        function Dev([string]$id, [string]$name = '', [string]$class = 'Net') {
            [pscustomobject]@{ InstanceId = $id; FriendlyName = $name; Name = $name; Class = $class }
        }
        function Nic([string]$pnpId, $medium, [string]$mediaType = '') {
            [pscustomobject]@{ PnPDeviceID = $pnpId; NdisPhysicalMedium = $medium; PhysicalMediaType = $mediaType }
        }
        function Ascii([string]$s) { return ("$s" -cmatch '^[\x09\x0A\x0D\x20-\x7E]*$') }

        # 1. Path validation tests (non-elevated, using temp dirs + junction reparse point).
        $tempBase = Join-Path $env:TEMP ('lb-airdrop-install-selftest-' + [guid]::NewGuid().ToString('N'))
        New-Item -ItemType Directory -Path $tempBase -Force | Out-Null
        $temps += $tempBase
        $normalDir = Join-Path $tempBase ('Test ' + [char]0x6D4B + [char]0x8BD5 + '\plugins\airdrop')
        New-Item -ItemType Directory -Path $normalDir -Force | Out-Null

        if (-not (Test-SafeInstallPath $normalDir).Valid) { $fail += 'valid Unicode/space directory rejected' }
        if (-not (Test-SafeInstallPath (Join-Path $tempBase 'future\airdrop') -AllowNonExistent).Valid) { $fail += 'AllowNonExistent valid path rejected' }

        foreach ($badPath in '', '   ', 'plugins\airdrop', '.\airdrop', '\\server\share\airdrop', '//server/share/airdrop', '\\?\C:\LocalBridge\airdrop', 'C:\', 'D:\', 'C:', 'C:\LocalBridge\..\airdrop', "C:\bad`0path") {
            $res = Test-SafeInstallPath $badPath -AllowNonExistent
            if ($res.Valid) { $fail += "unsafe path accepted: '$badPath'" }
        }

        $mockReparse = Test-SafeInstallPath 'C:\LocalBridge\plugins\airdrop' -AllowNonExistent -ReparseChecker {
            param($p) $p -ieq 'C:\LocalBridge\plugins\airdrop'
        }
        if ($mockReparse.Valid) { $fail += 'mock reparse point target was accepted' }

        $junctionLink = Join-Path $tempBase 'junction-airdrop'
        $junctionTarget = Join-Path $tempBase 'real-target'
        New-Item -ItemType Directory -Path $junctionTarget -Force | Out-Null
        $prevEap = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try {
            $null = & cmd.exe /c "mklink /J `"$junctionLink`" `"$junctionTarget`"" 2>$null
            $mkExit = $LASTEXITCODE
        } finally {
            $ErrorActionPreference = $prevEap
        }
        if ($mkExit -eq 0 -and (Test-Path -LiteralPath $junctionLink)) {
            if ((Test-SafeInstallPath $junctionLink).Valid) { $fail += 'real NTFS junction reparse point was accepted' }
            if ((Test-SafeInstallPath (Join-Path $junctionLink 'sub') -AllowNonExistent).Valid) { $fail += 'child under NTFS junction reparse point was accepted' }
        }

        # 2. Service ownership & external NekoDropService checks.
        $targetExe = Join-Path $normalDir 'NekoDropService.exe'
        $extExe = Join-Path $tempBase 'External\NekoDropService.exe'
        $missingExe = Join-Path $tempBase 'Missing\NekoDropService.exe'
        $fakeExists = { param($p) [string]::Equals($p, $targetExe, [StringComparison]::OrdinalIgnoreCase) -or [string]::Equals($p, $extExe, [StringComparison]::OrdinalIgnoreCase) }

        if ((Get-ExecutableFromServicePath "`"$extExe`" --service") -ne [IO.Path]::GetFullPath($extExe)) {
            $fail += 'failed to parse quoted service binary path with arguments'
        }
        if ((Get-ExecutableFromServicePath "$extExe --service") -ne [IO.Path]::GetFullPath($extExe)) {
            $fail += 'failed to parse unquoted service binary path with arguments'
        }

        $ownEmpty = Test-ServiceOwnership -ServiceBinaryPath '' -TargetDirPath $normalDir -FileExists $fakeExists
        if (-not $ownEmpty.Allowed -or $ownEmpty.Conflict) { $fail += 'absent service should be allowed' }

        $ownSame = Test-ServiceOwnership -ServiceBinaryPath "`"$targetExe`"" -TargetDirPath $normalDir -FileExists $fakeExists
        if (-not $ownSame.Allowed -or $ownSame.Conflict) { $fail += 'matching service path should be allowed' }

        $ownStale = Test-ServiceOwnership -ServiceBinaryPath "`"$missingExe`"" -TargetDirPath $normalDir -FileExists $fakeExists
        if (-not $ownStale.Allowed -or $ownStale.Conflict) { $fail += 'stale missing external service path should be allowed' }

        $ownBlocked = Test-ServiceOwnership -ServiceBinaryPath "`"$extExe`"" -TargetDirPath $normalDir -FileExists $fakeExists
        if ($ownBlocked.Allowed -or -not $ownBlocked.Conflict) { $fail += 'external existing NekoDropService must be blocked without -ForceTakeover' }

        $ownTakeover = Test-ServiceOwnership -ServiceBinaryPath "`"$extExe`"" -TargetDirPath $normalDir -Takeover -FileExists $fakeExists
        if (-not $ownTakeover.Allowed -or -not $ownTakeover.Conflict) { $fail += 'external existing NekoDropService should be allowed with -ForceTakeover' }

        $oldManagedExe = Join-Path $tempBase 'old-install\plugins\airdrop\NekoDropService.exe'
        $fakeExistsManaged = { param($p) [string]::Equals($p, $oldManagedExe, [StringComparison]::OrdinalIgnoreCase) }
        $ownManagedMigrate = Test-ServiceOwnership -ServiceBinaryPath "`"$oldManagedExe`"" -TargetDirPath $normalDir -FileExists $fakeExistsManaged
        if (-not $ownManagedMigrate.Allowed -or -not $ownManagedMigrate.Conflict) { $fail += 'managed plugins/airdrop NekoDropService should allow migration without -ForceTakeover' }

        # 3. Supported Wi-Fi card table & refusal checks.
        if ($SupportedCardPattern -ne '^(?:PCI\\(?:VEN_8086&DEV_(43F0|A0F0|02F0|06F0|34F0|3DF0|4DF0|2723|2725|7A70|7AF0|51F0|51F1|54F0|7F70|7740|A840|7E40|E440)|VEN_8086&DEV_272B|VEN_10EC&DEV_(C852|B852|B85B|8922)|VEN_14C3&DEV_(7902|7961|0608|7922|0616|7925|0717|7927|6639|0738))|USB\\VID_2357&PID_0150)(?=&|\\|$)') {
            $fail += "supported-card pattern drifted: $SupportedCardPattern"
        }
        foreach ($d in $SupportedIntelIds) {
            if ("PCI\VEN_8086&DEV_$d&SUBSYS_00748086&REV_00\3&1" -notmatch $SupportedCardPattern) { $fail += "8086:$d not accepted" }
            if ("PCI\VEN_8086&DEV_$($d)1&SUBSYS_00748086" -match $SupportedCardPattern) { $fail += "5-digit Intel DEV_$($d)1 matched" }
        }
        foreach ($mtkDev in '7902', '7961', '0608', '7922', '0616', '7925', '0717', '7927', '6639', '0738') {
            if ("PCI\VEN_14C3&DEV_$mtkDev&SUBSYS_60401A3B&REV_00\4&1" -notmatch $SupportedCardPattern) { $fail += "14C3:$mtkDev not accepted" }
            if ("PCI\VEN_14C3&DEV_$($mtkDev)1&SUBSYS_60401A3B" -match $SupportedCardPattern) { $fail += "5-digit MediaTek DEV_$($mtkDev)1 matched" }
        }
        foreach ($rtlDev in 'C852', 'B852', 'B85B', '8922') {
            if ("PCI\VEN_10EC&DEV_$rtlDev&SUBSYS_000010EC\4&1" -notmatch $SupportedCardPattern) { $fail += "10EC:$rtlDev not accepted" }
            if ("PCI\VEN_10EC&DEV_$($rtlDev)0&SUBSYS_000010EC" -match $SupportedCardPattern) { $fail += "5-digit Realtek DEV_$($rtlDev)0 matched" }
        }
        if ('USB\VID_2357&PID_0150\00E04C000001' -notmatch $SupportedCardPattern) { $fail += 'USB 2357:0150 not accepted' }
        if ('USB\VID_2357&PID_01500\1' -match $SupportedCardPattern) { $fail += '5-digit USB PID_01500 matched' }

        $be211 = Dev 'PCI\VEN_8086&DEV_A840&SUBSYS_00E48086\3&1' 'Intel(R) Wi-Fi 7 BE211 320MHz'
        if (Test-SupportedWifiCard $be211) { $fail += 'A840 BE211 should be refused' }
        $e440Gf = Dev 'PCI\VEN_8086&DEV_E440&SUBSYS_00948086\3&1' 'Intel(R) Wi-Fi 6E AX211'
        $e440Wh = Dev 'PCI\VEN_8086&DEV_E440&SUBSYS_01148086\3&1' 'Intel(R) Wi-Fi 7 BE211'
        if (-not (Test-SupportedWifiCard $e440Gf) -or (Test-SupportedWifiCard $e440Wh)) { $fail += 'E440 must only accept SUBSYS_00948086' }
        $cnvi7 = Dev 'PCI\VEN_8086&DEV_7740&SUBSYS_00E48086\3&1' 'Intel(R) Wi-Fi 7 BE201 320MHz'
        if (Test-SupportedWifiCard $cnvi7) { $fail += '7740 BE201 should be refused' }
        if (Test-UnportedCnviRadio (Dev 'PCI\VEN_8086&DEV_7740&SUBSYS_00948086\3&1' 'winawdl register proxy')) { $fail += '7740 winawdl register proxy should not be refused' }

        $rtlPnp = @(
            (Dev 'PCI\VEN_10EC&DEV_8852&SUBSYS_885217AA&REV_00\4&1' ''),
            (Dev 'PCI\VEN_10EC&DEV_8168&SUBSYS_86771043&REV_15\4&2' 'Realtek PCIe GbE Family Controller')
        )
        $rtlNics = @((Nic 'PCI\VEN_10EC&DEV_8168&SUBSYS_86771043&REV_15\4&2' 14 '802.3'))
        $sel = @(Select-WirelessDevices $rtlPnp $rtlNics)
        if ($sel.Count -ne 1 -or $sel[0].InstanceId -notmatch 'DEV_8852') { $fail += 'Select-WirelessDevices failed to pick RTL8852AE only' }
        $msg = Format-UnsupportedCardMessage $sel
        if (-not (Ascii $msg) -or -not $msg.Contains('10EC:8852') -or $msg.Contains('8168')) { $fail += 'Format-UnsupportedCardMessage output unexpected' }

        # 4. Firewall helper checks.
        $fwTarget = 'C:\Program Files\LocalBridge\plugins\airdrop'
        if (-not (Test-NekoDropFirewallProgram "$fwTarget\python\python.exe" $fwTarget)) { $fail += 'python.exe firewall path not matched' }
        if (Test-NekoDropFirewallProgram 'C:\Python312\python.exe' $fwTarget) { $fail += 'unrelated python.exe matched' }
        $fwHits = @(Select-BlockingNekoDropFirewallRules @(
            [pscustomobject]@{ DisplayName = 'Blocked'; Action = 'Block'; Program = "$fwTarget\python\python.exe" },
            [pscustomobject]@{ DisplayName = 'Allowed'; Action = 'Allow'; Program = "$fwTarget\python\python.exe" }
        ) $fwTarget)
        if ($fwHits.Count -ne 1 -or $fwHits[0].DisplayName -ne 'Blocked') { $fail += 'firewall block rule selection failed' }

        # 5. PS AST parse check.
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
    Write-Host 'install-airdrop.ps1 self-test: path guards, service ownership, Wi-Fi catalog, firewall helpers, and AST parse passed'
    exit 0
}

# ----------------------------------------------------------------- Elevation
$isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole(
    [Security.Principal.WindowsBuiltInRole]::Administrator
)
if (-not $isAdmin) {
    Write-Host 'install-airdrop.ps1 requires administrator privileges.'
    exit 1
}

$LogDir = Join-Path $env:ProgramData 'LocalBridge'
New-Item -ItemType Directory -Path $LogDir -Force | Out-Null
if (Test-IsReparsePoint $LogDir) {
    throw "Refusing reparse point log directory: $LogDir"
}
Set-DirectoryHardenedAcl -Path $LogDir

$LogPath = Join-Path $LogDir 'airdrop-install.log'
$ErrorLogPath = Join-Path $LogDir 'airdrop-install-error.txt'
if (Test-IsReparsePoint $ErrorLogPath) { throw "Refusing reparse point error log: $ErrorLogPath" }
Remove-Item -LiteralPath $ErrorLogPath -Force -ErrorAction SilentlyContinue

if (-not $DryRun) {
    if (Test-IsReparsePoint $LogPath) { throw "Refusing reparse point log file: $LogPath" }
    Start-Transcript -LiteralPath $LogPath -Force | Out-Null
}

$script:ServiceWasRunning = $false
trap {
    $errText = ($_ | Out-String).Trim()
    try {
        [IO.File]::WriteAllText($ErrorLogPath, $errText, (New-Object Text.UTF8Encoding $false))
    } catch { }
    if (-not $DryRun -and $script:ServiceWasRunning) {
        try {
            $svc = Get-Service $ServiceName -ErrorAction SilentlyContinue
            if ($svc -and $svc.Status -ne 'Running') {
                Start-Service $ServiceName -ErrorAction SilentlyContinue
            }
        } catch { }
    }
    if (-not $DryRun) {
        try { Stop-Transcript | Out-Null } catch { }
    }
    Write-Error $errText
    exit 1
}

function Invoke-Step([string]$Title, [scriptblock]$Action) {
    Write-Host "  $Title"
    if (-not $DryRun) { & $Action }
}

# Validate TargetDir and optional StageDir before touching anything.
$targetCheck = Test-SafeInstallPath -Path $TargetDir -AllowNonExistent:(-not [string]::IsNullOrWhiteSpace($StageDir))
if (-not $targetCheck.Valid) {
    throw "Invalid TargetDir '$TargetDir': $($targetCheck.Reason)"
}
$TargetDir = $targetCheck.FullPath

if (-not [string]::IsNullOrWhiteSpace($StageDir)) {
    if ($RepairOnly) {
        throw '-StageDir and -RepairOnly cannot be used together.'
    }
    $stageCheck = Test-SafeInstallPath -Path $StageDir
    if (-not $stageCheck.Valid) {
        throw "Invalid StageDir '$StageDir': $($stageCheck.Reason)"
    }
    $StageDir = $stageCheck.FullPath
    if (-not (Test-Path -LiteralPath (Join-Path $StageDir 'NekoDropService.exe') -PathType Leaf)) {
        throw "StageDir is missing NekoDropService.exe: $StageDir"
    }
} elseif (-not (Test-Path -LiteralPath (Join-Path $TargetDir 'NekoDropService.exe') -PathType Leaf)) {
    throw "TargetDir is missing NekoDropService.exe: $TargetDir"
}

# Check external NekoDropService ownership before stopping or modifying anything.
$existingBinPath = Get-RegisteredServiceBinaryPath $ServiceName
$ownership = Test-ServiceOwnership -ServiceBinaryPath $existingBinPath -TargetDirPath $TargetDir -Takeover:$ForceTakeover
if (-not $ownership.Allowed) {
    throw $ownership.Reason
}
if ($ownership.Conflict -and $ForceTakeover) {
    Write-Host "  Takeover approved: replacing external NekoDropService ($($ownership.ExistingExe))"
}

# Check Wi-Fi hardware support before modifying drivers or services.
$pnpAll = @(Get-PnpDevice -PresentOnly)
if (-not ($pnpAll | Where-Object { Test-SupportedWifiCard $_ })) {
    $cnviWifi7 = $pnpAll | Where-Object { Test-UnportedCnviRadio $_ } | Select-Object -First 1
    if ($cnviWifi7) { throw (Format-CnviWifi7Message $cnviWifi7) }
    $unportedBe211 = $pnpAll | Where-Object { Test-UnportedBe211 $_.InstanceId $_.FriendlyName } | Select-Object -First 1
    if ($unportedBe211) {
        if ($unportedBe211.InstanceId -match '^PCI\\VEN_8086&DEV_E440(?=&|\\|$)') {
            throw 'Panther Lake E440: AirDrop sidecar supports the AX211 GF variant (SUBSYS_00948086) only.'
        }
        throw $Be211UnsupportedMessage
    }
    $refusal = $null
    try {
        $adapters = @()
        try { $adapters = @(Get-NetAdapter -IncludeHidden -ErrorAction Stop) } catch { }
        $refusal = Format-UnsupportedCardMessage (Select-WirelessDevices $pnpAll $adapters)
    } catch { }
    if (-not $refusal) { $refusal = $NoSupportedCard }
    throw $refusal
}

Write-Host '1. Runtime files & permissions'
Invoke-Step 'Stop running AirDrop service and target processes' {
    Stop-ServiceAndTargetProcesses $TargetDir
    if ($ownership.Conflict -and $ownership.ExistingExe) {
        $extRoot = Split-Path -Parent $ownership.ExistingExe
        if ($extRoot) { Stop-ProcessesInTarget $extRoot | Out-Null }
    }
}

if (-not [string]::IsNullOrWhiteSpace($StageDir)) {
    Invoke-Step "Sync stage directory into $TargetDir" {
        Copy-StageDirectory -FromDir $StageDir -ToDir $TargetDir
    }
} else {
    Invoke-Step "Harden ACL permissions on $TargetDir" {
        Set-DirectoryHardenedAcl -Path $TargetDir
    }
}

Write-Host '2. Driver signing & registration'
$driverDir = Join-Path $TargetDir 'driver'
$regProxyInf = Join-Path $driverDir 'winawdl_regproxy.inf'
if (-not $DryRun -and -not (Test-Path -LiteralPath $regProxyInf -PathType Leaf)) {
    throw "Required driver INF is missing: $regProxyInf"
}
$winusbInf = Join-Path $driverDir 'nekodrop_winusb.inf'
$hasWinusb = Test-Path -LiteralPath $winusbInf -PathType Leaf
if (-not $hasWinusb) {
    $usbPresent = [bool]@($pnpAll | Where-Object { "$($_.InstanceId)" -match '^USB\\VID_2357&PID_0150(?=&|\\|$)' }).Count
    $pciPresent = [bool]@($pnpAll | Where-Object { (Test-SupportedWifiCard $_) -and "$($_.InstanceId)" -match '^PCI\\' }).Count
    if ($usbPresent -and -not $pciPresent) {
        throw 'The TP-Link RTL8832CU USB adapter requires driver\nekodrop_winusb.inf, which is missing from this runtime package.'
    }
}

Invoke-Step 'Sign register-proxy driver with local self-signed certificate and trust it' {
    foreach ($store in $TrustStores) {
        Get-ChildItem "Cert:\LocalMachine\$store" | Where-Object { $_.Subject -eq $CertSubject } | Remove-Item -ErrorAction SilentlyContinue
    }
    $certStore = 'Cert:\LocalMachine\My'
    $cert = New-SelfSignedCertificate -Type CodeSigningCert -Subject $CertSubject `
        -CertStoreLocation $certStore -KeyExportPolicy NonExportable `
        -HashAlgorithm SHA256 -NotAfter (Get-Date).AddYears(10)
    try {
        $publicCer = Join-Path $driverDir 'localbridge-airdrop-signing.cer'
        Export-Certificate -Cert $cert -FilePath $publicCer | Out-Null
        foreach ($store in $TrustStores) {
            Import-Certificate -FilePath $publicCer -CertStoreLocation "Cert:\LocalMachine\$store" | Out-Null
        }

        $signtool = @(
            (Join-Path $TargetDir 'tools\signtool\signtool.exe'),
            (Join-Path $TargetDir 'shell\signtool.exe')
        ) | Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Select-Object -First 1

        $driverFiles = @('winawdl_regproxy.cat', 'winawdl_regproxy.dll')
        if ($hasWinusb -and (Test-Path -LiteralPath (Join-Path $driverDir 'nekodrop_winusb.cat') -PathType Leaf)) {
            $driverFiles += 'nekodrop_winusb.cat'
        }

        foreach ($file in $driverFiles) {
            $full = Join-Path $driverDir $file
            if (-not (Test-Path -LiteralPath $full -PathType Leaf)) {
                throw "Expected driver file missing for signing: $full"
            }
            $primaryErr = $null
            try {
                $r = Set-AuthenticodeSignature -FilePath $full -Certificate $cert -HashAlgorithm SHA256 -ErrorAction Stop
                if ($r.Status -ne 'Valid' -or $r.SignerCertificate.Thumbprint -ne $cert.Thumbprint) {
                    $primaryErr = "$($r.Status): $($r.StatusMessage)"
                }
            } catch {
                $primaryErr = $_.Exception.Message
            }
            if ($null -eq $primaryErr) { continue }
            if (-not $signtool) { throw "$file could not be signed: $primaryErr" }

            Write-Host "    Set-AuthenticodeSignature failed on $file ($primaryErr); retrying with signtool.exe"
            $st = Invoke-SignTool $signtool @('sign', '/fd', 'SHA256', '/sm', '/s', 'My', '/sha1', $cert.Thumbprint, $full)
            $v = Get-AuthenticodeSignature -FilePath $full
            $stVerified = $false
            if ($st.Exit -eq 0 -and $v.SignerCertificate.Thumbprint -eq $cert.Thumbprint) {
                if ($v.Status -eq 'Valid') {
                    $stVerified = $true
                } else {
                    if ((Invoke-SignTool $signtool @('verify', '/pa', '/q', $full)).Exit -eq 0) { $stVerified = $true }
                }
            }
            if (-not $stVerified) {
                throw "$file could not be signed: Set-AuthenticodeSignature=$primaryErr; signtool (exit $($st.Exit), verify=$($v.Status)): $($st.Output)"
            }
        }
    } finally {
        Remove-Item "$certStore\$($cert.Thumbprint)" -DeleteKey -ErrorAction SilentlyContinue
    }
}

Invoke-Step 'Add driver package(s) to Windows driver store' {
    $pnputil = if (-not [Environment]::Is64BitProcess -and (Test-Path "$env:WINDIR\sysnative\pnputil.exe")) {
        "$env:WINDIR\sysnative\pnputil.exe"
    } elseif (Test-Path "$env:WINDIR\System32\pnputil.exe") {
        "$env:WINDIR\System32\pnputil.exe"
    } else {
        'pnputil.exe'
    }
    & $pnputil /add-driver $regProxyInf | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "pnputil /add-driver failed for winawdl_regproxy.inf (exit $LASTEXITCODE)" }
    if ($hasWinusb) {
        & $pnputil /add-driver $winusbInf | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "pnputil /add-driver failed for nekodrop_winusb.inf (exit $LASTEXITCODE)" }
    }
}

Write-Host '3. Network & firewall'
Invoke-Step 'Configure TAP-Windows adapter (best-effort)' {
    $setupTap = @((Join-Path $TargetDir 'setup-tap.ps1'), (Join-Path $PSScriptRoot 'setup-tap.ps1')) |
        Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Select-Object -First 1
    $tapExe = @((Join-Path $TargetDir 'tap-windows.exe'), (Join-Path $PSScriptRoot 'tap-windows.exe')) |
        Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Select-Object -First 1
    if ($setupTap) {
        try {
            if ($tapExe) {
                & $setupTap -TapSetup $tapExe | Out-Host
            } else {
                & $setupTap | Out-Host
            }
        } catch {
            Write-Host "    TAP adapter not ready ($($_.Exception.Message)); concurrent mode will fall back to on-demand"
        }
    } else {
        Write-Host '    setup-tap.ps1 not present; skipping TAP adapter provisioning'
    }
}

Invoke-Step "Configure AirDrop-only firewall rules ($FirewallGroup)" {
    Get-NetFirewallRule -Group $FirewallGroup -ErrorAction SilentlyContinue | Remove-NetFirewallRule -ErrorAction SilentlyContinue
    try {
        $blocked = @(Get-NetFirewallApplicationFilter -ErrorAction SilentlyContinue |
            Where-Object { Test-NekoDropFirewallProgram $_.Program $TargetDir } |
            ForEach-Object { $_ | Get-NetFirewallRule -ErrorAction SilentlyContinue } |
            Where-Object { "$($_.Action)" -eq 'Block' })
        if ($blocked.Count -gt 0) {
            $blocked | Remove-NetFirewallRule -ErrorAction SilentlyContinue
            Write-Host "    Removed $($blocked.Count) conflicting Windows Firewall block rule(s)"
        }
    } catch { }

    $common = @{ Group = $FirewallGroup; Direction = 'Inbound'; Action = 'Allow'; Profile = 'Any'; RemoteAddress = 'fe80::/64' }
    New-NetFirewallRule @common -DisplayName 'LocalBridge AirDrop receiver' -Protocol TCP -LocalPort '8771-8779', '18771-18779', '28771-28779' | Out-Null
    New-NetFirewallRule @common -DisplayName 'LocalBridge AirDrop discovery' -Protocol UDP -LocalPort 5353 | Out-Null

    $pyExe = Join-Path $TargetDir 'python\python.exe'
    if (Test-Path -LiteralPath $pyExe -PathType Leaf) {
        New-NetFirewallRule -Group $FirewallGroup -DisplayName 'LocalBridge AirDrop engine' -Direction Inbound -Action Allow -Profile Any -Program $pyExe -RemoteAddress 'fe80::/64', 'LocalSubnet' | Out-Null
    }
}

Write-Host '4. NekoDropService registration & managed marker'
Invoke-Step "Register and start $ServiceName" {
    $exe = Join-Path $TargetDir 'NekoDropService.exe'
    if (-not (Test-Path -LiteralPath $exe -PathType Leaf)) {
        throw "NekoDropService.exe is missing in $TargetDir"
    }
    if (-not (Get-Service $ServiceName -ErrorAction SilentlyContinue)) {
        New-Service -Name $ServiceName -BinaryPathName "`"$exe`"" -DisplayName 'LocalBridge AirDrop (NekoDropService)' `
            -Description 'AirDrop sidecar service managed by LocalBridge.' -StartupType Automatic | Out-Null
        & "$env:SystemRoot\System32\sc.exe" failure $ServiceName reset= 86400 actions= restart/5000/restart/30000/""/0 | Out-Null
    } else {
        $existingStartType = (Get-Service -Name $ServiceName -ErrorAction SilentlyContinue).StartType
        $arguments = if ($existingStartType -ne 'Disabled') {
            'config {0} binPath= "\"{1}\"" start= auto' -f $ServiceName, $exe
        } else {
            'config {0} binPath= "\"{1}\""' -f $ServiceName, $exe
        }
        $config = Start-Process -FilePath "$env:SystemRoot\System32\sc.exe" -ArgumentList $arguments -WindowStyle Hidden -Wait -PassThru
        if ($config.ExitCode -ne 0) { throw "sc.exe config $ServiceName binPath exited $($config.ExitCode)" }
    }

    $serviceDisabled = (Get-Service -Name $ServiceName -ErrorAction Stop).StartType -eq 'Disabled'
    if (-not $serviceDisabled) {
        try {
            Start-Service $ServiceName -ErrorAction Stop
        } catch {
            $cause = $_.Exception
            while ($cause -and $cause -isnot [System.ComponentModel.Win32Exception]) {
                $cause = $cause.InnerException
            }
            if (-not $cause -or $cause.NativeErrorCode -ne 1058) { throw }
            $serviceDisabled = $true
        }
    }
    if ($serviceDisabled) {
        Write-Warning "$ServiceName is disabled. Set it to Automatic and start it in Windows Services to enable AirDrop."
    }

    Write-ManagedMarker $TargetDir
}

if ($DryRun) {
    Write-Host 'Dry run complete: no system changes were made.'
} else {
    Write-Host 'LocalBridge AirDrop runtime installed successfully.'
    try { Stop-Transcript | Out-Null } catch { }
}
exit 0
