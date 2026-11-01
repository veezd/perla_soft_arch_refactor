"""Shared fixtures: gRPC stubs generated from the repo's can.proto, independent of buf."""

from __future__ import annotations

from importlib import resources
from pathlib import Path

import pytest

REPO = Path(__file__).resolve().parents[3]
PROTO_ROOT = REPO / "proto" / "perla"


@pytest.fixture(scope="session")
def stubs(tmp_path_factory):
    from grpc_tools import protoc

    from canbus_viewer.core.stubs import load_stubs

    out = tmp_path_factory.mktemp("grpc-gen")
    include = resources.files("grpc_tools") / "_proto"
    code = protoc.main([
        "protoc",
        f"-I{PROTO_ROOT}",
        f"-I{include}",
        f"--python_out={out}",
        f"--grpc_python_out={out}",
        "can/v1/can.proto",
    ])
    assert code == 0, "protoc failed"
    return load_stubs(out)
