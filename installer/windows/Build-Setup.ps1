[CmdletBinding()]
param(
    [Parameter(Mandatory)] [string] $MsiPath,
    [Parameter(Mandatory)] [ValidateSet('amd64', 'arm64')] [string] $Architecture,
    [Parameter(Mandatory)] [ValidatePattern('\.exe$')] [string] $OutputPath,
    [Parameter(Mandatory)] [string] $WixSdkDirectory,
    [string] $ZigExecutable = 'zig',
    [string] $WixExecutable = 'wix',
    [string[]] $WixExtensions = @('WixToolset.BootstrapperApplications.wixext', 'WixToolset.Util.wixext')
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

function Get-MsiMetadata([string] $Path) {
    $installer = $database = $summary = $view = $record = $null
    try {
        $installer = New-Object -ComObject WindowsInstaller.Installer
        $database = $installer.OpenDatabase($Path, 0) # msiOpenDatabaseModeReadOnly
        $summary = $database.SummaryInformation(0)
        $properties = @{ Platform = ([string]$summary.Property(7) -split ';', 2)[0] }
        $view = $database.OpenView('SELECT `Property`, `Value` FROM `Property`')
        $null = $view.Execute()
        while ($null -ne ($record = $view.Fetch())) {
            try {
                $name = $record.StringData(1)
                if ($name -in @('ProductName', 'ProductVersion', 'ProductCode', 'UpgradeCode')) {
                    $properties[$name] = $record.StringData(2)
                }
            } finally {
                $null = [Runtime.InteropServices.Marshal]::FinalReleaseComObject($record)
                $record = $null
            }
        }
        return $properties
    } finally {
        if ($null -ne $view) { $null = $view.Close() }
        foreach ($object in @($view, $summary, $database, $installer)) {
            if ($null -ne $object) { $null = [Runtime.InteropServices.Marshal]::FinalReleaseComObject($object) }
        }
    }
}

$msi = (Resolve-Path -LiteralPath $MsiPath).ProviderPath
$destination = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputPath)
$icon = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../../cmd/adaptivevpn/AdaptiveVPN.ico')).ProviderPath
$source = Join-Path $PSScriptRoot 'Setup.wxs'
$sdk = (Resolve-Path -LiteralPath $WixSdkDirectory).ProviderPath
$platform = @{ amd64 = 'x64'; arm64 = 'arm64' }[$Architecture]
$target = @{ amd64 = 'x86_64-windows-gnu'; arm64 = 'aarch64-windows-gnu' }[$Architecture]
$work = Join-Path ([IO.Path]::GetTempPath()) ('avp-setup-' + [guid]::NewGuid().ToString('N'))
$null = [IO.Directory]::CreateDirectory($work)

try {
    # Stage the MSI on the Windows filesystem for Windows Installer COM and WiX.
    $msiName = [IO.Path]::GetFileName($msi)
    $stagedMsi = Join-Path $work $msiName
    Copy-Item -LiteralPath $msi -Destination $stagedMsi
    $metadata = Get-MsiMetadata $stagedMsi
    $upgradeCode = [guid]::Empty
    $productCode = [guid]::Empty
    if ($metadata['ProductName'] -cne 'AdaptiveVPN' -or
        $metadata['ProductVersion'] -notmatch '^\d+\.\d+\.\d+$' -or
        -not [guid]::TryParseExact($metadata['ProductCode'], 'B', [ref]$productCode) -or
        -not [guid]::TryParseExact($metadata['UpgradeCode'], 'B', [ref]$upgradeCode) -or
        $upgradeCode -eq [guid]::Empty -or $productCode -eq [guid]::Empty) {
        throw 'The input must be an AdaptiveVPN MSI with a product version, product code, and upgrade code.'
    }
    if ($metadata.Platform -ne $platform) {
        throw "The MSI platform '$($metadata.Platform)' does not match '$Architecture'."
    }

    $actions = Join-Path $work 'SetupActions.dll'
    & $ZigExecutable c++ -target $target -Os -shared -o $actions `
        -I (Join-Path $sdk 'wixtoolset.bootstrapperapplicationapi/build/native/include') `
        -I (Join-Path $sdk 'wixtoolset.wixstandardbootstrapperapplicationfunctionapi/lib/native/include') `
        (Join-Path $PSScriptRoot 'SetupActions.cpp') -ladvapi32 -lmsi -lshell32 -lole32 -luuid -luser32
    if ($LASTEXITCODE -ne 0) { throw "Building the Setup actions failed with exit code $LASTEXITCODE." }

    $stagedSetup = Join-Path $work ([IO.Path]::GetFileName($destination))
    $wixArguments = @('build', $source, '-arch', $platform, '-out', $stagedSetup, '-pdbtype', 'none',
        '-d', "MsiPath=$stagedMsi", '-d', "MsiName=$msiName", '-d', "IconPath=$icon",
        '-d', "ThemeDirectory=$PSScriptRoot", '-d', "ThemeFunctionsPath=$actions",
        '-d', "ProductVersion=$($metadata.ProductVersion)", '-d', "MsiUpgradeCode=$($metadata.UpgradeCode)",
        '-d', "MsiProductCode=$($metadata.ProductCode)")
    foreach ($extension in $WixExtensions) { $wixArguments += @('-ext', $extension) }
    & $WixExecutable @wixArguments
    if ($LASTEXITCODE -ne 0) { throw "WiX failed with exit code $LASTEXITCODE." }

    $null = [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($destination))
    Copy-Item -LiteralPath $stagedSetup -Destination $destination -Force
    Write-Output $destination
} finally {
    Remove-Item -LiteralPath $work -Recurse -Force
}
