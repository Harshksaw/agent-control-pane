"""Decode the shared golden fixture written by the Go contract test."""

from pathlib import Path

from orchestrator.worker.v1 import worker_pb2

FIXTURE = Path(__file__).parents[4] / "tests/contract/fixtures/worker/v1/worker_message_hello.binpb"


def test_decodes_golden_worker_hello() -> None:
    data = FIXTURE.read_bytes()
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
