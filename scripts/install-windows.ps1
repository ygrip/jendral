[CmdletBinding()]
param([switch]$NoProfileUpdate)

$ErrorActionPreference = 'Stop'

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    throw 'Go 1.25 or newer is required. Install Go, then rerun this script.'
}

$root = Split-Path -Parent $PSScriptRoot
$goBin = go env GOBIN
if ([string]::IsNullOrWhiteSpace($goBin)) {
    $goBin = Join-Path (go env GOPATH) 'bin'
}
New-Item -ItemType Directory -Force -Path $goBin | Out-Null

Push-Location $root
try {
    $env:GOBIN = $goBin
    go install ./cmd/jendral
} finally {
    Pop-Location
}

try {
    & (Join-Path $goBin 'jendral.exe') mcp install --client auto
} catch {
    Write-Warning 'Jendral could not configure an MCP client automatically. Run: jendral mcp install --client auto'
}

try {
    & (Join-Path $goBin 'jendral.exe') skill install
    if ($LASTEXITCODE -ne 0) { throw "exit code $LASTEXITCODE" }
} catch {
    Write-Warning 'Jendral could not install its agent skill. Run: jendral skill install'
}

$env:Path = "$goBin;$env:Path"
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if (($userPath -split ';') -notcontains $goBin) {
    [Environment]::SetEnvironmentVariable('Path', "$goBin;$userPath", 'User')
}

if (-not $NoProfileUpdate) {
    $profilePath = $PROFILE.CurrentUserAllHosts
    $profileDirectory = Split-Path -Parent $profilePath
    New-Item -ItemType Directory -Force -Path $profileDirectory | Out-Null
    if (-not (Test-Path $profilePath)) {
        New-Item -ItemType File -Path $profilePath | Out-Null
    }
    $escapedGoBin = $goBin.Replace("'", "''")
    $pathLine = "`$env:Path = '$escapedGoBin;' + `$env:Path"
    if (-not (Select-String -LiteralPath $profilePath -SimpleMatch $pathLine -Quiet)) {
        Add-Content -LiteralPath $profilePath -Value "`n# Jendral`n$pathLine"
    }
}

Write-Host "Installed jendral in $goBin"
Write-Host 'Run: jendral org setup <name> --url <url> --username <user> --token-env <variable>'
if (-not $NoProfileUpdate) {
    Write-Host 'Restart PowerShell to load the persistent PATH update.'
}
