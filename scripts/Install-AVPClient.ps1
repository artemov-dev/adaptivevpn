[CmdletBinding()]
param(
    [ValidateSet('Install', 'Reinstall', 'Uninstall')]
    [string] $Action = 'Install'
)

& {
    $ErrorActionPreference = 'Stop'
    if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT -or -not $env:LOCALAPPDATA) {
        throw 'Run this script in PowerShell on Windows.'
    }

    $destination = "$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient"
    $files = @('avp-admin.exe', 'avp-client.exe', 'avp-setup.exe', 'wintun.dll')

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

        $api = 'https://api.github.com/repos/artemov-dev/adaptivevpn'
        $release = Invoke-RestMethod -Uri "$api/releases/tags/v0.1.5" -UseBasicParsing
        $package = "avp-windows-$architecture.zip"
        $asset = $release.assets | Where-Object { $_.name -eq $package }
        if (-not $asset -or $asset.digest -notmatch '^sha256:[0-9a-f]{64}$') {
            throw "GitHub did not provide $package with its SHA-256 digest."
        }

        $avpZip = Join-Path $Work $package
        $wintunZip = Join-Path $Work 'wintun.zip'
        Invoke-WebRequest -UseBasicParsing -Uri $asset.browser_download_url -OutFile $avpZip
        Invoke-WebRequest -UseBasicParsing -Uri 'https://www.wintun.net/builds/wintun-0.14.1.zip' -OutFile $wintunZip

        $avpHash = $asset.digest.Substring('sha256:'.Length)
        $wintunHash = '07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51'
        if ((Get-FileHash -LiteralPath $avpZip).Hash -ne $avpHash -or
            (Get-FileHash -LiteralPath $wintunZip).Hash -ne $wintunHash) {
            throw 'The downloaded archives failed SHA-256 verification.'
        }

        Expand-Archive -LiteralPath $avpZip -DestinationPath $Client
        Expand-Archive -LiteralPath $wintunZip -DestinationPath (Join-Path $Work 'driver')
        Copy-Item -LiteralPath "$Work\driver\wintun\bin\$architecture\wintun.dll" -Destination $Client
        foreach ($file in $files) {
            if (-not (Test-Path -LiteralPath (Join-Path $Client $file) -PathType Leaf)) {
                throw "The downloaded package is missing $file."
            }
        }
    }

    $work = "$destination-work-$([guid]::NewGuid())"
    $client = Join-Path $work 'client'
    $backup = Join-Path $work 'backup'
    $null = [IO.Directory]::CreateDirectory($backup)
    $keepBackup = $false
    try {
        if ($Action -ne 'Uninstall') {
            Get-AvpPackage $work $client
        }

        try {
            $lock = [IO.FileStream]::new("$destination.lock", [IO.FileMode]::OpenOrCreate,
                [IO.FileAccess]::Write, [IO.FileShare]::None, 1, [IO.FileOptions]::DeleteOnClose)
        } catch {
            throw "Could not lock the AdaptiveVPN installation. $($_.Exception.Message)"
        }

        try {
            if (Test-Path -LiteralPath $destination) {
                $directory = Get-Item -LiteralPath $destination -Force
                if (-not $directory.PSIsContainer -or ($directory.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
                    throw "Expected a regular directory at $destination."
                }
            }
            if ($Action -ne 'Uninstall') {
                $null = [IO.Directory]::CreateDirectory($destination)
            }
            $existingFiles = @()
            foreach ($file in $files) {
                $current = Join-Path $destination $file
                if (Test-Path -LiteralPath $current) {
                    if (-not (Test-Path -LiteralPath $current -PathType Leaf)) {
                        throw "Expected a file at $current."
                    }
                    $existingFiles += $file
                }
            }

            if ($Action -eq 'Install') {
                foreach ($file in $existingFiles) {
                    if ((Get-FileHash -LiteralPath (Join-Path $destination $file)).Hash -ne
                        (Get-FileHash -LiteralPath (Join-Path $client $file)).Hash) {
                        throw 'A different version is installed. Close AdaptiveVPN and retry with -Action Reinstall.'
                    }
                }
            }
            if ($Action -ne 'Install' -and $existingFiles) {
                foreach ($process in Get-Process -Name avp-admin, avp-client, avp-setup -ErrorAction SilentlyContinue) {
                    if (-not $process.Path -or [IO.Path]::GetDirectoryName($process.Path) -eq $destination) {
                        throw 'Close the AdaptiveVPN client and setup window before continuing.'
                    }
                }
            }

            $savedFiles = @()
            $installedFiles = @()
            try {
                if ($Action -ne 'Install') {
                    foreach ($file in $existingFiles) {
                        [IO.File]::Move((Join-Path $destination $file), (Join-Path $backup $file))
                        $savedFiles += $file
                    }
                }
                if ($Action -ne 'Uninstall') {
                    foreach ($file in $files) {
                        if ($Action -eq 'Install' -and $file -in $existingFiles) {
                            continue
                        }
                        [IO.File]::Move((Join-Path $client $file), (Join-Path $destination $file))
                        $installedFiles += $file
                    }
                }
                Update-AvpPath
            } catch {
                $operationError = $_
                try {
                    foreach ($file in $installedFiles) {
                        [IO.File]::Delete((Join-Path $destination $file))
                    }
                    foreach ($file in $savedFiles) {
                        [IO.File]::Move((Join-Path $backup $file), (Join-Path $destination $file))
                    }
                } catch {
                    $keepBackup = $true
                    throw "AdaptiveVPN could not restore all files. The backup is at $backup. $($_.Exception.Message)"
                }
                throw $operationError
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
