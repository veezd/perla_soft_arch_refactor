from pathlib import Path

import pytest

from canbus_viewer.core.stubs import (
    ENV_VAR,
    FIX_HINT,
    StubsError,
    find_grpc_gen,
    load_stubs,
)


def test_find_grpc_gen_walks_up_to_tools(tmp_path: Path):
    gen = tmp_path / "tools" / "grpc-gen"
    gen.mkdir(parents=True)
    start = tmp_path / "tools" / "canbus-viewer" / "src"
    start.mkdir(parents=True)
    assert find_grpc_gen(start, env={}) == gen


def test_env_var_overrides(tmp_path: Path):
    assert find_grpc_gen(Path("/"), env={ENV_VAR: str(tmp_path)}) == tmp_path


def test_missing_directory_explains_the_fix():
    with pytest.raises(StubsError) as e:
        load_stubs(None)
    assert FIX_HINT in str(e.value)


def test_missing_grpc_module_is_named(tmp_path: Path):
    (tmp_path / "can" / "v1").mkdir(parents=True)
    (tmp_path / "can" / "v1" / "can_pb2.py").write_text("")
    with pytest.raises(StubsError, match="can_pb2_grpc.py") as e:
        load_stubs(tmp_path)
    assert FIX_HINT in str(e.value)


def test_unimportable_stubs_report_the_cause(tmp_path: Path):
    v1 = tmp_path / "can" / "v1"
    v1.mkdir(parents=True)
    (v1 / "can_pb2.py").write_text("raise RuntimeError('protobuf runtime too old')\n")
    (v1 / "can_pb2_grpc.py").write_text("from can.v1 import can_pb2\n")
    with pytest.raises(StubsError, match="protobuf runtime too old"):
        load_stubs(tmp_path)


def test_loads_generated_stubs(stubs):
    assert stubs.pb2.SubscribeRequest is not None
    assert stubs.pb2_grpc.CanBridgeServiceStub is not None


def test_reload_after_failure_succeeds(stubs, tmp_path: Path):
    v1 = tmp_path / "can" / "v1"
    v1.mkdir(parents=True)
    (v1 / "can_pb2.py").write_text("raise RuntimeError('broken')\n")
    (v1 / "can_pb2_grpc.py").write_text("")
    with pytest.raises(StubsError):
        load_stubs(tmp_path)
    again = load_stubs(stubs.path)
    assert again.pb2.Frame is not None


def test_python_can_shadowing_is_named(stubs, tmp_path: Path, monkeypatch):
    (tmp_path / "can").mkdir()
    (tmp_path / "can" / "__init__.py").write_text("")  # a regular package, like python-can's
    monkeypatch.syspath_prepend(str(tmp_path))
    with pytest.raises(StubsError, match="python-can"):
        load_stubs(stubs.path)
    monkeypatch.undo()
    assert load_stubs(stubs.path).pb2.Frame is not None
