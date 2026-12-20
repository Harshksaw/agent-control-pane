import type { DirectoryListing, FileEntry } from "@ro/api-client";
import { describe, expect, it } from "vitest";

import {
  MAX_FILE_BYTES,
  NOT_SUPPORTED_TEXT,
  OFFLINE_TEXT,
  PROXY_TOO_LARGE_TEXT,
  SLOT_MAX_BYTES,
  SLOT_MAX_FILES,
  TIMEOUT_TEXT,
  canRetry,
  hasPendingUpload,
  insertText,
  isPartFile,
  isSensitiveName,
  namePastedFiles,
  preflight,
  progressText,
  readUploadAnswer,
  removeProblemText,
  slotBlock,
  slotFiles,
  slotFolder,
  slotPath,
  slotUsage,
  storedAs,
  uploadProblemText,
} from "./context-slot";

const SHOP = "/home/me/projects/shop-api";

function file(name: string, size = 10, kind: FileEntry["kind"] = "file"): FileEntry {
  return {
    name,
    path: `${SHOP}/.ro-context/${name}`,
    kind,
    size,
    modified_at: "2026-11-06T10:00:00Z",
    git: null,
    ignored: true,
    sensitive: false,
    outside_root: false,
    changed_inside: false,
    invalid_name: false,
  } as FileEntry;
}

describe("slotPath and slotFolder", () => {
  it("puts the slot in the project", () => {
    expect(slotPath(SHOP)).toBe(`${SHOP}/.ro-context`);
    expect(slotPath(`${SHOP}/`)).toBe(`${SHOP}/.ro-context`);
  });

  it("follows the selected tab, never the Home tab or no folder", () => {
    const session = { workspace_dir: SHOP };
    expect(slotFolder({ slot: "main", directory: "", session })).toBe(SHOP);
    expect(slotFolder({ slot: "agent-2", directory: "/x/new", session: null })).toBe("/x/new");
    expect(
      slotFolder({
        slot: "home",
        directory: "/home/me/projects",
        session: { workspace_dir: "/home/me/projects" },
      }),
    ).toBeNull();
    expect(slotFolder({ slot: "main", directory: "", session: null })).toBeNull();
    expect(slotFolder(null)).toBeNull();
  });
});

describe("slotFiles", () => {
  it("hides the worker's .gitignore, part files and anything not a file", () => {
    const listing = {
      path: `${SHOP}/.ro-context`,
      root: "/home/me/projects",
      parent: SHOP,
      git: null,
      truncated: false,
      entries: [
        file(".gitignore"),
        file(".upload-a1b2.part"),
        file(".UPLOAD-c3d4.PART"),
        file("movie.part", 50),
        file("spec.pdf", 2048),
        file("sub", 0, "directory"),
        file("link", 0, "symlink"),
        { ...file("bad"), path: null },
        file("shot.png", 300),
      ],
    } as DirectoryListing;
    // Only the worker's own part files are hidden: movie.part is the owner's.
    expect(slotFiles(listing).map((f) => f.name)).toEqual(["movie.part", "spec.pdf", "shot.png"]);
    expect(isPartFile(".upload-x.part")).toBe(true);
    expect(isPartFile("movie.part")).toBe(false);
    expect(slotFiles(undefined)).toEqual([]);
  });

  it("counts as the worker's checkRoom: every entry but .gitignore and part files, and every file's bytes", () => {
    expect(slotUsage([file("a", 5), file("b", 7)])).toEqual({ count: 2, bytes: 12, partBytes: 0 });
    expect(
      slotUsage(
        [
          file(".gitignore", 2),
          file(".upload-1.part", 1000),
          file("sub", 0, "directory"),
          file("link", 0, "symlink"),
          { ...file("bad", 3), path: null },
          file("a", 5),
        ],
        Date.parse("2026-11-06T10:30:00Z"),
      ),
    ).toEqual({ count: 4, bytes: 1008, partBytes: 1000 });
  });

  it("leaves out part files the worker sweeps before it counts", () => {
    const now = Date.parse("2026-11-06T12:00:00Z");
    const old = {
      ...file(".upload-old.part", 190 * 1024 * 1024),
      modified_at: "2026-11-06T10:00:00Z",
    };
    const fresh = { ...file(".upload-new.part", 5), modified_at: "2026-11-06T11:30:00Z" };
    expect(slotUsage([old, fresh, file("a", 1)], now)).toEqual({
      count: 1,
      bytes: 6,
      partBytes: 5,
    });
    expect(preflight({ name: "b", size: 20 * 1024 * 1024 }, slotUsage([old], now))).toBeNull();
  });
});

