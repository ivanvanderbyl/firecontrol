#!/bin/sh
# Runs after the files are unpacked, on a fresh install, on a reinstall after
# `apt remove`, and on every upgrade.
set -e

CONFIG=/etc/default/firecontrol
UNIT=firecontrol.service
UNIT_PACKAGED=/usr/lib/systemd/system/firecontrol.service
UNIT_ETC=/etc/systemd/system/firecontrol.service
DROPIN_DIR=/etc/systemd/system/firecontrol.service.d
BIN=/usr/bin/firecontrol
OLD_BIN=/usr/local/bin/firecontrol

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

# enabled_links lists what in /etc/systemd/system, such as the symlink
# `systemctl enable` creates, starts the service at boot.
enabled_links() {
    find /etc/systemd/system -mindepth 2 -maxdepth 2 -name "$UNIT" -type l 2>/dev/null
}

# effective_exec prints the program the service will run, taking the main unit
# and every drop-in into account. With systemd running, it asks systemd; the
# fallback reads the same files in the same order, for an install into a system
# that is not running systemd.
effective_exec() {
    if use_systemd; then
        systemctl show -p ExecStart --value "$UNIT" 2>/dev/null |
            sed -n 's/^{ path=\([^ ]*\) ;.*/\1/p' | head -n 1
        return
    fi
    base=$UNIT_PACKAGED
    [ -f "$UNIT_ETC" ] && [ ! -L "$UNIT_ETC" ] && base=$UNIT_ETC
    # An empty ExecStart= clears the earlier ones, as it does in systemd.
    { cat "$base"; cat "$DROPIN_DIR"/*.conf 2>/dev/null; } |
        awk '/^ExecStart=/ { v = substr($0, 11); sub(/^[-@:+!]+/, "", v); split(v, a, " "); path = a[1] } END { print path }'
}

# override_files lists the files, other than the packaged unit, that decide
# what the service runs.
override_files() {
    if use_systemd; then
        frag=$(systemctl show -p FragmentPath --value "$UNIT" 2>/dev/null)
        # On a system with merged /usr, systemd names the packaged unit through /lib.
        if [ -n "$frag" ] && [ "$(readlink -f "$frag")" != "$(readlink -f "$UNIT_PACKAGED")" ]; then echo "$frag"; fi
        for f in $(systemctl show -p DropInPaths --value "$UNIT" 2>/dev/null); do echo "$f"; done
        return
    fi
    [ -f "$UNIT_ETC" ] && [ ! -L "$UNIT_ETC" ] && echo "$UNIT_ETC"
    ls "$DROPIN_DIR"/*.conf 2>/dev/null || true
}

# --- Move aside the files an earlier hand installation left ------------------
#
# A copy of firecontrol.service in /etc/systemd/system, and a drop-in next to
# it, both override the packaged unit, so the service would keep running the
# binary in /usr/local/bin. A file is only moved when it is exactly what this
# project used to tell people to install, or exactly the --debug drop-in. Any
# other file is left alone, and the report at the end says so.
unit_match=no
if [ -f "$UNIT_ETC" ] && [ ! -L "$UNIT_ETC" ]; then
    exec_start=$(sed -n 's/^ExecStart=//p' "$UNIT_ETC")
    [ "$exec_start" = "$OLD_BIN start-homekit-accessory --data-dir /var/lib/firecontrol" ] && unit_match=yes
fi

debug_dropins=""
for f in "$DROPIN_DIR"/*.conf; do
    [ -f "$f" ] || continue
    # Ignoring blank lines, the file must be exactly these three lines.
    content=$(grep -v '^[[:space:]]*$' "$f" | tr '\n' '|')
    if [ "$content" = "[Service]|ExecStart=|ExecStart=$OLD_BIN --debug start-homekit-accessory --data-dir /var/lib/firecontrol|" ]; then
        debug_dropins="$debug_dropins $f"
    fi
done

migrated=no
was_enabled=no
was_active=no
if [ "$unit_match" = yes ] || [ -n "$debug_dropins" ]; then
    migrated=yes
    [ -n "$(enabled_links)" ] && was_enabled=yes
    if use_systemd && systemctl is-active --quiet "$UNIT" 2>/dev/null; then was_active=yes; fi
fi

if [ "$unit_match" = yes ]; then
    # The links that started the old unit at boot would dangle once it is moved.
    for l in $(enabled_links); do
        [ "$(readlink "$l")" = "$UNIT_ETC" ] && rm -f "$l"
    done
    mv "$UNIT_ETC" "$UNIT_ETC.pre-package"
    echo "firecontrol: moved your hand-installed $UNIT_ETC to $UNIT_ETC.pre-package."
fi

want_debug=no
for f in $debug_dropins; do
    mv "$f" "$f.pre-package"
    want_debug=yes
    echo "firecontrol: moved your drop-in $f to $f.pre-package;"
    echo "  it ran /usr/local/bin/firecontrol with --debug. Debug logging is now switched on by"
    echo "  FIRECONTROL_DEBUG=true in $CONFIG instead."
done

# --- The setup code and the settings file -------------------------------------
#
# A fresh install gets a random setup code, so no two installs share one and
# nobody has to be told to pick one. An existing file is never replaced, so the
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

# Log every request the Home app sends.
#FIRECONTROL_DEBUG=true
EOF
    )
    chmod 0600 "$CONFIG"
    generated=yes
fi
if [ "$want_debug" = yes ] && ! grep -q '^FIRECONTROL_DEBUG=' "$CONFIG"; then
    printf '\n# Log every request the Home app sends. Added when the package replaced your --debug drop-in.\nFIRECONTROL_DEBUG=true\n' >>"$CONFIG"
fi

# --- Enable and start the service ---------------------------------------------
#
# deb-systemd-helper is how Debian packages remember whether the administrator
# enabled the service, so that a reinstall after `apt remove` enables it again
# and an upgrade keeps an administrator's `systemctl disable`.
dsh() {
    if command -v deb-systemd-helper >/dev/null 2>&1; then
        deb-systemd-helper "$@" >/dev/null || true
    fi
}

dsh unmask "$UNIT"
if [ "$migrated" = yes ] && [ "$was_enabled" = no ]; then
    # The hand-installed service was disabled; keep it that way.
    dsh update-state "$UNIT"
elif command -v deb-systemd-helper >/dev/null 2>&1; then
    # A first installation counts as enabled.
    if deb-systemd-helper --quiet was-enabled "$UNIT"; then
        dsh enable "$UNIT"
    else
        dsh update-state "$UNIT"
    fi
elif use_systemd; then
    systemctl enable "$UNIT" >/dev/null 2>&1 || true
fi

if use_systemd; then
    systemctl daemon-reload || true
    if systemctl is-enabled --quiet "$UNIT" 2>/dev/null; then
        # Starts the service when it is stopped, as after `apt remove`.
        if command -v deb-systemd-invoke >/dev/null 2>&1; then
            deb-systemd-invoke restart "$UNIT" >/dev/null || true
        else
            systemctl restart "$UNIT" || true
        fi
    elif [ "$was_active" = yes ] || systemctl is-active --quiet "$UNIT" 2>/dev/null; then
        systemctl try-restart "$UNIT" || true
    fi
fi

# --- Report what the service will really run ----------------------------------
exec_path=$(effective_exec)
if [ "$exec_path" = "$BIN" ]; then
    if [ "$migrated" = yes ]; then
        echo "firecontrol: the service is now set to run $BIN. The HomeKit pairing in /var/lib/firecontrol and the"
        echo "  setup code in $CONFIG are unchanged."
    fi
    if [ -x "$OLD_BIN" ]; then
        echo "firecontrol: WARNING: $OLD_BIN is an older hand-installed copy that comes first in your PATH,"
        echo "  ahead of the packaged $BIN. The service does not use it; delete it when you no longer need it."
    fi
else
    echo "firecontrol: WARNING: the service still runs ${exec_path:-an unknown program}, not the packaged $BIN,"
    echo "  because of these files, which were left alone:"
    override_files | sed 's/^/    /'
    echo "  The packaged $BIN is installed but unused, so upgrading this package will not change what"
    echo "  the service runs. To use it, edit those files so ExecStart is $BIN start-homekit-accessory"
    echo "  --data-dir /var/lib/firecontrol (or delete them), then run:"
    echo "    sudo systemctl daemon-reload && sudo systemctl restart firecontrol"
    if [ "$exec_path" = "$OLD_BIN" ]; then
        echo "  Do not delete $OLD_BIN until then: the service is running it."
    fi
fi

# The restart above can be refused, for example by policy-rc.d in a container.
if use_systemd && [ -n "$exec_path" ]; then
    pid=$(systemctl show -p MainPID --value "$UNIT" 2>/dev/null)
    if [ -n "$pid" ] && [ "$pid" != 0 ] &&
        [ "$(readlink -f "/proc/$pid/exe" 2>/dev/null)" != "$(readlink -f "$exec_path" 2>/dev/null)" ]; then
        echo "firecontrol: the running service has not been restarted, so it is still the old program."
        echo "  Restart it with: sudo systemctl restart firecontrol"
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
