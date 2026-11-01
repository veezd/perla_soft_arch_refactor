#!/usr/bin/env bash
# ==============================================================================
# Brings the CAN interface (can.interface in perla.yaml) up or down.
# vcan* interfaces are created as virtual CAN, anything else is configured
# as a real adapter with can.bitrate. Needs sudo.
# ==============================================================================
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

show_help() {
    cat <<EOF
Usage: $(basename "$0") <up|down|status> [interface]

  up       Create (vcan) or configure (real CAN, can.bitrate) and raise the interface
  down     Set the interface down
  status   Show interface details and statistics

The interface defaults to can.interface from perla.yaml.
EOF
}

ACTION="${1:-}"
case "$ACTION" in
    up|down|status) ;;
    -h|--help) show_help; exit 0 ;;
    "") show_help; exit 1 ;;
    *) die "Unknown action '$ACTION'" ;;
esac

require_cmd ip
load_config
IFACE="${2:-$CAN_IFACE}"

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
esac
