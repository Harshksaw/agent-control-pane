"""Decode the shared golden fixtures written by the Go contract test."""

from pathlib import Path

from orchestrator.execution.v1 import execution_pb2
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


EXECUTION_ID = "exec_01j00000000000000000000000"


def _worker(name: str) -> worker_pb2.WorkerMessage:
    data = _read(name)
    msg = worker_pb2.WorkerMessage.FromString(data)
    again = msg.SerializeToString(deterministic=True)
    if msg.WhichOneof("body") == "files_reply" and msg.files_reply.part:
        # Go writes a message's plain fields before its oneof, so
        # FilesReply.part (6) comes before listing (3); Python writes them in
        # number order. Both are valid encodings: compare the messages.
        assert worker_pb2.WorkerMessage.FromString(again) == msg
        assert len(again) == len(data)
    else:
        assert again == data
    return msg


def _control_plane(name: str) -> worker_pb2.ControlPlaneMessage:
    data = _read(name)
    msg = worker_pb2.ControlPlaneMessage.FromString(data)
    assert msg.SerializeToString(deterministic=True) == data
    return msg


def test_decodes_hello_with_instance_id_and_managed_runs() -> None:
    msg = _worker("worker_message_hello_instance.binpb")
    assert msg.WhichOneof("body") == "hello"
    assert msg.hello.instance_id == "5f0c2a9e8b7d4c3e9a1f6b2d8c4e7a90"
    assert "managed_runs" in msg.hello.capabilities.features


def test_decodes_rejected_another_instance() -> None:
    msg = _control_plane("control_plane_message_rejected_another_instance.binpb")
    assert msg.rejected.reason == worker_pb2.WorkerRejected.REASON_ANOTHER_INSTANCE_CONNECTED


def test_decodes_execution_dispatch() -> None:
    msg = _control_plane("control_plane_message_execution_dispatch.binpb")
    assert msg.WhichOneof("body") == "execution_dispatch"
    d = msg.execution_dispatch
    assert d.execution_id == EXECUTION_ID
    assert d.run_id == "arun_01j00000000000000000000000"
    assert d.attempt == 1
    assert d.agent_type == "claude-code"
    assert (d.workspace.repo_path, d.workspace.base_ref) == ("/srv/project", "main")
    assert d.limits.wall_clock_ms == 1_800_000
    assert d.limits.token_limit == 2_000_000
    assert d.policy == execution_pb2.POLICY_ASK
    assert d.isolation == execution_pb2.ISOLATION_RUN_USER


def test_decodes_execution_accepted_and_refused() -> None:
    accepted = _worker("worker_message_execution_accepted_ended.binpb").execution_accepted
    assert accepted.state == execution_pb2.ExecutionAccepted.STATE_ENDED
    assert accepted.ended.outcome == execution_pb2.OUTCOME_LIMIT_REACHED
    assert accepted.instance_id == "0a1b2c3d4e5f60718293a4b5c6d7e8f9"
    refused = _worker("worker_message_execution_refused.binpb").execution_refused
    assert refused.reason == execution_pb2.ExecutionRefused.REASON_LINGERING_UNAVAILABLE
    assert refused.detail == "isolation unavailable: enable lingering"


def test_decodes_execution_events() -> None:
    tool = _worker("worker_message_execution_event_tool_call.binpb").execution_event
    assert tool.seq == 3
    assert tool.WhichOneof("kind") == "tool_call"
    assert tool.tool_call.kind == "edit"
    assert tool.tool_call.status == execution_pb2.TOOL_CALL_STATUS_IN_PROGRESS
    assert list(tool.tool_call.paths) == ["pkg/clock/clock.go"]
    gap = _worker("worker_message_execution_event_gap.binpb").execution_event
    assert gap.seq == 4
    assert gap.WhichOneof("kind") == "gap"
    assert (gap.gap.covers_from, gap.gap.covers_to) == (4, 9)
    ack = _control_plane("control_plane_message_execution_events_ack.binpb").execution_events_ack
    assert ack.last_contiguous_seq == 17
    assert ack.end_recorded


