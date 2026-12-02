#Requires -Version 5.1
#Requires -RunAsAdministrator

[CmdletBinding()]
param(
    [Parameter(Mandatory)] [string] $PlanPath,
    [Parameter(Mandatory)] [uint32] $DirectInterfaceIndex,
    [Parameter(Mandatory)] [uint32] $TunnelInterfaceIndex,
    [string] $DirectAddress = '2.56.24.1',
    [string] $TunnelAddress = '203.0.113.53',
    [switch] $ProbeTraffic,
    [Diagnostics.Process] $SessionOwner,
    [string] $SessionReadyPath
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
if ([bool] $SessionOwner -ne [bool] $SessionReadyPath) {
    throw 'Pass both the session owner and its readiness path.'
}

function Get-RouteKeys {
    Get-NetRoute -AddressFamily IPv4 -PolicyStore ActiveStore | ForEach-Object {
        '{0}|{1}|{2}|{3}' -f $_.DestinationPrefix, $_.InterfaceIndex, $_.NextHop, $_.RouteMetric
    } | Sort-Object
}

function Assert-Route($Address, $InterfaceIndex, $ExpectedPrefixes) {
    $route = @(Find-NetRoute -RemoteIPAddress $Address | Where-Object {
        $_.CimClass.CimClassName -eq 'MSFT_NetRoute'
    })
    if ($route.Count -ne 1 -or $route[0].InterfaceIndex -ne $InterfaceIndex -or
        $route[0].DestinationPrefix -notin $ExpectedPrefixes) {
        throw "Unexpected route for $Address (expected a test prefix via interface $InterfaceIndex)."
    }
}

function Assert-Traffic($Address, $Line, $SourceAddress, $DnsAnswer) {
    $tcp = [Net.Sockets.TcpClient]::new()
    try {
        $pending = $tcp.ConnectAsync($Address, 8080)
        if (-not $pending.Wait(5000) -or $tcp.Client.LocalEndPoint.Address.ToString() -ne $SourceAddress) {
            throw "Unexpected TCP connection to $Address."
        }
        $stream = $tcp.GetStream()
        $stream.ReadTimeout = 5000
        $request = [Text.Encoding]::ASCII.GetBytes("GET / HTTP/1.1`r`nHost: $Address`r`nConnection: close`r`n`r`n")
        $stream.Write($request, 0, $request.Length)
        $response = [IO.StreamReader]::new($stream).ReadToEnd() -split "`r`n`r`n", 2
        if ($response.Count -ne 2 -or $response[0] -notmatch '^HTTP/1\.[01] 200 ' -or $response[1].Trim() -ne $Line) {
            throw "Unexpected HTTP response from $Address."
        }
        Write-Output "TCP $Line $($tcp.Client.LocalEndPoint) -> $($tcp.Client.RemoteEndPoint): HTTP 200."
    } finally { $tcp.Dispose() }

    $udp = [Net.Sockets.UdpClient]::new([Net.Sockets.AddressFamily]::InterNetwork)
    try {
        $udp.Connect($Address, 8080)
        $udp.Client.ReceiveTimeout = 5000
        $request = [Text.Encoding]::ASCII.GetBytes("probe-$Line")
        [void] $udp.Send($request, $request.Length)
        $peer = [Net.IPEndPoint]::new([Net.IPAddress]::Any, 0)
        $response = [Text.Encoding]::ASCII.GetString($udp.Receive([ref] $peer))
        if ($udp.Client.LocalEndPoint.Address.ToString() -ne $SourceAddress -or
            $peer.Address.ToString() -ne $Address -or $peer.Port -ne 8080 -or $response -ne $Line) {
            throw "Unexpected UDP response from $Address."
        }
        Write-Output "UDP $Line $($udp.Client.LocalEndPoint) -> $peer received the expected echo."
    } finally { $udp.Dispose() }

    $dns = @(Resolve-DnsName -Name "$Line.avp.test." -Type A -Server $Address -DnsOnly -NoHostsFile -QuickTimeout |
        Where-Object Type -eq 'A')
    if ($dns.Count -ne 1 -or $dns[0].IPAddress -ne $DnsAnswer) {
        throw "Unexpected DNS answer from $Address."
    }
    Write-Output "DNS $Line $Address answered $DnsAnswer."
}

function Invoke-RouteTrial($DirectPrefixes, $FailAfter) {
    $created = [LabRoutes]::new()
    $installation = [Diagnostics.Stopwatch]::StartNew()
    try {
        $created.Add('0.0.0.0/0', $TunnelInterfaceIndex)
        foreach ($prefix in $DirectPrefixes) {
            $created.Add($prefix, $DirectInterfaceIndex)
            if ($created.Count -eq $FailAfter) {
                throw [OperationCanceledException]::new('Injected setup failure.')
            }
        }
        $installation.Stop()
        $installed = @(Get-NetRoute -AddressFamily IPv4 -PolicyStore ActiveStore -InterfaceIndex $DirectInterfaceIndex)
        $expected = [System.Collections.Generic.HashSet[string]]::new([string[]] $DirectPrefixes)
        foreach ($route in $installed) {
            if ($route.NextHop -eq '0.0.0.0') {
                [void] $expected.Remove($route.DestinationPrefix)
            }
        }
        if ($expected.Count -ne 0) {
            throw "Expected $($expected.Count) additional direct routes in ActiveStore."
        }
        Assert-Route $DirectAddress $DirectInterfaceIndex $DirectPrefixes
        Assert-Route $TunnelAddress $TunnelInterfaceIndex '0.0.0.0/0'
        Write-Output ("Installed {0} routes in {1:N2}s. Route selection passed." -f $created.Count, $installation.Elapsed.TotalSeconds)
        if ($ProbeTraffic) {
            Assert-Traffic $DirectAddress 'direct' '192.0.2.2' '192.0.2.1'
            Assert-Traffic $TunnelAddress 'tunnel' '198.51.100.2' '198.51.100.1'
        }
        if ($SessionOwner -and -not $SessionOwner.HasExited) {
            $worker = Get-Process -Id $PID
            $temporary = "$SessionReadyPath.tmp"
            @{ Id = $PID; StartTicks = $worker.StartTime.ToUniversalTime().Ticks.ToString() } |
                ConvertTo-Json -Compress | Set-Content -LiteralPath $temporary -Encoding UTF8
            Move-Item -LiteralPath $temporary -Destination $SessionReadyPath
            $SessionOwner.WaitForExit()
        }
    } catch [OperationCanceledException] {
        if ($FailAfter -eq 0 -or $_.Exception.Message -ne 'Injected setup failure.') {
            throw
        }
        Write-Output "Injected a failure after $($created.Count) route additions."
    } finally {
        $rollback = [Diagnostics.Stopwatch]::StartNew()
        $created.RemoveAll()
        $difference = Compare-Object -ReferenceObject $baseline -DifferenceObject @(Get-RouteKeys)
        if ($difference) {
            $difference | Out-String | Write-Warning
            throw 'The IPv4 routing table differs from the baseline after rollback.'
        }
        Write-Output ("Restored the routing table in {0:N2}s." -f $rollback.Elapsed.TotalSeconds)
    }
}

$system = Get-CimInstance Win32_ComputerSystem
if ($system.Manufacturer -ne 'Microsoft Corporation' -or $system.Model -ne 'Virtual Machine') {
    throw 'Run this test in an isolated Hyper-V Windows guest.'
}
if ($DirectInterfaceIndex -eq $TunnelInterfaceIndex) {
    throw 'Choose two different lab interfaces.'
}
$defaultRoutes = @(Get-NetRoute -AddressFamily IPv4 -PolicyStore ActiveStore | Where-Object DestinationPrefix -eq '0.0.0.0/0')
if ($defaultRoutes.Count -ne 0) {
    throw 'Disconnect the guest from its regular network before running this test.'
}
foreach ($index in $DirectInterfaceIndex, $TunnelInterfaceIndex) {
    $addresses = @(Get-NetIPAddress -InterfaceIndex $index -AddressFamily IPv4 | Where-Object AddressState -eq 'Preferred')
    if ($addresses.Count -eq 0 -or (Get-NetAdapter -InterfaceIndex $index).Status -ne 'Up') {
        throw "Lab interface $index must be up with a preferred IPv4 address."
    }
}

$plan = Get-Content -LiteralPath $PlanPath -Raw | ConvertFrom-Json
$prefixes = [string[]] $plan.direct
if ($prefixes.Length -lt 2 -or '0.0.0.0/0' -in $prefixes) {
    throw 'Expected an IPv4 split-routing plan from the RIPEstat routing probe.'
}
Add-Type -Path (Join-Path $PSScriptRoot 'windows-iphelper.cs')
$baseline = @(Get-RouteKeys)
if ($SessionOwner -and $SessionOwner.HasExited) {
    throw 'The session owner exited before route setup.'
}
Invoke-RouteTrial $prefixes 0
if (-not $SessionOwner) {
    Invoke-RouteTrial $prefixes 3
}
