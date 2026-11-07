#!/usr/bin/env bash
# ==============================================================================
# Brings the CAN interface (can.interface in perla.yaml) up or down.
# vcan* interfaces are created as virtual CAN, anything else is configured
# as a real adapter with can.bitrate. Needs sudo.
#
# install/uninstall manage the systemd-networkd config from deploy/systemd-networkd/
# (vcan0 and every can* adapter), which sets the interfaces up at every boot.
# ==============================================================================
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

show_help() {
    cat <<EOF
Usage: $(basename "$0") <up|down|status|install|uninstall> [interface]

  up         Create (vcan) or configure (real CAN, can.bitrate) and raise the interface
  down       Set the interface down
  status     Show interface details and statistics
  install    Install systemd-networkd config so vcan0 and every can* adapter
             (can.bitrate) come up at boot, enable systemd-networkd and apply it now
  uninstall  Remove that networkd config (interfaces stay as they are until reboot)

The interface defaults to can.interface from perla.yaml (not used by install/uninstall).
EOF
}

ACTION="${1:-}"
case "$ACTION" in
    up|down|status|install|uninstall) ;;
    -h|--help) show_help; exit 0 ;;
    "") show_help; exit 1 ;;
    *) die "Unknown action '$ACTION'" ;;
esac

require_cmd ip
load_config
IFACE="${2:-$CAN_IFACE}"

NETWORKD_SRC="$ROOT_DIR/deploy/systemd-networkd"
NETWORKD_DIR="/etc/systemd/network"

iface_exists() {
    ip link show dev "$IFACE" >/dev/null 2>&1
}

case "$ACTION" in
    up)
        if [[ "$IFACE" == vcan* ]]; then
            step "Raising virtual CAN interface $IFACE"
            as_root modprobe vcan
            iface_exists || as_root ip link add dev "$IFACE" type vcan
        else
            step "Raising CAN interface $IFACE (bitrate $CAN_BITRATE)"
            iface_exists || die "Interface '$IFACE' not found (is the adapter plugged in and its driver loaded?)"
            as_root ip link set dev "$IFACE" down
            as_root ip link set dev "$IFACE" type can bitrate "$CAN_BITRATE"
        fi
        as_root ip link set dev "$IFACE" up
        ok "$IFACE is up"
        ;;
    down)
        iface_exists || die "Interface '$IFACE' not found"
        as_root ip link set dev "$IFACE" down
        ok "$IFACE is down"
        ;;
    status)
        iface_exists || die "Interface '$IFACE' not found (run '$(basename "$0") up')"
        ip -details -statistics link show dev "$IFACE"
        ;;
    install)
        require_cmd systemctl networkctl
        systemctl cat systemd-networkd.service >/dev/null 2>&1 \
            || die "systemd-networkd is not installed (Fedora: sudo dnf install systemd-networkd)"
        step "Installing systemd-networkd config for CAN (bitrate $CAN_BITRATE)"
        as_root mkdir -p "$NETWORKD_DIR"
        for src in "$NETWORKD_SRC"/*; do
            [ -f "$src" ] || continue
            rendered="$(mktemp)"
            sed -e "s|@CAN_BITRATE@|$CAN_BITRATE|g" "$src" >"$rendered"
            as_root install -m 0644 "$rendered" "$NETWORKD_DIR/$(basename "$src")"
            rm -f "$rendered"
            ok "$NETWORKD_DIR/$(basename "$src")"
        done
        as_root systemctl enable --now --quiet systemd-networkd.service
        ok "systemd-networkd enabled and running"
        # reload creates new netdevs (vcan0), reconfigure applies the config to links that already exist
        as_root networkctl reload
        for dev in /sys/class/net/can* /sys/class/net/vcan0; do
            [ -e "$dev" ] || continue
            as_root networkctl reconfigure "$(basename "$dev")"
        done
        ok "CAN config applied, vcan0 and can* adapters now come up at boot"
        ;;
    uninstall)
        step "Removing systemd-networkd config for CAN"
        for src in "$NETWORKD_SRC"/*; do
            [ -f "$src" ] || continue
            as_root rm -f "$NETWORKD_DIR/$(basename "$src")"
            ok "removed $NETWORKD_DIR/$(basename "$src")"
        done
        if systemctl is-active --quiet systemd-networkd.service; then
            as_root networkctl reload
        fi
        info "systemd-networkd was left enabled, interfaces stay as they are until reboot"
        ;;
esac
