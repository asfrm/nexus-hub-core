param([Parameter(Mandatory)][string]$Destination)
$ErrorActionPreference = 'Stop'
$out = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Destination)
$oldCgo = $env:CGO_ENABLED
Push-Location (Split-Path -Parent $PSScriptRoot)
try {
    if (Test-Path -LiteralPath $out) { throw 'Choose a new package directory' }
    $env:CGO_ENABLED = '0'
    New-Item -ItemType Directory -Force $out | Out-Null
    Copy-Item LICENSE,ACKNOWLEDGEMENTS.md,OPERATIONS.md,scripts/Start-Nexus.ps1 $out
    go build -trimpath -ldflags "-s -w -X main.Version=dev-$(git rev-parse --short HEAD) -X main.GitCommit=$(git rev-parse HEAD) -X main.BuildDate=$([datetime]::UtcNow.ToString('yyyy-MM-ddTHH:mm:ssZ'))" -o "$out/nexus-hub.exe" .
    if ($LASTEXITCODE) { throw 'Build failed' }
    & "$out/nexus-hub.exe" -version
    Copy-Item scripts/Install.ps1 $out
    @('nexus-hub.exe','LICENSE','ACKNOWLEDGEMENTS.md','OPERATIONS.md','Start-Nexus.ps1') | ForEach-Object { "$((Get-FileHash -LiteralPath (Join-Path $out $_) -Algorithm SHA256).Hash)  $_" } | Set-Content "$out/SHA256SUMS" -Encoding ASCII
} finally {
    $env:CGO_ENABLED = $oldCgo
    Pop-Location
}
