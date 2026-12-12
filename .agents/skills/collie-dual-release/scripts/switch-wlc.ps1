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
    if ($process.SessionId -ne $SessionId -or $SessionId -eq 0) {
        throw 'The switch must run in the release user session.'
    }
    if ($parent.ProcessName -ne 'WmiPrvSE') {
        $scheduler = Get-CimInstance Win32_Service -Filter "Name='Schedule'"
        if ($SessionId -ne 1 -or ($parent.ProcessName -ne 'taskeng' -and $parent.Id -ne $scheduler.ProcessId)) {
            throw 'Launch the switch through local WMI or an interactive scheduled task in session 1.'
        }
    }
    Start-Sleep -Seconds 5
    if ((Get-FileHash -LiteralPath $pending -Algorithm SHA256).Hash -ne $Sha256) {
        throw 'Staged wlc hash mismatch.'
    }

    & $bin daemon stop node
    if ($LASTEXITCODE -ne 0) { throw 'Could not stop the node daemon.' }
    $replaced = $false
    $lastErr = $null
    for ($attempt = 1; $attempt -le 8; $attempt++) {
        try {
            [IO.File]::Replace($pending, $bin, [System.Management.Automation.Language.NullString]::Value)
            $replaced = $true
            break
        } catch {
            $lastErr = $_
            if ($attempt -lt 8) {
                Start-Sleep -Milliseconds 500
            }
        }
    }
    if (-not $replaced) {
        # Bring the installed node back online if replacement failed (e.g. a file lock).
        & $bin daemon start node --
        throw $lastErr
    }
    if ((Get-FileHash -LiteralPath $bin -Algorithm SHA256).Hash -ne $Sha256) {
        throw 'Installed wlc hash mismatch.'
    }
    & $bin daemon start node --
    if ($LASTEXITCODE -ne 0) { throw 'Could not start the node daemon.' }
    & $bin daemon status node
    if ($LASTEXITCODE -ne 0) { throw 'Node daemon is not running.' }
    if (Test-Path -LiteralPath $errorLog) { Remove-Item -LiteralPath $errorLog -Force -ErrorAction SilentlyContinue }
    foreach ($pat in @('collie-*.pending.exe', 'collie-*.pending.exe.error.log', '.collie-stage-*.exe')) {
        Get-ChildItem -LiteralPath $binDir -Filter $pat -Force -ErrorAction SilentlyContinue |
            Remove-Item -Force -ErrorAction SilentlyContinue
    }
} catch {
    $_ | Out-String | Set-Content -LiteralPath $errorLog -Encoding UTF8
    exit 1
}
