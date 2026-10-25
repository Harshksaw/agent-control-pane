# Run Control Brand Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the public Cockpit/Remote Orchestrator identity with Run Control and ship a small, accessible bounded-terminal mark without changing internal `ro` contracts.

**Architecture:** Centralize public name, tagline, and description in a small web-only brand module, then consume those values from Next.js metadata and visible UI surfaces. Evolve the existing uncommitted Cockpit icon prototype into a provider-neutral Run Control component and matching static assets while preserving all unrelated responsive-layout changes.

**Tech Stack:** Next.js 16 App Router, React 19, TypeScript, Tailwind CSS, inline SVG, Vitest, Python Playwright UI tests

**Spec:** `docs/superpowers/specs/2026-10-22-run-control-brand-design.md` (D-044)

**Note, 23 Oct:** this plan was written on a stale checkout with Codex's uncommitted edits. Those edits are no longer in any worktree: the responsive layout already merged in `ui/mobile-responsive`, and the `CockpitIcon` sketch, `icon.svg` and `favicon.ico` are in `~/worktree-archive/2026-10-23/codex-untracked-brand.tgz`. Build from `main`; where the plan says to preserve uncommitted changes, there are none.

**Built, 23 Oct (`ui/run-control-brand`):** where the build differs from the steps below.

- **Icon files.** `apps/web/app/icon.svg` is the only icon file and the canonical source. Next.js serves it at `/icon.svg` and links it as `<link rel="icon" type="image/svg+xml">` on every page. There is no `public/icon.svg` and no `favicon.ico`: every current browser takes the SVG, and a second copy or a raster would be a source that can drift (spec anti-goal). `cockpit-icon.tsx` and the ICO files were never on `main`, so there was nothing to remove or regenerate.
- **`RunControlIcon`** takes `size` and SVG props, but not `withBackground`: the mark has one drawing, with its graphite field. `app/components/run-control-icon.test.ts` checks that the component draws the same shapes as `app/icon.svg`, without pinning the geometry.
- **`RunControlLockup`** (mark plus visible name) is used in the signed-in header, the landing page, `/install`, and the sign-in, sign-up, setup and connect cards. Below `sm` the signed-in header shows the mark only, as it did before; its link keeps the name as `aria-label`.
- **Titles.** The root layout sets `title.default` to Run Control and `title.template` to `%s · Run Control`; `/install` sets only "Install and use".

## Global Constraints

- Limit implementation to `apps/web` and its UI tests.
- Preserve all pre-existing uncommitted responsive and accessibility changes.
- Public product name is exactly `Run Control`.
- Primary tagline is exactly `Run coding agents on your machines. Keep control.`
- Keep repository names, package names, CLI commands, API routes, protobufs, database entities, `ro` identifiers, and `RO_*` environment variables unchanged.
- Do not claim sandboxing, guaranteed safety, or policy enforcement.
- The SVG is the canonical visual source; duplicate delivery assets must use matching geometry.
- Do not stage or commit unrelated pre-existing changes.

## Review Focus

- Signed-out visitors should see Run Control in both visible navigation and the browser title, not Cockpit or Remote Orchestrator; Task 1 adds Playwright assertions.
- Signed-in operators should see Run Control in the application shell without losing the worker switcher or responsive header; Task 1 exercises the existing authenticated flow.
- The install guide should retain its deployment-specific command while using Run Control in visible and metadata branding; Task 1 exercises the real install route.
- The icon route should return a valid SVG and the mark should remain paired with visible product text; Task 2 checks the real HTTP asset and UI surfaces.
- Internal `RO_*` behavior must remain intact after the public rename; Task 3 runs the existing suites with their real environment configuration and scans the final public copy separately from identifiers.

---

### Task 1: Centralize and expose the Run Control identity

