#!/bin/bash
set -euo pipefail # setting wychwytuje jakiekolwiek bledy skrypcie (inaczej ignorowane przez bash)

ROOT_DIR="$(git rev-parse --show-toplevel)"
cd $ROOT_DIR

if ! command -v buf >/dev/null 2>&1; then
    echo "Required command not found : 'buf'"
    exit 1
fi

# Czyszczenie GO (chodzi o pliki .proto generowane)
rm -rf "$ROOT_DIR/services/gen"
mkdir -p "$ROOT_DIR/services/gen"

# Czyszczenie pythona
rm -rf "$ROOT_DIR/tools/gen"
mkdir -p "$ROOT_DIR/tools/gen"

mkdir -p "$ROOT_DIR/services/pkg/topics"
cp $ROOT_DIR/proto/perla/topics.yaml $ROOT_DIR/services/pkg/topics

buf generate --template "$ROOT_DIR/buf.gen.yaml"
