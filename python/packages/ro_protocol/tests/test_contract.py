"""Decode the shared golden fixtures written by the Go contract test."""

from pathlib import Path

from orchestrator.worker.v1 import worker_pb2

FIXTURES = Path(__file__).parents[4] / "tests/contract/fixtures/worker/v1"


def _read(name: str) -> bytes:
    return (FIXTURES / name).read_bytes()


def test_decodes_golden_worker_hello() -> None:
    data = _read("worker_message_hello.binpb")
    msg = worker_pb2.WorkerMessage.FromString(data)
    assert msg.WhichOneof("body") == "hello"
    h = msg.hello
    assert h.worker_id == "worker_01j00000000000000000000000"
    assert list(h.supported_protocol_versions) == ["orchestrator.worker.v1"]
    assert (h.os, h.architecture) == ("linux", "arm64")
    assert list(h.capabilities.agents) == ["claude-code"]
    assert h.capabilities.resources.cpu_count == 8
    assert h.capabilities.resources.memory_bytes == 17179869184
    # Python's encoder must agree with Go's byte for byte.
    assert msg.SerializeToString(deterministic=True) == data


def test_decodes_golden_session_output() -> None:
    data = _read("worker_message_session_output.binpb")
    msg = worker_pb2.WorkerMessage.FromString(data)
    assert msg.WhichOneof("body") == "session_output"
    o = msg.session_output
    assert o.session_id == "tsess_00000000000000000000000000"
    assert o.seq == 1
    assert o.data == b"hi"
    assert msg.SerializeToString(deterministic=True) == data


def test_decodes_golden_session_announce() -> None:
    data = _read("worker_message_session_announce.binpb")
    msg = worker_pb2.WorkerMessage.FromString(data)
    assert msg.WhichOneof("body") == "session_announce"
    a = msg.session_announce
    assert a.tmux_name == "ro-main"
    assert a.workspace_dir == "/srv/project"
    assert a.agent_type == "claude-code"
    assert msg.SerializeToString(deterministic=True) == data


def test_decodes_golden_rejected_unauthorized() -> None:
    data = _read("control_plane_message_rejected_unauthorized.binpb")
    msg = worker_pb2.ControlPlaneMessage.FromString(data)
    assert msg.WhichOneof("body") == "rejected"
    assert msg.rejected.reason == worker_pb2.WorkerRejected.REASON_UNAUTHORIZED
    assert msg.rejected.detail == "hello worker_id does not match the credential"
    assert msg.SerializeToString(deterministic=True) == data
