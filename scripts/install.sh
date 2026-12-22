#!/usr/bin/env bash
# Installs a verified release binary. No Go or clone required.
set -euo pipefail
version=latest
bin_dir=${JENDRAL_INSTALL_BIN:-"$HOME/.local/bin"}
yes=false
path_update=ask
skill=ask
mcp=ask
die() { printf 'Jendral: %s\n' "$*" >&2; exit 1; }
usage() {
  echo "Usage: install.sh [--version vX.Y.Z|latest] [--bin-dir DIR] [--yes] [--path|--no-path] [--skill|--no-skill] [--mcp|--no-mcp]"
}
while (( $# )); do
  case "$1" in
    --version) (( $# >= 2 )) || die "missing version"; version=$2; shift ;;
    --bin-dir) (( $# >= 2 )) || die "missing directory"; bin_dir=$2; shift ;;
    --yes) yes=true ;;
    --path) path_update=yes ;;
    --no-path) path_update=no ;;
    --skill) skill=yes ;;
    --no-skill) skill=no ;;
    --mcp) mcp=yes ;;
    --no-mcp) mcp=no ;;
    --help|-h) usage; exit ;;
    *) die "unknown option $1" ;;
  esac
  shift
done
[[ $version == latest || $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "version must be latest or vX.Y.Z"
case "$(uname -s)" in Linux) os=linux;; Darwin) os=darwin;; *) die "unsupported OS; use Windows PowerShell installer";; esac
case "$(uname -m)" in x86_64|amd64) arch=amd64;; arm64|aarch64) arch=arm64;; *) die "unsupported architecture";; esac
command -v curl >/dev/null || die "curl is required"
if command -v sha256sum >/dev/null; then hash=(sha256sum); elif command -v shasum >/dev/null; then hash=(shasum -a 256); else die "sha256sum or shasum required"; fi
interactive=false
if [[ $yes == false ]] && [[ -t 1 ]] && ( : </dev/tty ) 2>/dev/null; then interactive=true; fi
ask() {
  case "$1" in yes) return 0;; no) return 1;; esac
  [[ $interactive == true ]] || return 1
  local answer
  printf '%s [y/N] ' "$2" >/dev/tty
  read -r answer </dev/tty || return 1
  [[ $answer == y || $answer == Y || $answer == yes || $answer == YES ]]
}
printf '\n  ╭─ JENDRAL ──────────────────────╮\n  │ Jenkins CLI and agent companion │\n  ╰─────────────────────────────────╯\n\n'
if [[ $interactive == true ]]; then
  printf 'Install directory [%s]: ' "$bin_dir" >/dev/tty
  read -r choice </dev/tty || die "installation canceled"
  [[ -z $choice ]] || bin_dir=$choice
  ask ask "Install Jendral $version for $os/$arch?" || die "installation canceled"
