import { createApiClient } from "@ro/api-client";

// Same-origin: next.config.ts proxies /api/v1/* to the control plane. fetch is
// looked up on each call, so tests can replace globalThis.fetch.
export const api = createApiClient({
  baseUrl: "",
  fetch: (input, init) => globalThis.fetch(input, init),
});
