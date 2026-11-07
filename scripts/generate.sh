#!/usr/bin/env bash
# ==============================================================================
# Generates code that is never committed:
#   services/grpc-gen/                           Go protobuf/gRPC (buf)
#   tools/grpc-gen/                              Python protobuf/gRPC (buf)
#   services/internal/candb/gen/                 Go DBC bindings for can_db.main_dbc (einride cantool),
#                                                package candbgen, shared by all services via services/internal/candb
# ==============================================================================
set -euo pipefail # stop on any error (bash ignores them by default)

source "$(dirname "${BASH_SOURCE[0]}")/lib/common.sh"

case "${1:-}" in
    -h|--help) echo "Usage: $(basename "$0")"; echo "Regenerates gRPC code from proto/ and DBC bindings from can-db/<can_db.main_dbc>."; exit 0 ;;
    "") ;;
    *) die "Unknown option '$1'" ;;
esac

require_cmd buf go
load_config
cd "$ROOT_DIR"

DBC_FILE="$ROOT_DIR/can-db/$MAIN_DBC"
DBC_OUT="$ROOT_DIR/services/internal/candb/gen"
DBC_PKG="candbgen"

[ -f "$DBC_FILE" ] || die "Main DBC not found: can-db/$MAIN_DBC (run scripts/sync.sh or check can_db.main_dbc)"

# ------------------------------------------------------------------------------
# gRPC code (buf)
# ------------------------------------------------------------------------------
step "Generating gRPC code (buf)"
rm -rf "$ROOT_DIR/services/grpc-gen" "$ROOT_DIR/tools/grpc-gen"
mkdir -p "$ROOT_DIR/services/grpc-gen" "$ROOT_DIR/tools/grpc-gen"
buf generate --template "$ROOT_DIR/buf.gen.yaml"
ok "services/grpc-gen, tools/grpc-gen"

# ------------------------------------------------------------------------------
# DBC bindings (cantool), so can-bridge can encode/decode CAN frames
# ------------------------------------------------------------------------------
# cantool takes a folder and generates every .dbc in it, so it gets a temp folder with only main_dbc.
# The version is pinned (@v...) so cantool's dependencies stay out of go.mod.
# cantool names the package after the DBC file (CAN_DB -> CANDBcan), so the package clause is
# rewritten to a stable name ($DBC_PKG) that does not depend on can_db.main_dbc.
step "Generating DBC bindings from can-db/$MAIN_DBC (cantool)"
DBC_TMP="$(mktemp -d)"
trap 'rm -rf "$DBC_TMP"' EXIT
cp "$DBC_FILE" "$DBC_TMP/"

mkdir -p "$DBC_OUT"
rm -f "$DBC_OUT"/*.dbc.go
go run "$CANTOOL" generate "$DBC_TMP" "$DBC_OUT"
for f in "$DBC_OUT"/*.dbc.go; do
    sed -i -E "s/^package [A-Za-z0-9_]+\$/package $DBC_PKG/; s|^// Package [A-Za-z0-9_]+ |// Package $DBC_PKG |" "$f"
done
ok "${DBC_OUT#"$ROOT_DIR"/}"
