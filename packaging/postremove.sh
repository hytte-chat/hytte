#!/bin/sh
# deb/rpm: the data in /var/lib/hytte and the hytte user stay (your chats).
set -e
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    systemctl daemon-reload || true
fi
