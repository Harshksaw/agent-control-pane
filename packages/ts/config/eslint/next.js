// Shared flat ESLint config for Next.js apps: base rules plus Next's
// core-web-vitals set.
import nextVitals from "eslint-config-next/core-web-vitals";
import nextTs from "eslint-config-next/typescript";
import prettier from "eslint-config-prettier";

export default [{ ignores: [".next/**", "next-env.d.ts"] }, ...nextVitals, ...nextTs, prettier];
