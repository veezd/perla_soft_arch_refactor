"""Locate and import the monorepo's generated Python gRPC code (tools/grpc-gen).

python-can must not be installed in this environment: its `can` package shadows the
generated `can.v1` namespace package (same rule as tools/canbus-viewer).
"""

from __future__ import annotations

import importlib
import os
import sys
from dataclasses import dataclass
from pathlib import Path
from types import ModuleType

ENV_VAR = "ITEST_GRPC_GEN"
FIX_HINT = "Run scripts/generate.sh from the repo root (needs buf and go)."


class StubsError(Exception):
    pass


@dataclass(frozen=True)
class Stubs:
    state_pb2: ModuleType
    state_grpc: ModuleType
    health_pb2: ModuleType
    health_grpc: ModuleType


def repo_root() -> Path:
    """The monorepo root: this file lives in <root>/tools/itest/src/itest/."""
    return Path(__file__).resolve().parents[4]


def find_grpc_gen() -> Path:
    if os.environ.get(ENV_VAR):
        return Path(os.environ[ENV_VAR])
    return repo_root() / "tools" / "grpc-gen"


def load_stubs() -> Stubs:
    path = find_grpc_gen()
    needed = [path / "state" / "v1" / "state_pb2.py", path / "health" / "v1" / "health_pb2.py"]
    missing = [str(p.relative_to(path)) for p in needed if not p.is_file()] if path.is_dir() else ["(directory)"]
    if missing:
        raise StubsError(f"gRPC stubs not found in {path}: missing {', '.join(missing)}. {FIX_HINT}")
    if str(path) not in sys.path:
        sys.path.insert(0, str(path))
    importlib.invalidate_caches()
    try:
        mods = [
            importlib.import_module(n)
            for n in ("state.v1.state_pb2", "state.v1.state_pb2_grpc", "health.v1.health_pb2", "health.v1.health_pb2_grpc")
        ]
    except Exception as e:  # noqa: BLE001 - generated code fails in many ways (protobuf runtime version, shadowing)
        can = sys.modules.get("can")
        if getattr(can, "__file__", None):
            raise StubsError(f"'can' resolves to {can.__file__}: python-can is installed, remove it from this environment") from e
        raise StubsError(f"cannot import gRPC stubs from {path}: {type(e).__name__}: {e}. {FIX_HINT}") from e
    return Stubs(*mods)
