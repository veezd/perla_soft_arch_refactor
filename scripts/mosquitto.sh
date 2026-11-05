#!/usr/bin/env bash
# ==============================================================================
# Installs the mosquitto bridge config that forwards telemetry to pitstop:
#   deploy/mosquitto/perla-bridge.conf  ->  /etc/mosquitto/conf.d/perla-bridge.conf
# @PITSTOP_ADDR@ is filled from mosquitto.pitstop_addr in perla.yaml (host:port).
#
# - /etc/mosquitto/mosquitto.conf is NEVER written, only read: a directive it (or another
#   conf.d file) already defines is not repeated in the drop-in (mosquitto refuses to start
#   on a duplicate persistence_location). The check is a plain text match on
#   mosquitto.conf and conf.d/*.conf, include_dir pointing elsewhere is not followed.
# - When the drop-in is already installed and differs, the diff is shown first and the
#   previous file is kept as perla-bridge.conf.bak.
# - If mosquitto does not come up after the restart, the previous drop-in is restored.
#
# PERLA_MOSQUITTO_DIR exists for scripts/tests/deploy_test.sh, not for normal use.
# ==============================================================================
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

MOSQ_DIR="${PERLA_MOSQUITTO_DIR:-/etc/mosquitto}"
MAIN_CONF="$MOSQ_DIR/mosquitto.conf"
CONF_D="$MOSQ_DIR/conf.d"
DROPIN="$CONF_D/perla-bridge.conf"
TEMPLATE="$ROOT_DIR/deploy/mosquitto/perla-bridge.conf"
UNIT="mosquitto.service"

show_help() {
    cat <<HELP
Usage: $(basename "$0") <command>

Commands:
  install   Render the bridge drop-in, install it into $CONF_D and restart mosquitto
            (needs mosquitto.pitstop_addr in perla.yaml or perla.local.yaml)
  status    Compare the installed drop-in with the rendered one (diff), check the
            include_dir line in mosquitto.conf and show the state of $UNIT
  render    Print the rendered drop-in to stdout (changes nothing, needs no root)
HELP
}

COMMAND="${1:-}"
case "$COMMAND" in
    install|status|render) ;;
    -h|--help) show_help; exit 0 ;;
    "") show_help; exit 1 ;;
    *) die "Unknown command '$COMMAND'" ;;
esac

# read_file <path>: prints a file, through sudo when it is not readable
read_file() { cat "$1" 2>/dev/null || as_root cat "$1"; }

