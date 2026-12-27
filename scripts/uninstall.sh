#!/bin/bash
# Stops Backstage Relay and removes it from login. Show data, layout and logs
# are left in place; delete the folder printed below to remove them too.
set -euo pipefail
LABEL="com.bstudios.backstage-relay"
APP_DIR="$HOME/Library/Application Support/BackstageRelay"
launchctl bootout "gui/$(id -u)/$LABEL" 2>/dev/null || true
rm -f "$HOME/Library/LaunchAgents/$LABEL.plist" "$APP_DIR/bin/backstage-relay"
echo "Backstage Relay stopped and removed from login."
echo "Your show data, layout and logs are still in: $APP_DIR"