**Files:**
- Create: `apps/web/lib/brand.ts`
- Modify: `apps/web/app/layout.tsx`
- Modify: `apps/web/app/components/app-shell.tsx`
- Modify: `apps/web/app/landing.tsx`
- Modify: `apps/web/app/install/page.tsx`
- Modify: `apps/web/tests/test_auth_ui.py`

**Interfaces:**
- Produces: `PRODUCT_NAME: "Run Control"`, `PRODUCT_TAGLINE: "Run coding agents on your machines. Keep control."`, and `PRODUCT_DESCRIPTION: string` from `apps/web/lib/brand.ts`.
- Consumes: Existing Next.js `Metadata`, public landing flow, setup/auth flow, and authenticated `AppShell`.

- [x] **Step 1: Write the failing end-to-end brand assertions**

Update `test_auth_ui.py` to assert literal user-visible outcomes:

- Landing navigation contains `Run Control` and `page.title()` equals `Run Control`.
- `/install` contains `Run Control` and its title equals `Install and use · Run Control`.
- The authenticated home shell contains `Run Control` after initial setup.

- [x] **Step 2: Run the UI test and verify the brand assertions fail for the expected reason**

Run from the repository root:

```bash
/home/ubuntu/miniconda3/bin/python3 apps/web/tests/test_auth_ui.py
```

Expected: FAIL because the current prototype renders `Cockpit` in at least one asserted surface.

- [x] **Step 3: Add the centralized brand module**

Create `apps/web/lib/brand.ts` exporting the three exact constants in this task’s Interfaces block. The description must remain factual: self-hosted control plane, agents run on machines the operator owns, and the live terminal is available in the browser.

- [x] **Step 4: Update metadata and visible copy**

Consume the brand constants in `layout.tsx`, `app-shell.tsx`, `landing.tsx`, and `install/page.tsx`. Preserve architectural uses of the generic phrase “control plane” and every `RO_*` identifier.

- [x] **Step 5: Run the UI test and verify the brand assertions pass**

Run:

```bash
/home/ubuntu/miniconda3/bin/python3 apps/web/tests/test_auth_ui.py
```

Expected: PASS, including landing, install, setup, authenticated shell, worker modal, and sign-out flows.

- [x] **Step 6: Review the Task 1 diff without staging unrelated responsive edits**

Run:

```bash
git diff -- apps/web/lib/brand.ts apps/web/app/layout.tsx apps/web/app/components/app-shell.tsx apps/web/app/landing.tsx apps/web/app/install/page.tsx apps/web/tests/test_auth_ui.py
```

Expected: Run Control changes are present and existing responsive changes remain intact.

### Task 2: Replace the Cockpit prototype with the Run Control mark

**Files:**
- Create: `apps/web/app/components/run-control-icon.tsx`
- Remove: `apps/web/app/components/cockpit-icon.tsx`
- Modify: `apps/web/app/components/app-shell.tsx`
- Modify: `apps/web/app/landing.tsx`
- Modify: `apps/web/app/install/page.tsx`
- Modify: `apps/web/app/icon.svg`
- Modify: `apps/web/public/icon.svg`
- Modify: `apps/web/app/favicon.ico`
- Modify: `apps/web/public/favicon.ico`
- Modify: `apps/web/tests/test_auth_ui.py`

**Interfaces:**
- Produces: `RunControlIcon({ size, withBackground, className, ...svgProps })` with the same prop surface as the prototype component.
- Consumes: `PRODUCT_NAME` as adjacent visible text; the icon remains decorative with `aria-hidden="true"`.

- [x] **Step 1: Add an end-to-end asset assertion**

In `test_auth_ui.py`, request `/icon.svg` through Playwright’s real request context and assert status `200`, an SVG content type, and a non-empty body. Keep the visible Run Control text assertions from Task 1; do not test private SVG path strings.

- [x] **Step 2: Verify the asset assertion against the current application**

Run:

```bash
/home/ubuntu/miniconda3/bin/python3 apps/web/tests/test_auth_ui.py
```

Expected: PASS for asset delivery. This is a characterization check because the asset already exists; exact visual geometry is a design artifact and does not earn a source-text test.

