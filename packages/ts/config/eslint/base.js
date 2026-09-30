// Shared flat ESLint config for TypeScript packages.
import js from "@eslint/js";
import prettier from "eslint-config-prettier";
import tseslint from "typescript-eslint";

export default tseslint.config(
  { ignores: ["**/dist/**", "**/.next/**", "**/src/gen/**", "**/*.gen.ts"] },
  js.configs.recommended,
  ...tseslint.configs.strict,
  prettier,
);
