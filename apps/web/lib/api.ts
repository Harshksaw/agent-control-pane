import { createApiClient } from "@ro/api-client";

// Same-origin: next.config.ts proxies /api/v1/* to the control plane.
export const api = createApiClient({ baseUrl: "" });
