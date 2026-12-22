# Installation and releases

Jendral release assets are standalone Go executables (no Go runtime or git checkout required). Supported release targets: Linux, macOS and Windows on x86-64 (amd64) and ARM64. Install from the official repository over HTTPS; the checksums authenticate the binary against the release manifest, not against an independent signature. Only trust releases published by the repository owner.

## Linux and macOS

Download, inspect, then run the POSIX installer (Bash 3.2+):

```sh
curl -fsSLo install.sh https://raw.githubusercontent.com/ygrip/jendral/main/scripts/install.sh
bash install.sh
```

Interactive installation offers destination, shell PATH, skill and MCP registration. A non-interactive invocation installs only the verified binary unless explicit options are given:

```sh
bash install.sh --yes --version vX.Y.Z --bin-dir "$HOME/.local/bin" --path --skill --mcp
```

Replace vX.Y.Z with an existing release tag. Omit --version for the current stable release. --no-path, --no-skill and --no-mcp suppress those choices. The installer does not prompt for or store Jenkins credentials. It uses temporary files on the target filesystem and replaces the previous executable only after verification; a corrupt or unavailable download leaves it intact.

## Windows

PowerShell:

```powershell
Invoke-WebRequest https://raw.githubusercontent.com/ygrip/jendral/main/scripts/install-windows.ps1 -OutFile install-windows.ps1
.\install-windows.ps1
```

For unattended use, add `-Yes -Version vX.Y.Z -BinDir C:\Tools\Jendral -UpdatePath -InstallSkill -InstallMcp`. Omit optional switches to avoid configuration changes. `-NoProfileUpdate` suppresses user PATH updates. The Windows installer changes the user PATH only when opted in, rather than rewriting PowerShell profiles.

## Build from source

Install Go 1.25 or newer, clone the repository, and run:

```sh
git clone https://github.com/ygrip/jendral.git
cd jendral
go test ./...
go vet ./...
go install ./cmd/jendral
```

The binary is put in GOBIN (or GOPATH/bin). Add that directory to your PATH manually. `jendral skill install` and `jendral mcp install --client auto` may be run independently. Existing macOS checkout installer `scripts/install-macos.sh` remains a legacy source-building alternative.

## Upgrade / remove

Run the release installer again to upgrade, or pin a previous version to roll back. Remove only the installed executable and any installer-added PATH line or user PATH entry if no longer used. For skills, `jendral skill uninstall` removes only managed files; MCP entries can be removed via the respective harness's configuration UI/CLI. Jenkins organization config and credentials are not removed by binary uninstall.

## Maintainers

`bash scripts/build-release.sh vX.Y.Z dist` cross-compiles the six assets, sets the executable version with linker flags, and writes SHA256SUMS. The output directory must be empty. Publishing is an explicit tag operation: after reviewing tests, create and push an intentional stable vX.Y.Z tag. The GitHub workflow builds on Linux, verifies all six asset checksums and creates a release only if the tag exists and no release already exists. No workflow runs for normal development pushes.

Manual checksum validation on Linux: `sha256sum -c SHA256SUMS`; on macOS: `shasum -a 256 -c SHA256SUMS`. On Windows use `Get-FileHash -Algorithm SHA256 <asset>` and compare the matching manifest line.
