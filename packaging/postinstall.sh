#!/bin/sh
# deb/rpm: create the service user and data directory, reload systemd.
set -e

if ! getent group hytte >/dev/null 2>&1; then
    groupadd --system hytte
fi
if ! getent passwd hytte >/dev/null 2>&1; then
    useradd --system --gid hytte --home-dir /var/lib/hytte --no-create-home \
        --shell /usr/sbin/nologin --comment "hytte chat" hytte
fi
mkdir -p /var/lib/hytte
chown hytte:hytte /var/lib/hytte
chmod 0750 /var/lib/hytte
if [ -f /etc/default/hytte ]; then
    chown root:hytte /etc/default/hytte
    chmod 0640 /etc/default/hytte
fi

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    systemctl daemon-reload || true
    if systemctl is-active --quiet hytte; then
        systemctl restart hytte || true
    else
        cat <<'MSG'

hytte is installed. Settings: /etc/default/hytte, data: /var/lib/hytte.
Start it with:
  sudo systemctl enable --now hytte
Create the first account (it becomes the admin):
  sudo -u hytte hytte -d /var/lib/hytte -u NAME

MSG
    fi
fi
