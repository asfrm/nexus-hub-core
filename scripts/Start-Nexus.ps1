param([string]$DataDirectory)
$binRoot = $PSScriptRoot
if ((Split-Path -Leaf $PSScriptRoot) -eq 'scripts' -and !(Test-Path "$PSScriptRoot\nexus-hub.exe")) {
    $binRoot = Split-Path -Parent $PSScriptRoot
}
if (!$DataDirectory) { $DataDirectory = $binRoot }
$ErrorActionPreference = 'Stop'
[void][IO.Directory]::CreateDirectory($DataDirectory)
Push-Location -LiteralPath $DataDirectory
$previous = $env:NEXUS_API_KEY
try {
    if (-not $previous -and -not $env:NEXUS_API_KEY_FILE) {
        $key = Read-Host 'Choose a private API key (at least 16 characters)' -AsSecureString
        $env:NEXUS_API_KEY = [System.Net.NetworkCredential]::new('', $key).Password
    }
    if (-not $env:NEXUS_API_KEY_FILE -and $env:NEXUS_API_KEY.Length -lt 16) { throw 'API key too short' }
    Write-Host 'Starting headless Nexus Core. The optional Nexus Dashboard runs separately.'
    & "$binRoot\nexus-hub.exe"
    if ($LASTEXITCODE) { throw "Nexus exited with code $LASTEXITCODE" }
} finally {
    $env:NEXUS_API_KEY = $previous
    Pop-Location
}