- [x] **Step 3: Implement the Run Control React icon**

Create `run-control-icon.tsx` by simplifying the existing prototype into a 32-by-32 mark with a graphite rounded-square field, incomplete operational-blue boundary, white terminal chevron, and short control bar. Preserve `size`, `withBackground`, forwarded SVG props, and decorative accessibility behavior.

- [ ] **Step 4: Replace component imports and remove the prototype component** — n/a (see Built note)

Update the shell, landing page, and install page to import and render `RunControlIcon`, then remove `cockpit-icon.tsx`. Do not change surrounding responsive classes.

- [ ] **Step 5: Update canonical SVG and favicon deliveries** — n/a (see Built note)

Apply the same reviewed geometry to `apps/web/app/icon.svg` and `apps/web/public/icon.svg`, treating `apps/web/app/icon.svg` as canonical. Regenerate both ICO files at 16, 32, 48, and 64 pixels from the canonical SVG using the available image conversion tool.

- [ ] **Step 6: Verify icon assets and UI behavior** — n/a (see Built note)

Run:

```bash
cmp apps/web/app/icon.svg apps/web/public/icon.svg
/home/ubuntu/miniconda3/bin/python3 apps/web/tests/test_auth_ui.py
```

Expected: `cmp` exits 0 and the full UI test passes.

As built there is no `public/icon.svg` to compare. The `cmp` is replaced by the SVG parity test, `apps/web/app/components/run-control-icon.test.ts`, which fails if `RunControlIcon` draws different shapes or root attributes from `apps/web/app/icon.svg`; `test_auth_ui.py` checks the served `/icon.svg`.

### Task 3: Verify the complete web rebrand

**Files:**
- Modify: `docs/superpowers/plans/2026-10-22-run-control-brand.md`

**Interfaces:**
- Consumes: Tasks 1 and 2.
- Produces: Checked plan tasks and fresh verification evidence.

- [x] **Step 1: Check public-name cleanup and preserved internal identifiers**

Run:

```bash
rg -n "Remote Orchestrator|Cockpit|CockpitIcon" apps/web --glob '!**/node_modules/**' --glob '!apps/web/tests/**'
rg -n "RO_[A-Z_]+|@ro/|ro-worker" apps/web --glob '!**/node_modules/**'
```

Expected: The first command returns no matches in the rendered sources (the UI tests are excluded, because `test_auth_ui.py` asserts that "Remote Orchestrator" is absent); the second still finds the existing internal configuration, package, and worker identifiers.

- [x] **Step 2: Run unit tests**

Run from `apps/web`:

```bash
npm run test
```

Expected: all Vitest tests pass.

- [x] **Step 3: Run static verification**

Run from `apps/web`:

```bash
npm run lint
npm run typecheck
```

Expected: both commands exit 0 with no warnings or type errors.

- [x] **Step 4: Run the production build**

Run from `apps/web`:

```bash
npm run build
```

Expected: Next.js exits 0 and generates the `/icon.svg` route.

- [x] **Step 5: Run final end-to-end verification**

Run from the repository root:

```bash
/home/ubuntu/miniconda3/bin/python3 apps/web/tests/test_auth_ui.py
```

Expected: all authentication, install, dashboard, worker-modal, brand, and icon checks pass.

- [x] **Step 6: Check diff integrity**

Run:

```bash
git diff --check
git status --short
```

Expected: no whitespace errors; status clearly separates this implementation from pre-existing unrelated changes.

- [x] **Step 7: Commit only the implementation-owned hunks if they can be isolated safely**

Stage the new brand module, Run Control icon/assets, test assertions, plan checkbox updates, and branding-only hunks. Do not stage unrelated responsive work. If overlapping hunks cannot be isolated without risking user changes, leave implementation changes uncommitted and report that explicitly instead of committing a mixed concern.

Suggested commit message:

```text
feat(web): rebrand app as Run Control
```
