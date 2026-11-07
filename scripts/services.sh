#!/usr/bin/env bash
# ==============================================================================
# Installs and manages Perla services as systemd system units.
#
# A service is services/<name>/ with a unit template services/<name>/<name>.service.
# install copies:
#   build/<name>                  → /usr/local/bin/perla-<name>
#   services/<name>/<name>.service → /etc/systemd/system/perla-<name>.service
# and, when present, services/<name>/<name>.timer → /etc/systemd/system/perla-<name>.timer
# (the timer is enabled instead of the service). deploy/systemd/perla.target is installed
# too and enabled, so every unit (WantedBy=perla.target) comes up at boot and
# `systemctl start|stop perla.target` controls them all. Placeholders replaced in unit and timer:
#   @BIN@        /usr/local/bin/perla-<name>
#   @CAN_IFACE@  can.interface from perla.yaml
#   @USER@       the user who ran the script (SUDO_USER when run with sudo)
#   @REPO@       the repository root (for files shipped in the repo, e.g. @REPO@/can-db/errors.csv)
#   @CFG_<KEY>@  services.<name>.<key> from perla.yaml, key upper-cased with - → _
#                (e.g. services.data-logger.fsync_interval → @CFG_FSYNC_INTERVAL@)
# ==============================================================================
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

# PERLA_BIN_DIR / PERLA_UNIT_DIR exist for scripts/tests/deploy_test.sh, not for normal use
BIN_DIR="${PERLA_BIN_DIR:-/usr/local/bin}"
UNIT_DIR="${PERLA_UNIT_DIR:-/etc/systemd/system}"
TARGET="perla.target"
TARGET_SRC="$ROOT_DIR/deploy/systemd/$TARGET"

