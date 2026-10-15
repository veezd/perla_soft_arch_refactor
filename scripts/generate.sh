#!/bin/bash
set -euo pipefail # setting wychwytuje jakiekolwiek bledy skrypcie (inaczej ignorowane przez bash)

ROOT_DIR="$(git rev-parse --show-toplevel)"
cd $ROOT_DIR

if ! command -v buf >/dev/null 2>&1; then
    echo "Required command not found : 'buf'"
    exit 1
fi

if ! command -v go >/dev/null 2>&1; then
    echo "Required command not found : 'go'"
    exit 1
fi

# Czyszczenie GO (chodzi o pliki .proto generowane)
rm -rf "$ROOT_DIR/services/gen"
mkdir -p "$ROOT_DIR/services/gen"

# Czyszczenie pythona
rm -rf "$ROOT_DIR/tools/gen"
mkdir -p "$ROOT_DIR/tools/gen"

# Generuje kod do komunikacji po gRPC
buf generate --template "$ROOT_DIR/buf.gen.yaml"

# Generuje kod z pliku DBC zeby can-bridge mogl sobie latwo dekodowac CAN'a
# cantool przyjmuje katalog (nie plik) i musi byc uruchomiony w module can-bridge (tam jest zaleznosc go.einride.tech/can)
(cd "$ROOT_DIR/services/can-bridge" && go run go.einride.tech/can/cmd/cantool generate ../../can-db generated)
