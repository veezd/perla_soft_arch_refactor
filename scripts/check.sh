#!/bin/bash
set -euo pipefail

ROOT_DIR="$(git rev-parse --show-toplevel)"
cd $ROOT_DIR

if ! buf breaking --against '.git#ref=HEAD' >/dev/null 2>&1; then
    echo "Detected breaking protobuf changes, run buf breaking --against '.git#ref=HEAD' for more info"
    exit 1
fi