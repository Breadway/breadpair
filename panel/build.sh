#!/bin/sh
# Builds the Rust panel and installs it to ~/.local/bin/breadpair-panel.
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
bindir="${BREADPAIR_BINDIR:-$HOME/.local/bin}"
mkdir -p "$bindir"
cd "$root/panel"
cargo build --release --offline
install -m755 target/release/breadpair-panel "$bindir/breadpair-panel"
echo "installed $bindir/breadpair-panel"
