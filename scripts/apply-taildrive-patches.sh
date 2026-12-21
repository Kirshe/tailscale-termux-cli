#!/usr/bin/env bash
# Apply the version-sensitive Taildrive wiring, then install our source files.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
SRC_DIR="${1:?usage: apply-taildrive-patches.sh <tailscale-source>}"
PATCH_FILE="$ROOT/patches/taildrive-termux.patch"

if patch --batch --fuzz=0 --forward --dry-run -p1 -d "$SRC_DIR" < "$PATCH_FILE" >/dev/null 2>&1; then
    patch --batch --fuzz=0 --forward -p1 -d "$SRC_DIR" < "$PATCH_FILE"
elif patch --batch --fuzz=0 --reverse --dry-run -p1 -d "$SRC_DIR" < "$PATCH_FILE" >/dev/null 2>&1; then
    echo "-> Termux Taildrive wiring already applied."
else
    echo "Error: Termux Taildrive patch does not match the upstream source." >&2
    echo "       Review patches/taildrive-termux.patch before building this version." >&2
    exit 1
fi

cp "$ROOT/patches/drive_remote_android_termux.go" "$SRC_DIR/drive/remote_android_termux.go"
cp "$ROOT/patches/drive_termux.go" "$SRC_DIR/drive/driveimpl/termux.go"
cp "$ROOT/patches/fix_taildrive_android.go" "$SRC_DIR/cmd/tailscaled/"
