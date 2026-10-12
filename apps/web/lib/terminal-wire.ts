// The browser stream's binary frames: a one-byte tag, then a payload.
// Terminal bytes travel as they are, with no encoding and no parsing. This
// mirrors go/internal/controlplane/terminals/wire.go; the Go-written fixtures
// in tests/contract/fixtures/terminal/v1 keep the two in step.
//
// Control plane to browser:
//
//   0x01 output          seq (8 bytes, big-endian uint64), then the bytes
//   0x02 snapshot chunk  the bytes; more chunks follow
//   0x03 snapshot final  the bytes; the last chunk of this snapshot
//   0x04 status          UTF-8 JSON {"state": "...", "lastOutputUnixMs": n}
//   0x05 worker offline  no payload
//
// Browser to control plane:
//
//   0x01 input   the raw bytes typed, control characters included
//   0x02 resize  cols, rows (2 bytes each, big-endian uint16); 5 bytes in all

const TAG_OUTPUT = 0x01;
const TAG_SNAPSHOT = 0x02;
const TAG_SNAPSHOT_FINAL = 0x03;
const TAG_STATUS = 0x04;
const TAG_OFFLINE = 0x05;

const TAG_INPUT = 0x01;
const TAG_RESIZE = 0x02;

const OUTPUT_HEADER_LEN = 1 + 8;
const MAX_DIMENSION = 0xffff;

/** The session's state as the worker reports it, e.g. "STATE_RUNNING". */
export interface SessionStatus {
  state: string;
  /** Unix milliseconds of the last output; 0 means no output yet. */
  lastOutputUnixMs: number;
}

export type ServerMsg =
  | { kind: "output"; seq: bigint; data: Uint8Array }
  | { kind: "snapshot"; data: Uint8Array; final: boolean }
  | { kind: "status"; status: SessionStatus }
  | { kind: "offline" };

/** Frames bytes the user typed. */
export function encodeInput(data: Uint8Array): Uint8Array {
  const f = new Uint8Array(1 + data.length);
  f[0] = TAG_INPUT;
  f.set(data, 1);
  return f;
}

/**
 * Frames a terminal size. Throws for a size the control plane would refuse:
 * zero, fractional, or wider than a uint16.
 */
export function encodeResize(cols: number, rows: number): Uint8Array {
  for (const n of [cols, rows]) {
    if (!Number.isInteger(n) || n < 1 || n > MAX_DIMENSION) {
      throw new RangeError(`terminal-wire: bad resize ${cols}x${rows}`);
    }
  }
  const f = new Uint8Array(5);
  const v = new DataView(f.buffer);
  v.setUint8(0, TAG_RESIZE);
  v.setUint16(1, cols);
  v.setUint16(3, rows);
  return f;
}

/** Reads one control-plane frame. Payloads alias the frame. */
export function decodeServer(frame: Uint8Array): ServerMsg {
  if (frame.length === 0) throw new Error("terminal-wire: empty frame");
  const payload = frame.subarray(1);
  switch (frame[0]) {
    case TAG_OUTPUT: {
      if (frame.length < OUTPUT_HEADER_LEN) {
        throw new Error(`terminal-wire: output frame is ${frame.length} bytes`);
      }
      const seq = new DataView(frame.buffer, frame.byteOffset, OUTPUT_HEADER_LEN).getBigUint64(1);
      return { kind: "output", seq, data: frame.subarray(OUTPUT_HEADER_LEN) };
    }
    case TAG_SNAPSHOT:
      return { kind: "snapshot", data: payload, final: false };
    case TAG_SNAPSHOT_FINAL:
      return { kind: "snapshot", data: payload, final: true };
    case TAG_STATUS:
      return { kind: "status", status: parseStatus(payload) };
    case TAG_OFFLINE:
      return { kind: "offline" };
    default:
      throw new Error(`terminal-wire: unknown tag 0x${frame[0]?.toString(16)}`);
  }
}

function parseStatus(payload: Uint8Array): SessionStatus {
  const j: unknown = JSON.parse(new TextDecoder().decode(payload));
  if (
    typeof j !== "object" ||
    j === null ||
    typeof (j as SessionStatus).state !== "string" ||
    typeof (j as SessionStatus).lastOutputUnixMs !== "number"
  ) {
    throw new Error("terminal-wire: malformed status");
  }
  const { state, lastOutputUnixMs } = j as SessionStatus;
  return { state, lastOutputUnixMs };
}
