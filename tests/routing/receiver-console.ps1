#Requires -Version 5.1

[CmdletBinding()]
param(
    [Parameter(Mandatory)] [ValidateNotNullOrEmpty()] [string] $PipeName,
    [string[]] $Command = @(),
    [ValidateRange(1, 180)] [int] $TimeoutSeconds = 30
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Send-ConsoleLine([string] $Line) {
    $bytes = [Text.Encoding]::ASCII.GetBytes($Line + [char]13)
    $pipe.Write($bytes, 0, $bytes.Length)
    $pipe.Flush()
}

function Read-ConsoleUntil([string] $Pattern) {
    $output = [Text.StringBuilder]::new()
    $buffer = [byte[]]::new(2048)
    $timer = [Diagnostics.Stopwatch]::StartNew()
    while ($timer.Elapsed.TotalSeconds -lt $TimeoutSeconds) {
        $pending = $pipe.ReadAsync($buffer, 0, $buffer.Length)
        if (-not $pending.Wait([TimeSpan]::FromSeconds($TimeoutSeconds) - $timer.Elapsed)) {
            break
        }
        $count = $pending.GetAwaiter().GetResult()
        if ($count -eq 0) {
            break
        }
        [void] $output.Append([Text.Encoding]::UTF8.GetString($buffer, 0, $count))
        $text = $output.ToString().Replace("`r`n", "`n").Replace("`r", "`n")
        $text = [regex]::Replace($text, '\x1b\[[0-?]*[ -/]*[@-~]', '')
        if ($text -match $Pattern) {
            return $text
        }
    }
    throw "Timed out waiting for the Alpine serial console. Received: $output"
}

$pipe = [IO.Pipes.NamedPipeClientStream]::new('.', $PipeName,
    [IO.Pipes.PipeDirection]::InOut, [IO.Pipes.PipeOptions]::Asynchronous)
try {
    $pipe.Connect($TimeoutSeconds * 1000)
    $rootPrompt = '(?m)^[\w.-]+:[^\r\n]*#\s*$'
    $loginPrompt = '(?m)^[\w.-]+ login:\s*$'
    Send-ConsoleLine ''
    $prompt = Read-ConsoleUntil "(?:$rootPrompt)|(?:$loginPrompt)"
    if ($prompt -match $loginPrompt) {
        Send-ConsoleLine 'root'
        [void] (Read-ConsoleUntil $rootPrompt)
    }
    foreach ($line in $Command) {
        if ([string]::IsNullOrWhiteSpace($line) -or $line -match '[\r\n]') {
            throw 'Pass one shell command per array element.'
        }
        $marker = '__AVP_EXIT_' + [guid]::NewGuid().ToString('N')
        $finish = 'printf ''\n{0}=%s\n'' "$?"' -f $marker
        Send-ConsoleLine "$line; $finish"
        $status = '(?m)^' + $marker + '=(\d+)\r?$'
        $output = Read-ConsoleUntil $status
        Write-Output $output.Trim()
        if ($output -match $status -and [int] $Matches[1] -ne 0) {
            throw "Receiver command failed with exit code $($Matches[1])."
        }
    }
} finally {
    $pipe.Dispose()
}
