#!/usr/bin/env bash
# ==============================================================================
# Brings the monorepo up to date: pulls, re-syncs external repos, regenerates
# code, refreshes dependencies and rebuilds services. With --ref it moves to a
# tag or commit instead (rollback), see ADR 0006.
# ==============================================================================
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

show_help() {
    cat <<EOF
Usage: $(basename "$0") [--services] [--ref <tag|commit>]

Runs 'git pull --ff-only' (skipped when there are uncommitted changes), then
sync, generate, dependencies and build.

With --ref the monorepo is fetched and checked out detached at that tag or commit
instead of pulled (rollback or pinning a release); the usual steps follow. Needs a
clean tree. From a detached HEAD a plain run refuses: 'git switch main' first.

Options:
  --services        Also reinstall and restart the installed systemd services (needs sudo)
  --ref <tag|commit>  Check out this tag or commit (detached) instead of 'git pull'
  -h, --help        Show this help message and exit
EOF
}

# checkout_ref <tag|commit>: detached checkout, validated before anything else is touched
checkout_ref() {
    local ref="$1"
    step "Checking out $ref"
    if [ -n "$(git -C "$ROOT_DIR" status --porcelain --untracked-files=no)" ]; then
        die "Uncommitted changes in the monorepo, commit or discard them before using --ref"
    fi
    # offline is fine when the tag or commit is already local
    git -C "$ROOT_DIR" fetch --quiet --tags --force origin || warn "git fetch failed, using what is already local"
    git -C "$ROOT_DIR" rev-parse --verify --quiet "$ref^{commit}" >/dev/null \
        || die "Unknown ref '$ref' (not a tag or commit in this repo, even after fetch)"
    git -C "$ROOT_DIR" checkout --quiet --detach "$ref" || die "git checkout $ref failed"
    ok "HEAD is now $(git -C "$ROOT_DIR" rev-parse --short HEAD) ($ref), detached"
}

# Everything runs inside main() so bash has read the whole script before
# 'git pull' can change this file on disk.
main() {
    local with_services=false ref=""
    while [[ $# -gt 0 ]]; do
        case "$1" in
            --services) with_services=true ;;
            --ref)
                [ $# -ge 2 ] && [ -n "$2" ] || die "--ref needs a tag or commit"
                ref="$2"
                shift
                ;;
            --ref=*)
                ref="${1#--ref=}"
                [ -n "$ref" ] || die "--ref needs a tag or commit"
                ;;
            -h|--help) show_help; exit 0 ;;
            *) die "Unknown option '$1'" ;;
        esac
        shift
    done

    require_cmd git

    if [ -n "$ref" ]; then
        checkout_ref "$ref"
    else
        step "Pulling monorepo"
        if ! git -C "$ROOT_DIR" symbolic-ref -q HEAD >/dev/null; then
            die "HEAD is detached (checked out with --ref), 'git pull' would do nothing. Run 'git switch main' to follow main again, or pass --ref <tag|commit>"
        fi
        if [ -n "$(git -C "$ROOT_DIR" status --porcelain --untracked-files=no)" ]; then
            warn "Uncommitted changes in the monorepo, skipping git pull"
        else
            git -C "$ROOT_DIR" pull --ff-only || die "git pull --ff-only failed (branch diverged?), resolve it manually"
        fi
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