describe("isSensitiveName", () => {
  it("matches the worker's list, ignoring case and any folder", () => {
    for (const name of [
      ".env",
      ".env.local",
      "server.PEM",
      "tls.key",
      "id_rsa",
      "id_ed25519.pub",
      ".netrc",
      "credentials",
      "Credentials.json",
      "hosts.yml",
      "C:\\keys\\a.p12",
      "../x/.git-credentials",
    ]) {
      expect(isSensitiveName(name), name).toBe(true);
    }
    // As the worker's cleanName judges them: trailing and leading dots and spaces, and the cleaned name.
    for (const name of [".env ", ".env.", "  id_rsa", "credentials..", "a\u0007.pem"]) {
      expect(isSensitiveName(name), JSON.stringify(name)).toBe(true);
    }
    // Mapped as the worker maps: a superscript digit is not Nd, an invisible letter is "_".
    expect(isSensitiveName("id\u00b2rsa")).toBe(true);
    expect(isSensitiveName("id\u034frsa")).toBe(true);
    expect(isSensitiveName("id1rsa")).toBe(false);
    // The worker stores " .env" as "env", which it does not ask about either.
    expect(isSensitiveName(" .env")).toBe(false);
    for (const name of [
      "spec.pdf",
      "env",
      "my.env",
      "keyboard.png",
      "rsa.txt",
      "credentials.txt",
      "pem",
    ]) {
      expect(isSensitiveName(name), name).toBe(false);
    }
  });
});

describe("storedAs", () => {
  it("matches the name the worker stores, or its numbered form", () => {
    expect(storedAs("notes.md", "notes.md")).toBe(true);
    expect(storedAs("notes-2.md", "notes.md")).toBe(true);
    expect(storedAs("notes-12.md", "notes.md")).toBe(true);
    expect(storedAs("notes-x.md", "notes.md")).toBe(false);
    expect(storedAs("notes-2.txt", "notes.md")).toBe(false);
    expect(storedAs("other.md", "notes.md")).toBe(false);
  });

  it("cleans the name as the worker's cleanName does", () => {
    expect(storedAs("Report _1_.pdf", "Report (1).pdf")).toBe(true);
    expect(storedAs("Report (1).pdf", "Report (1).pdf")).toBe(false);
    expect(storedAs("a_b.txt", "a+b.txt")).toBe(true);
    expect(storedAs("notes_ v2.md", "notes, v2.md")).toBe(true);
    // macOS screenshots put U+202F before PM.
    expect(storedAs("Shot at 3.04.05_PM.png", "Shot at 3.04.05\u202fPM.png")).toBe(true);
    expect(storedAs("env", " .env")).toBe(true);
    expect(storedAs("file.txt", "dir/file.txt")).toBe(true);
    expect(storedAs("x", "...")).toBe(false);
  });

  it("caps long names at 200 bytes, keeping the extension and whole characters", () => {
    expect(storedAs(`${"a".repeat(196)}.txt`, `${"a".repeat(250)}.txt`)).toBe(true);
    expect(storedAs(`${"a".repeat(196)}-2.txt`, `${"a".repeat(250)}.txt`)).toBe(true);
    // "é" is two bytes: 197 would cut one in half.
    expect(storedAs(`${"é".repeat(98)}.md`, `${"é".repeat(150)}.md`)).toBe(true);
  });
});

