"use client";

// A Markdown file, rendered (the file pane's "Rendered" view). It is
// imported only when a Markdown file is shown, so its parser costs the first
// page load nothing.
//
// The file is the agent's, so it is treated as untrusted:
// - raw HTML is dropped (skipHtml), so no tag, script or style from the file
//   reaches the page;
// - images are not loaded: a remote one would tell its server the page was
//   read, and the worker's own files come through the file API as text;
// - links go through resolveLink: a web page opens in a new tab with no
//   referrer, a file opens in the pane, javascript:, data: and paths outside
//   the Explorer's folder are shown as text and not followed.

import { type MouseEvent, type ReactNode, useEffect, useState } from "react";
import Markdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import { ImageOff, cn } from "@ro/ui";

import { type LinkTarget, resolveLink, slugify } from "@/lib/file-links";
import { languageFor } from "@/lib/file-language";

interface MarkdownViewProps {
  text: string;
  /** The file's absolute path: relative links resolve from its folder. */
  path: string;
  /** The Explorer's folder: links never leave it. */
  root: string;
  /** Opens another file in the pane. */
  onOpenFile: (path: string, anchor: string | null) => void;
  /** Scrolls to a heading in this file. */
  onAnchor: (id: string) => void;
}

function textOf(node: ReactNode): string {
  if (node === null || node === undefined || typeof node === "boolean") return "";
  if (typeof node === "string" || typeof node === "number") return String(node);
  if (Array.isArray(node)) return node.map(textOf).join("");
  if (typeof node === "object" && "props" in node) {
    return textOf((node as { props: { children?: ReactNode } }).props.children);
  }
  return "";
}

const headingClass: Record<string, string> = {
  h1: "mt-6 mb-3 border-b border-zinc-200 pb-1.5 text-2xl font-semibold first:mt-0 dark:border-zinc-800",
  h2: "mt-6 mb-3 border-b border-zinc-200 pb-1 text-xl font-semibold first:mt-0 dark:border-zinc-800",
  h3: "mt-5 mb-2 text-lg font-semibold first:mt-0",
  h4: "mt-4 mb-2 text-base font-semibold first:mt-0",
  h5: "mt-4 mb-2 text-sm font-semibold first:mt-0",
  h6: "mt-4 mb-2 text-sm font-semibold text-zinc-500 first:mt-0",
};

function heading(tag: "h1" | "h2" | "h3" | "h4" | "h5" | "h6") {
  const Heading = ({ children }: { children?: ReactNode }) => {
    const Tag = tag;
    return (
      <Tag id={slugify(textOf(children))} className={cn("scroll-mt-2", headingClass[tag])}>
        {children}
      </Tag>
    );
  };
  Heading.displayName = `Markdown${tag.toUpperCase()}`;
  return Heading;
}

