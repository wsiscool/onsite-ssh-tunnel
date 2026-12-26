param(
    [string]$AdminPublicKey = "",
    [string]$SignThumbprint = ""
)

$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent $PSScriptRoot
Push-Location $repoRoot
try {
    # Ensure Go is on PATH in fresh shells
    if (-not (Get-Command go -ErrorAction SilentlyContinue) -and (Test-Path "C:\Program Files\Go\bin\go.exe")) {
        $env:Path = "C:\Program Files\Go\bin;" + $env:Path
    }

    $distShare = Join-Path $repoRoot "dist\share"
    $distAdmin = Join-Path $repoRoot "dist\admin"
    $pluginStage = Join-Path $distShare "onsite-ssh-tunnel"

    if (Test-Path (Join-Path $repoRoot "dist")) {
        Remove-Item -Recurse -Force (Join-Path $repoRoot "dist")
    }
    New-Item -ItemType Directory -Force -Path $distShare, $distAdmin, "$pluginStage\dist", "$pluginStage\panel" | Out-Null

    $env:GOOS = "windows"
    $env:GOARCH = "amd64"
    $env:CGO_ENABLED = "0"

    $manifest = Get-Content (Join-Path $repoRoot "orca-plugin\orca-plugin.json") -Raw -Encoding UTF8 | ConvertFrom-Json
    $appVersion = [string]$manifest.version

    if ([string]::IsNullOrWhiteSpace($AdminPublicKey) -and -not [string]::IsNullOrWhiteSpace($env:SSH_TUNNEL_ADMIN_PUBKEY)) {
        $AdminPublicKey = $env:SSH_TUNNEL_ADMIN_PUBKEY.Trim()
    }

    Write-Host "[1/4] Building relay-server.exe (v$appVersion)..."
    $relayOut = Join-Path $distShare "relay-server.exe"
    if ([string]::IsNullOrWhiteSpace($AdminPublicKey)) {
        Write-Warning "No -AdminPublicKey provided: relay-server.exe will start with discovery DISABLED unless admin_public_key is set in config.yaml."
        & go build -trimpath -o $relayOut ./cmd/relay-server
    } else {
        $ld = "-X main.buildAdminPublicKey=$($AdminPublicKey.Trim())"
        & go build -trimpath -ldflags $ld -o $relayOut ./cmd/relay-server
    }
    if ($LASTEXITCODE -ne 0) { throw "Failed to build relay-server.exe" }

    Write-Host "[2/4] Building tunnel-laptop.exe (v$appVersion, for GitHub Release / %USERPROFILE%\.ssh-tunnel\bin\)..."
    $laptopOut = Join-Path $distShare "tunnel-laptop.exe"
    & go build -trimpath -ldflags "-X main.version=$appVersion" -o $laptopOut ./cmd/tunnel-laptop
    if ($LASTEXITCODE -ne 0) { throw "Failed to build tunnel-laptop.exe" }

    Write-Host "[3/4] Building private relay-manager.exe (dist/admin only)..."
    $managerOut = Join-Path $distAdmin "relay-manager.exe"
    & go build -trimpath -o $managerOut ./cmd/relay-manager
    if ($LASTEXITCODE -ne 0) { throw "Failed to build relay-manager.exe" }

    Write-Host "[4/4] Typechecking, testing, building, and staging shareable Orca plugin..."
    Push-Location (Join-Path $repoRoot "orca-plugin")
    try {
        if (-not (Test-Path "node_modules")) {
            Write-Host "node_modules missing; running npm ci..."
            & npm ci
            if ($LASTEXITCODE -ne 0) { throw "orca-plugin npm ci failed" }
        }
        & npm run typecheck
        if ($LASTEXITCODE -ne 0) { throw "orca-plugin typecheck failed" }
        & npm test
        if ($LASTEXITCODE -ne 0) { throw "orca-plugin tests failed" }
        & npm run build
        if ($LASTEXITCODE -ne 0) { throw "Failed to build orca-plugin" }
    } finally {
        Pop-Location
    }

    Copy-Item (Join-Path $repoRoot "orca-plugin\orca-plugin.json") "$pluginStage\"
    Copy-Item (Join-Path $repoRoot "orca-plugin\README.md") "$pluginStage\"
    Copy-Item (Join-Path $repoRoot "orca-plugin\README.zh-CN.md") "$pluginStage\"
    Copy-Item (Join-Path $repoRoot "orca-plugin\LICENSE") "$pluginStage\"
    Copy-Item (Join-Path $repoRoot "orca-plugin\dist\worker.mjs") "$pluginStage\dist\"
    Copy-Item (Join-Path $repoRoot "orca-plugin\panel\*") "$pluginStage\panel\"

    if (-not [string]::IsNullOrWhiteSpace($SignThumbprint)) {
        Write-Host "Signing Windows binaries with Authenticode thumbprint $SignThumbprint..."
        foreach ($bin in @($relayOut, $laptopOut, $managerOut)) {
            & signtool sign /sha1 $SignThumbprint /fd SHA256 /tr http://timestamp.digicert.com /td SHA256 $bin
            if ($LASTEXITCODE -ne 0) { throw "Authenticode signing failed for $bin" }
        }
    }

    # Safety assertion: dist/share must NEVER contain relay-manager, wd-onsite-tunnel, or private keys.
    $forbidden = Get-ChildItem -Path $distShare -Recurse -File | Where-Object {
        $_.Name -match 'relay-manager|wd-onsite-tunnel|\.key$|\.pem$|admin-ed25519'
    }
    if ($forbidden) {
        $names = ($forbidden | Select-Object -ExpandProperty FullName) -join ", "
        throw "SECURITY CHECK FAILED: forbidden admin files found in dist/share: $names"
    }

    # Safety assertion: plugin folder must contain ZERO binary .exe files (Orca community catalog rule).
    $pluginBins = Get-ChildItem -Path $pluginStage -Recurse -File | Where-Object { $_.Extension -eq '.exe' }
    if ($pluginBins) {
        throw "CATALOG CHECK FAILED: binary files found inside plugin folder: $($pluginBins.FullName -join ', ')"
    }

    Write-Host ""
    Write-Host "Build complete:"
    Write-Host "  Shareable bundle : $distShare (relay-server.exe + tunnel-laptop.exe + onsite-ssh-tunnel pure-JS plugin)"
    Write-Host "  Private admin    : $distAdmin (relay-manager.exe)"
} finally {
    Pop-Location
}