fi
# Absolute destination; newline and colon cannot be represented safely in PATH.
[[ -n $bin_dir && $bin_dir != *$'\n'* && $bin_dir != *$'\r'* && $bin_dir != *:* ]] || die "invalid bin directory"
mkdir -p -- "$bin_dir"
bin_dir="$(cd "$bin_dir" && pwd -P)"
[[ $bin_dir != *
tmp="$(mktemp -d "$bin_dir/.jendral-install.XXXXXXXX")"
trap 'rm -rf -- "$tmp"' EXIT
base=https://github.com/ygrip/jendral/releases
if [[ $version == latest ]]; then
  # Resolve the latest tag once, avoiding races between checksum and binary downloads.
  resolved="$(curl -fsSL --retry 2 -o /dev/null -w '%{url_effective}' "$base/latest")" || die "cannot resolve latest release"
  version=${resolved##*/}
  [[ $resolved == "$base/tag/$version" && $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "latest release is not a stable Jendral version"
fi
asset="jendral-$os-$arch"
url="$base/download/$version"
printf '  1/3  Downloading %s (%s)\n' "$asset" "$version"
curl -fsSL --retry 2 "$url/SHA256SUMS" -o "$tmp/SHA256SUMS" || die "checksum download failed"
curl -fsSL --retry 2 "$url/$asset" -o "$tmp/$asset" || die "binary download failed"
printf '  2/3  Verifying SHA-256 and version\n'
expected="$(awk -v name="$asset" '$2 == name { print $1 }' "$tmp/SHA256SUMS")"
[[ $expected =~ ^[0-9a-fA-F]{64}$ ]] || die "missing or duplicate checksum"
actual="$("${hash[@]}" "$tmp/$asset")"; actual=${actual%% *}
[[ $(printf '%s' "$actual" | tr 'A-F' 'a-f') == $(printf '%s' "$expected" | tr 'A-F' 'a-f') ]] || die "checksum mismatch"
chmod 755 "$tmp/$asset"
[[ "$("$tmp/$asset" version)" == "$version" ]] || die "binary version mismatch"
[[ ! -d "$bin_dir/jendral" ]] || die "destination is a directory"
mv -f -- "$tmp/$asset" "$bin_dir/jendral"
printf '  3/3  Installed %s\n' "$bin_dir/jendral"
export PATH="$bin_dir:$PATH"
if ask "$path_update" 'Add install directory to shell PATH permanently?'; then
  case "${SHELL:-}" in */zsh) profile="$HOME/.zshrc";; */bash) profile="$HOME/.bashrc";; *) profile="$HOME/.profile";; esac
  # %q safely quotes metacharacters for bash/zsh; use POSIX single-quoted form for generic profiles.
  quoted="$(printf '%s' "$bin_dir" | sed "s/'/'\\\\''/g")"
  line="export PATH='$quoted':\$PATH"
  if [[ ! -e $profile ]] || ! grep -Fqx -- "$line" "$profile"; then
    printf '\n# Jendral\n%s\n' "$line" >> "$profile"
  fi
fi
if ask "$skill" 'Install the embedded skill for detected agents?'; then
  "$bin_dir/jendral" skill install || printf 'Warning: skill install failed; run jendral skill install manually.\n' >&2
fi
if ask "$mcp" 'Register MCP for detected Codex and Claude clients?'; then
  "$bin_dir/jendral" mcp install --client auto || printf 'Warning: MCP registration failed.\n' >&2
fi
printf '\nReady!\n  %s version\n  jendral org setup <name>\n' "$bin_dir/jendral"
printf 'Add %s to PATH in your current shell if needed.\n' "$bin_dir"
\n'* && $bin_dir != *
tmp="$(mktemp -d "$bin_dir/.jendral-install.XXXXXXXX")"
trap 'rm -rf -- "$tmp"' EXIT
base=https://github.com/ygrip/jendral/releases
if [[ $version == latest ]]; then
  # Resolve the latest tag once, avoiding races between checksum and binary downloads.
  resolved="$(curl -fsSL --retry 2 -o /dev/null -w '%{url_effective}' "$base/latest")" || die "cannot resolve latest release"
  version=${resolved##*/}
  [[ $resolved == "$base/tag/$version" && $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "latest release is not a stable Jendral version"
fi
asset="jendral-$os-$arch"
url="$base/download/$version"
printf '  1/3  Downloading %s (%s)\n' "$asset" "$version"
curl -fsSL --retry 2 "$url/SHA256SUMS" -o "$tmp/SHA256SUMS" || die "checksum download failed"
curl -fsSL --retry 2 "$url/$asset" -o "$tmp/$asset" || die "binary download failed"
printf '  2/3  Verifying SHA-256 and version\n'
expected="$(awk -v name="$asset" '$2 == name { print $1 }' "$tmp/SHA256SUMS")"
[[ $expected =~ ^[0-9a-fA-F]{64}$ ]] || die "missing or duplicate checksum"
actual="$("${hash[@]}" "$tmp/$asset")"; actual=${actual%% *}
[[ $(printf '%s' "$actual" | tr 'A-F' 'a-f') == $(printf '%s' "$expected" | tr 'A-F' 'a-f') ]] || die "checksum mismatch"
chmod 755 "$tmp/$asset"
[[ "$("$tmp/$asset" version)" == "$version" ]] || die "binary version mismatch"
[[ ! -d "$bin_dir/jendral" ]] || die "destination is a directory"
mv -f -- "$tmp/$asset" "$bin_dir/jendral"
printf '  3/3  Installed %s\n' "$bin_dir/jendral"
export PATH="$bin_dir:$PATH"
if ask "$path_update" 'Add install directory to shell PATH permanently?'; then
  case "${SHELL:-}" in */zsh) profile="$HOME/.zshrc";; */bash) profile="$HOME/.bashrc";; *) profile="$HOME/.profile";; esac
  # %q safely quotes metacharacters for bash/zsh; use POSIX single-quoted form for generic profiles.
  quoted="$(printf '%s' "$bin_dir" | sed "s/'/'\\\\''/g")"
  line="export PATH='$quoted':\$PATH"
  if [[ ! -e $profile ]] || ! grep -Fqx -- "$line" "$profile"; then
    printf '\n# Jendral\n%s\n' "$line" >> "$profile"
  fi
fi
if ask "$skill" 'Install the embedded skill for detected agents?'; then
  "$bin_dir/jendral" skill install || printf 'Warning: skill install failed; run jendral skill install manually.\n' >&2
fi
if ask "$mcp" 'Register MCP for detected Codex and Claude clients?'; then
  "$bin_dir/jendral" mcp install --client auto || printf 'Warning: MCP registration failed.\n' >&2
fi
printf '\nReady!\n  %s version\n  jendral org setup <name>\n' "$bin_dir/jendral"
printf 'Add %s to PATH in your current shell if needed.\n' "$bin_dir"
\r'* && $bin_dir != *:* ]] || die "invalid resolved bin directory"
tmp="$(mktemp -d "$bin_dir/.jendral-install.XXXXXXXX")"
trap 'rm -rf -- "$tmp"' EXIT
base=https://github.com/ygrip/jendral/releases
if [[ $version == latest ]]; then
  # Resolve the latest tag once, avoiding races between checksum and binary downloads.
  resolved="$(curl -fsSL --retry 2 -o /dev/null -w '%{url_effective}' "$base/latest")" || die "cannot resolve latest release"
  version=${resolved##*/}
  [[ $resolved == "$base/tag/$version" && $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "latest release is not a stable Jendral version"
fi
asset="jendral-$os-$arch"
url="$base/download/$version"
printf '  1/3  Downloading %s (%s)\n' "$asset" "$version"
curl -fsSL --retry 2 "$url/SHA256SUMS" -o "$tmp/SHA256SUMS" || die "checksum download failed"
curl -fsSL --retry 2 "$url/$asset" -o "$tmp/$asset" || die "binary download failed"
printf '  2/3  Verifying SHA-256 and version\n'
expected="$(awk -v name="$asset" '$2 == name { print $1 }' "$tmp/SHA256SUMS")"
[[ $expected =~ ^[0-9a-fA-F]{64}$ ]] || die "missing or duplicate checksum"
actual="$("${hash[@]}" "$tmp/$asset")"; actual=${actual%% *}
[[ $(printf '%s' "$actual" | tr 'A-F' 'a-f') == $(printf '%s' "$expected" | tr 'A-F' 'a-f') ]] || die "checksum mismatch"
chmod 755 "$tmp/$asset"
[[ "$("$tmp/$asset" version)" == "$version" ]] || die "binary version mismatch"
[[ ! -d "$bin_dir/jendral" ]] || die "destination is a directory"
mv -f -- "$tmp/$asset" "$bin_dir/jendral"
printf '  3/3  Installed %s\n' "$bin_dir/jendral"
export PATH="$bin_dir:$PATH"
if ask "$path_update" 'Add install directory to shell PATH permanently?'; then
  case "${SHELL:-}" in */zsh) profile="$HOME/.zshrc";; */bash) profile="$HOME/.bashrc";; *) profile="$HOME/.profile";; esac
  # %q safely quotes metacharacters for bash/zsh; use POSIX single-quoted form for generic profiles.
  quoted="$(printf '%s' "$bin_dir" | sed "s/'/'\\\\''/g")"
  line="export PATH='$quoted':\$PATH"
  if [[ ! -e $profile ]] || ! grep -Fqx -- "$line" "$profile"; then
    printf '\n# Jendral\n%s\n' "$line" >> "$profile"
  fi
fi
if ask "$skill" 'Install the embedded skill for detected agents?'; then
  "$bin_dir/jendral" skill install || printf 'Warning: skill install failed; run jendral skill install manually.\n' >&2
fi
if ask "$mcp" 'Register MCP for detected Codex and Claude clients?'; then
  "$bin_dir/jendral" mcp install --client auto || printf 'Warning: MCP registration failed.\n' >&2
fi
printf '\nReady!\n  %s version\n  jendral org setup <name>\n' "$bin_dir/jendral"
printf 'Add %s to PATH in your current shell if needed.\n' "$bin_dir"
