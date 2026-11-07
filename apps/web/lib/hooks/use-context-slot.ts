"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, type ContextFile, type FileEntry } from "@ro/api-client";

import { api } from "../api";
import {
  BUSY_RETRY_MS,
  DROPPED_TEXT,
  NOT_SUPPORTED_TEXT,
  OFFLINE_TEXT,
  type SlotUsage,
  type UploadResult,
  canRetry,
  isSensitiveName,
  preflight,
  removeProblemText,
  slotFiles,
  slotPath,
  slotUsage,
  uploadProblemText,
} from "../context-slot";
import { uploadContextFile } from "../context-upload";
import { filesProblem } from "../file-browser";

/** One folder's slot as this page last listed it. */
export interface SlotList {
  status: "loading" | "loaded" | "error";
  /** The slot's files; empty until listed, and for a slot that does not exist yet. */
  files: FileEntry[];
  /** What its caps count: more than the files shown, as the worker counts. */
  usage: SlotUsage;
  problem?: { code: string; text: string } | undefined;
}

export type UploadState = "confirm" | "queued" | "uploading" | "stored" | "failed" | "cancelled";

/** One file the owner added, from choosing it to its outcome. */
export interface Upload {
  id: number;
  /** The project folder it goes to. */
  folder: string;
  file: File;
  size: number;
  /** Bytes sent so far. */
  loaded: number;
  state: UploadState;
  /** The owner said yes to a sensitive name. */
  allowSensitive: boolean;
  /** Whether a busy answer was already tried again. */
  busyRetried: boolean;
  code?: string | undefined;
  text?: string | undefined;
  detail?: string | undefined;
  retry: boolean;
  /** Chosen with +: only such an upload may move the focus to its Insert. */
  fromPicker: boolean;
  stored?: ContextFile | undefined;
}

export interface ContextSlot {
  /** Slots by project folder. Memory only. */
  lists: Readonly<Record<string, SlotList>>;
  /** Every upload of this visit, oldest first; one is sent at a time. */
  uploads: readonly Upload[];
  /** The file stored last, so its row can be marked; at is Date.now() then. */
  justStored: { folder: string; name: string; seq: number; at: number; fromPicker: boolean } | null;
  /**
   * Whether this upload may still move the focus to its Insert: true once
   * per stored file, so a remount long after does not take it again.
   */
  claimFocus: (seq: number) => boolean;
  refresh: (folder: string) => Promise<void>;
  /** Adds files; fromPicker when they came from the + button's picker. */
  add: (folder: string, files: File[], opts?: { fromPicker?: boolean }) => void;
  /** The owner's answer to a sensitive name. */
  confirm: (id: number, yes: boolean) => void;
  cancel: (id: number) => void;
  retry: (id: number) => void;
  dismiss: (id: number) => void;
  /** Deletes a file from a slot; rejects with the words to show. */
  remove: (folder: string, name: string) => Promise<void>;
}

const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));
const EMPTY: SlotUsage = { count: 0, bytes: 0, partBytes: 0 };

/**
 * The context slot's state for the workspace page (D-069, spec §4.6): each
 * project folder's files and the uploads of this visit. Files go one after
 * another; a busy worker is asked once more after a second.
 */
