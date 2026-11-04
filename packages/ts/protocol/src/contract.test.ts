import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

import { equals, fromBinary, toBinary } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { executionV1, workerV1 } from "./index";

// Golden fixtures written by the Go contract test
// (go/internal/transport/workerws/contract_test.go).
function fixture(name: string): Uint8Array {
  const path = fileURLToPath(
    new URL(`../../../../tests/contract/fixtures/worker/v1/${name}`, import.meta.url),
  );
  return new Uint8Array(readFileSync(path));
}

describe("worker protocol v1 contract", () => {
  it("decodes the golden WorkerHello written by Go", () => {
    const bytes = fixture("worker_message_hello.binpb");
    const msg = fromBinary(workerV1.WorkerMessageSchema, bytes);
    expect(msg.body.case).toBe("hello");
    if (msg.body.case !== "hello") return;
    const h = msg.body.value;
    expect(h.workerId).toBe("worker_01j00000000000000000000000");
    expect(h.supportedProtocolVersions).toEqual(["orchestrator.worker.v1"]);
    expect(h.capabilities?.resources?.cpuCount).toBe(8);
    expect(h.capabilities?.resources?.memoryBytes).toBe(17179869184n);
    expect(toBinary(workerV1.WorkerMessageSchema, msg)).toEqual(bytes);
  });

  it("decodes the golden SessionOutput written by Go", () => {
    const bytes = fixture("worker_message_session_output.binpb");
    const msg = fromBinary(workerV1.WorkerMessageSchema, bytes);
    expect(msg.body.case).toBe("sessionOutput");
    if (msg.body.case !== "sessionOutput") return;
    const o = msg.body.value;
    expect(o.sessionId).toBe("tsess_00000000000000000000000000");
    expect(o.seq).toBe(1n);
    expect(o.data).toEqual(new TextEncoder().encode("hi"));
    expect(toBinary(workerV1.WorkerMessageSchema, msg)).toEqual(bytes);
  });

  it("decodes the golden SessionAnnounce written by Go", () => {
    const bytes = fixture("worker_message_session_announce.binpb");
    const msg = fromBinary(workerV1.WorkerMessageSchema, bytes);
    expect(msg.body.case).toBe("sessionAnnounce");
    if (msg.body.case !== "sessionAnnounce") return;
    const a = msg.body.value;
    expect(a.tmuxName).toBe("ro-main");
    expect(a.workspaceDir).toBe("/srv/project");
    expect(a.agentType).toBe("claude-code");
    expect(toBinary(workerV1.WorkerMessageSchema, msg)).toEqual(bytes);
  });

  it("decodes the golden WorkerRejected{REASON_UNAUTHORIZED} written by Go", () => {
    const bytes = fixture("control_plane_message_rejected_unauthorized.binpb");
    const msg = fromBinary(workerV1.ControlPlaneMessageSchema, bytes);
    expect(msg.body.case).toBe("rejected");
    if (msg.body.case !== "rejected") return;
    expect(msg.body.value.reason).toBe(workerV1.WorkerRejected_Reason.UNAUTHORIZED);
    expect(msg.body.value.detail).toBe("hello worker_id does not match the credential");
    expect(toBinary(workerV1.ControlPlaneMessageSchema, msg)).toEqual(bytes);
  });
});

