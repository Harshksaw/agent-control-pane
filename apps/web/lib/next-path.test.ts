import { describe, expect, it } from "vitest";

import { safeNext, withNext } from "./next-path";

describe("safeNext", () => {
  it("keeps a path on this site", () => {
    expect(safeNext("/connect?code=AB12-CD34")).toBe("/connect?code=AB12-CD34");
    expect(safeNext("/")).toBe("/");
  });

  it.each([
    null,
    undefined,
    "",
    "https://evil.example",
    "//evil.example",
    "/\\evil.example",
    "\\\\evil.example",
    "javascript:alert(1)",
    "/\t/evil.example",
    "/\n/evil.example",
    "connect",
  ])("refuses %j", (bad) => {
    expect(safeNext(bad)).toBe("/");
  });
});

describe("withNext", () => {
  it("carries next, encoded", () => {
    expect(withNext("/login", "/connect?code=AB12-CD34")).toBe(
      "/login?next=%2Fconnect%3Fcode%3DAB12-CD34",
    );
  });

  it("leaves the link bare for the home page", () => {
    expect(withNext("/login", "/")).toBe("/login");
  });
});
