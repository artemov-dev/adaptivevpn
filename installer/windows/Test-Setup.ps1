[CmdletBinding()]
param(
    [Parameter(Mandatory)] [string] $SetupPath,
    [Parameter(Mandatory)] [string] $PreviousMsiPath,
    [Parameter(Mandatory)] [ValidatePattern('^\d+\.\d+\.\d+$')] [string] $Version,
    [Parameter(Mandatory)] [string] $ExpectedGui,
    [Parameter(Mandatory)] [string] $LogDirectory
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
if (-not [Security.Principal.WindowsPrincipal]::new($identity).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Run this test in an elevated PowerShell on a disposable Windows x64 machine.'
}
$setup = (Resolve-Path -LiteralPath $SetupPath).ProviderPath
$previous = (Resolve-Path -LiteralPath $PreviousMsiPath).ProviderPath
$logs = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($LogDirectory)
$null = [IO.Directory]::CreateDirectory($logs)
$gui = Join-Path $env:ProgramFiles 'AdaptiveVPN Client\AdaptiveVPN.exe'
$ownerKey = 'HKLM:\Software\AdaptiveVPN\Installer'
$appList = 'HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall'
$menu = Join-Path ([Environment]::GetFolderPath('CommonPrograms')) 'AdaptiveVPN.lnk'
$expectedHash = (Get-FileHash -LiteralPath $ExpectedGui).Hash

function Get-VisibleEntries {
    Get-ChildItem -LiteralPath $appList | ForEach-Object { Get-ItemProperty -LiteralPath $_.PSPath } |
        Where-Object { $_.PSObject.Properties['DisplayName'] -and $_.DisplayName -eq 'AdaptiveVPN' -and
            -not ($_.PSObject.Properties['SystemComponent'] -and $_.SystemComponent -eq 1) }
}

function Assert-Clean {
    if ((Get-Service AdaptiveVPN -ErrorAction SilentlyContinue) -or
        (Test-Path -LiteralPath (Split-Path -Parent $gui)) -or
        (Test-Path -LiteralPath (Join-Path $env:ProgramFiles 'AdaptiveVPN')) -or
        (Test-Path -LiteralPath $menu) -or @(Get-VisibleEntries).Count) {
        throw 'Expected no AdaptiveVPN installation on the test machine.'
    }
}

function Invoke-Setup([string] $Operation, [string] $Name) {
    $log = Join-Path $logs "$Name.log"
    $process = Start-Process -FilePath $setup -ArgumentList "$Operation -quiet -norestart -log `"$log`"" -Wait -PassThru
    if ($process.ExitCode -ne 0) {
        throw "Setup $Name returned $($process.ExitCode). See $log."
    }
}

function Assert-Installed {
    $entries = @(Get-VisibleEntries)
    if ((Get-Service AdaptiveVPN).Status -ne 'Running' -or
        (Get-ItemPropertyValue -LiteralPath $ownerKey -Name OperatorSid) -ne $identity.User.Value -or
        (Get-FileHash -LiteralPath $gui).Hash -ne $expectedHash -or
        -not (Test-Path -LiteralPath $menu) -or $entries.Count -ne 1 -or
        [version]$entries[0].DisplayVersion -notin @([version]$Version, [version]"$Version.0")) {
        throw 'Setup installed unexpected files, service configuration, or application entries.'
    }
}

Assert-Clean
$profile = Join-Path $env:LOCALAPPDATA ('AdaptiveVPN\Profiles\setup-test-' + [guid]::NewGuid().ToString('N'))
$marker = Join-Path $profile 'client.json'
$previousInstalled = $false
try {
    $null = [IO.Directory]::CreateDirectory($profile)
    [IO.File]::WriteAllText($marker, '{}')
    $markerHash = (Get-FileHash -LiteralPath $marker).Hash
    Invoke-Setup '-install' 'clean-install'
    Assert-Installed
    Invoke-Setup '-uninstall' 'clean-uninstall'
    Assert-Clean

    $previousLog = Join-Path $logs 'previous-msi.log'
    $previousInstalled = $true
    $process = Start-Process msiexec.exe -ArgumentList "/i `"$previous`" /qn /norestart /l*v `"$previousLog`"" -Wait -PassThru
    if ($process.ExitCode -ne 0) { throw "Previous MSI install returned $($process.ExitCode). See $previousLog." }
    Invoke-Setup '-install' 'upgrade'
    Assert-Installed

    [IO.File]::WriteAllText($gui, 'damaged AdaptiveVPN executable')
    Invoke-Setup '-repair' 'repair'
    Assert-Installed
    Invoke-Setup '-uninstall' 'uninstall'
    Assert-Clean
    if ((Get-FileHash -LiteralPath $marker).Hash -ne $markerHash) { throw 'Setup changed the existing profile.' }
    'Setup clean install, MSI upgrade, file repair, and uninstall passed.'
} finally {
    try { Invoke-Setup '-uninstall' 'cleanup' } catch { Write-Warning $_ }
    if ($previousInstalled -and (Get-Service AdaptiveVPN -ErrorAction SilentlyContinue)) {
        $null = Start-Process msiexec.exe -ArgumentList "/x `"$previous`" /qn /norestart" -Wait -PassThru
    }
    if (Test-Path -LiteralPath $marker) { Remove-Item -LiteralPath $marker }
    if (Test-Path -LiteralPath $profile) { Remove-Item -LiteralPath $profile }
}
