#!/usr/bin/env bash
# Use a disposable, unpacked upstream source tree; this command patches it.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
SRC_DIR="${1:?usage: test-taildrive.sh <tailscale-source>}"
bash "$ROOT/scripts/apply-taildrive-patches.sh" "$SRC_DIR"
cp "$ROOT/patches/drive_termux_test.go" "$SRC_DIR/drive/driveimpl/termux_test.go"
cd "$SRC_DIR"
go test -race -tags ts_termux ./drive/...
