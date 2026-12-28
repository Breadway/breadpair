#!/bin/sh
# Builds the Slint loading library and a patched scrcpy that reuses its window.
# usage: panel/build.sh /path/to/scrcpy-5.1-source
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
src=${1:?usage: panel/build.sh path/to/scrcpy-5.1-source}
libdir="${BREADPAIR_LIBDIR:-$HOME/.local/lib/breadpair}"
mkdir -p "$libdir"
cd "$root/panel"
cargo build --release --offline
install -m755 target/release/libbreadpair_panel.so "$libdir/libbreadpair_panel.so"
cp scrcpy/panel.c scrcpy/panel.h "$src/app/src/"
if ! grep -q 'breadpair_panel' "$src/app/meson.build"; then
    (cd "$src" && patch -p1 < "$root/panel/scrcpy/scrcpy.patch")
fi
meson setup "$src/build-breadpair" "$src" --buildtype=release -Dcompile_server=false \
    -Dprebuilt_server=/usr/share/scrcpy/scrcpy-server --prefix=/usr
ninja -C "$src/build-breadpair"
install -m755 "$src/build-breadpair/app/scrcpy" "$libdir/scrcpy"
echo "installed $libdir/scrcpy and $libdir/libbreadpair_panel.so"
