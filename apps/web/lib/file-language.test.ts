import { describe, expect, it } from "vitest";

import { languageFor, lineNumbers } from "./file-language";

describe("languageFor", () => {
  it("knows a language by extension, ignoring case", () => {
    expect(languageFor("main.go")).toBe("go");
    expect(languageFor("page.TSX")).toBe("typescript");
    expect(languageFor("Taskfile.yml")).toBe("yaml");
    expect(languageFor("/a/b/schema.proto")).toBe("protobuf");
    expect(languageFor("pyproject.toml")).toBe("ini");
  });
  it("knows a few files by name", () => {
    expect(languageFor("Dockerfile")).toBe("dockerfile");
    expect(languageFor("Dockerfile.dev")).toBe("dockerfile");
    expect(languageFor("Makefile")).toBe("makefile");
    expect(languageFor(".bashrc")).toBe("bash");
  });
  it("leaves the rest plain", () => {
    expect(languageFor("LICENSE")).toBeNull();
    expect(languageFor(".env")).toBeNull();
    expect(languageFor("notes.weird")).toBeNull();
  });
});

describe("lineNumbers", () => {
  it("numbers each line; a final newline starts none", () => {
    expect(lineNumbers("")).toBe("1");
    expect(lineNumbers("a")).toBe("1");
    expect(lineNumbers("a\nb")).toBe("1\n2");
    expect(lineNumbers("a\nb\n")).toBe("1\n2");
    expect(lineNumbers("\n\n")).toBe("1\n2");
  });
});
