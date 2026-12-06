[CmdletBinding()]
param(
    [ValidateSet('Install', 'Reinstall', 'Uninstall')]
    [string] $Action = 'Install',
    [switch] $Service,
    [string] $PackageDirectory
)

& {
    $ErrorActionPreference = 'Stop'
    if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT -or -not $env:LOCALAPPDATA) {
        throw 'Run this script in PowerShell on Windows.'
    }

    $userDestination = "$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient"
    $serviceDestination = Join-Path ([Environment]::GetFolderPath('ProgramFiles')) 'AdaptiveVPN'
    $destination = $userDestination
    $baseFiles = @('avp-admin.exe', 'avp-client.exe', 'avp-setup.exe', 'wintun.dll', 'Wintun-LICENSE.txt')
    $desktopFiles = @('AdaptiveVPN.exe', 'AdaptiveVPN.ico')
    $files = $baseFiles + $desktopFiles

    function Assert-ProtectedAvpPath {
        param([string] $Path, [System.Security.AccessControl.FileSystemSecurity] $Security)
        $item = Get-Item -LiteralPath $Path -Force
        $sections = [Security.AccessControl.AccessControlSections]'Owner, Group, Access'
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) {
            throw "Unexpected reparse point at $Path."
        }
        # Windows can add auto-inheritance metadata to a protected DACL.
        $actual = (Get-Acl -LiteralPath $Path).GetSecurityDescriptorSddlForm($sections) -creplace 'D:P(?:AR)?(?:AI)?(?=\()', 'D:P'
        if ($actual -cne $Security.GetSecurityDescriptorSddlForm($sections)) {
            throw "Unexpected permissions at $Path."
        }
    }

    function New-ProtectedAvpDirectory {
        param([string] $Path)
        if (-not [IO.Directory]::Exists($Path)) {
            if ($PSVersionTable.PSEdition -eq 'Desktop') {
                $null = [IO.Directory]::CreateDirectory($Path, $directorySecurity)
            } else {
                [IO.FileSystemAclExtensions]::Create([IO.DirectoryInfo]::new($Path), $directorySecurity)
            }
        }
        Assert-ProtectedAvpPath $Path $directorySecurity
    }

    function Register-AvpService {
        $null = New-Service -Name 'AdaptiveVPN' -BinaryPathName $serviceCommand -DisplayName 'AdaptiveVPN' -StartupType Automatic
    }

    function Stop-AvpService {
        $controller = Get-Service -Name AdaptiveVPN
        $process = $null
        try {
            $serviceProcessId = (Get-CimInstance -ClassName Win32_Service -Filter "Name = 'AdaptiveVPN'").ProcessId
            if ($serviceProcessId) {
                $process = Get-Process -Id $serviceProcessId -ErrorAction SilentlyContinue
            }
            if ($controller.Status -ne 'Stopped') { Stop-Service -Name AdaptiveVPN }
            $controller.WaitForStatus('Stopped', [TimeSpan]::FromSeconds(60))
            # SCM can report Stopped while the executable still has an open handle.
            if ($process -and -not $process.WaitForExit(30000)) {
                throw 'The AdaptiveVPN service process did not exit.'
            }
        } finally {
            if ($process) { $process.Dispose() }
            $controller.Dispose()
        }
    }

    function Remove-AvpService {
        $null = & (Join-Path ([Environment]::SystemDirectory) 'sc.exe') delete AdaptiveVPN
        if ($LASTEXITCODE -ne 0) { throw 'Could not remove the AdaptiveVPN Windows service.' }
    }

    if ($Service) {
        $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
        $principal = [Security.Principal.WindowsPrincipal]::new($identity)
        if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
            throw 'Open PowerShell as administrator to install or remove the AdaptiveVPN service.'
        }
        $destination = $serviceDestination
        $serviceCommand = '"{0}\avp-client.exe" -service {1}' -f $destination, $identity.User.Value
        $serviceKey = 'HKLM:\SYSTEM\CurrentControlSet\Services\AdaptiveVPN'
        $directorySecurity = [Security.AccessControl.DirectorySecurity]::new()
        # Owner Rights restricts implicit DACL writes on newly created, inherited files.
        $directorySecurity.SetSecurityDescriptorSddlForm('O:BAG:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)(A;OICI;0x120089;;;OW)')
        $fileSecurity = [Security.AccessControl.FileSecurity]::new()
        $fileSecurity.SetSecurityDescriptorSddlForm('O:BAG:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x1200a9;;;BU)')
        if (Test-Path -LiteralPath $destination) { Assert-ProtectedAvpPath $destination $directorySecurity }
    }

    function Update-AvpPathValue {
        param([string] $Value, [bool] $Expand)

        $entries = $Value -split ';'
        $remaining = @(
            foreach ($entry in $entries) {
                $directory = $entry.Trim().Trim('"')
                if ($Expand) {
                    $directory = [Environment]::ExpandEnvironmentVariables($directory)
                }
                if ($directory.TrimEnd('\', '/') -ne $destination) {
                    $entry
                }
            }
        )
        if ($Action -eq 'Uninstall') {
            return $remaining -join ';'
        }
        if ($Service) {
            return (@($destination) + @($remaining | Where-Object { $_ })) -join ';'
        }
        if ($remaining.Count -lt $entries.Count) {
            return $Value
        }
        return (@($Value, $destination) | Where-Object { $_ }) -join ';'
    }

    function Update-AvpPath {
        # Keep the registry type and any unexpanded variables in the user's PATH.
        $environmentKey = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
        try {
            $userPath = $environmentKey.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
            $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
            if ($null -ne $userPath) {
                $kind = $environmentKey.GetValueKind('Path')
            }
            $updatedUserPath = Update-AvpPathValue $userPath ($kind -eq [Microsoft.Win32.RegistryValueKind]::ExpandString)
            $previousProcessPath = $env:Path
            $updatedProcessPath = Update-AvpPathValue $previousProcessPath $false
            $changeUserPath = $updatedUserPath -cne [string] $userPath

            if ($changeUserPath -and -not ('AdaptiveVpn.EnvironmentNotification' -as [type])) {
                Add-Type -Namespace AdaptiveVpn -Name EnvironmentNotification -MemberDefinition @'
[DllImport("user32.dll", CharSet = CharSet.Unicode)]
public static extern IntPtr SendMessageTimeout(IntPtr window, uint message, UIntPtr wParam,
    string lParam, uint flags, uint timeout, out UIntPtr result);
'@
            }

            $env:Path = $updatedProcessPath
            if ($changeUserPath) {
                try {
                    if ($updatedUserPath) {
                        $environmentKey.SetValue('Path', $updatedUserPath, $kind)
                    } else {
                        $environmentKey.DeleteValue('Path', $false)
                    }
                } catch {
                    $env:Path = $previousProcessPath
                    throw
                }
                $result = [UIntPtr]::Zero
                # Notify Explorer so newly opened terminals inherit the user PATH.
                $null = [AdaptiveVpn.EnvironmentNotification]::SendMessageTimeout(
                    [IntPtr]0xffff, 0x001a, [UIntPtr]::Zero, 'Environment', 2, 1000, [ref]$result)
            }
        } finally {
            $environmentKey.Dispose()
        }
    }

    function Get-AvpPackage {
        param([string] $Work, [string] $Client)

        if (-not [Environment]::Is64BitOperatingSystem) {
            throw 'AdaptiveVPN requires Windows x64 or ARM64.'
        }

        $nativeArchitecture = $env:PROCESSOR_ARCHITEW6432
        if (-not $nativeArchitecture) {
            $nativeArchitecture = $env:PROCESSOR_ARCHITECTURE
        }

        # Prefer the Windows processor architecture when PowerShell is emulated.
        $processorArchitecture = Get-CimInstance -ClassName Win32_Processor -Property Architecture -ErrorAction SilentlyContinue |
            Select-Object -First 1 -ExpandProperty Architecture
        switch ($processorArchitecture) {
            9 { $nativeArchitecture = 'AMD64' }
            12 { $nativeArchitecture = 'ARM64' }
        }

        $architecture = switch ($nativeArchitecture) {
            'AMD64' { 'amd64' }
            'ARM64' { 'arm64' }
            default { throw 'AdaptiveVPN requires Windows x64 or ARM64.' }
        }

        $package = "avp-windows-$architecture.zip"
        $avpZip = Join-Path $Work $package
        if ($PackageDirectory) {
            $localDirectory = (Resolve-Path -LiteralPath $PackageDirectory).ProviderPath
            $checksums = Join-Path $localDirectory 'SHA256SUMS'
            $pattern = '^(?<hash>[0-9a-f]{64})[ \t]+\*?' + [regex]::Escape($package) + '$'
            $hashes = @(foreach ($line in Get-Content -LiteralPath $checksums) {
                if ($line -match $pattern) { $Matches['hash'] }
            })
            if ($hashes.Count -ne 1) {
                throw "Expected one SHA-256 entry for $package in SHA256SUMS."
            }
            $avpHash = $hashes[0]
            [IO.File]::Copy((Join-Path $localDirectory $package), $avpZip)
        } else {
            $api = 'https://api.github.com/repos/artemov-dev/adaptivevpn'
            $release = Invoke-RestMethod -Uri "$api/releases/tags/v0.1.13" -UseBasicParsing
            $asset = $release.assets | Where-Object { $_.name -eq $package }
            if (-not $asset -or $asset.digest -notmatch '^sha256:[0-9a-f]{64}$') {
                throw "GitHub did not provide $package with its SHA-256 digest."
            }
            $avpHash = $asset.digest.Substring('sha256:'.Length)
            Invoke-WebRequest -UseBasicParsing -Uri $asset.browser_download_url -OutFile $avpZip
        }

        if ((Get-FileHash -LiteralPath $avpZip).Hash -ne $avpHash) {
            throw 'The Windows archive failed SHA-256 verification.'
        }

        Expand-Archive -LiteralPath $avpZip -DestinationPath $Client
        foreach ($file in $baseFiles) {
            if (-not (Test-Path -LiteralPath (Join-Path $Client $file) -PathType Leaf)) {
                throw "The Windows package is missing $file."
            }
        }
        # Older releases contain only the command-line tools and the setup wizard.
        $includedDesktopFiles = @($desktopFiles | Where-Object {
            Test-Path -LiteralPath (Join-Path $Client $_) -PathType Leaf
        })
        if ($includedDesktopFiles.Count -eq 1) {
            throw 'The Windows package must contain both AdaptiveVPN.exe and AdaptiveVPN.ico.'
        }
        $baseFiles + $includedDesktopFiles
    }

    function Remove-AvpStartupEntry {
        param([string] $Executable)

        $run = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Software\Microsoft\Windows\CurrentVersion\Run', $true)
        if ($null -eq $run) { return }
        try {
            if ($run.GetValue('AdaptiveVPN') -eq ('"{0}" --auto-connect' -f $Executable)) {
                $run.DeleteValue('AdaptiveVPN', $false)
            }
        } finally {
            $run.Dispose()
        }
    }

    function Update-AvpDesktopShortcut {
        param([string] $Executable, [string] $Work, [bool] $Present)

        $folderOption = if ($Present) { 'Create' } else { 'None' }
        $desktop = [Environment]::GetFolderPath('DesktopDirectory', $folderOption)
        if (-not $desktop) {
            if ($Present) { throw 'Windows did not provide a desktop directory.' }
            return
        }
        $path = Join-Path $desktop 'AdaptiveVPN.lnk'
        $existing = Test-Path -LiteralPath $path
        if (-not $existing -and -not $Present) { return }

        $shell = New-Object -ComObject WScript.Shell
        $icon = (Join-Path $destination 'AdaptiveVPN.ico') + ',0'
        if ($existing) {
            $item = Get-Item -LiteralPath $path -Force
            if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
                if ($Present) { throw 'The desktop name AdaptiveVPN.lnk is already in use.' }
                return
            }
            $previous = $shell.CreateShortcut($path)
            if (-not $Present) {
                if ($previous.TargetPath -eq $Executable) { [IO.File]::Delete($path) }
                return
            }
            $knownTargets = @((Join-Path $userDestination 'AdaptiveVPN.exe'), (Join-Path $serviceDestination 'AdaptiveVPN.exe'))
            if ($previous.TargetPath -notin $knownTargets) {
                throw 'The desktop name AdaptiveVPN.lnk is already used by another shortcut.'
            }
            if ($previous.TargetPath -eq $Executable -and $previous.IconLocation -eq $icon -and
                $previous.WorkingDirectory -eq $destination -and -not $previous.Arguments) { return }
        }

        # Create the COM output in the installation workspace, not at an existing desktop path.
        $staged = Join-Path $Work 'AdaptiveVPN.lnk'
        $shortcut = $shell.CreateShortcut($staged)
        $shortcut.TargetPath = $Executable
        $shortcut.WorkingDirectory = $destination
        $shortcut.IconLocation = $icon
        $shortcut.Description = 'AdaptiveVPN'
        $shortcut.Save()
        $pending = Join-Path $desktop ('.adaptivevpn-' + [guid]::NewGuid() + '.tmp')
        $backupLink = "$pending.backup"
        [IO.File]::Copy($staged, $pending)
        try {
            if ($existing) {
                [IO.File]::Replace($pending, $path, $backupLink)
                [IO.File]::Delete($backupLink)
            } else {
                [IO.File]::Move($pending, $path)
            }
        } catch {
            if (-not [IO.File]::Exists($path) -and [IO.File]::Exists($backupLink)) {
                [IO.File]::Move($backupLink, $path)
            }
            throw
        } finally {
            [IO.File]::Delete($pending)
        }
    }

    $work = "$destination-work-$([guid]::NewGuid())"
    $client = Join-Path $work 'client'
    $backup = Join-Path $work 'backup'
    if ($Service) { New-ProtectedAvpDirectory $work }
    $null = [IO.Directory]::CreateDirectory($backup)
    $keepBackup = $false
    try {
        if ($Action -ne 'Uninstall') {
            $packageFiles = @(Get-AvpPackage $work $client)
            if ($Service) {
                foreach ($file in $packageFiles) {
                    Set-Acl -LiteralPath (Join-Path $client $file) -AclObject $fileSecurity
                }
            }
        }

        try {
            $lock = [IO.FileStream]::new("$destination.lock", [IO.FileMode]::OpenOrCreate,
                [IO.FileAccess]::Write, [IO.FileShare]::None, 1, [IO.FileOptions]::DeleteOnClose)
        } catch {
            throw "Could not lock the AdaptiveVPN installation. $($_.Exception.Message)"
        }

        try {
            if ($Service) {
                $serviceRegistered = Test-Path -LiteralPath $serviceKey
                if ($serviceRegistered -and (Get-ItemPropertyValue -LiteralPath $serviceKey -Name ImagePath) -ne $serviceCommand) {
                    throw 'The AdaptiveVPN service belongs to another installation or Windows account.'
                }
            }
            if (Test-Path -LiteralPath $destination) {
                $directory = Get-Item -LiteralPath $destination -Force
                if (-not $directory.PSIsContainer -or ($directory.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
                    throw "Expected a regular directory at $destination."
                }
            }
            if ($Action -ne 'Uninstall') {
                if ($Service) {
                    New-ProtectedAvpDirectory $destination
                } else {
                    $null = [IO.Directory]::CreateDirectory($destination)
                }
            }
            $existingFiles = @()
            foreach ($file in $files) {
                $current = Join-Path $destination $file
                if (Test-Path -LiteralPath $current) {
                    if (-not (Test-Path -LiteralPath $current -PathType Leaf)) {
                        throw "Expected a file at $current."
                    }
                    if ($Service) { Assert-ProtectedAvpPath $current $fileSecurity }
                    $existingFiles += $file
                }
            }

            if ($Action -eq 'Install') {
                foreach ($file in $existingFiles) {
                    if ($file -notin $packageFiles -or (Get-FileHash -LiteralPath (Join-Path $destination $file)).Hash -ne
                        (Get-FileHash -LiteralPath (Join-Path $client $file)).Hash) {
                        throw 'A different version is installed. Close AdaptiveVPN and retry with -Action Reinstall.'
                    }
                }
            }
            $savedFiles = @()
            $installedFiles = @()
            $stoppedService = $false
            $createdService = $false
            $deletedService = $false
            $startedService = $false
            try {
                if ($Service -and $serviceRegistered -and $Action -ne 'Install') {
                    $stoppedService = (Get-Service -Name AdaptiveVPN).Status -ne 'Stopped'
                    Stop-AvpService
                }
                if ($Action -ne 'Install' -and $existingFiles) {
                    foreach ($process in Get-Process -Name avp-admin, avp-client, avp-setup, AdaptiveVPN -ErrorAction SilentlyContinue) {
                        if (-not $process.HasExited -and $process.Path -and
                            [IO.Path]::GetDirectoryName($process.Path) -eq $destination) {
                            throw 'Close the AdaptiveVPN client and setup window before continuing.'
                        }
                    }
                }
                if ($Action -ne 'Install') {
                    foreach ($file in $existingFiles) {
                        [IO.File]::Move((Join-Path $destination $file), (Join-Path $backup $file))
                        $savedFiles += $file
                    }
                }
                if ($Action -ne 'Uninstall') {
                    foreach ($file in $packageFiles) {
                        if ($Action -eq 'Install' -and $file -in $existingFiles) {
                            continue
                        }
                        [IO.File]::Move((Join-Path $client $file), (Join-Path $destination $file))
                        $installedFiles += $file
                    }
                    if ($Service) {
                        if (-not $serviceRegistered) {
                            Register-AvpService
                            $createdService = $true
                        }
                        if ((Get-Service -Name AdaptiveVPN).Status -ne 'Running') {
                            $startedService = $true
                            Start-Service -Name AdaptiveVPN
                        }
                    }
                } elseif ($Service -and $serviceRegistered) {
                    Remove-AvpService
                    $deletedService = $true
                }
                Update-AvpPath
            } catch {
                $operationError = $_
                try {
                    if ($startedService) {
                        Stop-AvpService
                    }
                    if ($createdService) { Remove-AvpService }
                    foreach ($file in $installedFiles) {
                        [IO.File]::Delete((Join-Path $destination $file))
                    }
                    foreach ($file in $savedFiles) {
                        [IO.File]::Move((Join-Path $backup $file), (Join-Path $destination $file))
                    }
                    if ($deletedService) { Register-AvpService }
                    if ($stoppedService) { Start-Service -Name AdaptiveVPN }
                } catch {
                    $keepBackup = $true
                    throw "AdaptiveVPN could not restore all files. The backup is at $backup. $($_.Exception.Message)"
                }
                throw $operationError
            }

            $gui = Join-Path $destination 'AdaptiveVPN.exe'
            $guiInstalled = $Action -ne 'Uninstall' -and 'AdaptiveVPN.exe' -in $packageFiles
            if (-not $guiInstalled) {
                try { Remove-AvpStartupEntry $gui } catch { Write-Warning $_.Exception.Message }
            }
            try {
                Update-AvpDesktopShortcut $gui $work $guiInstalled
            } catch {
                Write-Warning "Could not update the AdaptiveVPN desktop shortcut. $($_.Exception.Message)"
            }

            if ($Action -eq 'Uninstall') {
                Write-Output 'AdaptiveVPN client removed. Profiles were kept.'
            } else {
                Write-Output "AdaptiveVPN is ready at $destination"
            }
        } finally {
            $lock.Dispose()
        }
    } finally {
        if (-not $keepBackup) {
            Remove-Item -LiteralPath $work -Recurse -Force
        }
    }
}