describe("supervised runs contract (orchestrator.execution.v1)", () => {
  const executionId = "exec_01j00000000000000000000000";

  function worker(name: string) {
    const bytes = fixture(name);
    const msg = fromBinary(workerV1.WorkerMessageSchema, bytes);
    // TypeScript's encoder must agree with Go's byte for byte.
    expect(toBinary(workerV1.WorkerMessageSchema, msg)).toEqual(bytes);
    return msg.body;
  }

  function controlPlane(name: string) {
    const bytes = fixture(name);
    const msg = fromBinary(workerV1.ControlPlaneMessageSchema, bytes);
    expect(toBinary(workerV1.ControlPlaneMessageSchema, msg)).toEqual(bytes);
    return msg.body;
  }

  it("decodes a hello with an instance id and managed_runs", () => {
    const body = worker("worker_message_hello_instance.binpb");
    if (body.case !== "hello") throw new Error(`body ${body.case}`);
    expect(body.value.instanceId).toBe("5f0c2a9e8b7d4c3e9a1f6b2d8c4e7a90");
    expect(body.value.capabilities?.features).toContain("managed_runs");
  });

  it("decodes WorkerRejected{REASON_ANOTHER_INSTANCE_CONNECTED}", () => {
    const body = controlPlane("control_plane_message_rejected_another_instance.binpb");
    if (body.case !== "rejected") throw new Error(`body ${body.case}`);
    expect(body.value.reason).toBe(workerV1.WorkerRejected_Reason.ANOTHER_INSTANCE_CONNECTED);
  });

  it("decodes ExecutionDispatch with a wall-clock duration", () => {
    const body = controlPlane("control_plane_message_execution_dispatch.binpb");
    if (body.case !== "executionDispatch") throw new Error(`body ${body.case}`);
    const d = body.value;
    expect(d.executionId).toBe(executionId);
    expect(d.runId).toBe("arun_01j00000000000000000000000");
    expect(d.attempt).toBe(1);
    expect(d.agentType).toBe("claude-code");
    expect(d.workspace?.repoPath).toBe("/srv/project");
    expect(d.workspace?.baseRef).toBe("main");
    expect(d.limits?.wallClockMs).toBe(1_800_000n);
    expect(d.limits?.tokenLimit).toBe(2_000_000n);
    expect(d.policy).toBe(executionV1.Policy.ASK);
    expect(d.isolation).toBe(executionV1.Isolation.RUN_USER);
  });

  it("decodes ExecutionAccepted carrying the end report", () => {
    const body = worker("worker_message_execution_accepted_ended.binpb");
    if (body.case !== "executionAccepted") throw new Error(`body ${body.case}`);
    expect(body.value.state).toBe(executionV1.ExecutionAccepted_State.ENDED);
    expect(body.value.ended?.outcome).toBe(executionV1.Outcome.LIMIT_REACHED);
    expect(body.value.instanceId).toBe("0a1b2c3d4e5f60718293a4b5c6d7e8f9");
  });

  it("decodes ExecutionRefused", () => {
    const body = worker("worker_message_execution_refused.binpb");
    if (body.case !== "executionRefused") throw new Error(`body ${body.case}`);
    expect(body.value.reason).toBe(executionV1.ExecutionRefused_Reason.LINGERING_UNAVAILABLE);
    expect(body.value.detail).toBe("isolation unavailable: enable lingering");
  });

  it("decodes a tool-call ExecutionEvent", () => {
    const body = worker("worker_message_execution_event_tool_call.binpb");
    if (body.case !== "executionEvent") throw new Error(`body ${body.case}`);
    expect(body.value.seq).toBe(3n);
    const kind = body.value.kind;
    if (kind.case !== "toolCall") throw new Error(`kind ${kind.case}`);
    expect(kind.value.kind).toBe("edit");
    expect(kind.value.status).toBe(executionV1.ToolCallStatus.IN_PROGRESS);
    expect(kind.value.paths).toEqual(["pkg/clock/clock.go"]);
  });

  it("decodes a gap ExecutionEvent and the range it covers", () => {
    const body = worker("worker_message_execution_event_gap.binpb");
    if (body.case !== "executionEvent") throw new Error(`body ${body.case}`);
    expect(body.value.seq).toBe(4n);
    const kind = body.value.kind;
    if (kind.case !== "gap") throw new Error(`kind ${kind.case}`);
    expect([kind.value.coversFrom, kind.value.coversTo]).toEqual([4n, 9n]);
  });

  it("decodes ExecutionEventsAck", () => {
    const body = controlPlane("control_plane_message_execution_events_ack.binpb");
    if (body.case !== "executionEventsAck") throw new Error(`body ${body.case}`);
    expect(body.value.lastContiguousSeq).toBe(17n);
    expect(body.value.endRecorded).toBe(true);
  });

  it("decodes ApprovalAsked and ApprovalDecision", () => {
    const asked = worker("worker_message_approval_asked.binpb");
    if (asked.case !== "approvalAsked") throw new Error(`body ${asked.case}`);
    expect(asked.value.approvalId).toBe("approval_1");
    expect(asked.value.options).toEqual([
      executionV1.Decision.ALLOW_ONCE,
      executionV1.Decision.DENY,
    ]);
    expect(asked.value.expiresAfterMs).toBe(1_800_000n);

    const decided = controlPlane("control_plane_message_approval_decision.binpb");
    if (decided.case !== "approvalDecision") throw new Error(`body ${decided.case}`);
    expect(decided.value.decision).toBe(executionV1.Decision.ALLOW_ONCE);
    expect(decided.value.decidedBy).toBe("acct_01j00000000000000000000000");
  });

  it("decodes ExecutionCancel", () => {
    const body = controlPlane("control_plane_message_execution_cancel.binpb");
    if (body.case !== "executionCancel") throw new Error(`body ${body.case}`);
    expect(body.value.executionId).toBe(executionId);
  });

  it("decodes a recovery ExecutionEnded", () => {
    const body = worker("worker_message_execution_ended.binpb");
    if (body.case !== "executionEnded") throw new Error(`body ${body.case}`);
    const e = body.value;
    expect(e.stopReason).toBe(executionV1.StopReason.WALL_CLOCK);
    expect(e.termination).toBe(executionV1.Termination.UNVERIFIED);
    expect(e.leftoverPids).toEqual([4242, 4243]);
    expect(e.usage?.totalTokens).toBe(1540n);
    expect(e.diff?.filesChanged).toBe(3);
    expect(e.diff?.sha256).toBe("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855");
    expect(e.lastSeq).toBe(17n);
    expect(e.recovery).toBe(true);
  });

  it("decodes the reconnect exchange", () => {
    const held = worker("worker_message_held_executions.binpb");
    if (held.case !== "heldExecutions") throw new Error(`body ${held.case}`);
    expect(held.value.executions.map((h) => [h.executionId, h.lastSeq])).toEqual([
      [executionId, 17n],
    ]);

    const reply = controlPlane("control_plane_message_held_executions_reply.binpb");
    if (reply.case !== "heldExecutionsReply") throw new Error(`body ${reply.case}`);
    expect(reply.value.answers.map((a) => a.action)).toEqual([
      executionV1.HeldExecutionsReply_Action.CONTINUE,
      executionV1.HeldExecutionsReply_Action.UNKNOWN,
    ]);
    expect(reply.value.answers[0]?.lastContiguousSeq).toBe(12n);
  });
});

