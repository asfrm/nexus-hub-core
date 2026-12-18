param(
    [string]$Destination = "$env:LOCALAPPDATA\Nexus\Core",
    [switch]$Rollback
)
$ErrorActionPreference = 'Stop'
$root = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Destination)
$files = @('nexus-hub.exe', 'LICENSE', 'ACKNOWLEDGEMENTS.md', 'OPERATIONS.md', 'Start-Nexus.ps1')
function Test-NexusPackage([string]$Folder) {
    $manifest = Join-Path $Folder 'SHA256SUMS'
    $lines = @(Get-Content -LiteralPath $manifest)
    if ($lines.Count -ne $files.Count) { throw 'Incomplete package manifest' }
    foreach ($name in $files) {
        $hash = (Get-FileHash -LiteralPath (Join-Path $Folder $name) -Algorithm SHA256).Hash
        if ($lines -cnotcontains "$hash  $name") { throw "Checksum mismatch for $name" }
    }
    return (Get-FileHash -LiteralPath $manifest -Algorithm SHA256).Hash
}

$active = Join-Path $root 'current.txt'
$previous = Join-Path $root 'previous.txt'
$launcher = Join-Path $root 'Run-Core.ps1'
if ($Rollback) {
    $id = (Get-Content -LiteralPath $previous -Raw).Trim()
    if ($id -cnotmatch '^[A-F0-9]{64}$') { throw 'Invalid previous release' }
} else {
    $id = Test-NexusPackage $PSScriptRoot
}
$folder = Join-Path $root "releases\$id"
if (-not $Rollback -and -not (Test-Path -LiteralPath $folder)) {
    $stage = Join-Path $root ("releases\" + [guid]::NewGuid())
    [void][IO.Directory]::CreateDirectory($stage)
    foreach ($name in ($files + 'SHA256SUMS')) {
        Copy-Item -LiteralPath (Join-Path $PSScriptRoot $name) -Destination $stage
    }
    if ((Test-NexusPackage $stage) -cne $id) { throw 'Staged files changed' }
    [IO.Directory]::Move($stage, $folder)
}
if ((Test-NexusPackage $folder) -cne $id) { throw 'Release verification failed' }
$scriptText = @'
$ErrorActionPreference = 'Stop'
$id = (Get-Content -LiteralPath "$PSScriptRoot\current.txt" -Raw).Trim()
if ($id -cnotmatch '^[A-F0-9]{64}$') { throw 'Invalid release identifier' }
& "$PSScriptRoot\releases\$id\Start-Nexus.ps1" -DataDirectory "$PSScriptRoot\state"
'@
if (Test-Path -LiteralPath $launcher) {
    if ((Get-Content -LiteralPath $launcher -Raw) -cne $scriptText) { throw 'Launcher differs. Check the destination.' }
} else {
    [IO.File]::WriteAllText($launcher, $scriptText)
}
$temp = Join-Path $root ([guid]::NewGuid().ToString())
if (-not (Test-Path -LiteralPath $active)) {
    [IO.File]::WriteAllText($active, $id)
} elseif ((Get-Content -LiteralPath $active -Raw).Trim() -cne $id) {
    [IO.File]::WriteAllText($temp, $id)
    [IO.File]::Replace($temp, $active, $previous)
}
Write-Host "Verified Core. Launch with $launcher"
