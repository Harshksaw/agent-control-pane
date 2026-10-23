# Run Control Brand Design

Decision: D-044 (approved by the owner, 22–23 Oct).

## Intent

Replace the public-facing “Remote Orchestrator” identity with **Run Control**: a calm, serious identity for operators who run coding agents on machines they own and need to remain visibly in control.

Primary message:

> Run coding agents on your machines. Keep control.

The brand should feel like infrastructure software, not an AI chatbot. It should emphasize observable execution and human intervention without implying that the current host execution model is a hardened security sandbox.

## Goals

- Use **Run Control** consistently as the public product name.
- Introduce a distinctive, compact mark combining a terminal prompt with an incomplete operational boundary.
- Preserve the existing blue/graphite visual direction and work in light and dark themes.
- Keep the mark legible at favicon size and pair it with visible text wherever space permits.
- Centralize public brand copy so metadata, navigation, and landing content do not drift.

## Non-goals

- Do not rename the repository, binaries, CLI commands, environment variables, packages, API routes, protobufs, database entities, or `ro` identifiers.
- Do not change product behavior, architecture, authentication, terminal transport, or worker enrollment.
- Do not claim sandboxing, guaranteed safety, or policy enforcement that the current product does not provide.
- Do not redesign general worker, status, or action icons as part of this change.

## Anti-goals

- No robot, brain, sparkle, shield, or padlock logo motifs.
- No futuristic or playful AI-assistant styling.
- No icon-only brand treatment where users need to identify the product.
- No duplicated raster and vector sources that can drift independently.

## Constraints

- Work is limited to `apps/web` and its UI tests, consistent with the repository ownership rules.
- The responsive layout on `main` (`ui/mobile-responsive`, merged 22 Oct) must be kept.
- Existing internal `RO_*` configuration remains stable.
- The SVG is the canonical icon source; Next.js metadata may expose it directly.
- Brand text must remain accessible even when the decorative mark is hidden from assistive technology.

## Approaches considered

### 1. Run Control with a bounded-terminal mark — selected

Use a direct product name and a geometric mark built from an incomplete rounded boundary, terminal chevron, and deliberate control bar. This is the clearest expression of serious infrastructure plus operator control. The descriptive name is less ownable than an invented word, but it explains the product immediately and avoids a misleading security promise.

### 2. Agent Operations with a fleet/status mark

This would make future fleet management obvious and sound enterprise-ready. It was not selected because it is generic, impersonal, and underplays the product’s most important promise: the operator can intervene in a run.

### 3. R/O with a “Run / Observe” monogram

This would preserve the existing `RO` visual shorthand and minimize visual change. It was not selected because “observe” understates control and the abbreviation requires explanation before it communicates value.

## Visual design

### Mark

The mark uses a 32-by-32 view box:

- A dark graphite rounded-square field provides consistency on mixed backgrounds.
- An incomplete blue boundary communicates a controlled execution area without resembling a security shield.
- A white terminal chevron identifies the product as developer infrastructure.
- A short amber or blue vertical control bar represents a gate, pause point, or operator intervention.
- Fine detail must be removed if it does not survive at 16 pixels.

The cockpit/HUD icon Codex sketched on 22 Oct (never committed; `CockpitIcon` in `~/worktree-archive/2026-10-23/codex-untracked-brand.tgz` and in a stash) is treated as source exploration, not discarded work. Its terminal chevron, dark field, and open circular boundary should be simplified into the Run Control mark rather than replaced with an unrelated concept.

### Color

- Graphite/navy: base surfaces and icon field.
- Operational blue: links, primary actions, live connections, and the main mark.
- Safety amber: approvals and waiting-for-operator states only.
- Emerald: healthy or connected states only.
- Red: destructive actions, failures, and stop controls only.

### Typography and tone

Use the existing application typography. Copy should be concise, factual, and operational. Prefer “run,” “watch,” “resume,” “approve,” and “stop” over broad claims such as “autonomous,” “secure,” or “fully managed.”

## UI changes

- Application metadata uses `Run Control` as the default title and title-template suffix.
- The authenticated application shell shows the Run Control mark and name.
- The public landing navigation and hero use the new name and primary message.
- Installation-page metadata and navigation use the new name.
- Authentication/setup surfaces use the centralized public name wherever they currently identify the product.
- Existing copy that refers to the architectural “control plane” remains unchanged when it describes a component rather than the brand.

## Implementation shape

- Add a small brand module containing the product name, tagline, and description.
- Replace the exploratory `CockpitIcon` component with a provider-neutral `RunControlIcon` component.
- Use one canonical SVG source for metadata/favicon delivery and keep the React component geometrically equivalent.
- Update existing UI assertions from “Remote Orchestrator” to “Run Control” and add focused coverage for the centralized metadata/copy.

## Acceptance criteria

- Every public product-name occurrence in `apps/web` reads `Run Control`; internal `RO_*` identifiers remain unchanged.
- The header and landing page render the Run Control mark with adjacent visible product text.
- Browser metadata uses `Run Control` consistently.
- The SVG remains recognizable in a 16-by-16 rendering and works on light and dark surfaces.
- No wording claims hardened isolation or guaranteed safety.
- Web unit tests, UI tests relevant to branding, lint, and the production web build pass.

## Builder choices

- Exact SVG path geometry may be adjusted during implementation to improve small-size rendering, provided the conceptual elements and color semantics above remain intact.
- Existing responsive-layout edits should be merged around, not reformatted or rewritten.
- If duplicate icon files are required by Next.js routing conventions, generate or copy them from the same reviewed SVG geometry and document which file is canonical.
