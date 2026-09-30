import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

import { fromBinary, toBinary } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { workerV1 } from "./index";

// Golden fixture written by the Go contract test (tests/contract/README.md).
const fixture = fileURLToPath(
  new URL(
    "../../../../tests/contract/fixtures/worker/v1/worker_message_hello.binpb",
    import.meta.url,
  ),
);

describe("worker protocol v1 contract", () => {
  it("decodes the golden WorkerHello written by Go", () => {
    const bytes = new Uint8Array(readFileSync(fixture));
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
});
