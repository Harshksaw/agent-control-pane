import { readFileSync } from "node:fs";

import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";

import { RunControlIcon } from "./run-control-icon";

// app/icon.svg is the one source for the mark (D-044); the React component
// repeats its shapes. This test does not pin any geometry: it only checks
// that both draw the same shapes with the same attributes.

type Shape = { tag: string; attrs: Record<string, string> };

function attributes(raw: string): Record<string, string> {
  return Object.fromEntries(
    [...raw.matchAll(/([\w-]+)="([^"]*)"/g)].map((m) => [m[1] ?? "", m[2] ?? ""]),
  );
}

function shapes(svg: string): Shape[] {
  const body = svg
    .replace(/<!--[\s\S]*?-->/g, "")
    .replace(/^[\s\S]*?<svg[^>]*>|<\/svg>[\s\S]*$/g, "");
  return [...body.matchAll(/<(\w+)([^>]*?)\/?>/g)].map((m) => ({
    tag: m[1] ?? "",
    attrs: attributes(m[2] ?? ""),
  }));
}

function rootAttrs(svg: string): Record<string, string> {
  return attributes(/<svg([^>]*)>/.exec(svg)?.[1] ?? "");
}

const canonical = readFileSync(new URL("../icon.svg", import.meta.url), "utf8");
const rendered = renderToStaticMarkup(createElement(RunControlIcon, { size: 16 }));

describe("RunControlIcon", () => {
  it("draws the same shapes as app/icon.svg", () => {
    expect(shapes(canonical).length).toBeGreaterThan(0);
    expect(shapes(rendered)).toEqual(shapes(canonical));
  });

  it("sets the same root attributes as app/icon.svg", () => {
    // Size and accessibility belong to where the mark is used, not to the
    // drawing; every other attribute on <svg> must match.
    const usage = new Set(["width", "height", "xmlns", "aria-hidden", "focusable"]);
    const drawing = (svg: string) =>
      Object.fromEntries(Object.entries(rootAttrs(svg)).filter(([k]) => !usage.has(k)));
    expect(drawing(canonical)).toHaveProperty("viewBox");
    expect(drawing(rendered)).toEqual(drawing(canonical));
  });

  it("is hidden from assistive technology", () => {
    expect(rootAttrs(rendered)["aria-hidden"]).toBe("true");
  });
});
