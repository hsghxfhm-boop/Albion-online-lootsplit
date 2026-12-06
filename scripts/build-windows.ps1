param(
    [string]$Version = "2.5.4"
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    New-Item -ItemType Directory -Force -Path dist | Out-Null

    if (Get-Command go-winres -ErrorAction SilentlyContinue) {
        Write-Host "[build] Embedding icon, VERSIONINFO, and manifest via go-winres..."
        go-winres make --in winres\winres.json --out cmd\lootsplit-client\rsrc --arch amd64
    } else {
        Write-Host "[build] go-winres not found in PATH; building without .syso resources."
        Write-Host "        Install once with: go install github.com/tc-hib/go-winres@latest"
    }

    Write-Host "[build] Running unit tests..."
    go test -v ./...

    $cleanVer = $Version.TrimStart('v', 'V')
    Write-Host "[build] Compiling dist\aegis-lootsplit.exe (v$cleanVer)..."
    go build -trimpath -ldflags "-X main.clientVersionLabel=$cleanVer" -o dist\aegis-lootsplit.exe ./cmd/lootsplit-client

    $hash = (Get-FileHash dist\aegis-lootsplit.exe -Algorithm SHA256).Hash.ToLower()
    "$hash  aegis-lootsplit.exe" | Set-Content -Encoding ASCII dist\SHA256SUMS.txt
    Write-Host "[build] Done: dist\aegis-lootsplit.exe ($hash)"
} finally {
    Pop-Location
}