describe("parallel terminals contract (D-035)", () => {
  const sessionId = "tsess_01j00000000000000000000000";

  function worker(name: string) {
    const bytes = fixture(name);
    const msg = fromBinary(workerV1.WorkerMessageSchema, bytes);
    expect(toBinary(workerV1.WorkerMessageSchema, msg)).toEqual(bytes);
    return msg.body;
  }

  function controlPlane(name: string) {
    const bytes = fixture(name);
    const msg = fromBinary(workerV1.ControlPlaneMessageSchema, bytes);
    expect(toBinary(workerV1.ControlPlaneMessageSchema, msg)).toEqual(bytes);
    return msg.body;
  }

  it("decodes a hello with parallel_terminals", () => {
    const body = worker("worker_message_hello_parallel.binpb");
    if (body.case !== "hello") throw new Error(`body ${body.case}`);
    expect(body.value.capabilities?.features).toContain("parallel_terminals");
    expect(body.value.capabilities?.maxTerminalSessions).toBe(4);
  });

  it("decodes an announce that replaces a session, and its assignment", () => {
    const announce = worker("worker_message_session_announce_replaces.binpb");
    if (announce.case !== "sessionAnnounce") throw new Error(`body ${announce.case}`);
    expect(announce.value.tmuxName).toBe("ro-k3f9");
    expect(announce.value.replacesSessionId).toBe(sessionId);
    expect(announce.value.startRequestId).toBe("treq_01j00000000000000000000000");

    const assigned = controlPlane("control_plane_message_session_assigned_slot.binpb");
    if (assigned.case !== "sessionAssigned") throw new Error(`body ${assigned.case}`);
    expect(assigned.value.tmuxName).toBe("ro-k3f9");
  });

  it("decodes SessionStart and SessionEnd", () => {
    const start = controlPlane("control_plane_message_session_start.binpb");
    if (start.case !== "sessionStart") throw new Error(`body ${start.case}`);
    expect(start.value.agentType).toBe("codex");
    expect(start.value.directory).toBe("~/projects/website");
    expect(start.value.replacesSessionId).toBe(sessionId);

    const end = controlPlane("control_plane_message_session_end.binpb");
    if (end.case !== "sessionEnd") throw new Error(`body ${end.case}`);
    expect(end.value.sessionId).toBe(sessionId);
  });

  it("decodes SessionCommandRefused and ProjectsReport", () => {
    const refused = worker("worker_message_session_command_refused.binpb");
    if (refused.case !== "sessionCommandRefused") throw new Error(`body ${refused.case}`);
    expect(refused.value.reason).toBe(workerV1.SessionCommandRefused_Reason.FOLDER_IN_USE);

    const report = worker("worker_message_projects_report.binpb");
    if (report.case !== "projectsReport") throw new Error(`body ${report.case}`);
    expect(report.value.root).toBe("/home/ro-agent");
    expect(report.value.projects.map((p) => [p.path, p.git])).toEqual([
      ["/home/ro-agent/projects/website", true],
      ["/home/ro-agent/notes", false],
    ]);
    expect(report.value.truncated).toBe(true);
  });
});

