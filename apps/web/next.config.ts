import type { NextConfig } from "next";

// The browser only ever talks to this origin. Requests to /api/v1/* are
// proxied to the control plane, so the control plane needs no CORS policy and
// its address is server-side configuration, not something baked into JS.
//
// The rewrite also carries the terminal stream's WebSocket upgrade
// (/api/v1/sessions/{id}/stream), under both `next dev` and `next start`
// (checked by TestStreamThroughTheWebProxy in go/internal/controlplane/terminals).
// The upgrade reaches the control plane with the browser's Origin, so the
// dashboard's address must be listed in RO_WEB_ORIGINS there.
//
// The rewrite is fixed when the app is built: `next start` proxies to the
// RO_CONTROL_PLANE_URL that `next build` saw, whatever is set at start.
const controlPlaneUrl = process.env.RO_CONTROL_PLANE_URL ?? "http://127.0.0.1:8080";

const config: NextConfig = {
  // Workspace packages ship TypeScript source.
  transpilePackages: ["@ro/api-client", "@ro/ui"],
  async rewrites() {
    return [{ source: "/api/v1/:path*", destination: `${controlPlaneUrl}/api/v1/:path*` }];
  },
};

export default config;
