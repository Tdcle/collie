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
    $parent = Get-Process -Id $process.ParentProcessId -ErrorAction Stop
    if ($process.SessionId -ne $SessionId -or $SessionId -eq 0) {
        throw "The switch must run in the release user session (actual=$($process.SessionId), expected=$SessionId)."
    }
    $scheduler = Get-CimInstance Win32_Service -Filter "Name='Schedule'" -ErrorAction SilentlyContinue
    $taskHost = $parent
    if ($parent.ProcessName -eq 'wscript') {
        # The hidden launcher waits for this script. Verify its scheduler parent too.
        $wrapper = Get-CimInstance Win32_Process -Filter "ProcessId=$($parent.Id)"
        $launcher = Join-Path $PSScriptRoot 'switch-wlc-hidden.vbs'
        if ($wrapper.ExecutablePath -ne (Join-Path $env:SystemRoot 'System32\wscript.exe') -or
            $wrapper.CommandLine -notmatch [regex]::Escape('"' + $launcher + '"')) {
            throw 'Unexpected switch launcher.'
        }
        $taskHost = Get-Process -Id $wrapper.ParentProcessId -ErrorAction Stop
    }
    $isScheduledTask = ($SessionId -eq 1) -and (
        $taskHost.ProcessName -eq 'taskeng' -or
        ($scheduler -and $scheduler.ProcessId -gt 0 -and $taskHost.Id -eq $scheduler.ProcessId)
    )
    $isWmi = ($parent.ProcessName -eq 'WmiPrvSE')
    if (-not ($isScheduledTask -or $isWmi)) {
        throw "Launch the switch through an interactive scheduled task in session 1 (preferred) or local WMI fallback (parent=$($parent.ProcessName) pid=$($parent.Id) session=$($process.SessionId))."
    }
    Start-Sleep -Seconds 5
    if ((Get-FileHash -LiteralPath $pending -Algorithm SHA256).Hash -ne $Sha256) {
        throw 'Staged wlc hash mismatch.'
    }

    $stopOut = (& $bin daemon stop node 2>&1 | Out-String).Trim()
    if ($LASTEXITCODE -ne 0) { throw "Could not stop the node daemon (exit=$LASTEXITCODE): $stopOut" }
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
        & $bin daemon start node -- | Out-Null
        throw $lastErr
    }
    if ((Get-FileHash -LiteralPath $bin -Algorithm SHA256).Hash -ne $Sha256) {
        throw 'Installed wlc hash mismatch.'
    }
    $startOut = (& $bin daemon start node -- 2>&1 | Out-String).Trim()
    if ($LASTEXITCODE -ne 0) { throw "Could not start the node daemon (exit=$LASTEXITCODE): $startOut" }
    $statusOut = (& $bin daemon status node 2>&1 | Out-String).Trim()
    if ($LASTEXITCODE -ne 0) { throw "Node daemon is not running (exit=$LASTEXITCODE): $statusOut" }
    if (Test-Path -LiteralPath $errorLog) { Remove-Item -LiteralPath $errorLog -Force -ErrorAction SilentlyContinue }
    foreach ($pat in @('collie-*.pending.exe', 'collie-*.pending.exe.error.log', '.collie-stage-*.exe')) {
        Get-ChildItem -LiteralPath $binDir -Filter $pat -Force -ErrorAction SilentlyContinue |
            Remove-Item -Force -ErrorAction SilentlyContinue
    }
} catch {
    $parentInfo = if ($parent) { "$($parent.ProcessName) (pid=$($parent.Id))" } else { 'unknown' }
    $header = "[$(Get-Date -Format o)] switch-wlc failed (pid=$PID, session=$SessionId, parent=$parentInfo)"
    @($header, ($_ | Out-String)) -join "`r`n" | Set-Content -LiteralPath $errorLog -Encoding UTF8
    exit 1
}