describe("file browser contract (D-047)", () => {
  // Go writes a message's plain fields before its oneof, so FilesReply.part
  // (6) comes before listing (3); this library writes them in number order.
  // Both are valid encodings: for a fixture with part set, the decoded
  // messages are compared instead of the bytes.
  function worker(name: string) {
    const bytes = fixture(name);
    const msg = fromBinary(workerV1.WorkerMessageSchema, bytes);
    const again = toBinary(workerV1.WorkerMessageSchema, msg);
    if (msg.body.case === "filesReply" && msg.body.value.part !== 0) {
      expect(
        equals(workerV1.WorkerMessageSchema, fromBinary(workerV1.WorkerMessageSchema, again), msg),
      ).toBe(true);
      expect(again.length).toBe(bytes.length);
    } else {
      expect(again).toEqual(bytes);
    }
    return msg.body;
  }

  function controlPlane(name: string) {
    const bytes = fixture(name);
    const msg = fromBinary(workerV1.ControlPlaneMessageSchema, bytes);
    expect(toBinary(workerV1.ControlPlaneMessageSchema, msg)).toEqual(bytes);
    return msg.body;
  }

  it("decodes a hello with file_browser", () => {
    const body = worker("worker_message_hello_file_browser.binpb");
    if (body.case !== "hello") throw new Error(`body ${body.case}`);
    expect(body.value.capabilities?.features).toContain("file_browser");
  });

  it("decodes both kinds of FilesRequest", () => {
    const list = controlPlane("control_plane_message_files_request_list.binpb");
    if (list.case !== "filesRequest") throw new Error(`body ${list.case}`);
    expect(list.value.requestId).toBe("freq_01j00000000000000000000000");
    if (list.value.kind.case !== "list") throw new Error(`kind ${list.value.kind.case}`);
    expect(list.value.kind.value.path).toBe("~/projects/website");

    const read = controlPlane("control_plane_message_files_request_read.binpb");
    if (read.case !== "filesRequest") throw new Error(`body ${read.case}`);
    if (read.value.kind.case !== "read") throw new Error(`kind ${read.value.kind.case}`);
    expect(read.value.kind.value.path).toBe("/home/ro-agent/projects/website/.env");
    expect(read.value.kind.value.allowSensitive).toBe(true);
  });

  it("decodes a listing, a file's content and an error", () => {
    const listing = worker("worker_message_files_reply_listing.binpb");
    if (listing.case !== "filesReply") throw new Error(`body ${listing.case}`);
    expect(listing.value.last).toBe(true);
    if (listing.value.body.case !== "listing") throw new Error(`reply ${listing.value.body.case}`);
    const l = listing.value.body.value;
    expect(l.git?.branch).toBe("main");
    expect([l.git?.ahead, l.git?.hasUpstream]).toEqual([1, true]);
    expect([l.root, l.parent]).toEqual(["/home/ro-agent", "/home/ro-agent/projects"]);
    expect(
      l.entries.map((e) => [
        e.name,
        e.kind,
        e.git,
        e.ignored,
        e.sensitive,
        e.outsideRoot,
        e.changedInside,
      ]),
    ).toEqual([
      [
        "node_modules",
        workerV1.DirectoryListing_Kind.DIRECTORY,
        workerV1.DirectoryListing_GitState.UNSPECIFIED,
        true,
        false,
        false,
        false,
      ],
      [
        "src",
        workerV1.DirectoryListing_Kind.DIRECTORY,
        workerV1.DirectoryListing_GitState.UNSPECIFIED,
        false,
        false,
        false,
        true,
      ],
      [
        ".env",
        workerV1.DirectoryListing_Kind.FILE,
        workerV1.DirectoryListing_GitState.UNSPECIFIED,
        true,
        true,
        false,
        false,
      ],
      [
        "caf\uFFFD.txt",
        workerV1.DirectoryListing_Kind.FILE,
        workerV1.DirectoryListing_GitState.UNSPECIFIED,
        false,
        false,
        false,
        false,
      ],
      [
        "README.md",
        workerV1.DirectoryListing_Kind.FILE,
        workerV1.DirectoryListing_GitState.MODIFIED,
        false,
        false,
        false,
        false,
      ],
      [
        "shared",
        workerV1.DirectoryListing_Kind.SYMLINK,
        workerV1.DirectoryListing_GitState.UNSPECIFIED,
        false,
        false,
        true,
        false,
      ],
    ]);
    expect(l.entries.map((e) => e.invalidName)).toEqual([false, false, false, true, false, false]);
    expect(l.entries[4]?.size).toBe(12n);

    const content = worker("worker_message_files_reply_content.binpb");
    if (content.case !== "filesReply") throw new Error(`body ${content.case}`);
    expect(content.value.requestId).toBe("freq_01j00000000000000000000003");
    if (content.value.body.case !== "content") throw new Error(`reply ${content.value.body.case}`);
    expect(content.value.body.value.size).toBe(12n);
    expect(new TextDecoder().decode(content.value.body.value.data)).toBe("hello world\n");
    expect(content.value.body.value.sha256).toBe(
      "a948904f2f0f479b8f8197694b30184b0d2ed1c1cd2a1ec0fb85d299a192a447",
    );

    const error = worker("worker_message_files_reply_error.binpb");
    if (error.case !== "filesReply") throw new Error(`body ${error.case}`);
    if (error.value.body.case !== "error") throw new Error(`reply ${error.value.body.case}`);
    expect(error.value.body.value.code).toBe(workerV1.FilesError_Code.SENSITIVE);
  });

  it("decodes a first part with every git state, a socket and an upstream", () => {
    const part = worker("worker_message_files_reply_listing_first_part.binpb");
    if (part.case !== "filesReply") throw new Error(`body ${part.case}`);
    expect(part.value.last).toBe(false);
    if (part.value.body.case !== "listing") throw new Error(`reply ${part.value.body.case}`);
    const l = part.value.body.value;
    expect([l.git?.ahead, l.git?.behind, l.git?.hasUpstream, l.git?.unavailable]).toEqual([
      1,
      3,
      true,
      false,
    ]);
    expect(l.git?.branch).toBe("feature/checkout");
    expect(l.entries.map((e) => [e.name, e.kind, e.git])).toEqual([
      [
        "assets",
        workerV1.DirectoryListing_Kind.DIRECTORY,
        workerV1.DirectoryListing_GitState.UNSPECIFIED,
      ],
      ["added.go", workerV1.DirectoryListing_Kind.FILE, workerV1.DirectoryListing_GitState.ADDED],
      [
        "conflict.txt",
        workerV1.DirectoryListing_Kind.FILE,
        workerV1.DirectoryListing_GitState.CONFLICTED,
      ],
      [
        "events.sock",
        workerV1.DirectoryListing_Kind.OTHER,
        workerV1.DirectoryListing_GitState.UNSPECIFIED,
      ],
      ["moved.md", workerV1.DirectoryListing_Kind.FILE, workerV1.DirectoryListing_GitState.RENAMED],
      [
        "new.txt",
        workerV1.DirectoryListing_Kind.FILE,
        workerV1.DirectoryListing_GitState.UNTRACKED,
      ],
    ]);
  });

  it("decodes a truncated listing, a binary file and an invalid name", () => {
    const listing = worker("worker_message_files_reply_listing_truncated.binpb");
    if (listing.case !== "filesReply") throw new Error(`body ${listing.case}`);
    if (listing.value.body.case !== "listing") throw new Error(`reply ${listing.value.body.case}`);
    expect(listing.value.last).toBe(true);
    expect(listing.value.body.value.truncated).toBe(true);
    expect(listing.value.body.value.git?.unavailable).toBe(true);

    const lastPart = worker("worker_message_files_reply_listing_last_part.binpb");
    if (lastPart.case !== "filesReply") throw new Error(`body ${lastPart.case}`);
    if (lastPart.value.body.case !== "listing")
      throw new Error(`reply ${lastPart.value.body.case}`);
    expect([lastPart.value.part, lastPart.value.last, lastPart.value.body.value.truncated]).toEqual(
      [1, true, true],
    );
    expect(lastPart.value.body.value.entries.map((e) => [e.name, e.size])).toEqual([
      ["README.md", 12n],
    ]);

    const binary = worker("worker_message_files_reply_content_binary.binpb");
    if (binary.case !== "filesReply") throw new Error(`body ${binary.case}`);
    if (binary.value.body.case !== "content") throw new Error(`reply ${binary.value.body.case}`);
    const c = binary.value.body.value;
    expect([c.binary, c.truncated, c.size, c.data.length]).toEqual([true, true, 3000000n, 0]);

    const error = worker("worker_message_files_reply_error_invalid_name.binpb");
    if (error.case !== "filesReply") throw new Error(`body ${error.case}`);
    if (error.value.body.case !== "error") throw new Error(`reply ${error.value.body.case}`);
    expect(error.value.body.value.code).toBe(workerV1.FilesError_Code.INVALID_NAME);
  });
});

