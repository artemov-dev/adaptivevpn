#Requires -Version 5.1
#Requires -RunAsAdministrator

[CmdletBinding()]
param(
    [Parameter(Mandatory)] [string] $ClientDirectory,
    [Parameter(Mandatory)] [uint32] $DirectInterfaceIndex,
    [ValidateRange(1, 200000)] [int] $ExpectedPrefixes = 8690
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$system = Get-CimInstance Win32_ComputerSystem
if ($system.Manufacturer -ne 'Microsoft Corporation' -or $system.Model -ne 'Virtual Machine') {
    throw 'Run this test in an isolated Hyper-V Windows guest.'
}

$endpoint = '192.0.2.1'
$outside = '203.0.113.79'
$defaults = @(Get-NetRoute -AddressFamily IPv4 -DestinationPrefix '0.0.0.0/0' -ErrorAction SilentlyContinue)
if ($defaults.Count -ne 1 -or $defaults[0].InterfaceIndex -ne $DirectInterfaceIndex -or $defaults[0].NextHop -ne $endpoint) {
    throw 'The guest must have a single IPv4 default route on the private lab network.'
}
if (Get-NetAdapter -Name AdaptiveVPN -ErrorAction SilentlyContinue) {
    throw 'An AdaptiveVPN adapter is already present.'
}

function Get-NetworkSnapshot {
    $rows = Get-NetRoute -AddressFamily IPv4 -PolicyStore ActiveStore | ForEach-Object {
        'route|{0}|{1}|{2}|{3}' -f $_.InterfaceIndex, $_.DestinationPrefix, $_.NextHop, $_.RouteMetric
    }
    $dns = Get-DnsClientServerAddress | ForEach-Object {
        'dns|{0}|{1}|{2}' -f $_.InterfaceIndex, $_.AddressFamily, ($_.ServerAddresses -join ',')
    }
    @($rows; $dns) | Sort-Object
}

function Assert-Route($Address, $Index, $Prefix = '') {
    $route = @(Find-NetRoute -RemoteIPAddress $Address | Where-Object {
        $_.CimClass.CimClassName -eq 'MSFT_NetRoute'
    })
    if ($route.Count -ne 1 -or $route[0].InterfaceIndex -ne $Index -or
        ($Prefix -and $route[0].DestinationPrefix -ne $Prefix)) {
        throw "Unexpected route for $Address."
    }
}

function Assert-Traffic($Address, $Line, $Source, $DnsAnswer) {
    $url = 'http://{0}:8080/' -f $Address
    $response = @(& curl.exe --silent --show-error --fail --max-time 8 --noproxy '*' --write-out '%{local_ip}' $url)
    if ($LASTEXITCODE -ne 0 -or ($response -join '|') -ne "$Line|$Source") {
        throw "Unexpected TCP path or HTTP response from $Address."
    }

    $udp = [Net.Sockets.UdpClient]::new([Net.Sockets.AddressFamily]::InterNetwork)
    try {
        $udp.Connect($Address, 8080)
        $udp.Client.ReceiveTimeout = 5000
        $probe = [Text.Encoding]::ASCII.GetBytes("probe-$Line")
        [void] $udp.Send($probe, $probe.Length)
        $peer = [Net.IPEndPoint]::new([Net.IPAddress]::Any, 0)
        $reply = [Text.Encoding]::ASCII.GetString($udp.Receive([ref] $peer))
        if ($udp.Client.LocalEndPoint.Address.ToString() -ne $Source -or
            $peer.Address.ToString() -ne $Address -or $peer.Port -ne 8080 -or $reply -ne $Line) {
            throw "Unexpected UDP path or response from $Address."
        }
    } finally { $udp.Dispose() }

    $dns = @(Resolve-DnsName -Name "$Line.avp.test." -Type A -Server $Address -DnsOnly -NoHostsFile -QuickTimeout |
        Where-Object Type -eq 'A')
    if ($dns.Count -ne 1 -or $dns[0].IPAddress -ne $DnsAnswer) {
        throw "Unexpected DNS answer from $Address."
    }
    Write-Output "TCP, UDP and DNS passed for $Line via $Address, source IPv4 $Source."
}

function Invoke-ClientTrial([switch] $Crash) {
    $start = [Diagnostics.ProcessStartInfo]::new()
    $start.FileName = Join-Path $ClientDirectory 'avp-client.exe'
    $start.WorkingDirectory = $ClientDirectory
    $start.Arguments = '-config client.json'
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardInput = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $client = [Diagnostics.Process]::Start($start)
    $stderr = $client.StandardError.ReadToEndAsync()
    try {
        $header = $client.StandardOutput.ReadLineAsync()
        if (-not $header.Wait(90000) -or $header.Result -notmatch "^Policy revision \d+ from server, $ExpectedPrefixes IPv4 prefixes,") {
            if ($client.HasExited) { throw "The client exited during startup. $($stderr.Result)" }
            throw "The client did not apply the expected policy. $($header.Status)"
        }
        $ready = $client.StandardOutput.ReadLineAsync()
        if (-not $ready.Wait(5000) -or $ready.Result -notmatch '^AdaptiveVPN tunnel active, IPv4 ([0-9.]+)/32$') {
            throw 'The client did not report an assigned IPv4 address.'
        }
        $tunnelClient = $Matches[1]
        $vpn = Get-NetAdapter -Name AdaptiveVPN
        $servers = (Get-DnsClientServerAddress -InterfaceIndex $vpn.InterfaceIndex -AddressFamily IPv4).ServerAddresses
        if (($servers -join ',') -ne $outside) {
            throw 'The Wintun IPv4 DNS setting does not match the test profile.'
        }
        Assert-Route $endpoint $DirectInterfaceIndex "$endpoint/32"
        Assert-Route '2.56.24.1' $DirectInterfaceIndex
        Assert-Route $outside $vpn.InterfaceIndex "$outside/32"
        Assert-Route '203.0.113.80' $vpn.InterfaceIndex '128.0.0.0/1'
        Assert-Route '8.8.8.8' $vpn.InterfaceIndex '0.0.0.0/1'
        Assert-Traffic '2.56.24.1' 'direct' '192.0.2.2' '192.0.2.1'
        Assert-Traffic $outside 'tunnel' $tunnelClient '198.18.7.2'
        if ($Crash) {
            $client.Kill()
        } else {
            $client.StandardInput.Close()
        }
        $timer = [Diagnostics.Stopwatch]::StartNew()
        if (-not $client.WaitForExit(30000)) {
            throw 'The client did not exit.'
        }
        if (-not $Crash -and $client.ExitCode -ne 0) {
            throw "Graceful disconnect failed with exit code $($client.ExitCode). $($stderr.Result)"
        }
        while (Get-NetAdapter -Name AdaptiveVPN -ErrorAction SilentlyContinue) {
            if ($timer.Elapsed.TotalSeconds -ge 30) { throw 'The network worker did not remove the Wintun adapter.' }
            Start-Sleep -Milliseconds 250
        }
        if (Compare-Object -ReferenceObject $baseline -DifferenceObject @(Get-NetworkSnapshot)) {
            throw 'The IPv4 routing table or DNS settings differ from the baseline after disconnect.'
        }
        if (-not $stderr.Wait(5000) -or $stderr.Result.Trim()) {
            throw 'The network worker reported errors or stayed alive after rollback.'
        }
        Assert-Traffic '2.56.24.1' 'direct' '192.0.2.2' '192.0.2.1'
        Write-Output ('Restored IPv4 routes and DNS in {0:N2}s (forced owner exit = {1}).' -f $timer.Elapsed.TotalSeconds, [bool] $Crash)
    } finally {
        if (-not $client.HasExited) {
            $client.StandardInput.Close()
            if (-not $client.WaitForExit(30000)) {
                $client.Kill()
                [void] $client.WaitForExit(5000)
            }
        }
        $client.Dispose()
    }
}

$baseline = @(Get-NetworkSnapshot)
Invoke-ClientTrial
Invoke-ClientTrial -Crash