describe("preflight", () => {
  it("refuses what the worker would, before sending", () => {
    const none = { count: 0, bytes: 0 };
    expect(preflight({ name: "a", size: MAX_FILE_BYTES }, none)).toBeNull();
    expect(preflight({ name: "a", size: MAX_FILE_BYTES + 1 }, none)).toBe("too_large");
    expect(preflight({ name: "a", size: 1 }, { count: 1, bytes: SLOT_MAX_BYTES })).toBe(
      "slot_full",
    );
    expect(preflight({ name: "a", size: 1 }, { count: 1, bytes: SLOT_MAX_BYTES - 1 })).toBeNull();
    expect(preflight({ name: "a", size: 1 }, { count: SLOT_MAX_FILES, bytes: 0 })).toBe(
      "slot_full",
    );
    expect(preflight({ name: "a", size: 1 }, { count: SLOT_MAX_FILES - 1, bytes: 0 })).toBeNull();
  });
});

describe("slotBlock", () => {
  it("says why nothing can be added", () => {
    expect(slotBlock({ status: "offline", context_slot: null, file_browser: true })).toEqual({
      code: "worker_offline",
      text: OFFLINE_TEXT,
    });
    expect(slotBlock({ status: "online", context_slot: false, file_browser: true })).toEqual({
      code: "not_supported",
      text: NOT_SUPPORTED_TEXT,
    });
    // No file browser, so nothing to list the slot with: asked nothing.
    expect(slotBlock({ status: "online", context_slot: null, file_browser: false })).toEqual({
      code: "not_supported",
      text: NOT_SUPPORTED_TEXT,
    });
    expect(slotBlock({ status: "online", context_slot: true, file_browser: true })).toBeNull();
    // Unknown: the control plane answers not_supported if it must.
    expect(slotBlock({ status: "online", context_slot: null, file_browser: true })).toBeNull();
  });
});

describe("insertText", () => {
  it("is the path from the tab's folder, quoted only when it must be, and never ends a line", () => {
    expect(insertText("spec.pdf")).toBe(".ro-context/spec.pdf");
    expect(insertText("spec-2.pdf")).toBe(".ro-context/spec-2.pdf");
    // Single quotes: a shell expands nothing inside them, not $, ` or an interactive shell's !.
    expect(insertText("café notes.md")).toBe("'.ro-context/café notes.md'");
    expect(insertText('a"$`\\b!')).toBe("'.ro-context/a\"$`\\b!'");
    expect(insertText("it's")).toBe("'.ro-context/it'\\''s'");
    for (const name of ["x\r", "y\n", "a\u001b[2Jb", "c\u009bd"]) {
      expect(insertText(name), JSON.stringify(name)).not.toMatch(/[\u0000-\u001f\u007f-\u009f]/u);
    }
    expect(insertText("x\r")).toBe(".ro-context/x_");
  });
});

describe("readUploadAnswer", () => {
  const stored = {
    path: `${SHOP}/.ro-context/spec.pdf`,
    relative_path: ".ro-context/spec.pdf",
    name: "spec.pdf",
    size: 3,
    sha256: "ab",
  };

  it("reads a 201, a problem, a proxy's 413 and a dropped connection", () => {
    expect(readUploadAnswer(201, "application/json", JSON.stringify(stored))).toEqual({
      kind: "stored",
      file: stored,
    });
    expect(
      readUploadAnswer(
        409,
        "application/problem+json",
        JSON.stringify({ code: "slot_full", detail: "full" }),
      ),
    ).toEqual({ kind: "problem", status: 409, code: "slot_full", detail: "full" });
    expect(readUploadAnswer(413, "text/html", "<html>413</html>")).toEqual({
      kind: "problem",
      status: 413,
      code: "proxy_too_large",
    });
    expect(
      readUploadAnswer(413, "application/problem+json", JSON.stringify({ code: "too_large" })),
    ).toMatchObject({ code: "too_large" });
    expect(readUploadAnswer(500, "text/plain", "oops")).toEqual({
      kind: "problem",
      status: 500,
      code: "http",
    });
    expect(readUploadAnswer(0, null, "")).toEqual({ kind: "network" });
    // A 201 that is not a file: stored, by the status, so no retry is offered.
    expect(readUploadAnswer(201, "application/json", "{}")).toEqual({
      kind: "problem",
      status: 201,
      code: "unknown_outcome",
    });
    expect(readUploadAnswer(504, "text/html", "<html>gateway</html>")).toMatchObject({
      code: "unknown_outcome",
    });
    expect(readUploadAnswer(502, "text/html", "")).toMatchObject({ code: "unknown_outcome" });
    // The control plane's 401 has no code.
    expect(
      readUploadAnswer(401, "application/problem+json", JSON.stringify({ status: 401 })),
    ).toMatchObject({ code: "signed_out" });
  });
});

