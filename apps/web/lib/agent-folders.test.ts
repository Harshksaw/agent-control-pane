import type { Projects, TerminalRequest, TerminalSession } from "@ro/api-client";
import { describe, expect, it } from "vitest";

import {
  filterFolders,
  folderChoices,
  folderInUse,
  folderName,
  sameFolder,
  foldersOverlap,
  typedPathProblem,
} from "./agent-folders";

const session = (over: Partial<TerminalSession>): TerminalSession => ({
  id: "tsess_a",
  tmux_name: "ro-main",
  slot: "main",
  agent_type: "claude-code",
  workspace_dir: "/home/me/projects/shop-api",
  status: "running",
  start_request_id: "",
  title: null,
  started_at: "2026-10-24T10:00:00Z",
  ended_at: null,
  ...over,
});

const request = (over: Partial<TerminalRequest>): TerminalRequest => ({
  id: "treq_a",
  kind: "start",
  agent_type: "codex",
  directory: "/home/me/notes",
  session_id: "",
  tmux_name: "",
  state: "pending",
  reason: "",
  detail: "",
  at: "2026-10-24T10:05:00Z",
  requested_by: "owner",
  end_reason: "",
  ...over,
});

const projects: Projects = {
  root: "/home/me",
  truncated: false,
  items: [
    { path: "/home/me/ro-workspace", git: false },
    { path: "/home/me/notes", git: false },
    { path: "/home/me/projects", git: false },
    { path: "/home/me/projects/shop-api", git: true },
    { path: "/home/me/projects/website", git: true },
    { path: "/srv/elsewhere", git: true },
  ],
};

describe("folderName", () => {
  it("takes the last segment", () => {
    expect(folderName("/home/me/projects/website")).toBe("website");
    expect(folderName("/home/me/projects/website/")).toBe("website");
    expect(folderName("~/projects/shop-api")).toBe("shop-api");
    expect(folderName("relative")).toBe("relative");
  });

  it("keeps the root and the home directory recognisable", () => {
    expect(folderName("/")).toBe("/");
    expect(folderName("~")).toBe("~");
    expect(folderName("")).toBe("");
  });

  it("is empty for an unknown folder rather than throwing", () => {
    expect(folderName(undefined)).toBe("");
    expect(folderName(null)).toBe("");
  });
});

describe("foldersOverlap", () => {
  it("is true for the same folder, one inside the other, and the other way round", () => {
    expect(foldersOverlap("/home/me/a", "/home/me/a")).toBe(true);
    expect(foldersOverlap("/home/me/a", "/home/me/a/b")).toBe(true);
    expect(foldersOverlap("/home/me/a/b", "/home/me/a")).toBe(true);
    expect(foldersOverlap("/", "/home")).toBe(true);
  });

  it("does not take a shared prefix for a parent", () => {
    expect(foldersOverlap("/home/me/app", "/home/me/app-2")).toBe(false);
    expect(foldersOverlap("/home/me/a", "/home/me/b")).toBe(false);
  });

  it("compares cleaned paths", () => {
    expect(foldersOverlap("/home/me/a/", "/home//me/./a")).toBe(true);
    expect(foldersOverlap("/home/me/x/../a", "/home/me/a/b")).toBe(true);
  });

  it("cannot compare a path relative to an unknown home", () => {
    expect(foldersOverlap("~/a", "/home/me/a")).toBe(false);
  });
});

describe("sameFolder", () => {
  it("compares an absolute folder after cleaning it", () => {
    expect(sameFolder("/home/me/a/", "/home/me/a")).toBe(true);
    expect(sameFolder("/home/me/./a", "/home/me/a")).toBe(true);
    expect(sameFolder("/home/me/a", "/home/me/a/b")).toBe(false);
  });

  it("never matches a folder asked for with ~/, as the worker's home is not known", () => {
    expect(sameFolder("~/blog", "/home/me/projects/blog")).toBe(false);
    expect(sameFolder("~/projects/a", "/home/me/projects/a")).toBe(false);
    expect(sameFolder("~/projects/a", "/home/me/projects/ab")).toBe(false);
    expect(sameFolder("~/", "/home/me")).toBe(false);
    expect(sameFolder("projects/a", "/home/me/projects/a")).toBe(false);
  });
});

