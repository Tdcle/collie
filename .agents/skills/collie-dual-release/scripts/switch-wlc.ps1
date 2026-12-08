param(
    [Parameter(Mandatory)][ValidatePattern('^[0-9a-fA-F]{64}$')][string]$Sha256,
    [Parameter(Mandatory)][int]$SessionId
)

$ErrorActionPreference = 'Stop'
$binDir = Join-Path $env:USERPROFILE '.local\bin'
$bin = Join-Path $binDir 'collie.exe'
$pending = Join-Path $binDir "collie-$Sha256.pending.exe"
$errorLog = "$pending.error.log"

try {
    $process = Get-CimInstance Win32_Process -Filter "ProcessId=$PID"
    $parent = Get-Process -Id $process.ParentProcessId
    if ($parent.ProcessName -ne 'WmiPrvSE' -or $process.SessionId -ne $SessionId -or $SessionId -eq 0) {
        throw 'Run the switch through local WMI in the release user session.'
    }
    Start-Sleep -Seconds 5
    if ((Get-FileHash -LiteralPath $pending -Algorithm SHA256).Hash -ne $Sha256) {
        throw 'Staged wlc hash mismatch.'
    }

    & $bin daemon stop node
    if ($LASTEXITCODE -ne 0) { throw 'Could not stop the node daemon.' }
    try {
        [IO.File]::Replace($pending, $bin, [System.Management.Automation.Language.NullString]::Value)
    } catch {
        # Bring the installed node back online if replacement failed (e.g. a file lock).
        & $bin daemon start node --
        throw
    }
    if ((Get-FileHash -LiteralPath $bin -Algorithm SHA256).Hash -ne $Sha256) {
        throw 'Installed wlc hash mismatch.'
    }
    & $bin daemon start node --
    if ($LASTEXITCODE -ne 0) { throw 'Could not start the node daemon.' }
    & $bin daemon status node
    if ($LASTEXITCODE -ne 0) { throw 'Node daemon is not running.' }
    if (Test-Path -LiteralPath $errorLog) { Remove-Item -LiteralPath $errorLog }
} catch {
    $_ | Out-String | Set-Content -LiteralPath $errorLog -Encoding UTF8
    exit 1
}
