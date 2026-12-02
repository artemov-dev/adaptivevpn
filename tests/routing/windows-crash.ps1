#Requires -Version 5.1
#Requires -RunAsAdministrator

[CmdletBinding()]
param(
    [Parameter(Mandatory)] [string] $PlanPath,
    [Parameter(Mandatory)] [uint32] $DirectInterfaceIndex,
    [Parameter(Mandatory)] [uint32] $TunnelInterfaceIndex,
    [ValidateSet('Test', 'Owner', 'Worker')] [string] $Role = 'Test',
    [string] $RunDirectory,
    [int] $PeerId,
    [long] $PeerStartTicks
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Get-LabAdapters {
    $system = Get-CimInstance Win32_ComputerSystem
    if ($system.Manufacturer -ne 'Microsoft Corporation' -or $system.Model -ne 'Virtual Machine') {
        throw 'Run this test in an isolated Hyper-V Windows guest.'
    }
    if ($DirectInterfaceIndex -eq $TunnelInterfaceIndex -or
        @(Get-NetRoute -AddressFamily IPv4 -PolicyStore ActiveStore | Where-Object DestinationPrefix -eq '0.0.0.0/0').Count -ne 0) {
        throw 'The test requires two lab interfaces and no IPv4 default route.'
    }
    $adapters = @(
        [pscustomobject]@{ Index = $DirectInterfaceIndex; Address = '192.0.2.2'; Dhcp = $null; Changed = $false },
        [pscustomobject]@{ Index = $TunnelInterfaceIndex; Address = '198.51.100.2'; Dhcp = $null; Changed = $false }
    )
    foreach ($adapter in $adapters) {
        $existing = @(Get-NetIPAddress -InterfaceIndex $adapter.Index -AddressFamily IPv4 -PolicyStore ActiveStore -ErrorAction SilentlyContinue |
            Where-Object IPAddress -notlike '169.254.*')
        if ($existing.Count -ne 0 -or (Get-NetAdapter -InterfaceIndex $adapter.Index).Status -ne 'Up') {
            throw "Interface $($adapter.Index) must be up with no configured IPv4 address."
        }
        $adapter.Dhcp = (Get-NetIPInterface -InterfaceIndex $adapter.Index -AddressFamily IPv4 -PolicyStore ActiveStore).Dhcp
    }
    return $adapters
}

function Get-StableRouteKeys {
    # DHCP can recreate APIPA and its automatic routes asynchronously.
    Get-NetRoute -AddressFamily IPv4 -PolicyStore ActiveStore | Where-Object {
        $_.InterfaceIndex -notin @($DirectInterfaceIndex, $TunnelInterfaceIndex) -or
        ($_.DestinationPrefix -notlike '169.254.*' -and $_.DestinationPrefix -notin @('224.0.0.0/4', '255.255.255.255/32'))
    } | ForEach-Object {
        '{0}|{1}|{2}|{3}' -f $_.DestinationPrefix, $_.InterfaceIndex, $_.NextHop, $_.RouteMetric
    } | Sort-Object
}

function Get-PeerProcess([int] $ProcessId, [long] $StartTicks) {
    $process = Get-Process -Id $ProcessId
    [void] $process.Handle
    if ($process.StartTime.ToUniversalTime().Ticks -ne $StartTicks) {
        throw "Process $ProcessId differs from the original peer."
    }
    return $process
}

function Start-CrashChild($ChildRole, $Directory) {
    $current = Get-Process -Id $PID
    $arguments = @(
        '-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-File', ('"{0}"' -f $PSCommandPath),
        '-Role', $ChildRole, '-RunDirectory', ('"{0}"' -f $Directory), '-PlanPath', ('"{0}"' -f $PlanPath),
        '-DirectInterfaceIndex', $DirectInterfaceIndex, '-TunnelInterfaceIndex', $TunnelInterfaceIndex,
        '-PeerId', $PID, '-PeerStartTicks', $current.StartTime.ToUniversalTime().Ticks
    )
    $process = Start-Process -FilePath (Join-Path $PSHOME 'powershell.exe') -ArgumentList $arguments -WindowStyle Hidden -PassThru `
        -RedirectStandardOutput (Join-Path $Directory "$ChildRole.out") -RedirectStandardError (Join-Path $Directory "$ChildRole.err")
    # Keep the process handle so the exit code remains available after it exits.
    [void] $process.Handle
    return $process
}

function Invoke-Owner {
    $driver = Get-PeerProcess $PeerId $PeerStartTicks
    $worker = Start-CrashChild 'Worker' $RunDirectory
    $workerFile = Join-Path $RunDirectory 'worker.json'
    @{ Id = $worker.Id; StartTicks = $worker.StartTime.ToUniversalTime().Ticks.ToString() } |
        ConvertTo-Json -Compress | Set-Content -LiteralPath "$workerFile.tmp" -Encoding UTF8
    Move-Item -LiteralPath "$workerFile.tmp" -Destination $workerFile
    $disconnect = Join-Path $RunDirectory 'disconnect'
    while (-not $driver.HasExited -and -not (Test-Path -LiteralPath $disconnect)) {
        if ($worker.WaitForExit(250)) {
            throw "The rollback worker exited before disconnect with code $($worker.ExitCode)."
        }
    }
}

function Invoke-Worker {
    $owner = Get-PeerProcess $PeerId $PeerStartTicks
    $adapters = @(Get-LabAdapters)
    try {
        foreach ($adapter in $adapters) {
            if ($owner.HasExited) { throw 'The session owner exited during address setup.' }
            $adapter.Changed = $true
            Set-NetIPInterface -InterfaceIndex $adapter.Index -AddressFamily IPv4 -PolicyStore ActiveStore -Dhcp Disabled
            New-NetIPAddress -InterfaceIndex $adapter.Index -IPAddress $adapter.Address -PrefixLength 30 -PolicyStore ActiveStore | Out-Null
        }
        $deadline = (Get-Date).AddSeconds(15)
        do {
            $ready = @($adapters | Where-Object {
                (Get-NetIPAddress -InterfaceIndex $_.Index -IPAddress $_.Address -PolicyStore ActiveStore).AddressState -eq 'Preferred'
            })
            if ($ready.Count -eq $adapters.Count) { break }
            Start-Sleep -Milliseconds 250
        } while ((Get-Date) -lt $deadline)
        if ($ready.Count -ne $adapters.Count) { throw 'The temporary IPv4 addresses did not become ready.' }
        $trial = @{
            PlanPath = $PlanPath; DirectInterfaceIndex = $DirectInterfaceIndex; TunnelInterfaceIndex = $TunnelInterfaceIndex
            ProbeTraffic = $true; SessionOwner = $owner; SessionReadyPath = (Join-Path $RunDirectory 'ready.json')
        }
        & (Join-Path $PSScriptRoot 'windows.ps1') @trial
    } finally {
        $errors = @()
        foreach ($adapter in ($adapters | Where-Object Changed)) {
            try {
                $entry = Get-NetIPAddress -InterfaceIndex $adapter.Index -IPAddress $adapter.Address -PolicyStore ActiveStore -ErrorAction SilentlyContinue
                if ($entry) { Remove-NetIPAddress -InputObject $entry -Confirm:$false }
                Set-NetIPInterface -InterfaceIndex $adapter.Index -AddressFamily IPv4 -PolicyStore ActiveStore -Dhcp $adapter.Dhcp
            } catch { $errors += $_.Exception.Message }
        }
        if ($errors.Count -ne 0) { throw ($errors -join ' | ') }
    }
}

function Invoke-RecoveryTrial([string] $Label, [bool] $Force) {
    $adapters = @(Get-LabAdapters)
    $routes = @(Get-StableRouteKeys)
    $directory = Join-Path ([IO.Path]::GetTempPath()) ('adaptivevpn-crash-' + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $directory | Out-Null
    $workerFile = Join-Path $directory 'worker.json'
    $readyFile = Join-Path $directory 'ready.json'
    $disconnect = Join-Path $directory 'disconnect'
    $owner = $null
    $worker = $null
    $passed = $false
    try {
        $owner = Start-CrashChild 'Owner' $directory
        $deadline = (Get-Date).AddSeconds(45)
        while (-not (Test-Path -LiteralPath $readyFile)) {
            if ($owner.HasExited) { throw "$Label owner exited before readiness." }
            if ((Get-Date) -ge $deadline) { throw "$Label did not complete setup within the test window." }
            Start-Sleep -Milliseconds 250
        }
        $info = Get-Content -LiteralPath $readyFile -Raw | ConvertFrom-Json
        $worker = Get-PeerProcess $info.Id ([long] $info.StartTicks)
        $timer = [Diagnostics.Stopwatch]::StartNew()
        if ($Force) {
            Stop-Process -InputObject $owner -Force
        } else {
            New-Item -ItemType File -Path $disconnect | Out-Null
        }
        if (-not $owner.WaitForExit(10000)) {
            throw "$Label owner did not exit."
        }
        $exitCode = $owner.ExitCode
        if ($null -eq $exitCode) { throw "$Label owner exit code was unavailable." }
        $successfulExit = $exitCode -eq 0
        if ($successfulExit -ne (-not $Force)) {
            throw "$Label owner returned an unexpected exit code $exitCode."
        }
        if (-not $worker.WaitForExit(30000) -or $worker.ExitCode -ne 0) {
            throw "$Label rollback worker did not report success."
        }
        $timer.Stop()
        if (((Get-StableRouteKeys) -join '|') -ne ($routes -join '|')) {
            throw "$Label guest routing table differs from the original stable routes."
        }
        foreach ($adapter in $adapters) {
            $actual = Get-NetIPInterface -InterfaceIndex $adapter.Index -AddressFamily IPv4 -PolicyStore ActiveStore
            if ($actual.Dhcp -ne $adapter.Dhcp -or
                (Get-NetIPAddress -InterfaceIndex $adapter.Index -IPAddress $adapter.Address -PolicyStore ActiveStore -ErrorAction SilentlyContinue)) {
                throw "$Label did not restore interface $($adapter.Index)."
            }
        }
        Write-Output ("{0}: owner PID {1}, worker PID {2}, routes and DHCP restored in {3:N2}s." -f
            $Label, $owner.Id, $worker.Id, $timer.Elapsed.TotalSeconds)
        $passed = $true
    } finally {
        if ($owner -and -not $owner.HasExited) {
            if (-not (Test-Path -LiteralPath $disconnect)) { New-Item -ItemType File -Path $disconnect | Out-Null }
            [void] $owner.WaitForExit(10000)
        }
        if (-not $worker -and (Test-Path -LiteralPath $workerFile)) {
            $info = Get-Content -LiteralPath $workerFile -Raw | ConvertFrom-Json
            if (Get-Process -Id $info.Id -ErrorAction SilentlyContinue) {
                $worker = Get-PeerProcess $info.Id ([long] $info.StartTicks)
            }
        }
        if ($worker -and -not $worker.HasExited) { [void] $worker.WaitForExit(30000) }
        foreach ($file in 'Owner.out', 'Owner.err', 'Worker.out', 'Worker.err') {
            $path = Join-Path $directory $file
            if (Test-Path -LiteralPath $path) { Get-Content -LiteralPath $path }
        }
        if ($passed) { Remove-Item -LiteralPath $directory -Recurse -Force }
        else { Write-Warning "Trial diagnostics remain in $directory." }
    }
}

$PlanPath = (Resolve-Path -LiteralPath $PlanPath).Path
if ($Role -eq 'Owner') { Invoke-Owner; return }
if ($Role -eq 'Worker') { Invoke-Worker; return }

$mutex = [Threading.Mutex]::new($false, 'Global\AdaptiveVPN-Windows-Crash-Trial')
try {
    if (-not $mutex.WaitOne(0)) { throw 'Another Windows crash trial is already running.' }
    try {
        Invoke-RecoveryTrial 'Forced termination' $true
        Invoke-RecoveryTrial 'Reconnect and disconnect' $false
    } finally { $mutex.ReleaseMutex() }
} finally { $mutex.Dispose() }
