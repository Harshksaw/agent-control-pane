import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

import { fromBinary, toBinary } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { workerV1 } from "./index";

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
