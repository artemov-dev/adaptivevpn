& {
    $ErrorActionPreference = 'Stop'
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
    $release = Invoke-RestMethod -Uri "$api/releases/tags/v0.1.4" -UseBasicParsing
    $package = "avp-windows-$architecture.zip"
    $asset = $release.assets | Where-Object { $_.name -eq $package }
    if (-not $asset -or $asset.digest -notmatch '^sha256:[0-9a-f]{64}$') {
        throw "GitHub did not provide $package with its SHA-256 digest."
    }

    $destination = "$env:LOCALAPPDATA\AdaptiveVPN\WindowsClient"
    $work = "$destination-install-$([guid]::NewGuid())"
    $null = [IO.Directory]::CreateDirectory($work)

    try {
        $avpZip = Join-Path $work $package
        $wintunZip = Join-Path $work 'wintun.zip'

        Invoke-WebRequest -UseBasicParsing -Uri $asset.browser_download_url -OutFile $avpZip
        Invoke-WebRequest -UseBasicParsing -Uri 'https://www.wintun.net/builds/wintun-0.14.1.zip' -OutFile $wintunZip

        $avpHash = $asset.digest.Substring('sha256:'.Length)
        $wintunHash = '07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51'
        if ((Get-FileHash -LiteralPath $avpZip).Hash -ne $avpHash -or
            (Get-FileHash -LiteralPath $wintunZip).Hash -ne $wintunHash) {
            throw 'The downloaded archives failed SHA-256 verification.'
        }

        $client = Join-Path $work 'client'
        Expand-Archive -LiteralPath $avpZip -DestinationPath $client
        Expand-Archive -LiteralPath $wintunZip -DestinationPath (Join-Path $work 'driver')
        Copy-Item -LiteralPath "$work\driver\wintun\bin\$architecture\wintun.dll" -Destination $client

        if (Test-Path -LiteralPath $destination) {
            foreach ($file in Get-ChildItem -LiteralPath $client -File) {
                $current = Join-Path $destination $file.Name
                if (-not (Test-Path -LiteralPath $current -PathType Leaf) -or
                    (Get-FileHash -LiteralPath $current).Hash -ne (Get-FileHash -LiteralPath $file.FullName).Hash) {
                    throw "Different files already exist at $destination. Move the folder before retrying."
                }
            }
        } else {
            [IO.Directory]::Move($client, $destination)
        }
        Write-Output "AdaptiveVPN is ready at $destination"
    } finally {
        Remove-Item -LiteralPath $work -Recurse -Force
    }
}
