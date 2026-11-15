import path from "node:path";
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

// RO_WEB_STANDALONE=1 (production built by ro-build, D-083) builds Next's
// standalone server: .next/standalone holds server.js and only the
// node_modules it uses, so a root-owned copy of it runs without the
// checkout. Traced from the repository root, for the workspace packages.
// `pnpm --filter web build` runs in apps/web.
const standalone: Partial<NextConfig> =
  process.env.RO_WEB_STANDALONE === "1"
    ? { output: "standalone", outputFileTracingRoot: path.resolve(process.cwd(), "../..") }
    : {};

const config: NextConfig = {
  ...standalone,
  // Workspace packages ship TypeScript source.
  transpilePackages: ["@ro/api-client", "@ro/ui"],
  experimental: {
    // Next copies every proxied request body and passes on only the first
    // 10 MB of it: past that, the context slot's upload (50 MiB, D-069)
    // reaches the control plane short and stalls until its 30 s timeout.
    // 51mb is nginx's limit on that route (infra/deploy/nginx/ro.conf). The
    // copy is held in memory, so an install without that nginx site holds an
    // upload of up to 51 MiB here; production's nginx sends /api/ straight to
    // the control plane, so Next never sees one there. Checked by
    // TestUploadThroughTheWebProxy in go/internal/controlplane/api.
    proxyClientMaxBodySize: "51mb",
  },
  async rewrites() {
    return [{ source: "/api/v1/:path*", destination: `${controlPlaneUrl}/api/v1/:path*` }];
  },
};

export default config;
