#!/bin/bash
set -euo pipefail # setting wychwytuje jakiekolwiek bledy skrypcie (inaczej ignorowane przez bash)

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$ROOT_DIR"

if ! command -v buf >/dev/null 2>&1; then
    echo "Required command not found : 'buf'"
    exit 1
fi

if ! command -v go >/dev/null 2>&1; then
    echo "Required command not found : 'go'"
    exit 1
fi

# Czyszczenie GO (chodzi o pliki .proto generowane)
rm -rf "$ROOT_DIR/services/grpc-gen"
mkdir -p "$ROOT_DIR/services/grpc-gen"

# Czyszczenie pythona
rm -rf "$ROOT_DIR/tools/grpc-gen"
mkdir -p "$ROOT_DIR/tools/grpc-gen"

# Generuje kod do komunikacji po gRPC
buf generate --template "$ROOT_DIR/buf.gen.yaml"

# Generuje kod z pliku DBC zeby can-bridge mogl sobie latwo dekodowac CAN'a
# cantool przyjmuje katalog (nie plik). Wersja przypieta (@v...) zeby zaleznosci cantoola nie trafialy do go.mod,
# trzymac zgodnie z go.einride.tech/can w services/go.mod
(cd "$ROOT_DIR/services/can-bridge" && go run go.einride.tech/can/cmd/cantool@v0.17.0 generate ../../can-db internal/can-dbc-gen)
