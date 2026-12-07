#!/bin/sh
# Runs before the files are removed. An upgrade also runs it; the service is
# only stopped when the package is really being removed. It is not disabled:
# postremove.sh masks it, and the postinst of a later install enables it again.
set -e

if [ "$1" = remove ] && [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
    if command -v deb-systemd-invoke >/dev/null 2>&1; then
        deb-systemd-invoke stop firecontrol.service >/dev/null || true
    else
        systemctl stop firecontrol.service >/dev/null 2>&1 || true
    fi
fi

exit 0
