import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

import { describe, expect, it } from "vitest";

import { decodeServer, encodeInput, encodeResize } from "./terminal-wire";

// Golden frames written by the Go codec
// (go/internal/controlplane/terminals/wire_test.go).
function fixture(name: string): Uint8Array {
  const path = fileURLToPath(
    new URL(`../../../tests/contract/fixtures/terminal/v1/${name}`, import.meta.url),
  );
  return new Uint8Array(readFileSync(path));
}

const text = (b: Uint8Array) => new TextDecoder().decode(b);

describe("terminal wire", () => {
  it("encodes a resize as tag plus two big-endian uint16s", () => {
    expect(Array.from(encodeResize(132, 43))).toEqual([0x02, 0x00, 0x84, 0x00, 0x2b]);
  });

  it("refuses a resize the control plane would reject", () => {
    expect(() => encodeResize(0, 24)).toThrow();
    expect(() => encodeResize(80, 70000)).toThrow();
    expect(() => encodeResize(80.5, 24)).toThrow();
  });

  it("decodes an output frame and its sequence number", () => {
    const frame = new Uint8Array([0x01, 0, 0, 0, 0, 0, 0, 0, 7, 104, 105]);
    const msg = decodeServer(frame);
    expect(msg.kind).toBe("output");
    if (msg.kind !== "output") throw new Error("unreachable");
    expect(msg.seq).toBe(7n);
    expect(Array.from(msg.data)).toEqual([104, 105]);
  });

  it("marks the final snapshot frame", () => {
    expect(decodeServer(new Uint8Array([0x03, 122]))).toMatchObject({
      kind: "snapshot",
      final: true,
    });
  });

  it("decodes the worker-offline frame", () => {
    expect(decodeServer(new Uint8Array([0x05]))).toEqual({ kind: "offline" });
  });

  it("rejects an unknown tag, an empty frame and a short output frame", () => {
    expect(() => decodeServer(new Uint8Array([0x7f]))).toThrow();
    expect(() => decodeServer(new Uint8Array([]))).toThrow();
    expect(() => decodeServer(new Uint8Array([0x01, 0, 0, 0]))).toThrow();
  });

  it("rejects a status frame that is not the expected JSON", () => {
    const bad = new Uint8Array([0x04, ...new TextEncoder().encode('{"state":1}')]);
    expect(() => decodeServer(bad)).toThrow();
  });
});

describe("terminal wire matches the Go codec byte for byte", () => {
  it("decodes server_output.bin", () => {
    const msg = decodeServer(fixture("server_output.bin"));
    if (msg.kind !== "output") throw new Error(`got ${msg.kind}`);
    expect(msg.seq).toBe((1n << 40n) + 7n);
    expect(text(msg.data)).toBe("hi\r\n\x1b[0m");
  });

  it("decodes server_snapshot.bin and server_snapshot_final.bin", () => {
    const chunk = decodeServer(fixture("server_snapshot.bin"));
    if (chunk.kind !== "snapshot") throw new Error(`got ${chunk.kind}`);
    expect(chunk.final).toBe(false);
    expect(text(chunk.data)).toBe("scroll");

    const last = decodeServer(fixture("server_snapshot_final.bin"));
    if (last.kind !== "snapshot") throw new Error(`got ${last.kind}`);
    expect(last.final).toBe(true);
    expect(text(last.data)).toBe("back");
  });

  it("decodes server_status.bin", () => {
    expect(decodeServer(fixture("server_status.bin"))).toEqual({
      kind: "status",
      status: { state: "STATE_RUNNING", lastOutputUnixMs: 1760184000000 },
    });
  });

  it("decodes server_offline.bin", () => {
    expect(decodeServer(fixture("server_offline.bin"))).toEqual({ kind: "offline" });
  });

  it("encodes client_input.bin", () => {
    const typed = new TextEncoder().encode("ls\r\x03");
    expect(Array.from(encodeInput(typed))).toEqual(Array.from(fixture("client_input.bin")));
  });

  it("encodes client_resize.bin", () => {
    expect(Array.from(encodeResize(132, 43))).toEqual(Array.from(fixture("client_resize.bin")));
  });
});
