"""Locate and import the monorepo's generated gRPC code (tools/grpc-gen/can/v1).

Every failure becomes a StubsError whose message tells the user how to fix it; the GUI shows it
as-is. Generated code is never committed, so a fresh checkout hits this path first.
"""

from __future__ import annotations

import importlib
import os
import sys
from collections.abc import Mapping
from dataclasses import dataclass
from pathlib import Path
from types import ModuleType

ENV_VAR = "CANBUS_VIEWER_GRPC_GEN"
GEN_DIR = Path("tools") / "grpc-gen"
MODULES = ("can_pb2", "can_pb2_grpc")
FIX_HINT = "Run scripts/generate.sh from the repo root (needs buf and go), then press CONNECT."

_added_path: str | None = None


class StubsError(Exception):
    pass


@dataclass(frozen=True)
class Stubs:
    pb2: ModuleType
    pb2_grpc: ModuleType
    path: Path


def find_grpc_gen(start: Path, env: Mapping[str, str] = os.environ) -> Path | None:
    if env.get(ENV_VAR):
        return Path(env[ENV_VAR])
    start = Path(start).resolve()
    for directory in (start, *start.parents):
        candidate = directory / GEN_DIR
        if candidate.is_dir():
            return candidate
    return None


def load_stubs(path: Path | None) -> Stubs:
    if path is None:
        raise StubsError(f"gRPC stubs not found: there is no {GEN_DIR.as_posix()} directory. {FIX_HINT}")
    path = Path(path)
    missing = [f"can/v1/{m}.py" for m in MODULES if not (path / "can" / "v1" / f"{m}.py").is_file()]
    if missing:
        raise StubsError(f"gRPC stubs incomplete in {path}: missing {', '.join(missing)}. {FIX_HINT}")
    _use_path(path)
    try:
        pb2 = importlib.import_module("can.v1.can_pb2")
        pb2_grpc = importlib.import_module("can.v1.can_pb2_grpc")
    except Exception as e:  # noqa: BLE001 - generated code can fail in many ways (runtime version checks, syntax)
        _check_not_shadowed()  # a regular `can` package wins over the namespace one, so the import fails first
        _purge()
        raise StubsError(f"cannot import gRPC stubs from {path}: {type(e).__name__}: {e}. {FIX_HINT}") from e
    _check_not_shadowed()
    return Stubs(pb2, pb2_grpc, path)


def _check_not_shadowed() -> None:
    can = sys.modules.get("can")
    if getattr(can, "__file__", None):
        _purge()
        raise StubsError(
            f"'can' resolves to {can.__file__}, not the generated package: python-can is installed. "
            "Remove it from this environment (it shadows can.v1)."
        )


def _use_path(path: Path) -> None:
    """Make `path` the import root for `can.*`, dropping any previously loaded generation."""
    global _added_path
    _purge()
    if _added_path is not None and _added_path in sys.path:
        sys.path.remove(_added_path)
    _added_path = str(path)
    sys.path.insert(0, _added_path)
    importlib.invalidate_caches()


def _purge() -> None:
    for name in [n for n in sys.modules if n == "can" or n.startswith("can.")]:
        del sys.modules[name]