def test_decodes_approvals_and_cancel() -> None:
    asked = _worker("worker_message_approval_asked.binpb").approval_asked
    assert asked.approval_id == "approval_1"
    assert list(asked.options) == [execution_pb2.DECISION_ALLOW_ONCE, execution_pb2.DECISION_DENY]
    assert asked.expires_after_ms == 1_800_000
    decided = _control_plane("control_plane_message_approval_decision.binpb").approval_decision
    assert decided.decision == execution_pb2.DECISION_ALLOW_ONCE
    assert decided.decided_by == "acct_01j00000000000000000000000"
    cancel = _control_plane("control_plane_message_execution_cancel.binpb").execution_cancel
    assert cancel.execution_id == EXECUTION_ID


def test_decodes_recovery_execution_ended() -> None:
    e = _worker("worker_message_execution_ended.binpb").execution_ended
    assert e.stop_reason == execution_pb2.STOP_REASON_WALL_CLOCK
    assert e.termination == execution_pb2.TERMINATION_UNVERIFIED
    assert list(e.leftover_pids) == [4242, 4243]
    assert e.usage.total_tokens == 1540
    assert e.diff.files_changed == 3
    assert e.diff.sha256 == "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
    assert e.last_seq == 17
    assert e.recovery


def test_decodes_reconnect_exchange() -> None:
    held = _worker("worker_message_held_executions.binpb").held_executions
    assert [(h.execution_id, h.last_seq) for h in held.executions] == [(EXECUTION_ID, 17)]
    reply = _control_plane(
        "control_plane_message_held_executions_reply.binpb"
    ).held_executions_reply
    assert [a.action for a in reply.answers] == [
        execution_pb2.HeldExecutionsReply.ACTION_CONTINUE,
        execution_pb2.HeldExecutionsReply.ACTION_UNKNOWN,
    ]
    assert reply.answers[0].last_contiguous_seq == 12


def test_decodes_parallel_terminals_messages() -> None:
    hello = _worker("worker_message_hello_parallel.binpb").hello
    assert "parallel_terminals" in hello.capabilities.features
    assert hello.capabilities.max_terminal_sessions == 4
    announce = _worker("worker_message_session_announce_replaces.binpb").session_announce
    assert (announce.tmux_name, announce.agent_type) == ("ro-k3f9", "codex")
    assert announce.replaces_session_id == "tsess_01j00000000000000000000000"
    assert announce.start_request_id == "treq_01j00000000000000000000000"
    assigned = _control_plane("control_plane_message_session_assigned_slot.binpb").session_assigned
    assert assigned.tmux_name == "ro-k3f9"
    start = _control_plane("control_plane_message_session_start.binpb").session_start
    assert (start.agent_type, start.directory) == ("codex", "~/projects/website")
    assert start.replaces_session_id == "tsess_01j00000000000000000000000"
    end = _control_plane("control_plane_message_session_end.binpb").session_end
    assert end.session_id == "tsess_01j00000000000000000000000"
    refused = _worker("worker_message_session_command_refused.binpb").session_command_refused
    assert refused.reason == worker_pb2.SessionCommandRefused.REASON_FOLDER_IN_USE
    report = _worker("worker_message_projects_report.binpb").projects_report
    assert report.root == "/home/ro-agent"
    assert [(p.path, p.git) for p in report.projects] == [
        ("/home/ro-agent/projects/website", True),
        ("/home/ro-agent/notes", False),
    ]
    assert report.truncated


