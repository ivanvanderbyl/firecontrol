#!/bin/sh
# Runs after the files are removed.
set -e

dsh() {
    if command -v deb-systemd-helper >/dev/null 2>&1; then
        deb-systemd-helper "$@" >/dev/null || true
    fi
}

if [ "$1" = remove ]; then
    # Keeps the unit from starting while the package is removed, and remembers
    # whether it was enabled for a later install.
    dsh mask firecontrol.service
fi

if [ "$1" = purge ]; then
    # Forgets that, and deletes the setup code. The HomeKit pairing in
    # /var/lib/firecontrol is kept, so installing again does not mean adding the
    # fireplace to the Home app again.
    dsh purge firecontrol.service
    dsh unmask firecontrol.service
    rm -f /etc/default/firecontrol
fi

if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
    systemctl daemon-reload || true
fi

exit 0
