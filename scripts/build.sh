#!/usr/bin/env bash
# ==============================================================================
# Builds every Go service (services/<name>/ with a main package) into build/<name>.
# ==============================================================================
set -euo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

show_help() {
    cat <<EOF
Usage: $(basename "$0") [name...]

Builds services/<name> into build/<name>. Without names, builds every service
with a main package (skipping *_ext and grpc-gen). Run scripts/generate.sh first.
The binaries carry the version from "git describe --always --dirty" (reported to
health-monitor by perlakit/status).
EOF
}

case "${1:-}" in
    -h|--help) show_help; exit 0 ;;
    -*) die "Unknown option '$1'" ;;
esac

require_cmd go

# Services whose top-level folder holds a main package
buildable_services() {
    local dir name
    for dir in "$ROOT_DIR"/services/*/; do
        name="$(basename "$dir")"
        [[ "$name" == *_ext || "$name" == grpc-gen ]] && continue
        grep -qs '^package main$' "$dir"*.go && echo "$name"
    done
}

if [ $# -gt 0 ]; then
    NAMES=("$@")
else
    mapfile -t NAMES < <(buildable_services)
fi

[ ${#NAMES[@]} -gt 0 ] || die "No services to build"

[ -d "$ROOT_DIR/services/grpc-gen" ] || warn "services/grpc-gen is missing, run scripts/generate.sh first"

# Injected into perlakit/status.BuildVersion, outside git (e.g. a tarball) it stays "dev".
VERSION="$(git -C "$ROOT_DIR" describe --always --dirty 2>/dev/null || echo dev)"
LDFLAGS="-X github.com/Eko-Energia/Perla-main/services/internal/perlakit/status.BuildVersion=$VERSION"

step "Building services (version $VERSION)"
mkdir -p "$ROOT_DIR/build"
for name in "${NAMES[@]}"; do
    [ -d "$ROOT_DIR/services/$name" ] || die "No such service: services/$name"
    (cd "$ROOT_DIR/services" && go build -ldflags "$LDFLAGS" -o "$ROOT_DIR/build/$name" "./$name") || die "Build failed: $name"
    ok "build/$name"
done
