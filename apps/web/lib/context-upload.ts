import { type UploadResult, readUploadAnswer } from "./context-slot";

/**
 * Sends one file to a context slot's upload URL (api.contextUploadUrl). It
 * uses XMLHttpRequest, since fetch reports no upload progress, and sends the
 * File itself, so a 50 MiB file is never read into the page's memory (spec
 * §4.6). It never rejects: aborting answers { kind: "aborted" }, and a
 * connection that closed with no answer { kind: "network" }.
 */
export function uploadContextFile(
  url: string,
  file: Blob,
  opts: { onProgress?: (loaded: number, total: number) => void; signal?: AbortSignal } = {},
): Promise<UploadResult> {
  return new Promise((resolve) => {
    if (opts.signal?.aborted) {
      resolve({ kind: "aborted" });
      return;
    }
    const xhr = new XMLHttpRequest();
    let done = false;
    const finish = (r: UploadResult) => {
      if (done) return;
      done = true;
      opts.signal?.removeEventListener("abort", onAbort);
      resolve(r);
    };
    const onAbort = () => {
      xhr.abort();
      finish({ kind: "aborted" });
    };
    opts.signal?.addEventListener("abort", onAbort);
    xhr.open("POST", url);
    xhr.setRequestHeader("Content-Type", "application/octet-stream");
    xhr.upload.onprogress = (ev) => {
      if (ev.lengthComputable) opts.onProgress?.(ev.loaded, ev.total);
    };
    xhr.onload = () =>
      finish(readUploadAnswer(xhr.status, xhr.getResponseHeader("Content-Type"), xhr.responseText));
    xhr.onerror = () => finish({ kind: "network" });
    xhr.ontimeout = () => finish({ kind: "network" });
    xhr.onabort = () => finish({ kind: "aborted" });
    xhr.send(file);
  });
}
