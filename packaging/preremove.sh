#!/bin/sh
# deb/rpm: stop the service before the binary goes away. On an upgrade
# (deb: "upgrade", rpm: $1 = 1) it keeps running and postinstall restarts it.
set -e
case "$1" in
    upgrade|1) exit 0 ;;
esac
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    systemctl disable --now hytte >/dev/null 2>&1 || true
fi