def test_decodes_file_browser_messages() -> None:
    hello = _worker("worker_message_hello_file_browser.binpb").hello
    assert "file_browser" in hello.capabilities.features
    listed = _control_plane("control_plane_message_files_request_list.binpb").files_request
    assert listed.WhichOneof("kind") == "list"
    assert listed.list.path == "~/projects/website"
    read = _control_plane("control_plane_message_files_request_read.binpb").files_request
    assert (read.read.path, read.read.allow_sensitive) == (
        "/home/ro-agent/projects/website/.env",
        True,
    )
    reply = _worker("worker_message_files_reply_listing.binpb").files_reply
    assert reply.last
    listing = reply.listing
    assert (listing.git.branch, listing.git.ahead, listing.git.has_upstream) == ("main", 1, True)
    assert (listing.root, listing.parent) == ("/home/ro-agent", "/home/ro-agent/projects")
    assert [e.name for e in listing.entries] == [
        "node_modules",
        "src",
        ".env",
        "caf\ufffd.txt",
        "README.md",
        "shared",
    ]
    assert [e.invalid_name for e in listing.entries] == [False, False, False, True, False, False]
    assert listing.entries[1].changed_inside
    assert listing.entries[2].sensitive
    assert listing.entries[4].git == worker_pb2.DirectoryListing.GIT_STATE_MODIFIED
    assert listing.entries[4].size == 12
    assert listing.entries[5].kind == worker_pb2.DirectoryListing.KIND_SYMLINK
    assert listing.entries[5].outside_root
    content_reply = _worker("worker_message_files_reply_content.binpb").files_reply
    assert content_reply.request_id == "freq_01j00000000000000000000003"
    content = content_reply.content
    assert content.size == 12
    assert content.data == b"hello world\n"
    assert content.sha256 == "a948904f2f0f479b8f8197694b30184b0d2ed1c1cd2a1ec0fb85d299a192a447"
    error = _worker("worker_message_files_reply_error.binpb").files_reply.error
    assert error.code == worker_pb2.FilesError.CODE_SENSITIVE


def test_decodes_every_remaining_file_browser_field() -> None:
    part = _worker("worker_message_files_reply_listing_first_part.binpb").files_reply
    assert not part.last
    git = part.listing.git
    assert (git.ahead, git.behind, git.has_upstream, git.unavailable) == (1, 3, True, False)
    states = worker_pb2.DirectoryListing
    assert [(e.name, e.kind, e.git) for e in part.listing.entries] == [
        ("assets", states.KIND_DIRECTORY, states.GIT_STATE_UNSPECIFIED),
        ("added.go", states.KIND_FILE, states.GIT_STATE_ADDED),
        ("conflict.txt", states.KIND_FILE, states.GIT_STATE_CONFLICTED),
        ("events.sock", states.KIND_OTHER, states.GIT_STATE_UNSPECIFIED),
        ("moved.md", states.KIND_FILE, states.GIT_STATE_RENAMED),
        ("new.txt", states.KIND_FILE, states.GIT_STATE_UNTRACKED),
    ]
    truncated = _worker("worker_message_files_reply_listing_truncated.binpb").files_reply
    assert truncated.last and truncated.listing.truncated and truncated.listing.git.unavailable
    last_part = _worker("worker_message_files_reply_listing_last_part.binpb").files_reply
    assert (last_part.part, last_part.last, last_part.listing.truncated) == (1, True, True)
    assert [(e.name, e.size) for e in last_part.listing.entries] == [("README.md", 12)]
    binary = _worker("worker_message_files_reply_content_binary.binpb").files_reply.content
    assert (binary.binary, binary.truncated, binary.size, binary.data) == (True, True, 3000000, b"")
    error = _worker("worker_message_files_reply_error_invalid_name.binpb").files_reply.error
    assert error.code == worker_pb2.FilesError.CODE_INVALID_NAME


