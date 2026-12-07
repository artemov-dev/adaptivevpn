[CmdletBinding()]
param(
    [Parameter(Mandatory)] [string] $PayloadDirectory,
    [Parameter(Mandatory)] [string] $ActionsExecutable,
    [Parameter(Mandatory)] [ValidateSet('amd64', 'arm64')] [string] $Architecture,
    [Parameter(Mandatory)] [ValidatePattern('^\d+\.\d+\.\d+$')] [string] $Version,
    [Parameter(Mandatory)] [string] $OutputPath
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$versionParts = [version]$Version
if ($versionParts.Major -gt 255 -or $versionParts.Minor -gt 255 -or $versionParts.Build -gt 65535) {
    throw 'The release version does not fit Windows Installer ProductVersion.'
}
$packagePlatform = @{ amd64 = 'x64'; arm64 = 'Arm64' }[$Architecture]
$upgradeCode = '{AAB0CB0F-1F80-4829-AC35-106B6B42B634}'
$hash = [Security.Cryptography.SHA256]::Create()
try { $productBytes = $hash.ComputeHash([Text.Encoding]::ASCII.GetBytes("AdaptiveVPN/$Architecture/$Version")) }
finally { $hash.Dispose() }
$productCode = ([guid]::new([byte[]]$productBytes[0..15])).ToString('B').ToUpperInvariant()
$payload = (Resolve-Path -LiteralPath $PayloadDirectory).Path
$actions = (Resolve-Path -LiteralPath $ActionsExecutable).Path
$destination = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputPath)
$work = Join-Path ([IO.Path]::GetTempPath()) ('avp-msi-' + [guid]::NewGuid().ToString('N'))
$null = [IO.Directory]::CreateDirectory($work)

# Import standard Windows Installer tables using documented IDT types and keys.
function Import-Table([string] $Name, [string] $Columns, [string] $Types, [string] $Keys, [string[]] $Rows) {
    $nameFile = "$Name.idt"
    $lines = @($Columns, $Types, "$Name|$Keys") + $Rows
    [IO.File]::WriteAllLines((Join-Path $work $nameFile), @($lines.Replace('|', "`t").Replace('{pipe}', '|')), [Text.Encoding]::ASCII)
    $database.Import($work, $nameFile)
}

function Insert-Stream([string] $Table, [string] $Name, [string] $Path) {
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { throw "MSI stream source is missing for $Name" }
    $view = $database.OpenView(('SELECT * FROM `{0}`' -f $Table))
    try {
        $view.Execute()
        $record = $installer.CreateRecord(2)
        $record.StringData(1) = $Name
        $record.SetStream(2, $Path)
        $view.Modify(1, $record) # msiViewModifyInsert
    } finally { $view.Close() }
}

