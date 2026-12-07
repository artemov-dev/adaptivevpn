[CmdletBinding()]
param(
    [Parameter(Mandatory)] [string] $Package,
    [Parameter(Mandatory)] [string] $PayloadDirectory,
    [Parameter(Mandatory)] [string] $ActionsExecutable,
    [Parameter(Mandatory)] [string] $LogDirectory
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
if (-not [Security.Principal.WindowsPrincipal]::new($identity).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Run this test in an elevated PowerShell on a disposable Windows x64 machine.'
}
$packagePath = (Resolve-Path -LiteralPath $Package).Path
$payload = (Resolve-Path -LiteralPath $PayloadDirectory).Path
$actions = (Resolve-Path -LiteralPath $ActionsExecutable).Path
$logs = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($LogDirectory)
$null = [IO.Directory]::CreateDirectory($logs)
$dir = Join-Path $env:ProgramFiles 'AdaptiveVPN Client'
$legacy = Join-Path $env:ProgramFiles 'AdaptiveVPN'
$menu = Join-Path ([Environment]::GetFolderPath('CommonPrograms')) 'AdaptiveVPN.lnk'
$key = 'HKLM:\Software\AdaptiveVPN\Installer'
$run = 'HKLM:\Software\Microsoft\Windows\CurrentVersion\Run'
$installer = New-Object -ComObject WindowsInstaller.Installer

function Get-Product([string] $Path) {
    $database = $installer.OpenDatabase($Path, 0)
    $view = $database.OpenView('SELECT `Property`, `Value` FROM `Property`')
    try {
        [void]$view.Execute()
        $properties = @{}
        while ($record = $view.Fetch()) { $properties[$record.StringData(1)] = $record.StringData(2) }
        return $properties
    } finally {
        [void]$view.Close()
        [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($view)
        [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($database)
    }
}

function Invoke-Package([string] $Operation, [string] $Path, [string] $Name, [int] $Expected = 0, [string] $Property = '') {
    $log = Join-Path $logs "$Name.log"
    $process = Start-Process msiexec.exe -ArgumentList "$Operation `"$Path`" /qn /norestart /l*v `"$log`" $Property" -Wait -PassThru
    if ($process.ExitCode -ne $Expected) {
        Get-Content -LiteralPath $log -Tail 60
        throw "Windows Installer returned $($process.ExitCode) for $Name, expected $Expected. See $log."
    }
}

function Assert-Installed([hashtable] $Product) {
    $arp = "HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\$($Product.ProductCode)"
    $entry = Get-ItemProperty -LiteralPath $arp
    if ($entry.DisplayName -ne 'AdaptiveVPN' -or $entry.DisplayVersion -ne $Product.ProductVersion -or
        $entry.UninstallString -notmatch 'MsiExec' -or $entry.WindowsInstaller -ne 1) {
        throw 'Programs and Features registration is incomplete.'
    }
    $service = Get-Service -Name AdaptiveVPN
    if ($service.Status -ne 'Running') { throw 'AdaptiveVPN service did not start.' }
    $service.Dispose()
    if ((Get-ItemPropertyValue -LiteralPath $key -Name OperatorSid) -ne $identity.User.Value) { throw 'Wrong VPN operator SID.' }
    if (-not (Test-Path -LiteralPath $menu)) { throw 'Start menu shortcut is missing.' }
    if ((Get-ItemPropertyValue -LiteralPath $run -Name AdaptiveVPN) -ne ('"' + (Join-Path $dir 'AdaptiveVPN.exe') + '" --auto-connect')) { throw 'Wrong logon command.' }
    $paths = [Environment]::GetEnvironmentVariable('Path', 'Machine') -split ';' | ForEach-Object { $_.TrimEnd('\') }
    if (@($paths | Where-Object { $_ -ieq $dir }).Count -ne 1) { throw 'The program path must appear exactly once.' }
    foreach ($file in Get-ChildItem -LiteralPath $payload -File) {
        if ((Get-FileHash -LiteralPath (Join-Path $dir $file.Name)).Hash -ne (Get-FileHash -LiteralPath $file.FullName).Hash) {
            throw "Installed file does not match the payload: $($file.Name)"
        }
    }
    & (Join-Path $dir 'avp-client.exe') status
    if ($LASTEXITCODE -ne 0) { throw 'The operator could not query the service.' }
}

$candidate = Get-Product $packagePath
$upgradeCode = $candidate.UpgradeCode
$related = @($installer.RelatedProducts($upgradeCode) | Where-Object { $_ })
if ((Get-Service -Name AdaptiveVPN -ErrorAction SilentlyContinue) -or (Test-Path -LiteralPath $dir) -or
    (Test-Path -LiteralPath $legacy) -or (Test-Path -LiteralPath $menu) -or $related.Count -ne 0) {
    throw 'The test requires a clean machine without AdaptiveVPN.'
}

$build = Join-Path $PSScriptRoot 'Build-MSI.ps1'
$olderPath = Join-Path $logs 'previous.msi'
$brokenPath = Join-Path $logs 'broken.msi'
$profile = Join-Path $env:LOCALAPPDATA ("AdaptiveVPN\Profiles\installer-test-" + [guid]::NewGuid().ToString('N'))
$marker = Join-Path $profile 'client.json'
$installedProducts = [Collections.Generic.List[string]]::new()
try {
    $null = [IO.Directory]::CreateDirectory($profile)
    Set-Content -LiteralPath $marker -Value '{}' -Encoding Ascii
    $version = [version]$candidate.ProductVersion
    if ($version -le [version]'0.0.0') { throw 'The candidate needs a nonzero release version.' }
    if ($version.Build -gt 0) { $older = [version]::new($version.Major, $version.Minor, ($version.Build - 1)) }
    elseif ($version.Minor -gt 0) { $older = [version]::new($version.Major, ($version.Minor - 1), 0) }
    else { $older = [version]::new(($version.Major - 1), 0, 0) }
    if ($version.Build -ge 65535) { throw 'The test needs room for a newer patch version.' }
    $newer = [version]::new($version.Major, $version.Minor, ($version.Build + 1))
    & $build -PayloadDirectory $payload -ActionsExecutable $actions -Architecture amd64 -Version $older.ToString() -OutputPath $olderPath
    $previous = Get-Product $olderPath
    $installedProducts.Add($previous.ProductCode)
    Invoke-Package /i $olderPath 'clean'
    Assert-Installed $previous

    $installedProducts.Add($candidate.ProductCode)
    Invoke-Package /i $packagePath 'upgrade' -Property "AVPOPERATOR=$($identity.User.Value)"
    if ($installer.ProductState($previous.ProductCode) -ne -1) { throw 'The previous MSI is still registered.' }
    Assert-Installed $candidate

    $brokenPayload = Join-Path $logs 'broken-payload'
    $null = New-Item -ItemType Directory -Path $brokenPayload
    Copy-Item -Path (Join-Path $payload '*') -Destination $brokenPayload
    Set-Content -LiteralPath (Join-Path $brokenPayload 'avp-client.exe') -Value 'invalid executable' -Encoding Ascii
    & $build -PayloadDirectory $brokenPayload -ActionsExecutable $actions -Architecture amd64 -Version $newer.ToString() -OutputPath $brokenPath
    $broken = Get-Product $brokenPath
    $installedProducts.Add($broken.ProductCode)
    Invoke-Package /i $brokenPath 'rollback' -Expected 1603
    if ($installer.ProductState($broken.ProductCode) -ne -1) { throw 'The failed upgrade stayed registered.' }
    Assert-Installed $candidate

    Invoke-Package /x $candidate.ProductCode 'uninstall'
    if ($installer.ProductState($candidate.ProductCode) -ne -1 -or (Get-Service -Name AdaptiveVPN -ErrorAction SilentlyContinue) -or
        (Test-Path -LiteralPath $dir) -or (Test-Path -LiteralPath $menu) -or
        ('AdaptiveVPN' -in (Get-Item -LiteralPath $run).GetValueNames())) { throw 'Uninstall left program resources.' }
    if ($dir -in ([Environment]::GetEnvironmentVariable('Path', 'Machine') -split ';' | ForEach-Object { $_.TrimEnd('\') })) {
        throw 'Uninstall left the program path.'
    }
    if ((Get-Content -LiteralPath $marker -Raw).Trim() -ne '{}') { throw 'The profile was changed or removed.' }
} finally {
    foreach ($product in $installedProducts) {
        if ($installer.ProductState($product) -eq 5) { Invoke-Package /x $product "cleanup-$product" }
    }
    if (Test-Path -LiteralPath $profile) { Remove-Item -LiteralPath $profile -Recurse -Force }
}
