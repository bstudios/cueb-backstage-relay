#!/bin/bash
# Installs Backstage Relay on a Mac and sets it to start at login and restart
# itself if it ever stops. Safe to run again to upgrade.
#
#   ./scripts/install.sh            use a binary next to this script, download
#                                   the latest release, or build from source
#   ./scripts/install.sh /path/to/backstage-relay
set -euo pipefail

LABEL="com.bstudios.backstage-relay"
REPO="bstudios/cueb-backstage-relay"
APP_DIR="$HOME/Library/Application Support/BackstageRelay"
BIN="$APP_DIR/bin/backstage-relay"
PLIST="$HOME/Library/LaunchAgents/$LABEL.plist"
HTTP_PORT="${RELAY_HTTP_PORT:-7480}"
OSC_PORT="${RELAY_OSC_PORT:-7400}"
HERE="$(cd "$(dirname "$0")" && pwd)"

if [ "$(uname -s)" != "Darwin" ]; then
  echo "This installer is for macOS. On other systems just run the binary." >&2
  exit 1
fi
case "$(uname -m)" in
  x86_64) ARCH=amd64 ;;
  arm64) ARCH=arm64 ;;
  *) echo "Unsupported processor: $(uname -m)" >&2; exit 1 ;;
esac

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
SRC=""
if [ $# -ge 1 ]; then
  SRC="$1"
elif [ -f "$HERE/backstage-relay-darwin-$ARCH" ]; then
  SRC="$HERE/backstage-relay-darwin-$ARCH"
elif [ -f "$HERE/../dist/backstage-relay-darwin-$ARCH" ]; then
  SRC="$HERE/../dist/backstage-relay-darwin-$ARCH"
elif curl -fsSL -o "$TMP/backstage-relay" "https://github.com/$REPO/releases/latest/download/backstage-relay-darwin-$ARCH"; then
  echo "Downloaded the latest release."
  SRC="$TMP/backstage-relay"
elif command -v go >/dev/null 2>&1 && [ -f "$HERE/../go.mod" ]; then
  echo "Building from source..."
  (cd "$HERE/.." && go build -o "$TMP/backstage-relay" .)
  SRC="$TMP/backstage-relay"
else
  echo "Could not find or download the backstage-relay program." >&2
  echo "Download backstage-relay-darwin-$ARCH from https://github.com/$REPO/releases" >&2
  echo "and run:  $0 /path/to/backstage-relay-darwin-$ARCH" >&2
  exit 1
fi
if [ ! -f "$SRC" ]; then
  echo "No such file: $SRC" >&2
  exit 1
fi

mkdir -p "$APP_DIR/bin" "$APP_DIR/logs" "$HOME/Library/LaunchAgents"
launchctl bootout "gui/$(id -u)/$LABEL" 2>/dev/null || true
cp "$SRC" "$BIN.new"
chmod 755 "$BIN.new"
xattr -d com.apple.quarantine "$BIN.new" 2>/dev/null || true
mv -f "$BIN.new" "$BIN"

cat > "$PLIST" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>$LABEL</string>
  <key>ProgramArguments</key>
  <array>
    <string>$BIN</string>
    <string>-http</string><string>:$HTTP_PORT</string>
    <string>-osc</string><string>:$OSC_PORT</string>
    <string>-data</string><string>$APP_DIR</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>2</integer>
  <key>ProcessType</key><string>Interactive</string>
  <key>StandardOutPath</key><string>$APP_DIR/logs/launchd.log</string>
  <key>StandardErrorPath</key><string>$APP_DIR/logs/launchd.log</string>
</dict>
</plist>
PLIST

: > "$APP_DIR/logs/launchd.log"
launchctl bootstrap "gui/$(id -u)" "$PLIST"

echo "Starting..."
for _ in $(seq 1 40); do
  if curl -fs "http://localhost:$HTTP_PORT/healthz" >/dev/null 2>&1; then
    echo
    echo "Backstage Relay is running and will start by itself at every login."
    echo "  Control page:   http://localhost:$HTTP_PORT/"
    echo "  OBS overlay:    http://localhost:$HTTP_PORT/overlay"
    echo "  OSC from QLab:  UDP port $OSC_PORT"
    echo "  Data and logs:  $APP_DIR"
    open "http://localhost:$HTTP_PORT/" 2>/dev/null || true
    exit 0
  fi
  sleep 0.25
done
echo "It did not start. Last lines of the log:" >&2
tail -n 20 "$APP_DIR/logs/launchd.log" >&2 || true
exit 1