try {
    $installer = New-Object -ComObject WindowsInstaller.Installer
    $package = Join-Path $work 'AdaptiveVPN.msi'
    $database = $installer.OpenDatabase($package, 3) # msiOpenDatabaseModeCreate
    $summary = $database.SummaryInformation(20)
    $summary.Property(1) = 1252
    $summary.Property(2) = 'Installation Database'
    $summary.Property(3) = 'AdaptiveVPN'
    $summary.Property(4) = 'AdaptiveVPN'
    $summary.Property(7) = "$packagePlatform;1033"
    $summary.Property(9) = [guid]::NewGuid().ToString('B').ToUpperInvariant()
    $summary.Property(14) = 500
    $summary.Property(15) = 2 # Compressed source, per-machine installation.
    $summary.Persist()

    $files = [ordered]@{
        GuiExe = 'AdaptiveVPN.exe'
        GuiIcon = 'AdaptiveVPN.ico'
        ClientExe = 'avp-client.exe'
        AdminExe = 'avp-admin.exe'
        SetupExe = 'avp-setup.exe'
        Wintun = 'wintun.dll'
        WintunLicense = 'Wintun-LICENSE.txt'
    }
    $fileRows = @()
    $components = @()
    $featureComponents = @()
    $cabinet = @('.OPTION EXPLICIT', '.Set CabinetNameTemplate=payload.cab', '.Set DiskDirectoryTemplate=.', '.Set MaxDiskSize=0', '.Set Cabinet=on', '.Set Compress=on', '.Set CompressionType=MSZIP')
    $sequence = 0
    foreach ($id in $files.Keys) {
        $sequence++
        $name = $files[$id]
        $source = Join-Path $payload $name
        $file = Get-Item -LiteralPath $source
        if ($file.PSIsContainer -or $file.Length -eq 0) { throw "Invalid package file $name" }
        Copy-Item -LiteralPath $source -Destination (Join-Path $work $name)
        $fileRows += "$id|$id|$name|$($file.Length)|||16896|$sequence"
        # Both packages use the same 64-bit component paths, including on Windows ARM64.
        $guid = '{95F02C75-7735-4864-AB1B-' + $sequence.ToString('D12') + '}'
        $components += "$id|$guid|InstallDir|256||$id"
        $featureComponents += "Client|$id"
        $cabinet += '"' + $name + '" ' + $id
    }
    [IO.File]::WriteAllLines((Join-Path $work 'payload.ddf'), [string[]]$cabinet, [Text.Encoding]::ASCII)
    Push-Location $work
    try { & (Join-Path $env:SystemRoot 'System32\makecab.exe') /F payload.ddf | Out-Null; if ($LASTEXITCODE -ne 0) { throw 'Could not build the MSI cabinet.' } }
    finally { Pop-Location }

    Import-Table Property 'Property|Value' 's72|l0' Property @(
        'ProductName|AdaptiveVPN', 'Manufacturer|AdaptiveVPN', "ProductCode|$productCode", "ProductVersion|$Version", 'ProductLanguage|1033', "UpgradeCode|$upgradeCode", 'ALLUSERS|1', 'INSTALLLEVEL|1',
        'ARPPRODUCTICON|ProductIcon.ico', 'ARPNOMODIFY|1', 'ARPURLINFOABOUT|https://github.com/artemov-dev/adaptivevpn', 'REINSTALLMODE|amus',
        'SecureCustomProperties|AVPOPERATOR;AVP_OLDER;AVP_NEWER'
    )
    Import-Table Directory 'Directory|Directory_Parent|DefaultDir' 's72|S72|l255' Directory @(
        'TARGETDIR||SourceDir', 'ProgramFiles64Folder|TARGETDIR|.', 'InstallDir|ProgramFiles64Folder|AVPCLI~1{pipe}AdaptiveVPN Client:.', 'ProgramMenuFolder|TARGETDIR|.'
    )
    Import-Table Component 'Component|ComponentId|Directory_|Attributes|Condition|KeyPath' 's72|S38|s72|i2|S255|S72' Component $components
    Import-Table Feature 'Feature|Feature_Parent|Title|Description|Display|Level|Directory_|Attributes' 's38|S38|L64|L255|I2|i2|S72|i2' Feature @('Client||AdaptiveVPN|AdaptiveVPN client and service|1|1|InstallDir|0')
    Import-Table FeatureComponents 'Feature_|Component_' 's38|s72' 'Feature_|Component_' $featureComponents
    Import-Table File 'File|Component_|FileName|FileSize|Version|Language|Attributes|Sequence' 's72|s72|l255|i4|S72|S20|I2|i4' File $fileRows
    Import-Table Media 'DiskId|LastSequence|DiskPrompt|Cabinet|VolumeLabel|Source' 'i2|i4|L64|S255|S32|S72' DiskId @("1|$sequence||#payload.cab||")
    Import-Table CreateFolder 'Directory_|Component_' 's72|s72' 'Directory_|Component_' @('InstallDir|GuiExe')
    Import-Table Registry 'Registry|Root|Key|Name|Value|Component_' 's72|i2|l255|L255|L0|s72' Registry @('Logon|2|Software\Microsoft\Windows\CurrentVersion\Run|AdaptiveVPN|"[#GuiExe]" --auto-connect|GuiExe')
    Import-Table Environment 'Environment|Name|Value|Component_' 's72|l255|L255|s72' Environment @('ClientPath|=-*PATH|[~];[InstallDir]|GuiExe')
    Import-Table Shortcut 'Shortcut|Directory_|Name|Component_|Target|Arguments|Description|Hotkey|Icon_|IconIndex|ShowCmd|WkDir|DisplayResourceDLL|DisplayResourceId|DescriptionResourceDLL|DescriptionResourceId' 's72|s72|l255|s72|s72|S255|L255|I2|S72|I2|I2|S72|S255|I2|S255|I2' Shortcut @('StartMenu|ProgramMenuFolder|AdaptiveVPN|GuiExe|[#GuiExe]||AdaptiveVPN||ProductIcon.ico|0|1|InstallDir||||')
    Import-Table Binary 'Name|Data' 's72|v0' Name @()
    Import-Table Icon 'Name|Data' 's72|v0' Name @()
    Insert-Stream _Streams 'payload.cab' (Join-Path $work 'payload.cab')
    Copy-Item -LiteralPath $actions -Destination (Join-Path $work 'Actions.exe')
    Insert-Stream Binary 'Actions' (Join-Path $work 'Actions.exe')
    Insert-Stream Icon 'ProductIcon.ico' (Join-Path $work 'AdaptiveVPN.ico')

    Import-Table Upgrade 'UpgradeCode|VersionMin|VersionMax|Language|Attributes|Remove|ActionProperty' 's38|S20|S20|S255|i4|S255|s72' 'UpgradeCode|VersionMin|VersionMax|Language|Attributes' @(
        "$upgradeCode||$Version||1||AVP_OLDER", "$upgradeCode|$Version|||258||AVP_NEWER"
    )
    Import-Table LaunchCondition 'Condition|Description' 's255|l255' Condition @(
        'Installed OR VersionNT64|AdaptiveVPN requires 64-bit Windows.',
        'Installed OR NOT AVP_NEWER|A newer or equivalent AdaptiveVPN package is already installed.',
        'NOT RollbackDisabled OR UPGRADINGPRODUCTCODE|Enable Windows Installer rollback before installing or removing AdaptiveVPN.'
    )
    # Embedded EXE actions run under LocalSystem in the MSI script.
    Import-Table CustomAction 'Action|Type|Source|Target' 's72|i2|S72|S255' Action @(
        'AvpRollback|3330|Actions|rollback [ProductCode]',
        'AvpPrepare|3074|Actions|prepare [ProductCode] "[UserSID]" "[AVPOPERATOR]" "[InstallDir]."',
        'AvpPrepareRemove|3074|Actions|prepare-remove [ProductCode]',
        'AvpRollbackStop|3330|Actions|rollback-stop [ProductCode]',
        'AvpFinish|3074|Actions|finish [ProductCode]',
        'AvpCommit|3586|Actions|commit [ProductCode]'
    )
    Import-Table InstallExecuteSequence 'Action|Condition|Sequence' 's72|S255|I2' Action @(
        'FindRelatedProducts||50', 'LaunchConditions||100', 'CostInitialize||800', 'FileCost||900', 'CostFinalize||1000', 'InstallValidate||1400', 'InstallInitialize||1500',
        'ProcessComponents||1600', 'AvpRollback|NOT UPGRADINGPRODUCTCODE|1610', 'AvpPrepare|NOT UPGRADINGPRODUCTCODE AND REMOVE <> "ALL"|1620', 'AvpPrepareRemove|NOT UPGRADINGPRODUCTCODE AND REMOVE = "ALL"|1621',
        'UnpublishFeatures||1800', 'RemoveRegistryValues||2600', 'RemoveShortcuts||3200', 'RemoveEnvironmentStrings||3300', 'RemoveFiles||3500', 'RemoveFolders||3600', 'CreateFolders||3700',
        'InstallFiles||4000', 'CreateShortcuts||4500', 'WriteRegistryValues||5000', 'WriteEnvironmentStrings||5200',
        'AvpRollbackStop|NOT UPGRADINGPRODUCTCODE AND REMOVE <> "ALL"|5890', 'AvpFinish|NOT UPGRADINGPRODUCTCODE|5900',
        'RegisterUser||6000', 'RegisterProduct||6100', 'PublishFeatures||6300', 'PublishProduct||6400', 'AvpCommit|NOT UPGRADINGPRODUCTCODE|6450',
        'InstallExecute||6500', 'RemoveExistingProducts|AVP_OLDER|6550', 'InstallFinalize||6600'
    )

    Import-Table Dialog 'Dialog|HCentering|VCentering|Width|Height|Attributes|Title|Control_First|Control_Default|Control_Cancel' 's72|i2|i2|i2|i2|i4|L128|s50|S50|S50' Dialog @(
        'OperatorDialog|50|50|310|150|3|AdaptiveVPN Setup|Operator|Install|Cancel', 'DoneDialog|50|50|280|105|3|AdaptiveVPN Setup|Finish|Finish|Finish'
    )
    Import-Table Control 'Dialog_|Control|Type|X|Y|Width|Height|Attributes|Property|Text|Control_Next|Help' 's72|s50|s20|i2|i2|i2|i2|i4|S50|L0|S50|S50' 'Dialog_|Control' @(
        'OperatorDialog|Title|Text|14|11|282|17|3||Install AdaptiveVPN||',
        'OperatorDialog|Hint|Text|14|36|282|36|3||Windows account or SID allowed to control the VPN. Leave blank for the current user on a fresh install. Updates retain the current operator.||',
        'OperatorDialog|Operator|Edit|14|77|282|16|3|AVPOPERATOR|{128}|Install|',
        'OperatorDialog|Install|PushButton|174|121|58|17|3||Install|Cancel|', 'OperatorDialog|Cancel|PushButton|238|121|58|17|3||Cancel|Operator|',
        'DoneDialog|Status|Text|14|14|250|32|3||Windows Installer finished. Open AdaptiveVPN from the Start menu.||',
        'DoneDialog|Finish|PushButton|206|76|58|17|3||Finish|Finish|'
    )
    Import-Table ControlEvent 'Dialog_|Control_|Event|Argument|Condition|Ordering' 's72|s50|s50|l255|S255|I2' 'Dialog_|Control_|Event|Argument|Condition' @(
        'OperatorDialog|Install|EndDialog|Return|1|1', 'OperatorDialog|Cancel|EndDialog|Exit|1|1', 'DoneDialog|Finish|EndDialog|Return|1|1'
    )
    Import-Table InstallUISequence 'Action|Condition|Sequence' 's72|S255|I2' Action @(
        'FindRelatedProducts||50', 'LaunchConditions||100', 'CostInitialize||800', 'FileCost||900', 'CostFinalize||1000',
        'OperatorDialog|NOT Installed AND NOT REMOVE|1200', 'ExecuteAction||1300', 'DoneDialog|NOT Installed AND NOT REMOVE|-1'
    )
    $database.Commit()
    [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($summary)
    [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($database)
    [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($installer)
    $null = [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($destination))
    Copy-Item -LiteralPath $package -Destination $destination -Force
} finally {
    Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
}
