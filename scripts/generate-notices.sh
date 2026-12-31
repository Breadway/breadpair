#!/usr/bin/env bash
# Generates the release third-party notices for the Rust app and panel
# (cargo-about) and the Go phone daemon.
set -euo pipefail
cd "$(dirname "$0")/.."
cargo about generate --locked --manifest-path app/Cargo.toml \
  --config about.toml --output-file THIRD_PARTY_NOTICES.txt about.hbs
cargo about generate --locked --manifest-path panel/Cargo.toml \
  --config about.toml --output-file /tmp/breadpair-panel-notices.txt about.hbs
{
  printf '\n'
  cat /tmp/breadpair-panel-notices.txt
  printf '\n'
  python3 scripts/generate-go-notices.py /tmp/breadpair-go-notices.txt .
  cat /tmp/breadpair-go-notices.txt
} >> THIRD_PARTY_NOTICES.txt
