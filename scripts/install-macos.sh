#!/usr/bin/env bash
set -euo pipefail

if [[ "$(uname -s)" != "Darwin" ]]; then
  printf '%s\n' 'This installer supports macOS only.' >&2
  exit 1
fi
if ! command -v go >/dev/null 2>&1; then
  printf '%s\n' 'Go 1.25 or newer is required. Install Go, then rerun this script.' >&2
  exit 1
fi

root="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
bin_dir="${JENDRAL_INSTALL_BIN:-$HOME/.local/bin}"
mkdir -p "$bin_dir"

(
  cd "$root"
  GOBIN="$bin_dir" go install ./cmd/jendral
)

if ! "$bin_dir/jendral" mcp install --client auto; then
  printf '%s\n' 'Warning: Jendral could not configure an MCP client automatically. Run: jendral mcp install --client auto' >&2
fi

if ! "$bin_dir/jendral" skill install; then
  printf '%s\n' 'Warning: Jendral could not install its agent skill. Run: jendral skill install' >&2
fi

case "${SHELL:-}" in
  */zsh) profile="$HOME/.zprofile" ;;
  */bash) profile="$HOME/.bash_profile" ;;
  *) profile="$HOME/.profile" ;;
esac
path_line="export PATH=\"$bin_dir:\$PATH\""
touch "$profile"
if ! grep -Fqx "$path_line" "$profile"; then
  printf '\n# Jendral\n%s\n' "$path_line" >>"$profile"
fi

printf 'Installed jendral in %s\n' "$bin_dir"
printf 'Run this once in current shell: export PATH="%s:$PATH"\n' "$bin_dir"
printf '%s\n' 'Then configure Jenkins: jendral org setup <name> --url <url> --username <user> --token-env <variable>'
