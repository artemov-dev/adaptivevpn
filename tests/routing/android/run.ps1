param(
    [Parameter(Mandatory)] [string] $ApkDirectory,
    [string] $AndroidDirectory = 'C:\AVPLab\Android'
)

$ErrorActionPreference = 'Stop'
$sdk = Join-Path $AndroidDirectory 'Sdk'
$env:ANDROID_HOME = $sdk
$env:ANDROID_SDK_ROOT = $sdk
$env:ANDROID_AVD_HOME = Join-Path $AndroidDirectory 'avd'
$env:ANDROID_USER_HOME = Join-Path $AndroidDirectory 'user'
$env:ANDROID_EMULATOR_HOME = $env:ANDROID_USER_HOME
$emulator = Join-Path $sdk 'emulator\emulator.exe'
$adb = Join-Path $sdk 'platform-tools\adb.exe'
$serial = 'emulator-5556'
$testRoot = 'dev.adaptivevpn.routing'
$suffix = [guid]::NewGuid().ToString('N').Substring(0, 8)
$dialogDump = "/data/local/tmp/avp-vpn-$suffix.xml"
$stdout = Join-Path $ApkDirectory "emulator-$suffix.out"
$stderr = Join-Path $ApkDirectory "emulator-$suffix.err"
$process = $null
$receiver = $null
$installed = @()

function Invoke-Adb {
    $ErrorActionPreference = 'Continue'
    $output = @(& $adb -s $serial @args 2>&1 | ForEach-Object { $_.ToString() })
    if ($LASTEXITCODE -ne 0) { throw "ADB $args exited with ${LASTEXITCODE}: $($output -join ' ')" }
    return $output
}

function Read-ProbeLog {
    Invoke-Adb logcat -d -s 'AdaptiveVPNRouting:I' '*:S'
}

function Wait-ProbeLog([string] $message) {
    $pattern = [regex]::Escape($message) + '$'
    $deadline = (Get-Date).AddSeconds(14)
    do {
        $latest = @(Read-ProbeLog)
        if ($latest -match $pattern) { return }
        Start-Sleep -Milliseconds 500
    } while ((Get-Date) -lt $deadline)
    throw "Missing '$message'. Log: $($latest -join ' | ')"
}

function Test-Package([string] $name, [string] $phase, [bool] $relayed) {
    $package = "$testRoot.$name"
    $token = "$phase-$name-$suffix"
    $expected = $token
    if ($relayed) { $expected = "relay:$token" }
    $launch = @(Invoke-Adb shell am start -W -n "$package/${testRoot}.ProbeActivity" --es token $token)
    if ($launch -match '^Error') {
        throw "Probe activity $package could not start. $($launch -join ' | ')"
    }
    Wait-ProbeLog "PROBE $package $token $expected"
    if (!$receiver.Received.ContainsKey($expected)) {
        throw "The loopback receiver did not observe '$expected'."
    }
    "$phase $name echoed $expected"
}

Add-Type -TypeDefinition @"
using System;
using System.Collections.Concurrent;
using System.Net;
using System.Net.Sockets;
using System.Text;
using System.Threading;

public sealed class AvpLoopbackReceiver : IDisposable {
    private readonly UdpClient socket;
    private readonly Thread thread;
    private volatile bool running = true;
    public readonly ConcurrentDictionary<string, bool> Received =
        new ConcurrentDictionary<string, bool>();

    public AvpLoopbackReceiver(int port) {
        socket = new UdpClient(new IPEndPoint(IPAddress.Loopback, port));
        socket.Client.ReceiveTimeout = 500;
        thread = new Thread(Receive);
        thread.IsBackground = true;
        thread.Start();
    }

    private void Receive() {
        var peer = new IPEndPoint(IPAddress.Loopback, 0);
        while (running) {
            try {
                byte[] packet = socket.Receive(ref peer);
                string message = Encoding.ASCII.GetString(packet);
                Received.TryAdd(message, true);
                socket.Send(packet, packet.Length, peer);
            } catch (SocketException error) {
                if (error.SocketErrorCode != SocketError.TimedOut) return;
            } catch (ObjectDisposedException) {
                return;
            }
        }
    }

    public void Dispose() {
        running = false;
        socket.Close();
        thread.Join(1500);
    }
}
"@