describe("home agent contract (D-046)", () => {
  function worker(name: string) {
    const bytes = fixture(name);
    const msg = fromBinary(workerV1.WorkerMessageSchema, bytes);
    expect(toBinary(workerV1.WorkerMessageSchema, msg)).toEqual(bytes);
    return msg.body;
  }

  function controlPlane(name: string) {
    const bytes = fixture(name);
    const msg = fromBinary(workerV1.ControlPlaneMessageSchema, bytes);
    expect(toBinary(workerV1.ControlPlaneMessageSchema, msg)).toEqual(bytes);
    return msg.body;
  }

  it("decodes a hello with home_agent, the Home start and its announce", () => {
    const hello = worker("worker_message_hello_home_agent.binpb");
    if (hello.case !== "hello") throw new Error(`body ${hello.case}`);
    expect(hello.value.capabilities?.features).toContain("home_agent");

    const start = controlPlane("control_plane_message_session_start_home.binpb");
    if (start.case !== "sessionStart") throw new Error(`body ${start.case}`);
    expect([start.value.agentType, start.value.role, start.value.directory]).toEqual([
      "claude-code",
      workerV1.SessionRole.HOME,
      "",
    ]);

    const announce = worker("worker_message_session_announce_home.binpb");
    if (announce.case !== "sessionAnnounce") throw new Error(`body ${announce.case}`);
    expect([announce.value.tmuxName, announce.value.workspaceDir, announce.value.role]).toEqual([
      "ro-home",
      "/home/ro-agent/projects",
      workerV1.SessionRole.HOME,
    ]);
  });

  it("decodes the three kinds of HomeCommand", () => {
    const open = worker("worker_message_home_command_open.binpb");
    if (open.case !== "homeCommand") throw new Error(`body ${open.case}`);
    expect(open.value.homeSessionId).toBe("tsess_01j0000000000000000000home");
    if (open.value.kind.case !== "open") throw new Error(`kind ${open.value.kind.case}`);
    expect([open.value.kind.value.agentType, open.value.kind.value.directory]).toEqual([
      "codex",
      "~/projects/website",
    ]);

    const end = worker("worker_message_home_command_end.binpb");
    if (end.case !== "homeCommand") throw new Error(`body ${end.case}`);
    if (end.value.kind.case !== "end") throw new Error(`kind ${end.value.kind.case}`);
    expect(end.value.kind.value.sessionId).toBe("tsess_01j00000000000000000000000");
    expect(end.value.kind.value.reason).toBe("its task is done and its branch is pushed");

    const status = worker("worker_message_home_command_status.binpb");
    if (status.case !== "homeCommand") throw new Error(`body ${status.case}`);
    if (status.value.kind.case !== "statusOf") throw new Error(`kind ${status.value.kind.case}`);
    expect(status.value.kind.value).toBe("hreq_01j00000000000000000000001");
  });

  it("decodes HomeCommandResult: done, awaiting the owner, refused", () => {
    const done = controlPlane("control_plane_message_home_command_result_done.binpb");
    if (done.case !== "homeCommandResult") throw new Error(`body ${done.case}`);
    expect([done.value.state, done.value.sessionId]).toEqual([
      workerV1.HomeCommandResult_State.DONE,
      "tsess_01j00000000000000000000001",
    ]);

    const waiting = controlPlane("control_plane_message_home_command_result_awaiting_owner.binpb");
    if (waiting.case !== "homeCommandResult") throw new Error(`body ${waiting.case}`);
    expect(waiting.value.state).toBe(workerV1.HomeCommandResult_State.AWAITING_OWNER);

    const refused = controlPlane("control_plane_message_home_command_result_refused.binpb");
    if (refused.case !== "homeCommandResult") throw new Error(`body ${refused.case}`);
    expect([refused.value.state, refused.value.reason]).toEqual([
      workerV1.HomeCommandResult_State.REFUSED,
      "folder_in_use",
    ]);
  });
});

