---
# Impeccable Design System Tokens
tokens:
  color:
    primitive:
      zinc-50: "#FAFAFA"
      zinc-100: "#F4F4F5"
      zinc-200: "#E4E4E7"
      zinc-300: "#D4D4D8"
      zinc-400: "#A1A1AA"
      zinc-500: "#71717A"
      zinc-600: "#52525B"
      zinc-700: "#3F3F46"
      zinc-800: "#27272A"
      zinc-900: "#18181B"
      zinc-950: "#09090B"
      blue-400: "#60A5FA"
      blue-500: "#3B82F6"
      blue-600: "#2563EB"
      blue-700: "#1D4ED8"
      emerald-400: "#34D399"
      emerald-500: "#10B981"
      emerald-600: "#059669"
      amber-400: "#FBBF24"
      amber-500: "#F59E0B"
      amber-600: "#D97706"
      rose-400: "#FB7185"
      rose-500: "#F43F5E"
      rose-600: "#E11D48"
    semantic:
      bg-canvas: "var(--color-zinc-950)"
      bg-surface: "var(--color-zinc-900)"
      bg-subtle: "var(--color-zinc-800)"
      border-default: "var(--color-zinc-800)"
      border-subtle: "var(--color-zinc-800)/60"
      border-highlight: "var(--color-blue-500)"
      text-primary: "var(--color-zinc-50)"
      text-secondary: "var(--color-zinc-400)"
      text-muted: "var(--color-zinc-500)"
      status-online: "var(--color-emerald-500)"
      status-working: "var(--color-blue-500)"
      status-warning: "var(--color-amber-500)"
      status-danger: "var(--color-rose-500)"
  typography:
    sans: "ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif"
    mono: "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, 'Liberation Mono', 'Courier New', monospace"
  layout:
    top-bar-height: "48px"
    sidebar-width-expanded: "240px"
    sidebar-width-collapsed: "56px"
    workspace-rail-width: "clamp(280px, 24vw, 420px)"
    fleet-card-min-width: "300px"
---

# Remote Orchestrator — Visual Design System (DESIGN.md)

> Grounding source for UI/UX implementation across `apps/web` and `packages/ts/ui`.

---

## 1. Overview & Aesthetic Philosophy

Remote Orchestrator is an industrial-grade operations cockpit for autonomous coding agents. The design aesthetic is **Dark-First, High-Density, Calm Precision, and Monospace-Grounded**.

* **No "AI Slop":** Zero generic purple-to-blue gradients, floating bubbly cards with excessive whitespace, or animated decorative sparkles.
* **Information Density with Breathing Room:** Every pixel serves operational clarity. Telemetry (tokens, costs, load, active slots) is rendered in clean, tabular monospace fonts.
* **Subtle Elevation:** Depth is communicated via 1px crisp borders (`border-zinc-800`) and surface contrast (`zinc-950` vs `zinc-900`), rather than heavy drop shadows.

---

## 2. Color System

### 2.1 Surfaces & Borders
* **Canvas Background:** `bg-zinc-950` (dark) / `bg-zinc-50` (light)
* **Card & Panel Surfaces:** `bg-zinc-900` (dark) / `bg-white` (light)
* **Subtle Inset / Active Elements:** `bg-zinc-800` (dark) / `bg-zinc-100` (light)
* **Borders:** `border-zinc-800` (dark) / `border-zinc-200` (light)

### 2.2 Semantic Accent & Status Palette
* **Emerald (`#10B981`):** Worker `online`, session healthy, prompt cache hit rate high, test suite passed.
* **Blue (`#3B82F6`):** Active agent working, current primary focus, active tab highlight, primary action CTA.
* **Amber (`#F59E0B`):** Approval checkpoint waiting, plan quota window > 75%, high load average warning, context compaction imminent.
* **Rose (`#F43F5E`):** Worker offline / heartbeat drop, process exited with non-zero code, quota exhausted (> 90%), test failure.

---

## 3. Typography & Hierarchy

### 3.1 Font Stacks
* **Prose & Navigation:** System Sans (`ui-sans-serif, system-ui, sans-serif`). Used for page titles, buttons, dialog copy, and general instructions.
* **Telemetry, Code & Identifiers:** Strict Monospace (`ui-monospace, monospace`). Used for:
  * Machine names, hostnames, and IDs (`wrk_...`, `tsess_...`).
  * Token figures, currency costs, and execution times (`$4.12`, `142 tok/s`).
  * Terminal dimensions (`120×34`) and command line paths (`~/projects/web`).

