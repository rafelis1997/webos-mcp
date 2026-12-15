#!/usr/bin/env bash
set -euo pipefail

TV_HOST="${1:-root@192.168.1.100}"
GOARCH_TARGET="${GOARCH_TARGET:-arm}"
GOARM_TARGET="${GOARM_TARGET:-7}"

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
OUT_BIN="$ROOT_DIR/build/webos-mcp"

mkdir -p "$ROOT_DIR/build"
echo "Building webos-mcp (linux/$GOARCH_TARGET)..."
(cd "$ROOT_DIR" && CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH_TARGET" GOARM="$GOARM_TARGET" go build -trimpath -ldflags="-s -w" -o "$OUT_BIN" ./cmd/webos-mcp)
ls -lh "$OUT_BIN"

echo "Deploying to $TV_HOST..."
ssh "$TV_HOST" 'mkdir -p /var/lib/webos-mcp'
scp -O "$OUT_BIN" "$TV_HOST:/var/lib/webos-mcp/webos-mcp.new"
scp -O "$SCRIPT_DIR/90-webos-mcp" "$TV_HOST:/var/lib/webosbrew/init.d/90-webos-mcp"
ssh "$TV_HOST" 'chmod +x /var/lib/webos-mcp/webos-mcp.new /var/lib/webosbrew/init.d/90-webos-mcp && mv /var/lib/webos-mcp/webos-mcp.new /var/lib/webos-mcp/webos-mcp && /var/lib/webosbrew/init.d/90-webos-mcp'
echo "Deployed! Check logs: ssh $TV_HOST tail -n 30 /tmp/webos-mcp.log"
