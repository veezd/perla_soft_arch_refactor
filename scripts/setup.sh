#!/usr/bin/env bash
# ==============================================================================
# First-time setup of the monorepo. Safe to run again.
# ==============================================================================
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

show_help() {
    cat <<EOF
Usage: $(basename "$0") [--can] [--services]

Checks dependencies, clones can-db and external repos, generates code,
installs Go/Python dependencies and builds services.

Options:
  --can         Also set up CAN interfaces via systemd-networkd, now and at boot
                (scripts/can.sh install, needs sudo)
  --services    Also install and start systemd services (scripts/services.sh install, needs sudo)
  -h, --help    Show this help message and exit
EOF
}

WITH_CAN=false
WITH_SERVICES=false
while [[ $# -gt 0 ]]; do
    case "$1" in
        --can) WITH_CAN=true ;;
        --services) WITH_SERVICES=true ;;
        -h|--help) show_help; exit 0 ;;
        *) die "Unknown option '$1'" ;;
    esac
    shift
done

step "Checking dependencies"
"$SCRIPTS_DIR/check.sh" --deps-only --quiet || die "Missing dependencies, fix the failures above and run setup again"

"$SCRIPTS_DIR/sync.sh" || warn "Some repos were not synced, continuing with what is there"
"$SCRIPTS_DIR/generate.sh"
install_deps
"$SCRIPTS_DIR/build.sh"

if $WITH_CAN; then
    "$SCRIPTS_DIR/can.sh" install
fi
if $WITH_SERVICES; then
    "$SCRIPTS_DIR/services.sh" install
fi

echo ""
ok "${BOLD}Setup complete${RESET}"
$WITH_CAN || info "Set up CAN (now and at boot) with: scripts/can.sh install"
$WITH_SERVICES || info "Install services with: scripts/services.sh install"
