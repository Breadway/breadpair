#!/bin/sh
# Builds the Rust panel and installs it to ~/.local/lib/breadpair/panel.
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
libdir="${BREADPAIR_LIBDIR:-$HOME/.local/lib/breadpair}"
mkdir -p "$libdir"
cd "$root/panel"
cargo build --release --offline
install -m755 target/release/breadpair-panel "$libdir/panel"
echo "installed $libdir/panel"