show_help() {
    cat <<EOF
Usage: $(basename "$0") <command> [name...]

Commands:
  install     Copy build/<name> and its unit (and timer, if any), then enable and
              (re)start it, or its timer when it has one; also installs and enables
              perla.target (default: every service with a services/<name>/<name>.service template)
  uninstall   Stop, disable and remove the unit and binary (default: all installed);
              perla.target is removed with the last Perla service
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
timer_of() { echo "perla-$1.timer"; }

# True when the service is driven by an installed timer
has_timer() { [ -f "$UNIT_DIR/$(timer_of "$1")" ]; }

# render <template> <name> <output>: fills in every placeholder, fails on unknown @CFG_*@
render() {
    local template="$1" name="$2" out="$3" key value placeholder repo
    repo="$(sed 's/[\\|&]/\\&/g' <<<"$ROOT_DIR")" # escape for sed replacement
    sed -e "s|@BIN@|$BIN_DIR/perla-$name|g" \
        -e "s|@CAN_IFACE@|$CAN_IFACE|g" \
        -e "s|@USER@|$SERVICE_USER|g" \
        -e "s|@REPO@|$repo|g" \
        "$template" >"$out"

    while IFS='=' read -r key value; do
        [ -n "$key" ] || continue
        placeholder="@CFG_$(tr 'a-z-' 'A-Z_' <<<"$key")@"
        value="$(sed 's/[\\|&]/\\&/g' <<<"$value")" # escape for sed replacement
        sed -i "s|$placeholder|$value|g" "$out"
    done < <(cfg ".services[\"$name\"] // {} | to_entries | .[] | .key + \"=\" + (.value | tostring)")

    local missing
    missing="$(grep -o '@CFG_[A-Z0-9_]*@' "$out" | sort -u | tr '\n' ' ' || true)"
    [ -z "$missing" ] || die "$(basename "$template"): no value in perla.yaml (services.$name) for: $missing"
}

# Installs and enables perla.target (once per run, whatever the number of services)
install_target() {
    [ -f "$TARGET_SRC" ] || die "Missing $TARGET_SRC"
    as_root install -m 0644 "$TARGET_SRC" "$UNIT_DIR/$TARGET"
    ok "$TARGET"
}

install_service() {
    local name="$1"
    local template="$ROOT_DIR/services/$name/$name.service"
    local timer_template="$ROOT_DIR/services/$name/$name.timer"
    local binary="$ROOT_DIR/build/$name"
    local target_bin="$BIN_DIR/perla-$name"
    local unit
    unit="$(unit_of "$name")"

    [ -f "$template" ] || die "No unit template: services/$name/$name.service"
    [ -x "$binary" ] || die "Not built: build/$name (run scripts/build.sh $name)"

    local rendered rendered_timer
    rendered="$(mktemp)"
    rendered_timer="$(mktemp)"
    render "$template" "$name" "$rendered"
    [ -f "$timer_template" ] && render "$timer_template" "$name" "$rendered_timer"

    as_root install -m 0755 "$binary" "$target_bin"
    as_root install -m 0644 "$rendered" "$UNIT_DIR/$unit"
    if [ -f "$timer_template" ]; then
        as_root install -m 0644 "$rendered_timer" "$UNIT_DIR/$(timer_of "$name")"
        ok "$unit + $(timer_of "$name") → $target_bin"
    else
        # the service may have had a timer in an older version
        as_root rm -f "$UNIT_DIR/$(timer_of "$name")"
        ok "$unit → $target_bin"
    fi
    rm -f "$rendered" "$rendered_timer"
}

case "$COMMAND" in
    install)
        load_config
        SERVICE_USER="${SUDO_USER:-$(id -un)}"
        step "Installing services"
        install_target
        for name in "${NAMES[@]}"; do
            install_service "$name"
        done
        as_root systemctl daemon-reload
        as_root systemctl enable --quiet "$TARGET"
        for name in "${NAMES[@]}"; do
            if has_timer "$name"; then
                # the service is started by its timer, so only the timer is enabled
                as_root systemctl enable --quiet "$(timer_of "$name")"
                as_root systemctl restart "$(timer_of "$name")"
                ok "$(timer_of "$name") enabled and running"
                continue
            fi
            as_root systemctl enable --quiet "$(unit_of "$name")"
            # restart (not just start) so an updated binary is picked up
            as_root systemctl restart "$(unit_of "$name")"
            ok "$(unit_of "$name") enabled and running"
        done
        ;;
    uninstall)
        step "Uninstalling services"
        for name in "${NAMES[@]}"; do
            as_root systemctl disable --now --quiet "$(timer_of "$name")" 2>/dev/null || true
            as_root systemctl disable --now --quiet "$(unit_of "$name")" 2>/dev/null || true
            as_root rm -f "$UNIT_DIR/$(unit_of "$name")" "$UNIT_DIR/$(timer_of "$name")" "$BIN_DIR/perla-$name"
            ok "$(unit_of "$name") removed"
        done
        # the target goes with the last Perla service
        if [ -z "$(installed_services)" ]; then
            as_root systemctl disable --now --quiet "$TARGET" 2>/dev/null || true
            as_root rm -f "$UNIT_DIR/$TARGET"
            ok "$TARGET removed"
        fi
        as_root systemctl daemon-reload
        ;;
    status)
        units=()
        for name in "${NAMES[@]}"; do
            units+=("$(unit_of "$name")")
            if has_timer "$name"; then units+=("$(timer_of "$name")"); fi
        done
        systemctl status --no-pager "${units[@]}" || true
        ;;
    restart)
        for name in "${NAMES[@]}"; do
            # for timer-driven services restart the timer, not the job itself
            unit="$(unit_of "$name")"
            if has_timer "$name"; then unit="$(timer_of "$name")"; fi
            as_root systemctl restart "$unit"
            ok "$unit restarted"
        done
        ;;
    logs)
        args=()
        for name in "${NAMES[@]}"; do args+=(-u "$(unit_of "$name")"); done
        journalctl -f "${args[@]}"
        ;;
esac
