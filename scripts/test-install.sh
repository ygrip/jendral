#!/usr/bin/env bash
# Offline release fixture; never uses the network or user configuration.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/tools" "$tmp/release" "$tmp/home"
export HOME="$tmp/home"
export RELEASE_FIXTURE="$tmp/release"
export PATH="$tmp/tools:$PATH"
asset="jendral-linux-amd64"; [[ "$(uname -s)" != Darwin ]] || asset=jendral-darwin-amd64
case "$(uname -m)" in arm64|aarch64) asset=${asset/amd64/arm64} ;; esac
cat > "$tmp/release/$asset" <<'BIN'
#!/usr/bin/env bash
[[ $1 == version ]] && echo v1.2.3
BIN
chmod +x "$tmp/release/$asset"
(cd "$tmp/release"; if command -v sha256sum >/dev/null; then sha256sum "$asset"; else shasum -a 256 "$asset"; fi > SHA256SUMS)
cat > "$tmp/tools/curl" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
out=; url=
while (( $# )); do
  case "$1" in -o) out=$2; shift;; --retry|-w) shift;; https://*) url=$1;; esac
  shift
done
if [[ $url == */latest ]]; then echo -n https://github.com/ygrip/jendral/releases/tag/v1.2.3; exit; fi
cp "$RELEASE_FIXTURE/${url##*/}" "$out"
MOCK
chmod +x "$tmp/tools/curl"
dest="$tmp/install dir"
bash "$root/scripts/install.sh" --yes --bin-dir "$dest"
[[ "$("$dest/jendral" version)" == v1.2.3 ]]
bash "$root/scripts/install.sh" --yes --version v1.2.3 --bin-dir "$dest"
bash "$root/scripts/install.sh" --yes --version v1.2.3 --bin-dir '~/tilde-bin'
[[ "$("$HOME/tilde-bin/jendral" version)" == v1.2.3 ]]
before="$(cat "$dest/jendral")"
printf '\ncorruption\n' >> "$tmp/release/$asset"
if bash "$root/scripts/install.sh" --yes --version v1.2.3 --bin-dir "$dest"; then echo "expected checksum failure" >&2; exit 1; fi
[[ "$(cat "$dest/jendral")" == "$before" ]]
cat >"$tmp/tools/uname" <<'MOCK'
#!/usr/bin/env bash
case "$1" in -s) echo Linux;; -m) echo incompatible;; esac
MOCK
chmod +x "$tmp/tools/uname"
if bash "$root/scripts/install.sh" --yes --bin-dir "$dest"; then echo "expected unsupported architecture failure" >&2; exit 1; fi
[[ ! -e "$HOME/.bashrc" && ! -e "$HOME/.zshrc" && ! -e "$HOME/.profile" ]]
echo "Installer smoke passed (latest, pinned, repeat, corrupt download, unsupported architecture, no profile mutation)."