# other_configs: prints every mosquitto config file except the perla drop-in
other_configs() {
    local f
    for f in "$MAIN_CONF" "$CONF_D"/*.conf; do
        [ -e "$f" ] || continue
        [ "$(basename "$f")" = "perla-bridge.conf" ] && continue
        echo "$f"
    done
}

# defined_elsewhere <directive-regex>: prints "<file>: <line>" of the first uncommented
# definition in the other config files, nothing when there is none
defined_elsewhere() {
    local f line
    while IFS= read -r f; do
        line="$(read_file "$f" | grep -E -m1 "^[[:space:]]*($1)[[:space:]]" || true)"
        if [ -n "$line" ]; then
            echo "$f: $line"
            return 0
        fi
    done < <(other_configs)
}

# render <pitstop_addr>: template -> stdout. A block that starts with `#@unless <regex>`
# (up to the next blank line) is commented out when <regex> is already defined elsewhere.
render() {
    local addr="$1" line regex found skipping=0
    while IFS= read -r line; do
        if [[ "$line" =~ ^\#@unless\ (.+)$ ]]; then
            regex="${BASH_REMATCH[1]}"
            found="$(defined_elsewhere "$regex")"
            if [ -n "$found" ]; then
                skipping=1
                echo "# not repeated, already defined in ${found%%: *} (${found#*: }):"
            else
                skipping=0
            fi
            continue
        fi
        if [ -z "$line" ]; then
            skipping=0
            echo
        elif [ "$skipping" = 1 ] && [[ "$line" != \#* ]]; then
            echo "# $line"
        else
            echo "${line//@PITSTOP_ADDR@/$addr}"
        fi
    done <"$TEMPLATE"
}

# load_pitstop_addr: sets PITSTOP_ADDR from the config, refuses an empty or malformed value
load_pitstop_addr() {
    load_config
    PITSTOP_ADDR="$(cfg '.mosquitto.pitstop_addr')"
    [ -n "$PITSTOP_ADDR" ] || die "mosquitto.pitstop_addr is not set: put it in perla.local.yaml (host:port of the pitstop broker)"
    [[ "$PITSTOP_ADDR" =~ ^[A-Za-z0-9._-]+:[0-9]+$ ]] || die "mosquitto.pitstop_addr must look like host:port, got '$PITSTOP_ADDR'"
}

# warn_about_main_config: mosquitto.conf is only read, so what it lacks is reported, not fixed
warn_about_main_config() {
    local found
    if [ -f "$MAIN_CONF" ] && ! read_file "$MAIN_CONF" | grep -Eq "^[[:space:]]*include_dir[[:space:]]+$CONF_D/?[[:space:]]*$"; then
        warn "$MAIN_CONF has no 'include_dir $CONF_D': the drop-in is ignored until that line is added (this script does not edit mosquitto.conf)"
    fi
    found="$(defined_elsewhere 'persistence')"
    if [[ "$found" =~ persistence[[:space:]]+false ]]; then
        warn "persistence is off in ${found%%: *}: queued batches will not survive a mosquitto restart"
    fi
    found="$(defined_elsewhere 'max_queued_messages')"
    if [ -n "$found" ]; then
        warn "max_queued_messages is set in ${found%%: *} (${found#*: }) and caps the bridge queue (perla default: 2000)"
    fi
}

case "$COMMAND" in
    render)
        load_pitstop_addr
        render "$PITSTOP_ADDR"
        ;;
    install)
        load_pitstop_addr
        [ -f "$TEMPLATE" ] || die "Missing $TEMPLATE"
        require_cmd systemctl
        step "Installing the mosquitto bridge to $PITSTOP_ADDR"
        rendered="$(mktemp)"
        trap 'rm -f "$rendered"' EXIT
        render "$PITSTOP_ADDR" >"$rendered"
        warn_about_main_config

        had_old=false
        backed_up=false
        if [ -f "$DROPIN" ]; then
            had_old=true
            if cmp -s "$rendered" "$DROPIN"; then
                ok "$DROPIN is up to date"
            else
                warn "$DROPIN differs from the new config, changes (installed -> new):"
                diff -u "$DROPIN" "$rendered" || true
                as_root cp -p "$DROPIN" "$DROPIN.bak"
                backed_up=true
                info "previous file kept as $DROPIN.bak"
            fi
        fi
        as_root install -d -m 0755 "$CONF_D"
        as_root install -m 0644 "$rendered" "$DROPIN"
        ok "$DROPIN"

        as_root systemctl restart "$UNIT" || true
        if as_root systemctl is-active --quiet "$UNIT"; then
            ok "$UNIT restarted"
        else
            if $backed_up; then
                as_root cp -p "$DROPIN.bak" "$DROPIN"
            elif ! $had_old; then
                as_root rm -f "$DROPIN"
            fi
            as_root systemctl restart "$UNIT" || true
            die "$UNIT did not start with the new config, previous state restored (see: journalctl -u $UNIT)"
        fi
        ;;
    status)
        load_pitstop_addr
        step "mosquitto bridge"
        rendered="$(mktemp)"
        trap 'rm -f "$rendered"' EXIT
        render "$PITSTOP_ADDR" >"$rendered"
        warn_about_main_config
        if [ ! -f "$DROPIN" ]; then
            warn "$DROPIN is not installed (run: scripts/mosquitto.sh install)"
        elif cmp -s "$rendered" "$DROPIN"; then
            ok "$DROPIN matches the rendered config"
        else
            warn "$DROPIN differs from the rendered config, changes (installed -> rendered):"
            diff -u "$DROPIN" "$rendered" || true
        fi
        systemctl status --no-pager "$UNIT" || true
        ;;
esac
