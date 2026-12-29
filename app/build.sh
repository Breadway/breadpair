#!/bin/sh
# Builds the Phone app and installs it with its launcher entry.
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
bindir="${BREADPAIR_BINDIR:-$HOME/.local/bin}"
apps="${XDG_DATA_HOME:-$HOME/.local/share}/applications"
mkdir -p "$bindir" "$apps"
cargo build --release --locked --manifest-path "$root/app/Cargo.toml"
install -m755 "$root/app/target/release/breadpair-app" "$bindir/breadpair-app"
install -m644 "$root/breadpair.desktop" "$apps/breadpair.desktop"
echo "installed $bindir/breadpair-app"
