[CmdletBinding()]
param(
    [string]$Version = 'latest',
    [string]$BinDir = $(if ($env:JENDRAL_INSTALL_BIN) { $env:JENDRAL_INSTALL_BIN } else { Join-Path $env:LOCALAPPDATA 'Jendral\bin' }),
    [switch]$Yes,
    [switch]$UpdatePath,
    [switch]$InstallSkill,
    [switch]$InstallMcp,
    [switch]$NoProfileUpdate
)
$ErrorActionPreference = 'Stop'
if ($Version -ne 'latest' -and $Version -notmatch '^v\d+\.\d+\.\d+$') { throw 'Version must be latest or vX.Y.Z' }
$arch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
switch ($arch) {
    'x64' { $arch = 'amd64' }
    'arm64' {}
    default { throw "Unsupported architecture: $arch" }
}
$interactive = -not $Yes -and [Environment]::UserInteractive -and -not [Console]::IsInputRedirected
function Confirm-Option([string]$Label, [bool]$Selected) {
    if ($Selected) { return $true }
    if (-not $interactive) { return $false }
    return (Read-Host "$Label [y/N]") -match '^(?i:y|yes)$'
}
Write-Host " "
Write-Host "  === JENDRAL | Jenkins CLI and agent companion ===" -ForegroundColor Cyan
if ($interactive) {
    $choice = Read-Host "Install directory [$BinDir]"
    if ($choice) { $BinDir = $choice }
    if (-not (Confirm-Option "Install Jendral $Version for Windows/$arch?" $false)) { return }
}
if ([string]::IsNullOrWhiteSpace($BinDir) -or $BinDir -match '[;\r\n]') { throw 'Invalid install directory' }
$BinDir = [IO.Path]::GetFullPath($BinDir)
New-Item -ItemType Directory -Path $BinDir -Force | Out-Null
$tmp = Join-Path $BinDir ('.jendral-install-' + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
    $base = 'https://github.com/ygrip/jendral/releases'
    if ($Version -eq 'latest') {
        $release = Invoke-RestMethod -Uri 'https://api.github.com/repos/ygrip/jendral/releases/latest' -Headers @{'User-Agent'='Jendral-Installer'}
        $Version = $release.tag_name
        if ($Version -notmatch '^v\d+\.\d+\.\d+$') { throw 'Latest release is not a stable Jendral version' }
    }
    $asset = "jendral-windows-$arch.exe"
    $manifest = Join-Path $tmp 'SHA256SUMS'
    $download = Join-Path $tmp $asset
    Write-Host "  1/3 Downloading $asset ($Version)" -ForegroundColor Cyan
    Invoke-WebRequest -UseBasicParsing -Uri "$base/download/$Version/SHA256SUMS" -OutFile $manifest
    Invoke-WebRequest -UseBasicParsing -Uri "$base/download/$Version/$asset" -OutFile $download
    Write-Host '  2/3 Verifying SHA-256 and version' -ForegroundColor Cyan
    $pattern = '^([a-fA-F0-9]{64})\s+\*?' + [regex]::Escape($asset) + '$'
    $matchesFound = @(Get-Content -LiteralPath $manifest | Where-Object { $_ -match $pattern })
    if ($matchesFound.Count -ne 1) { throw 'Missing or duplicate checksum' }
    $expected = [regex]::Match($matchesFound[0], $pattern).Groups[1].Value
    if ((Get-FileHash -LiteralPath $download -Algorithm SHA256).Hash -ne $expected) { throw 'Checksum mismatch' }
    $observed = & $download version
    if ($LASTEXITCODE -ne 0 -or $observed -ne $Version) { throw 'Binary version mismatch' }
    $target = Join-Path $BinDir 'jendral.exe'
    if ([IO.File]::Exists($target)) {
        [IO.File]::Replace($download, $target, $null)
    } else {
        [IO.File]::Move($download, $target)
    }
    Write-Host "  3/3 Installed $target" -ForegroundColor Green
    $env:Path = "$BinDir;$env:Path"
    if (-not $NoProfileUpdate -and (Confirm-Option 'Add install directory to user PATH permanently?' $UpdatePath)) {
        $userPath = [Environment]::GetEnvironmentVariable('Path','User')
        if (($userPath -split ';') -notcontains $BinDir) {
            $newPath = if ([string]::IsNullOrWhiteSpace($userPath)) { $BinDir } else { "$BinDir;$userPath" }
            [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
        }
    }
    if (Confirm-Option 'Install embedded skill for detected agents?' $InstallSkill) {
        try {
            & $target skill install
            if ($LASTEXITCODE -ne 0) { throw "exit code $LASTEXITCODE" }
        } catch { Write-Warning 'Skill installation failed; run jendral skill install manually.' }
    }
    if (Confirm-Option 'Register MCP for detected Codex and Claude clients?' $InstallMcp) {
        try {
            & $target mcp install --client auto
            if ($LASTEXITCODE -ne 0) { throw "exit code $LASTEXITCODE" }
        } catch { Write-Warning 'MCP registration failed; run jendral mcp install --client auto manually.' }
    }
    Write-Host "`nReady! $target version"
    Write-Host 'Next: jendral org setup <name>'
} finally {
    Remove-Item -LiteralPath $tmp -Force -Recurse
}
