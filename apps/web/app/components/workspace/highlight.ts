// Syntax colouring for the file preview (spec §4.6). This module is only
// ever imported dynamically, when a preview opens, so highlight.js costs the
// first page load nothing; each language is a chunk of its own as well.

import hljs from "highlight.js/lib/core";
import type { LanguageFn } from "highlight.js";

import type { PreviewLanguage } from "@/lib/file-language";

type Loader = () => Promise<{ default: LanguageFn }>;

const LOADERS: Record<PreviewLanguage, Loader> = {
  bash: () => import("highlight.js/lib/languages/bash"),
  c: () => import("highlight.js/lib/languages/c"),
  cpp: () => import("highlight.js/lib/languages/cpp"),
  css: () => import("highlight.js/lib/languages/css"),
  diff: () => import("highlight.js/lib/languages/diff"),
  dockerfile: () => import("highlight.js/lib/languages/dockerfile"),
  go: () => import("highlight.js/lib/languages/go"),
  ini: () => import("highlight.js/lib/languages/ini"),
  java: () => import("highlight.js/lib/languages/java"),
  javascript: () => import("highlight.js/lib/languages/javascript"),
  json: () => import("highlight.js/lib/languages/json"),
  kotlin: () => import("highlight.js/lib/languages/kotlin"),
  makefile: () => import("highlight.js/lib/languages/makefile"),
  markdown: () => import("highlight.js/lib/languages/markdown"),
  php: () => import("highlight.js/lib/languages/php"),
  protobuf: () => import("highlight.js/lib/languages/protobuf"),
  python: () => import("highlight.js/lib/languages/python"),
  ruby: () => import("highlight.js/lib/languages/ruby"),
  rust: () => import("highlight.js/lib/languages/rust"),
  scss: () => import("highlight.js/lib/languages/scss"),
  sql: () => import("highlight.js/lib/languages/sql"),
  swift: () => import("highlight.js/lib/languages/swift"),
  typescript: () => import("highlight.js/lib/languages/typescript"),
  xml: () => import("highlight.js/lib/languages/xml"),
  yaml: () => import("highlight.js/lib/languages/yaml"),
};

/**
 * The text as highlight.js HTML: every character of the text escaped, only
 * its own <span class="hljs-…"> added. Null when the language fails to load.
 */
export async function highlight(text: string, language: PreviewLanguage): Promise<string | null> {
  try {
    if (!hljs.getLanguage(language)) {
      const mod = await LOADERS[language]();
      hljs.registerLanguage(language, mod.default);
    }
    return hljs.highlight(text, { language, ignoreIllegals: true }).value;
  } catch {
    return null;
  }
}
