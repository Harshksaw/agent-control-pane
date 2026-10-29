// Which highlight.js language colours a previewed file (spec §4.6), from its
// name alone: nothing reads the contents to guess. Pure, so it is tested
// without a browser; the languages themselves load only when a preview opens.

/** The languages the preview can colour; each is its own lazily loaded chunk. */
export type PreviewLanguage =
  | "bash"
  | "c"
  | "cpp"
  | "css"
  | "diff"
  | "dockerfile"
  | "go"
  | "ini"
  | "java"
  | "javascript"
  | "json"
  | "kotlin"
  | "makefile"
  | "markdown"
  | "php"
  | "protobuf"
  | "python"
  | "ruby"
  | "rust"
  | "scss"
  | "sql"
  | "swift"
  | "typescript"
  | "xml"
  | "yaml";

const BY_EXTENSION: Record<string, PreviewLanguage> = {
  sh: "bash",
  bash: "bash",
  zsh: "bash",
  c: "c",
  h: "c",
  cc: "cpp",
  cpp: "cpp",
  cxx: "cpp",
  hpp: "cpp",
  hh: "cpp",
  css: "css",
  diff: "diff",
  patch: "diff",
  go: "go",
  ini: "ini",
  cfg: "ini",
  conf: "ini",
  toml: "ini",
  java: "java",
  js: "javascript",
  jsx: "javascript",
  mjs: "javascript",
  cjs: "javascript",
  json: "json",
  jsonc: "json",
  kt: "kotlin",
  kts: "kotlin",
  mk: "makefile",
  md: "markdown",
  markdown: "markdown",
  php: "php",
  proto: "protobuf",
  py: "python",
  pyi: "python",
  rb: "ruby",
  rs: "rust",
  scss: "scss",
  sql: "sql",
  swift: "swift",
  ts: "typescript",
  tsx: "typescript",
  mts: "typescript",
  cts: "typescript",
  html: "xml",
  htm: "xml",
  xml: "xml",
  svg: "xml",
  yml: "yaml",
  yaml: "yaml",
};

const BY_NAME: Record<string, PreviewLanguage> = {
  dockerfile: "dockerfile",
  containerfile: "dockerfile",
  makefile: "makefile",
  gnumakefile: "makefile",
  ".bashrc": "bash",
  ".bash_profile": "bash",
  ".profile": "bash",
  ".zshrc": "bash",
  ".gitconfig": "ini",
  ".editorconfig": "ini",
};

/** The language for a file name, or null for plain text. */
export function languageFor(name: string): PreviewLanguage | null {
  const base = name.slice(name.lastIndexOf("/") + 1).toLowerCase();
  const named = BY_NAME[base];
  if (named) return named;
  if (base.startsWith("dockerfile.") || base.endsWith(".dockerfile")) return "dockerfile";
  const dot = base.lastIndexOf(".");
  if (dot <= 0) return null;
  return BY_EXTENSION[base.slice(dot + 1)] ?? null;
}

/** Line numbers for a text: "1\n2\n3". A final newline does not start a line. */
export function lineNumbers(text: string): string {
  let count = 1;
  for (let i = 0; i < text.length; i++) if (text.charCodeAt(i) === 10) count++;
  if (text.endsWith("\n")) count--;
  const out = new Array<string>(Math.max(1, count));
  for (let i = 0; i < out.length; i++) out[i] = String(i + 1);
  return out.join("\n");
}
