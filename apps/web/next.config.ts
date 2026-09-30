import type { NextConfig } from "next";

// The browser only ever talks to this origin. Requests to /api/v1/* are
// proxied to the control plane, so the control plane needs no CORS policy and
// its address is server-side configuration, not something baked into JS.
const controlPlaneUrl = process.env.RO_CONTROL_PLANE_URL ?? "http://127.0.0.1:8080";

const config: NextConfig = {
  // Workspace packages ship TypeScript source.
  transpilePackages: ["@ro/api-client", "@ro/ui"],
  async rewrites() {
    return [{ source: "/api/v1/:path*", destination: `${controlPlaneUrl}/api/v1/:path*` }];
  },
};

export default config;