export function useContextSlot(workerId: string): ContextSlot {
  const [lists, setLists] = useState<Record<string, SlotList>>({});
  const [uploads, setUploads] = useState<Upload[]>([]);
  const [justStored, setJustStored] = useState<ContextSlot["justStored"]>(null);

  const latest = useRef({ lists, uploads });
  useEffect(() => {
    latest.current = { lists, uploads };
  }, [lists, uploads]);
  const seq = useRef(new Map<string, number>());
  const nextId = useRef(1);
  const storedSeq = useRef(0);
  const aborts = useRef(new Map<number, AbortController>());
  const sending = useRef(false);

  const refresh = useCallback(
    async (folder: string) => {
      const n = (seq.current.get(folder) ?? 0) + 1;
      seq.current.set(folder, n);
      setLists((l) => ({
        ...l,
        [folder]: {
          status: "loading",
          files: l[folder]?.files ?? [],
          usage: l[folder]?.usage ?? EMPTY,
        },
      }));
      try {
        const listing = await api.listFiles(workerId, slotPath(folder));
        if (seq.current.get(folder) !== n) return;
        setLists((l) => ({
          ...l,
          [folder]: {
            status: "loaded",
            files: slotFiles(listing),
            usage: slotUsage(listing.entries),
          },
        }));
      } catch (err) {
        if (seq.current.get(folder) !== n) return;
        const problem = filesProblem(err);
        // No slot yet: nothing has been added to this project.
        if (problem.code === "not_found") {
          setLists((l) => ({ ...l, [folder]: { status: "loaded", files: [], usage: EMPTY } }));
          return;
        }
        setLists((l) => ({
          ...l,
          [folder]: {
            status: "error",
            files: l[folder]?.files ?? [],
            usage: l[folder]?.usage ?? EMPTY,
            problem: { code: problem.code, text: problem.text },
          },
        }));
      }
    },
    [workerId],
  );

  const patch = useCallback((id: number, change: Partial<Upload>) => {
    setUploads((us) => us.map((u) => (u.id === id ? { ...u, ...change } : u)));
  }, []);

  const failWith = useCallback(
    (id: number, code: string, status: number, detail?: string) => {
      const words = uploadProblemText(code, status, detail);
      patch(id, {
        state: "failed",
        code,
        text: words.text,
        detail: words.detail,
        retry: canRetry(code),
      });
    },
    [patch],
  );

  // A dropped connection: refused or cut off. The worker's state says which
  // it may have been; otherwise say both.
  const explainDropped = useCallback(
    async (id: number, folder: string, signal: AbortSignal) => {
      void refresh(folder);
      let text = DROPPED_TEXT;
      let code = "network";
      try {
        const w = await api.getWorker(workerId, { signal });
        if (w.status !== "online") {
          text = OFFLINE_TEXT;
          code = "worker_offline";
        } else if (w.context_slot === false) {
          text = NOT_SUPPORTED_TEXT;
          code = "not_supported";
        }
      } catch {
        // The control plane is unreachable too: the dropped sentence stands.
      }
      // Cancelled while the worker was asked about: the owner's word wins.
      if (signal.aborted) {
        patch(id, { state: "cancelled" });
        return;
      }
      patch(id, { state: "failed", code, text, detail: undefined, retry: canRetry(code) });
    },
    [patch, refresh, workerId],
  );

  const send = useCallback(
    async (u: Upload) => {
      const controller = new AbortController();
      aborts.current.set(u.id, controller);
      patch(u.id, {
        state: "uploading",
        loaded: 0,
        code: undefined,
        text: undefined,
        detail: undefined,
      });
      const url = api.contextUploadUrl(workerId, {
        directory: u.folder,
        name: u.file.name,
        allowSensitive: u.allowSensitive,
      });
      let result: UploadResult = await uploadContextFile(url, u.file, {
        signal: controller.signal,
        onProgress: (loaded) => patch(u.id, { loaded }),
      });
      if (result.kind === "problem" && result.code === "busy" && !u.busyRetried) {
        patch(u.id, { busyRetried: true });
        await wait(BUSY_RETRY_MS);
        if (!controller.signal.aborted) {
          patch(u.id, { loaded: 0 });
          result = await uploadContextFile(url, u.file, {
            signal: controller.signal,
            onProgress: (loaded) => patch(u.id, { loaded }),
          });
        } else {
          result = { kind: "aborted" };
        }
      }
      switch (result.kind) {
        case "stored":
          aborts.current.delete(u.id);
          patch(u.id, { state: "stored", loaded: u.size, stored: result.file });
          storedSeq.current += 1;
          setJustStored({
            folder: u.folder,
            name: result.file.name,
            seq: storedSeq.current,
            at: Date.now(),
            fromPicker: u.fromPicker,
          });
          await refresh(u.folder);
          return;
        case "aborted":
          aborts.current.delete(u.id);
          patch(u.id, { state: "cancelled" });
          return;
        case "network":
          // Cancel still works, and the queue waits, while the worker is asked about.
          await explainDropped(u.id, u.folder, controller.signal);
          aborts.current.delete(u.id);
          return;
        case "problem":
          aborts.current.delete(u.id);
          if (result.code === "confirm_sensitive" && !u.allowSensitive) {
            // The worker's list said so where this page's did not: ask now.
            patch(u.id, { state: "confirm", loaded: 0 });
            return;
          }
          if (result.code === "worker_timeout" || result.code === "unknown_outcome")
            void refresh(u.folder);
          failWith(u.id, result.code, result.status, result.detail);
          return;
      }
    },
    [explainDropped, failWith, patch, refresh, workerId],
  );

  // One upload at a time, oldest first.
  useEffect(() => {
    if (sending.current || !uploads.some((u) => u.state === "queued")) return;
    const kick = setTimeout(() => {
      // Cancelled since, or another already started: look again.
      const next = latest.current.uploads.find((u) => u.state === "queued");
      if (sending.current || !next) return;
      sending.current = true;
      void send(next).finally(() => {
        sending.current = false;
        // Wake the effect for the next one.
        setUploads((us) => [...us]);
      });
    }, 0);
    return () => clearTimeout(kick);
  }, [uploads, send]);

  const add = useCallback((folder: string, files: File[], opts?: { fromPicker?: boolean }) => {
    if (files.length === 0) return;
    // What the slot holds plus what is on its way there.
    const known = latest.current.lists[folder]?.usage ?? EMPTY;
    const pending = latest.current.uploads.filter(
      (u) =>
        u.folder === folder &&
        (u.state === "queued" || u.state === "uploading" || u.state === "confirm"),
    );
    // A part file listed while its upload is in flight is counted in full as
    // pending already.
    const inFlight = pending.some((u) => u.state === "uploading");
    const usage: SlotUsage = {
      count: known.count + pending.length,
      bytes:
        known.bytes -
        (inFlight ? known.partBytes : 0) +
        pending.reduce((sum, u) => sum + u.size, 0),
      partBytes: 0,
    };
    const added: Upload[] = [];
    for (const file of files) {
      const id = nextId.current++;
      const base: Upload = {
        id,
        folder,
        file,
        size: file.size,
        loaded: 0,
        state: "queued",
        allowSensitive: false,
        busyRetried: false,
        retry: false,
        fromPicker: opts?.fromPicker === true,
      };
      const refused = preflight(file, usage);
      if (refused) {
        const words = uploadProblemText(refused, 0);
        added.push({ ...base, state: "failed", code: refused, text: words.text, retry: false });
        continue;
      }
      usage.count += 1;
      usage.bytes += file.size;
      added.push(isSensitiveName(file.name) ? { ...base, state: "confirm" } : base);
    }
    setUploads((us) => [
      ...us.filter((u) => u.state !== "stored" && u.state !== "cancelled"),
      ...added,
    ]);
  }, []);

  const confirm = useCallback((id: number, yes: boolean) => {
    setUploads((us) =>
      us.map((u) =>
        u.id !== id || u.state !== "confirm"
          ? u
          : yes
            ? { ...u, state: "queued", allowSensitive: true }
            : { ...u, state: "cancelled" },
      ),
    );
  }, []);

  const cancel = useCallback((id: number) => {
    const controller = aborts.current.get(id);
    if (controller) {
      controller.abort();
      return;
    }
    setUploads((us) =>
      us.map((u) =>
        u.id === id && (u.state === "queued" || u.state === "confirm")
          ? { ...u, state: "cancelled" }
          : u,
      ),
    );
  }, []);

  const retry = useCallback((id: number) => {
    setUploads((us) =>
      us.map((u) =>
        u.id === id && u.state === "failed" && u.retry
          ? {
              ...u,
              state: "queued",
              loaded: 0,
              busyRetried: false,
              code: undefined,
              text: undefined,
              detail: undefined,
            }
          : u,
      ),
    );
  }, []);

  const dismiss = useCallback((id: number) => {
    setUploads((us) => us.filter((u) => u.id !== id));
  }, []);

  const remove = useCallback(
    async (folder: string, name: string) => {
      try {
        await api.removeContextFile(workerId, { directory: folder, name });
      } catch (err) {
        if (err instanceof ApiError && err.problem?.code === "not_found") {
          // Gone already: the list catches up below.
        } else {
          const code = err instanceof ApiError ? (err.problem?.code ?? "http") : "network";
          const status = err instanceof ApiError ? err.status : 0;
          void refresh(folder);
          throw new Error(removeProblemText(code, status));
        }
      }
      await refresh(folder);
    },
    [refresh, workerId],
  );

  // A page that goes away stops its uploads.
  useEffect(() => {
    const controllers = aborts.current;
    return () => controllers.forEach((c) => c.abort());
  }, []);

  const claimed = useRef(new Set<number>());
  const claimFocus = useCallback((n: number) => {
    if (claimed.current.has(n)) return false;
    claimed.current.add(n);
    return true;
  }, []);

  return {
    lists,
    uploads,
    justStored,
    claimFocus,
    refresh,
    add,
    confirm,
    cancel,
    retry,
    dismiss,
    remove,
  };
}
