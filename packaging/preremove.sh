#!/bin/sh
# Runs before the files are removed. An upgrade also runs it; the service is
# only stopped when the package is really being removed.
set -e

if [ "$1" = remove ] && [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
    systemctl disable --now firecontrol >/dev/null 2>&1 || true
fi

exit 0