def test_decodes_home_agent_messages() -> None:
    hello = _worker("worker_message_hello_home_agent.binpb").hello
    assert "home_agent" in hello.capabilities.features
    start = _control_plane("control_plane_message_session_start_home.binpb").session_start
    assert (start.agent_type, start.role) == ("claude-code", worker_pb2.SESSION_ROLE_HOME)
    assert start.directory == ""
    announce = _worker("worker_message_session_announce_home.binpb").session_announce
    assert (announce.tmux_name, announce.workspace_dir) == ("ro-home", "/home/ro-agent/projects")
    assert announce.role == worker_pb2.SESSION_ROLE_HOME
    assert announce.start_request_id == "treq_01j00000000000000000000010"

    open_ = _worker("worker_message_home_command_open.binpb").home_command
    assert open_.WhichOneof("kind") == "open"
    assert open_.home_session_id == "tsess_01j0000000000000000000home"
    assert (open_.open.agent_type, open_.open.directory) == ("codex", "~/projects/website")
    end = _worker("worker_message_home_command_end.binpb").home_command
    assert end.WhichOneof("kind") == "end"
    assert end.end.session_id == "tsess_01j00000000000000000000000"
    assert end.end.reason == "its task is done and its branch is pushed"
    status = _worker("worker_message_home_command_status.binpb").home_command
    assert status.WhichOneof("kind") == "status_of"
    assert status.status_of == "hreq_01j00000000000000000000001"

    result = worker_pb2.HomeCommandResult
    done = _control_plane("control_plane_message_home_command_result_done.binpb")
    done_result = done.home_command_result
    assert done_result.request_id == "hreq_01j00000000000000000000000"
    assert done_result.state == result.STATE_DONE
    assert done_result.session_id == "tsess_01j00000000000000000000001"
    waiting = _control_plane("control_plane_message_home_command_result_awaiting_owner.binpb")
    assert waiting.home_command_result.state == result.STATE_AWAITING_OWNER
    refused = _control_plane(
        "control_plane_message_home_command_result_refused.binpb"
    ).home_command_result
    assert (refused.state, refused.reason) == (result.STATE_REFUSED, "folder_in_use")
    assert refused.detail == "codex is already running in /home/ro-agent/projects/website"


def test_decodes_context_slot_messages() -> None:
    request_id = "creq_01j00000000000000000000000"
    digest = "b5bb9d8014a0f9b1d61e21e796d78dccdf1352f23cd32812f4850b878ae4944c"

    hello = _worker("worker_message_hello_context_slot.binpb").hello
    assert "context_slot" in hello.capabilities.features

    begin = _control_plane("control_plane_message_context_begin.binpb").context_request
    assert begin.request_id == request_id
    assert begin.WhichOneof("kind") == "begin"
    assert (begin.begin.directory, begin.begin.name) == ("~/projects/website", "spec.pdf")
    assert (begin.begin.size, begin.begin.allow_sensitive) == (2202009, True)
    chunk = _control_plane("control_plane_message_context_chunk.binpb").context_request
    assert (chunk.chunk.index, chunk.chunk.data) == (3, b"%PDF\x00\xff")
    commit = _control_plane("control_plane_message_context_commit.binpb").context_request
    assert commit.commit.sha256 == digest
    abort = _control_plane("control_plane_message_context_abort.binpb").context_request
    assert abort.WhichOneof("kind") == "abort"
    remove = _control_plane("control_plane_message_context_remove.binpb").context_request
    assert (remove.remove.directory, remove.remove.name) == ("~/projects/website", "spec.pdf")

    ready = _worker("worker_message_context_ready.binpb").context_reply
    assert (ready.request_id, ready.WhichOneof("body")) == (request_id, "ready")
    ack = _worker("worker_message_context_ack.binpb").context_reply
    assert ack.ack.next_index == 4
    stored = _worker("worker_message_context_stored.binpb").context_reply.stored
    assert stored.path == "/home/ro-agent/projects/website/.ro-context/spec-2.pdf"
    assert (stored.name, stored.size, stored.sha256) == ("spec-2.pdf", 2202009, digest)
    removed = _worker("worker_message_context_removed.binpb").context_reply
    assert removed.WhichOneof("body") == "removed"
    error = _worker("worker_message_context_error.binpb").context_reply.error
    assert error.code == worker_pb2.ContextError.CODE_SLOT_FULL
    assert error.detail == "the slot holds 200 MiB, its limit"