describe("uploadProblemText and canRetry", () => {
  it("has words for every code the API names", () => {
    for (const code of [
      "not_found",
      "worker_offline",
      "not_supported",
      "busy",
      "slot_full",
      "length_required",
      "too_large",
      "invalid_path",
      "outside_root",
      "not_a_directory",
      "invalid_name",
      "permission_denied",
      "incomplete_body",
      "worker_error",
      "no_space",
      "worker_timeout",
      "proxy_too_large",
      "network",
    ]) {
      expect(uploadProblemText(code, 400).text, code).not.toMatch(/HTTP/);
    }
    expect(uploadProblemText("proxy_too_large", 413).text).toBe(PROXY_TOO_LARGE_TEXT);
    expect(uploadProblemText("weird", 418).text).toBe("The file was not stored (HTTP 418).");
    expect(uploadProblemText("worker_error", 502, "disk said no").detail).toBe("disk said no");
    expect(uploadProblemText("busy", 409, "who").detail).toBeUndefined();
  });

  it("offers no plain retry after a timeout, which could make a second copy", () => {
    expect(uploadProblemText("worker_timeout", 504).text).toBe(TIMEOUT_TEXT);
    expect(canRetry("worker_timeout")).toBe(false);
    expect(canRetry("unknown_outcome")).toBe(false);
    expect(canRetry("signed_out")).toBe(false);
    expect(canRetry("slot_full")).toBe(false);
    expect(canRetry("network")).toBe(true);
    expect(canRetry("busy")).toBe(true);
  });
});

describe("removeProblemText", () => {
  it("speaks of deleting, not storing", () => {
    expect(removeProblemText("permission_denied", 403)).toBe(
      "The worker's user is not allowed to write in this folder.",
    );
    expect(removeProblemText("weird", 418)).toBe("The file was not deleted (HTTP 418).");
    expect(removeProblemText("worker_timeout", 504)).toBe("The file was not deleted (HTTP 504).");
    expect(removeProblemText("http", 401)).toMatch(/signed out/);
    expect(removeProblemText("network", 0)).toMatch(/control plane/);
    expect(removeProblemText("worker_offline", 409)).toBe(
      "This machine is offline. Delete the file when it reconnects.",
    );
  });
});

describe("progressText", () => {
  it("rounds down and stops at 100%", () => {
    expect(progressText(0, 10)).toBe("0%");
    expect(progressText(999, 1000)).toBe("99%");
    expect(progressText(20, 10)).toBe("100%");
    expect(progressText(5, 0)).toBe("");
  });
});

describe("namePastedFiles", () => {
  it("names unnamed screenshots and leaves named files alone", () => {
    const shot = new File(["a"], "image.png", { type: "image/png" });
    const blank = new File(["b"], "", { type: "image/png" });
    const named = new File(["c"], "diagram.png", { type: "image/png" });
    const text = new File(["d"], "image.png", { type: "text/plain" });
    expect(namePastedFiles([shot, blank, named, text], 42).map((f) => f.name)).toEqual([
      "pasted-42.png",
      "pasted-42-2.png",
      "diagram.png",
      "image.png",
    ]);
  });
});

describe("hasPendingUpload", () => {
  it("counts queued, uploading and asking, not finished ones", () => {
    expect(hasPendingUpload([])).toBe(false);
    expect(
      hasPendingUpload([{ state: "stored" }, { state: "failed" }, { state: "cancelled" }]),
    ).toBe(false);
    for (const state of ["queued", "uploading", "confirm"]) {
      expect(hasPendingUpload([{ state: "stored" }, { state }])).toBe(true);
    }
  });
});
