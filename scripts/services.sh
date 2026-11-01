#!/usr/bin/env bash
# ==============================================================================
# Installs and manages Perla services as systemd system units.
#
# A service is services/<name>/ with a unit template services/<name>/<name>.service.
# install copies:
#   build/<name>                  → /usr/local/bin/perla-<name>
#   services/<name>/<name>.service → /etc/systemd/system/perla-<name>.service
# and replaces these placeholders in the unit:
#   @BIN@        /usr/local/bin/perla-<name>
#   @CAN_IFACE@  can.interface from perla.yaml
#   @USER@       the user who ran the script (SUDO_USER when run with sudo)
# ==============================================================================
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

BIN_DIR="/usr/local/bin"
UNIT_DIR="/etc/systemd/system"

show_help() {
    cat <<EOF
Usage: $(basename "$0") <command> [name...]

Commands:
  install     Copy build/<name> and its unit, then enable and (re)start it
              (default: every service with a services/<name>/<name>.service template)
  uninstall   Stop, disable and remove the unit and binary (default: all installed)
  status      Show unit status (default: all installed)
  restart     Restart units (default: all installed)
  logs        Follow journal logs (default: all installed)

Run scripts/build.sh before install.
EOF
}

COMMAND="${1:-}"
case "$COMMAND" in
    install|uninstall|status|restart|logs) shift ;;
    -h|--help) show_help; exit 0 ;;
    "") show_help; exit 1 ;;
    *) die "Unknown command '$COMMAND'" ;;
esac

require_cmd systemctl

if [ $# -gt 0 ]; then
    NAMES=("$@")
elif [ "$COMMAND" = install ]; then
    mapfile -t NAMES < <(service_templates)
    [ ${#NAMES[@]} -gt 0 ] || die "No unit templates found (services/<name>/<name>.service)"
else
    mapfile -t NAMES < <(installed_services)
    [ ${#NAMES[@]} -gt 0 ] || die "No Perla services installed"
fi

unit_of() { echo "perla-$1.service"; }

install_service() {
    local name="$1"
    local template="$ROOT_DIR/services/$name/$name.service"
    local binary="$ROOT_DIR/build/$name"
    local target_bin="$BIN_DIR/perla-$name"
    local unit
    unit="$(unit_of "$name")"

    [ -f "$template" ] || die "No unit template: services/$name/$name.service"
    [ -x "$binary" ] || die "Not built: build/$name (run scripts/build.sh $name)"

    local rendered
    rendered="$(mktemp)"
    sed -e "s|@BIN@|$target_bin|g" \
        -e "s|@CAN_IFACE@|$CAN_IFACE|g" \
        -e "s|@USER@|$SERVICE_USER|g" \
        "$template" >"$rendered"

    as_root install -m 0755 "$binary" "$target_bin"
    as_root install -m 0644 "$rendered" "$UNIT_DIR/$unit"
    rm -f "$rendered"
    ok "$unit → $target_bin"
}

case "$COMMAND" in
    install)
        load_config
        SERVICE_USER="${SUDO_USER:-$(id -un)}"
        step "Installing services"
        for name in "${NAMES[@]}"; do
            install_service "$name"
        done
        as_root systemctl daemon-reload
        for name in "${NAMES[@]}"; do
            as_root systemctl enable --quiet "$(unit_of "$name")"
            # restart (not just start) so an updated binary is picked up
            as_root systemctl restart "$(unit_of "$name")"
            ok "$(unit_of "$name") enabled and running"
        done
        ;;
    uninstall)
        step "Uninstalling services"
        for name in "${NAMES[@]}"; do
            as_root systemctl disable --now --quiet "$(unit_of "$name")" 2>/dev/null || true
            as_root rm -f "$UNIT_DIR/$(unit_of "$name")" "$BIN_DIR/perla-$name"
            ok "$(unit_of "$name") removed"
        done
        as_root systemctl daemon-reload
        ;;
    status)
        units=()
        for name in "${NAMES[@]}"; do units+=("$(unit_of "$name")"); done
        systemctl status --no-pager "${units[@]}" || true
        ;;
    restart)
        for name in "${NAMES[@]}"; do
            as_root systemctl restart "$(unit_of "$name")"
            ok "$(unit_of "$name") restarted"
        done
        ;;
    logs)
        args=()
        for name in "${NAMES[@]}"; do args+=(-u "$(unit_of "$name")"); done
        journalctl -f "${args[@]}"
        ;;
esac
