[CmdletBinding()]
param(
    [Parameter(Mandatory)] [string] $SetupPath,
    [Parameter(Mandatory)] [ValidatePattern('\.exe$')] [string] $OutputPath,
    [Parameter(Mandatory)] [ValidatePattern('^[0-9a-fA-F]{40}$')] [string] $CertificateThumbprint,
    [Parameter(Mandatory)] [ValidateScript({ $_.IsAbsoluteUri -and $_.Scheme -eq 'https' })] [uri] $TimestampServer,
    [switch] $MachineStore,
    [string] $SignTool = 'signtool.exe',
    [string] $WixExecutable = 'wix'
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

function Assert-Signature([string] $Path) {
    & $SignTool verify /pa /all /tw $Path
    if ($LASTEXITCODE -ne 0) { throw "Signature verification failed for $Path." }
    $signature = Get-AuthenticodeSignature -LiteralPath $Path
    if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Thumbprint -ne $CertificateThumbprint -or
        -not $signature.TimeStamperCertificate) {
        throw "Expected a trusted, timestamped signature from the selected certificate: $Path"
    }
}

function Sign-File([string] $Path) {
    $arguments = @('sign', '/sha1', $CertificateThumbprint, '/fd', 'SHA256', '/tr', $TimestampServer.AbsoluteUri, '/td', 'SHA256')
    if ($MachineStore) { $arguments += '/sm' }
    & $SignTool @arguments $Path
    if ($LASTEXITCODE -ne 0) { throw "Signing failed for $Path." }
    Assert-Signature $Path
}

$source = (Resolve-Path -LiteralPath $SetupPath).ProviderPath
$destination = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputPath)
$work = Join-Path ([IO.Path]::GetTempPath()) ('avp-sign-setup-' + [guid]::NewGuid().ToString('N'))
$null = [IO.Directory]::CreateDirectory($work)
try {
    $unsigned = Join-Path $work 'unsigned.exe'
    $engine = Join-Path $work 'Engine.exe'
    $signed = Join-Path $work 'SignedBundle.exe'
    Copy-Item -LiteralPath $source -Destination $unsigned
    & $WixExecutable burn detach $unsigned -engine $engine
    if ($LASTEXITCODE -ne 0) { throw 'Could not extract the Burn engine.' }
    Sign-File $engine
    & $WixExecutable burn reattach $unsigned -engine $engine -o $signed
    if ($LASTEXITCODE -ne 0) { throw 'Could not reattach the signed Burn engine.' }
    Sign-File $signed
    $null = [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($destination))
    Copy-Item -LiteralPath $signed -Destination $destination -Force
    Write-Output $destination
} finally {
    Remove-Item -LiteralPath $work -Recurse -Force
}
