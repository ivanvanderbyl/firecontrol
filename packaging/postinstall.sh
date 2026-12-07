#!/bin/sh
# Runs after the files are unpacked, on a fresh install and on every upgrade.
set -e

CONFIG=/etc/default/firecontrol
UNIT_ETC=/etc/systemd/system/firecontrol.service

use_systemd() {
    [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1
}

# generate_code prints a random 8-digit HomeKit setup code that the accessory
# accepts: not one of the codes HomeKit rejects as too easy to guess, and not
# the public default.
generate_code() {
    while :; do
        n=$(od -An -N4 -tu4 /dev/urandom | tr -d ' \n')
        code=$(printf '%08d' $((n % 100000000)))
        case "$code" in
            00000000|11111111|22222222|33333333|44444444|55555555|66666666|77777777|88888888|99999999|12345678|87654321|00102003) ;;
            *) echo "$code"; return ;;
        esac
    done
}

# A copy of firecontrol.service installed by hand into /etc/systemd/system
# overrides the packaged unit, so the service would keep running the binary in
# /usr/local/bin. Move it aside when it is exactly the unit this project used to
# tell people to install, and leave any other file alone.
migrated=no
was_enabled=no
was_active=no
if [ -f "$UNIT_ETC" ] && [ ! -L "$UNIT_ETC" ]; then
    exec_start=$(sed -n 's/^ExecStart=//p' "$UNIT_ETC")
    if [ "$exec_start" = "/usr/local/bin/firecontrol start-homekit-accessory --data-dir /var/lib/firecontrol" ]; then
        if use_systemd; then
            systemctl is-enabled --quiet firecontrol 2>/dev/null && was_enabled=yes
            systemctl is-active --quiet firecontrol 2>/dev/null && was_active=yes
            systemctl disable firecontrol >/dev/null 2>&1 || true
        fi
        mv "$UNIT_ETC" "$UNIT_ETC.pre-package"
        migrated=yes
        echo "firecontrol: moved your hand-installed $UNIT_ETC to $UNIT_ETC.pre-package;"
        echo "  the service now runs the packaged unit and /usr/bin/firecontrol."
        echo "  The HomeKit pairing in /var/lib/firecontrol and the setup code in $CONFIG are unchanged."
    else
        echo "firecontrol: WARNING: $UNIT_ETC overrides the packaged unit and was left alone,"
        echo "  because it is not the unit this project used to ship. Delete it, or edit it to run"
        echo "  /usr/bin/firecontrol, to use the packaged service."
    fi
fi

if [ -x /usr/local/bin/firecontrol ]; then
    echo "firecontrol: WARNING: /usr/local/bin/firecontrol is an older hand-installed copy that comes first"
    echo "  in your PATH, ahead of the packaged /usr/bin/firecontrol. Delete it when you no longer need it."
fi

# A fresh install gets a random setup code, so no two installs share one and
# nobody has to be told to pick one. An existing file is never touched, so the
# setup code survives upgrades and a hand-installed copy's code carries over.
generated=no
if [ ! -e "$CONFIG" ]; then
    code=$(generate_code)
    (
        umask 077
        cat >"$CONFIG" <<EOF
# FireControl settings, read by the firecontrol systemd service.
# After changing this file, run: sudo systemctl restart firecontrol

# The 8-digit code you enter in the Home app to add the fireplace.
FIRECONTROL_HOMEKIT_PIN=$code

# Extra options for firecontrol start-homekit-accessory, such as
# "--serial 107757" when several fireplaces share the network.
#FIRECONTROL_ARGS=
EOF
    )
    chmod 0600 "$CONFIG"
    generated=yes
fi

if use_systemd; then
    systemctl daemon-reload || true
    if [ "$migrated" = yes ]; then
        [ "$was_enabled" = yes ] && systemctl enable firecontrol >/dev/null 2>&1 || true
        [ "$was_active" = yes ] && systemctl restart firecontrol || true
    elif [ -z "$2" ]; then
        # Fresh install.
        systemctl enable firecontrol >/dev/null 2>&1 || true
        systemctl start firecontrol || true
    else
        # Upgrade: keep the admin's choice of enabled or disabled, and
        # restart the service if it is running.
        systemctl try-restart firecontrol || true
    fi
fi

if [ "$generated" = yes ]; then
    code=$(sed -n 's/^FIRECONTROL_HOMEKIT_PIN=//p' "$CONFIG")
    echo
    echo "firecontrol: your HomeKit setup code is $(echo "$code" | cut -c1-3)-$(echo "$code" | cut -c4-5)-$(echo "$code" | cut -c6-8)"
    echo "  In the Home app choose Add Accessory, More options, then Fireplace, and enter it."
    echo "  It is stored in $CONFIG (readable by root only)."
    if ! use_systemd; then
        echo "  systemd is not running here, so the service was not started."
    fi
fi

exit 0
