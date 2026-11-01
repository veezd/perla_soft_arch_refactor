#!/usr/bin/env bash
# ==============================================================================
# Removes generated and downloaded content.
# ==============================================================================
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

show_help() {
    cat <<EOF
Usage: $(basename "$0") [--all] [-y]

By default removes regenerable output: services/grpc-gen, tools/grpc-gen,
*.dbc.go bindings, build/ contents and Python .venv folders.

Options:
  --all         Also empty can-db/ and delete external clones (*_ext)
  -y, --yes     Don't ask for confirmation with --all
  -h, --help    Show this help message and exit
EOF
}

ALL=false
YES=false
while [[ $# -gt 0 ]]; do
    case "$1" in
        --all) ALL=true ;;
        -y|--yes) YES=true ;;
        -h|--help) show_help; exit 0 ;;
        *) die "Unknown option '$1'" ;;
    esac
    shift
done

cd "$ROOT_DIR"

step "Removing generated output"
rm -rf services/grpc-gen tools/grpc-gen
find services -name '*.dbc.go' -type f ! -path '*_ext/*' -delete
find build -mindepth 1 ! -name .gitkeep -exec rm -rf {} + 2>/dev/null || true
find tools -mindepth 2 -maxdepth 2 -name .venv -type d ! -path '*_ext/*' -exec rm -rf {} +
ok "grpc-gen, DBC bindings, build/, .venv"

if $ALL; then
    mapfile -t EXT_DIRS < <(find tools services -mindepth 1 -maxdepth 1 -type d -name '*_ext' | sort)

    echo ""
    warn "--all also deletes can-db/ contents and these external clones, including any local changes in them:"
    info "can-db/"
    for dir in "${EXT_DIRS[@]}"; do info "$dir/"; done

    if ! $YES; then
        read -r -p "  Type 'yes' to continue: " answer </dev/tty
        [ "$answer" = "yes" ] || die "Aborted"
    fi

    step "Removing downloaded repos"
    find can-db -mindepth 1 -maxdepth 1 ! -name .gitkeep -exec rm -rf {} +
    for dir in "${EXT_DIRS[@]}"; do rm -rf "$dir"; done
    ok "can-db/ emptied, ${#EXT_DIRS[@]} external clone(s) removed"
fi