### 3.2 Type Scale
| Size Class | Tailwind Utility | Standard Usage |
|---|---|---|
| **Micro (11px)** | `text-[11px]` | Telemetry labels, uptime stamps, token subtitles, rail headers |
| **Small (12px)** | `text-xs` | Status badges, tag chips, secondary captions, table metadata |
| **Body (14px)** | `text-sm` | Card body copy, list items, dialog descriptions, tab headers |
| **Subheading (16px)** | `text-base` | Worker card titles, modal titles, section headers |
| **Heading (18–20px)** | `text-lg` / `text-xl` | Workspace header title, fleet dashboard summary |

---

## 4. Layout & Responsive Geometry

### 4.1 Global App Shell
* **Top Bar:** 48px fixed height (`h-12`), edge-to-edge. Displays fleet counts, health dot, command palette (`⌘K`), and user account.
* **Navigation Sidebar:** Collapsible (`240px` expanded $\leftrightarrow$ `56px` collapsed $\leftrightarrow$ hidden drawer below `1024px`).
* **Full-Width Pages:** Signed-in dashboards drop `max-w-*` containers to maximize terminal and card visibility across 1440px+ ultra-wide monitors.

### 4.2 Workspace 3-Column Split
* **Left Explorer:** Collapsible (`clamp(220px, 18vw, 320px)`) via `⌘E`. Houses read-only file browser and Context Slot dropzone.
* **Center Terminal:** Flexible `flex-1`, minimum 360px height. Houses `AgentTabStrip` + live xterm.js instance.
* **Right Workspace Rail:** Collapsible (`clamp(280px, 24vw, 420px)`) via `⌘.`. Houses machine specs, update controls, usage, and recent activity.

---

## 5. Components & Interaction Specs

### 5.1 Worker Card (`apps/web/app/components/worker-card.tsx`)
* **Header:** Icon glyph + color avatar, display name, host name / ID, online badge.
* **Middle:** Active agent label, activity dot (pulsing blue when working $\le$ 10s, hollow when idle, grey when exited).
* **Telemetry Section:**
  * Today's cost (`$X.XX` or `$X.XX+` with incomplete disclaimer).
  * Total token count (input + output + cache).
  * Quota window progress bars with reset time countdown (`5h: 68% - resets in 1h 22m`).
* **Footer:** Rename button (`Pencil` icon) + "Open workspace →" link.

### 5.2 Agent Tab Strip (`AgentTabStrip`)
* Slot tabs: `ro-main` (pinned primary), `ro-xxxx` (parallel extra slots), `home` (Home agent), `shell` (system shell).
* Status dots:
  * 🟢 **Pulsing green ring:** Active LLM generation.
  * 🟡 **Solid amber dot:** Local tool execution (`bash`, build).
  * 🔵 **Hollow blue dot:** Waiting for user input.
  * 🔴 **Flashing red dot:** Approval waiting or process error.

---

## 6. Anti-Patterns & Do's / Don'ts

### ❌ Don'ts (Strictly Avoided)
1. **Never parse terminal output:** Never write regex or string matching against xterm escape bytes to infer status.
2. **Never steal terminal keystrokes:** Never bind global single-key shortcuts that swallow `Ctrl-B`, `Ctrl-C`, `Esc`, or arrow keys when typing into an agent.
3. **No emojis as UI icons:** Use curated Lucide SVG icons (`lucide-react`). No cartoon emojis for status.
4. **No fake or simulated metrics:** If a metric cannot be read (e.g. CodeBurn not installed), display the exact install command or state "not reported" rather than making up a number.
5. **No decorative purple AI gradients:** Keep background surfaces neutral zinc (`zinc-950`, `zinc-900`).

### ✅ Do's (Enforced Standards)
1. **Respect prefers-reduced-motion:** All pulsing activity dots must degrade to static filled dots when reduced motion is preferred.
2. **Accessible contrast ratios:** Minimum 4.5:1 text-to-background contrast on all telemetry and monospace labels.
3. **Truncate with tooltips:** Long machine names or directory paths must truncate cleanly with full string tooltips (`title="..."`).
4. **Resilient polling:** Use `useVisibleInterval` to suspend polling when the browser tab is hidden.
