#!/usr/bin/env bash
# ==============================================================================
# Brings the monorepo up to date: pulls, re-syncs external repos, regenerates
# code, refreshes dependencies and rebuilds services.
# ==============================================================================
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

show_help() {
    cat <<EOF
Usage: $(basename "$0") [--services]

Runs 'git pull --ff-only' (skipped when there are uncommitted changes), then
sync, generate, dependencies and build.

Options:
  --services    Also reinstall and restart the installed systemd services (needs sudo)
  -h, --help    Show this help message and exit
EOF
}

# Everything runs inside main() so bash has read the whole script before
# 'git pull' can change this file on disk.
main() {
    local with_services=false
    while [[ $# -gt 0 ]]; do
        case "$1" in
            --services) with_services=true ;;
            -h|--help) show_help; exit 0 ;;
            *) die "Unknown option '$1'" ;;
        esac
        shift
    done

    require_cmd git

    step "Pulling monorepo"
    if [ -n "$(git -C "$ROOT_DIR" status --porcelain --untracked-files=no)" ]; then
        warn "Uncommitted changes in the monorepo, skipping git pull"
    else
        git -C "$ROOT_DIR" pull --ff-only || die "git pull --ff-only failed (branch diverged?), resolve it manually"
    fi

    "$SCRIPTS_DIR/sync.sh" || warn "Some repos were not synced, continuing with what is there"
    "$SCRIPTS_DIR/generate.sh"
    install_deps
    "$SCRIPTS_DIR/build.sh"

    if $with_services; then
        local installed
        mapfile -t installed < <(installed_services)
        if [ ${#installed[@]} -gt 0 ]; then
            "$SCRIPTS_DIR/services.sh" install "${installed[@]}"
        else
            info "No installed services to update"
        fi
    fi

    echo ""
    ok "${BOLD}Update complete${RESET}"
}

main "$@"
exit
