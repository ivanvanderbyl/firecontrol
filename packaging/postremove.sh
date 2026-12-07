#!/bin/sh
# Runs after the files are removed.
set -e

if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
    systemctl daemon-reload || true
fi

# Purging deletes the setup code. The HomeKit pairing in /var/lib/firecontrol is
# kept, so installing again does not mean adding the fireplace to the Home app again.
if [ "$1" = purge ]; then
    rm -f /etc/default/firecontrol
fi

exit 0
