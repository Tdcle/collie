param(
    [switch]$DesktopShortcut
)

$ErrorActionPreference = 'Stop'

$kit = Join-Path $env:USERPROFILE 'Documents\Collie-repair-tools'
$env:Path = (Join-Path $kit 'go\bin') + ';' + $env:Path
$env:GOPATH = Join-Path $kit 'gopath'
$env:GOCACHE = Join-Path $kit 'gocache'
$env:GOTOOLCHAIN = 'local'
$env:CGO_ENABLED = '0'
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'

$outDir = Join-Path $env:USERPROFILE '.local\bin'
New-Item -ItemType Directory -Force -Path $outDir | Out-Null
$outPath = Join-Path $outDir 'collie-desk.exe'

Push-Location $PSScriptRoot
try {
    go build -trimpath -ldflags "-s -w -H=windowsgui" -o $outPath .
    if ($LASTEXITCODE -ne 0) {
        exit $LASTEXITCODE
    }
} finally {
    Pop-Location
}

$appDataDir = Join-Path $env:LOCALAPPDATA 'CollieDesktop'
New-Item -ItemType Directory -Force -Path $appDataDir | Out-Null
$iconSrc = Join-Path $PSScriptRoot 'assets\collie.ico'
$iconDst = Join-Path $appDataDir 'collie.ico'
Copy-Item -LiteralPath $iconSrc -Destination $iconDst -Force

if ($DesktopShortcut) {
    $desktopDir = [Environment]::GetFolderPath('Desktop')
    $lnkPath = Join-Path $desktopDir 'Collie.lnk'
    $shell = New-Object -ComObject WScript.Shell
    $sc = $shell.CreateShortcut($lnkPath)
    $sc.TargetPath = $outPath
    $sc.WorkingDirectory = $outDir
    $sc.IconLocation = "$iconDst,0"
    $sc.Description = 'Collie 桌面控制台'
    $sc.Save()
    Write-Output ("Created desktop shortcut: {0}" -f $lnkPath)
}

$info = Get-Item $outPath
Write-Output ("Built {0} ({1} bytes)" -f $info.FullName, $info.Length)