try {
    if (Get-NetTCPConnection -LocalPort 5556,5557 -State Listen -ErrorAction SilentlyContinue) {
        throw 'The test emulator ports are already in use.'
    }
    $receiver = [AvpLoopbackReceiver]::new(38838)
    'Starting Android 13 and the guest loopback UDP receiver.'
    $process = Start-Process -FilePath $emulator -ArgumentList @(
        '-avd','AVP_API_33','-no-window','-gpu','swiftshader','-accel','on',
        '-port','5556','-no-snapshot','-no-boot-anim','-no-audio'
    ) -RedirectStandardOutput $stdout -RedirectStandardError $stderr -WindowStyle Hidden -PassThru
    [void]$process.Handle
    $timer = [Diagnostics.Stopwatch]::StartNew()
    do {
        try {
            $boot = (Invoke-Adb shell getprop sys.boot_completed) -join ''
            if ($boot.Trim() -eq '1') { break }
        } catch { $boot = '' }
        Start-Sleep -Seconds 2
    } while ($timer.Elapsed.TotalSeconds -lt 200 -and !$process.HasExited)
    if ($boot.Trim() -ne '1' -or ((Invoke-Adb shell getprop ro.build.version.sdk) -join '').Trim() -ne '33') {
        throw "Android 13 failed to boot. $((Get-Content -LiteralPath $stderr -Tail 8) -join ' | ')"
    }
    "Android 13 ready after $([math]::Round($timer.Elapsed.TotalSeconds,1)) seconds."
    Invoke-Adb shell wm dismiss-keyguard | Out-Null
    foreach ($name in 'included','excluded','vpn') {
        $package = "$testRoot.$name"
        $existing = @(Invoke-Adb shell pm list packages $package)
        if ($existing -contains "package:$package") { throw "The test package $package is already installed." }
        Invoke-Adb install (Join-Path $ApkDirectory "$name.apk") | Out-Null
        $installed += $package
    }

    Test-Package 'included' 'before' $false
    Test-Package 'excluded' 'before' $false
    Invoke-Adb shell am start -W -n "$testRoot.vpn/${testRoot}.VpnActivity" | Out-Null
    $ready = @(Read-ProbeLog) -match 'TUN_READY$'
    if (!$ready) {
        Invoke-Adb shell uiautomator dump $dialogDump | Out-Null
        [xml]$hierarchy = (Invoke-Adb shell cat $dialogDump) -join [Environment]::NewLine
        $confirm = $hierarchy.SelectSingleNode('//node[@package="com.android.vpndialogs" and @resource-id="android:id/button1"]')
        if (!$confirm -or $confirm.bounds -notmatch '^\[(\d+),(\d+)\]\[(\d+),(\d+)\]$') {
            throw 'The Android VPN consent button was not found.'
        }
        $x = [int](([int]$Matches[1] + [int]$Matches[3]) / 2)
        $y = [int](([int]$Matches[2] + [int]$Matches[4]) / 2)
        Invoke-Adb shell input tap $x $y | Out-Null
        'Android VPN permission granted using the system consent dialog.'
    }
    Wait-ProbeLog 'TUN_READY'
    Test-Package 'included' 'active' $true
    Test-Package 'excluded' 'active' $false
    $directIncluded = "active-included-$suffix"
    $relayedExcluded = "relay:active-excluded-$suffix"
    if ($receiver.Received.ContainsKey($directIncluded) -or $receiver.Received.ContainsKey($relayedExcluded)) {
        throw 'The loopback receiver saw traffic from an unexpected path.'
    }
    $stop = @(Invoke-Adb shell am start -W -n "$testRoot.vpn/${testRoot}.VpnActivity" --ez stop true)
    if ($stop -match '^Error') {
        throw "The VPN stop activity could not start. $($stop -join ' | ')"
    }
    Wait-ProbeLog 'TUN_STOPPED'
    Test-Package 'included' 'after' $false
    Test-Package 'excluded' 'after' $false
    'Android per-application VPN routing check passed.'
} finally {
    if ($process -and !$process.HasExited) {
        foreach ($package in $installed) {
            try { Invoke-Adb uninstall $package | Out-Null } catch { Write-Warning $_ }
        }
        try { Invoke-Adb shell rm -f $dialogDump | Out-Null } catch { Write-Warning $_ }
        try { Invoke-Adb emu kill | Out-Null } catch { Write-Warning $_ }
        if (!$process.WaitForExit(15000)) { Stop-Process -InputObject $process -Force }
    }
    if ($receiver) {
        try { $receiver.Dispose() } catch { Write-Warning $_ }
    }
    foreach ($file in $stdout,$stderr) {
        for ($attempt=0; $attempt -lt 12 -and (Test-Path -LiteralPath $file); $attempt++) {
            try {
                [IO.File]::Delete($file)
                break
            } catch [IO.IOException] {
                if ($attempt -eq 11) { Write-Warning $_ }
                else { Start-Sleep -Milliseconds 250 }
            } catch {
                Write-Warning $_
                break
            }
        }
    }
}