/** A fenced block, coloured when its language is one the preview knows. */
function CodeBlock({ code, lang }: { code: string; lang: string | null }) {
  const language = lang ? languageFor(`x.${lang}`) : null;
  const [html, setHtml] = useState<{ code: string; html: string } | null>(null);
  useEffect(() => {
    if (!language || code === "") return;
    let live = true;
    import("./highlight")
      .then(({ highlight }) => highlight(code, language))
      .then((out) => {
        if (live && out !== null) setHtml({ code, html: out });
      })
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [code, language]);
  const colored = html && html.code === code ? html.html : null;
  return (
    <pre
      data-testid="md-code-block"
      className={cn(
        "my-3 overflow-x-auto rounded-lg border border-zinc-200 bg-zinc-50 px-3 py-2 font-mono text-[12px] leading-[18px] dark:border-zinc-800 dark:bg-zinc-900",
        colored && "hljs",
      )}
    >
      {colored ? (
        // highlight.js escapes every character of the text; it adds only its own spans.
        <code dangerouslySetInnerHTML={{ __html: colored }} />
      ) : (
        <code>{code}</code>
      )}
    </pre>
  );
}

export default function MarkdownView({
  text,
  path,
  root,
  onOpenFile,
  onAnchor,
}: MarkdownViewProps) {
  const follow = (target: LinkTarget) => (e: MouseEvent<HTMLAnchorElement>) => {
    if (target.kind === "external") return; // the browser opens it, in a new tab
    e.preventDefault();
    if (target.kind === "file") onOpenFile(target.path, target.anchor);
    if (target.kind === "anchor") onAnchor(slugify(target.id));
  };

  const components: Components = {
    h1: heading("h1"),
    h2: heading("h2"),
    h3: heading("h3"),
    h4: heading("h4"),
    h5: heading("h5"),
    h6: heading("h6"),
    p: ({ children }) => <p className="my-3 leading-relaxed">{children}</p>,
    ul: ({ children, className }) => (
      <ul
        className={cn(
          "my-3 space-y-1 pl-6",
          className?.includes("contains-task-list") ? "list-none pl-1" : "list-disc",
        )}
      >
        {children}
      </ul>
    ),
    ol: ({ children, start }) => (
      <ol start={start} className="my-3 list-decimal space-y-1 pl-6">
        {children}
      </ol>
    ),
    li: ({ children }) => <li className="leading-relaxed">{children}</li>,
    blockquote: ({ children }) => (
      <blockquote className="my-3 border-l-4 border-zinc-300 pl-3 text-zinc-600 dark:border-zinc-700 dark:text-zinc-400">
        {children}
      </blockquote>
    ),
    hr: () => <hr className="my-5 border-zinc-200 dark:border-zinc-800" />,
    table: ({ children }) => (
      <div className="my-3 overflow-x-auto">
        <table className="border-collapse text-[13px]">{children}</table>
      </div>
    ),
    th: ({ children, style }) => (
      <th
        style={style}
        className="border border-zinc-200 bg-zinc-50 px-2.5 py-1 text-left font-semibold dark:border-zinc-800 dark:bg-zinc-900"
      >
        {children}
      </th>
    ),
    td: ({ children, style }) => (
      <td style={style} className="border border-zinc-200 px-2.5 py-1 dark:border-zinc-800">
        {children}
      </td>
    ),
    pre: ({ children }) => <>{children}</>,
    code: ({ className, children }) => {
      const lang = /language-([\w+-]+)/.exec(className ?? "")?.[1] ?? null;
      const code = textOf(children);
      // A fenced block has a language class or ends in a newline.
      if (lang !== null || code.endsWith("\n")) {
        return <CodeBlock code={code.replace(/\n$/, "")} lang={lang} />;
      }
      return (
        <code className="rounded bg-zinc-100 px-1 py-0.5 font-mono text-[12px] dark:bg-zinc-800">
          {children}
        </code>
      );
    },
    a: ({ href, children }) => {
      const target = resolveLink(href ?? "", path, root);
      if (target.kind === "blocked") {
        return (
          <span
            data-testid="md-link-blocked"
            title="This link is not followed"
            className="text-zinc-500 underline decoration-dotted"
          >
            {children}
          </span>
        );
      }
      if (target.kind === "external") {
        return (
          <a
            data-testid="md-link-external"
            href={target.url}
            target="_blank"
            rel="noopener noreferrer nofollow"
            referrerPolicy="no-referrer"
            className="text-blue-600 underline hover:no-underline dark:text-blue-400"
          >
            {children}
          </a>
        );
      }
      return (
        <a
          data-testid={target.kind === "file" ? "md-link-file" : "md-link-anchor"}
          data-path={target.kind === "file" ? target.path : undefined}
          href={target.kind === "anchor" ? `#${slugify(target.id)}` : "#"}
          title={target.kind === "file" ? target.path : undefined}
          onClick={follow(target)}
          className="text-blue-600 underline hover:no-underline dark:text-blue-400"
        >
          {children}
        </a>
      );
    },
    img: ({ alt }) => (
      <span
        data-testid="md-image"
        title="Images are not loaded in the preview"
        className="inline-flex items-center gap-1 rounded border border-dashed border-zinc-300 px-1.5 py-0.5 text-[12px] text-zinc-500 dark:border-zinc-700"
      >
        <ImageOff aria-hidden="true" className="h-3.5 w-3.5" />
        {alt ? `Image: ${alt}` : "Image not shown"}
      </span>
    ),
    input: ({ checked, type }) =>
      type === "checkbox" ? (
        <input
          type="checkbox"
          checked={!!checked}
          disabled
          readOnly
          className="mr-1.5 align-middle"
        />
      ) : null,
  };

  return (
    <div
      data-testid="md-rendered"
      className="min-w-0 break-words px-5 py-4 text-sm text-zinc-800 dark:text-zinc-200"
    >
      <Markdown remarkPlugins={[remarkGfm]} skipHtml components={components}>
        {text}
      </Markdown>
    </div>
  );
}
