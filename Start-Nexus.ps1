$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
$previous = $env:NEXUS_API_KEY
try {
    if (-not $previous -and -not $env:NEXUS_API_KEY_FILE) {
        $key = Read-Host 'Choose a private API key (at least 16 characters)' -AsSecureString
        $env:NEXUS_API_KEY = [System.Net.NetworkCredential]::new('', $key).Password
    }
    if (-not $env:NEXUS_API_KEY_FILE -and $env:NEXUS_API_KEY.Length -lt 16) { throw 'API key too short' }
    Write-Host 'Starting headless Nexus Core. The optional Nexus Dashboard runs separately.'
    & .\nexus-hub.exe
    if ($LASTEXITCODE) { throw "Nexus exited with code $LASTEXITCODE" }
} finally {
    $env:NEXUS_API_KEY = $previous
    Pop-Location
}