describe("folderInUse", () => {
  const live = [session({})];

  it("names the agent in the folder, around it, or inside it", () => {
    expect(folderInUse("/home/me/projects/shop-api", live)).toBe("Claude Code is running here");
    expect(folderInUse("/home/me/projects", live)).toBe("Claude Code is running in shop-api");
    expect(folderInUse("/home/me/projects/shop-api/src", live)).toBe(
      "Claude Code is running in shop-api",
    );
    expect(folderInUse("/home/me/notes", live)).toBeNull();
  });

  it("ignores ended sessions and the session being changed", () => {
    expect(folderInUse("/home/me/projects/shop-api", [session({ status: "exited" })])).toBeNull();
    expect(folderInUse("/home/me/projects/shop-api", live, "tsess_a")).toBeNull();
  });

  it("ignores the Home tab, which runs around every folder (D-046)", () => {
    const home = session({ id: "tsess_h", slot: "home", workspace_dir: "/home/me/projects" });
    expect(folderInUse("/home/me/projects/website", [home])).toBeNull();
    expect(folderInUse("/home/me/projects", [home])).toBeNull();
  });
});

describe("folderChoices", () => {
  it("puts git repositories first and keeps the worker's order within each group", () => {
    const paths = folderChoices(projects, [], []).map((c) => c.path);
    expect(paths).toEqual([
      "/home/me/projects/shop-api",
      "/home/me/projects/website",
      "/srv/elsewhere",
      "/home/me/ro-workspace",
      "/home/me/notes",
      "/home/me/projects",
    ]);
  });

  it("lists the folders that can be chosen before the taken ones, in each group", () => {
    const paths = folderChoices(projects, [session({})], []).map((c) => c.path);
    expect(paths).toEqual([
      "/home/me/projects/website",
      "/srv/elsewhere",
      "/home/me/projects/shop-api",
      "/home/me/ro-workspace",
      "/home/me/notes",
      "/home/me/projects",
    ]);
  });

  it("shows paths under the root relative to it", () => {
    const shown = Object.fromEntries(folderChoices(projects, [], []).map((c) => [c.path, c.shown]));
    expect(shown["/home/me/projects/website"]).toBe("projects/website");
    expect(shown["/srv/elsewhere"]).toBe("/srv/elsewhere");
  });

  it("disables folders where an agent runs or starts, and names it", () => {
    const busy = Object.fromEntries(
      folderChoices(projects, [session({})], [request({})]).map((c) => [c.path, c.busy]),
    );
    expect(busy["/home/me/projects/shop-api"]).toBe("Claude Code is running here");
    expect(busy["/home/me/projects"]).toBe("Claude Code is running in shop-api");
    expect(busy["/home/me/notes"]).toBe("Codex is starting here");
    expect(busy["/home/me/projects/website"]).toBeNull();
  });

  it("marks the changed tab's own folder current rather than busy", () => {
    const own = folderChoices(projects, [session({})], [], "tsess_a").find(
      (c) => c.path === "/home/me/projects/shop-api",
    );
    expect(own).toMatchObject({ current: true, busy: null });
  });

  it("offers an ended tab its old folder", () => {
    const ended = session({ status: "exited", ended_at: "2026-10-24T10:30:00Z" });
    const old = folderChoices(projects, [ended], [], "tsess_a").find(
      (c) => c.path === "/home/me/projects/shop-api",
    );
    expect(old).toMatchObject({ current: false, busy: null });
  });

  it("is empty when the worker has not listed its folders", () => {
    expect(folderChoices(null, [], [])).toEqual([]);
  });
});

describe("filterFolders", () => {
  const choices = folderChoices(projects, [], []);

  it("matches the name or path, ignoring case", () => {
    expect(filterFolders(choices, "WEB").map((c) => c.name)).toEqual(["website"]);
    expect(filterFolders(choices, "srv").map((c) => c.name)).toEqual(["elsewhere"]);
  });

  it("returns everything for an empty query", () => {
    expect(filterFolders(choices, "  ")).toHaveLength(choices.length);
  });
});

describe("typedPathProblem", () => {
  it("accepts absolute paths and paths in the home directory", () => {
    expect(typedPathProblem("/srv/app")).toBeNull();
    expect(typedPathProblem("~/projects/app")).toBeNull();
    expect(typedPathProblem("  ~  ")).toBeNull();
  });

  it("refuses empty, relative and malformed paths", () => {
    expect(typedPathProblem("")).toBe("Type the folder's path.");
    expect(typedPathProblem("projects/app")).toBe("Use an absolute path, or one starting with ~/");
    expect(typedPathProblem("~me/app")).toBe("Use an absolute path, or one starting with ~/");
    expect(typedPathProblem("/srv/a\u0007b")).toBe("That path has control characters in it.");
    expect(typedPathProblem(`/${"a".repeat(4096)}`)).toBe("That path is too long.");
  });
});