describe("context slot contract (D-069)", () => {
  const requestId = "creq_01j00000000000000000000000";
  const sha256 = "b5bb9d8014a0f9b1d61e21e796d78dccdf1352f23cd32812f4850b878ae4944c";

  function reply(name: string) {
    const bytes = fixture(name);
    const msg = fromBinary(workerV1.WorkerMessageSchema, bytes);
    expect(toBinary(workerV1.WorkerMessageSchema, msg)).toEqual(bytes);
    if (msg.body.case !== "contextReply") throw new Error(`body ${msg.body.case}`);
    expect(msg.body.value.requestId).toBe(requestId);
    return msg.body.value.body;
  }

  function request(name: string) {
    const bytes = fixture(name);
    const msg = fromBinary(workerV1.ControlPlaneMessageSchema, bytes);
    expect(toBinary(workerV1.ControlPlaneMessageSchema, msg)).toEqual(bytes);
    if (msg.body.case !== "contextRequest") throw new Error(`body ${msg.body.case}`);
    expect(msg.body.value.requestId).toBe(requestId);
    return msg.body.value.kind;
  }

  it("decodes a hello with context_slot", () => {
    const hello = fromBinary(
      workerV1.WorkerMessageSchema,
      fixture("worker_message_hello_context_slot.binpb"),
    ).body;
    if (hello.case !== "hello") throw new Error(`body ${hello.case}`);
    expect(hello.value.capabilities?.features).toContain("context_slot");
  });

  it("decodes an upload's requests and a remove", () => {
    const begin = request("control_plane_message_context_begin.binpb");
    if (begin.case !== "begin") throw new Error(`kind ${begin.case}`);
    expect([
      begin.value.directory,
      begin.value.name,
      begin.value.size,
      begin.value.allowSensitive,
    ]).toEqual(["~/projects/website", "spec.pdf", 2202009n, true]);

    const chunk = request("control_plane_message_context_chunk.binpb");
    if (chunk.case !== "chunk") throw new Error(`kind ${chunk.case}`);
    expect(chunk.value.index).toBe(3);
    expect(chunk.value.data).toEqual(new Uint8Array([0x25, 0x50, 0x44, 0x46, 0x00, 0xff]));

    const commit = request("control_plane_message_context_commit.binpb");
    if (commit.case !== "commit") throw new Error(`kind ${commit.case}`);
    expect(commit.value.sha256).toBe(sha256);

    expect(request("control_plane_message_context_abort.binpb").case).toBe("abort");

    const remove = request("control_plane_message_context_remove.binpb");
    if (remove.case !== "remove") throw new Error(`kind ${remove.case}`);
    expect([remove.value.directory, remove.value.name]).toEqual(["~/projects/website", "spec.pdf"]);
  });

  it("decodes the worker's replies", () => {
    expect(reply("worker_message_context_ready.binpb").case).toBe("ready");

    const ack = reply("worker_message_context_ack.binpb");
    if (ack.case !== "ack") throw new Error(`body ${ack.case}`);
    expect(ack.value.nextIndex).toBe(4);

    const stored = reply("worker_message_context_stored.binpb");
    if (stored.case !== "stored") throw new Error(`body ${stored.case}`);
    expect([stored.value.path, stored.value.name, stored.value.size, stored.value.sha256]).toEqual([
      "/home/ro-agent/projects/website/.ro-context/spec-2.pdf",
      "spec-2.pdf",
      2202009n,
      sha256,
    ]);

    expect(reply("worker_message_context_removed.binpb").case).toBe("removed");

    const error = reply("worker_message_context_error.binpb");
    if (error.case !== "error") throw new Error(`body ${error.case}`);
    expect([error.value.code, error.value.detail]).toEqual([
      workerV1.ContextError_Code.SLOT_FULL,
      "the slot holds 200 MiB, its limit",
    ]);
  });
});
