#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
STATE_DIR="${MODELDOCK_DESKTOP_STATE_DIR:-$ROOT_DIR/.modeldock-desktop}"
mkdir -p "$STATE_DIR"
cd "$ROOT_DIR"
go build -o "$STATE_DIR/modeldock" ./cmd/modeldock
go build -tags 'wails production' -o "$STATE_DIR/modeldock-desktop" ./cmd/modeldock-desktop
MODELDOCK_SERVER_BIN="$STATE_DIR/modeldock" "$STATE_DIR/modeldock-desktop"
