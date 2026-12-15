#!/bin/sh
# Self-contained installer for webos-mcp bundled inside org.webosbrew.mcp .ipk
# Safe, idempotent, non-destructive (never writes to read-only rootfs).
set -e

APP_DIR="/media/developer/apps/usr/palm/applications/com.github.rafelis1997.webosmcp"
[ -d "$APP_DIR" ] || APP_DIR="/media/developer/apps/usr/palm/applications/org.webosbrew.mcp"
DATA_DIR="/var/lib/webos-mcp"
INIT_DIR="/var/lib/webosbrew/init.d"

mkdir -p "$DATA_DIR" "$INIT_DIR"

# 1. Stop previous daemon if running
if [ -f /tmp/webos-mcp.pid ]; then
    OLD_PID="$(cat /tmp/webos-mcp.pid 2>/dev/null || true)"
    [ -n "$OLD_PID" ] && kill "$OLD_PID" 2>/dev/null || true
    sleep 1
fi

# 2. Install daemon binary
if [ -f "$APP_DIR/bin/webos-mcp" ]; then
    cp "$APP_DIR/bin/webos-mcp" "$DATA_DIR/webos-mcp.tmp"
    chmod 755 "$DATA_DIR/webos-mcp.tmp"
    mv "$DATA_DIR/webos-mcp.tmp" "$DATA_DIR/webos-mcp"
fi

# 3. Install custom voice overlay (in-place write preserves existing bind mount inode)
if [ -f "$APP_DIR/overlay/index.html" ]; then
    cat "$APP_DIR/overlay/index.html" > "$DATA_DIR/overlay.html"
    chmod 644 "$DATA_DIR/overlay.html"
fi

# 4. Prepare non-destructive Alexa button suppression patch if not already customized
if [ ! -f "$DATA_DIR/appLaunch.js" ] && [ -f /usr/lib/qt5/qml/KeyFilters/appLaunch.js ]; then
    cp /usr/lib/qt5/qml/KeyFilters/appLaunch.js "$DATA_DIR/appLaunch.js"
    # Insert 'return KeyPolicy.Accepted; // webos-mcp' right after 'case WebOS.Key_webOS_ALEXA:'
    sed -i 's/case WebOS\.Key_webOS_ALEXA:/case WebOS.Key_webOS_ALEXA:\n            return KeyPolicy.Accepted; \/\/ webos-mcp/' "$DATA_DIR/appLaunch.js" 2>/dev/null || true
fi

# 5. Install Homebrew Channel boot init script
if [ -f "$APP_DIR/scripts/90-webos-mcp" ]; then
    cp "$APP_DIR/scripts/90-webos-mcp" "$INIT_DIR/90-webos-mcp"
    chmod 755 "$INIT_DIR/90-webos-mcp"
fi

# 6. Apply bind mounts now and start daemon
if [ -f "$DATA_DIR/overlay.html" ] && [ -f /usr/palm/applications/amazon.alexapr/index.html ]; then
    if ! grep -q 'amazon.alexapr/index.html' /proc/mounts 2>/dev/null; then
        mount --bind "$DATA_DIR/overlay.html" /usr/palm/applications/amazon.alexapr/index.html 2>/dev/null || true
    fi
fi

if [ -f "$DATA_DIR/appLaunch.js" ] && [ -f /usr/lib/qt5/qml/KeyFilters/appLaunch.js ]; then
    if ! grep -q 'KeyFilters/appLaunch.js' /proc/mounts 2>/dev/null; then
        if mount --bind "$DATA_DIR/appLaunch.js" /usr/lib/qt5/qml/KeyFilters/appLaunch.js 2>/dev/null; then
            systemctl restart surface-manager-daemon.service 2>/dev/null || true
        fi
    fi
fi

# Refresh warm overlay renderer if already loaded
APID="$(ps -ef | grep 'app-id=amazon.alexapr' | grep -v grep | awk '{print $2}' || true)"
[ -n "$APID" ] && kill -9 $APID 2>/dev/null || true

nohup "$DATA_DIR/webos-mcp" --listen :8765 --admin 127.0.0.1:8766 --config "$DATA_DIR/config.json" >> /tmp/webos-mcp.log 2>&1 </dev/null &
echo $! > /tmp/webos-mcp.pid
echo "webos-mcp installed and started (PID $(cat /tmp/webos-mcp.pid))"
