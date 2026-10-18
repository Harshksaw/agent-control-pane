import type { Worker, WorkerIcon, WorkerIconColor, WorkerIconGlyph } from "@ro/api-client";

// A worker's icon and random names (D-032, spec §12). The glyph and colour
// lists are the OpenAPI enums; `satisfies` below makes a value missing here,
// or one the API no longer has, a type error.

const glyphOrder = {
  server: 0,
  laptop: 1,
  monitor: 2,
  cpu: 3,
  "hard-drive": 4,
  cloud: 5,
  bot: 6,
  rocket: 7,
  zap: 8,
  flame: 9,
  leaf: 10,
  mountain: 11,
  sun: 12,
  moon: 13,
  star: 14,
  gem: 15,
  anchor: 16,
  compass: 17,
  coffee: 18,
  bird: 19,
  cat: 20,
  dog: 21,
  fish: 22,
  turtle: 23,
} satisfies Record<WorkerIconGlyph, number>;

const colorOrder = {
  red: 0,
  orange: 1,
  amber: 2,
  emerald: 3,
  teal: 4,
  sky: 5,
  violet: 6,
  pink: 7,
} satisfies Record<WorkerIconColor, number>;

/** The glyphs in the order the picker shows them (the API's order). */
export const ICON_GLYPHS = Object.keys(glyphOrder) as WorkerIconGlyph[];
/** The colours in the order the picker shows them. */
export const ICON_COLORS = Object.keys(colorOrder) as WorkerIconColor[];

/** A stable 32-bit hash (FNV-1a) of a string. */
function hash(s: string): number {
  let h = 0x811c9dc5;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 0x01000193);
  }
  return h >>> 0;
}

/**
 * The icon for a worker with none set: derived from its id, so it is the
 * same on every page and every visit, and older workers need no backfill.
 */
export function defaultIcon(workerId: string): WorkerIcon {
  const h = hash(workerId);
  return {
    glyph: ICON_GLYPHS[h % ICON_GLYPHS.length]!,
    color: ICON_COLORS[Math.floor(h / ICON_GLYPHS.length) % ICON_COLORS.length]!,
  };
}

/** The icon to draw for a worker: the owner's, otherwise the derived one. */
export function iconOf(worker: Pick<Worker, "id" | "icon">): WorkerIcon {
  return worker.icon ?? defaultIcon(worker.id);
}

// Copies of the Go lists in domain/worker/appearance.go, so the 🎲 button
// needs no round trip. They need not match exactly: any name is valid.
const ADJECTIVES = [
  "agile", "amber", "bold", "brave", "bright", "brisk", "calm", "clever",
  "cosmic", "crisp", "curious", "daring", "deft", "eager", "early", "fancy",
  "fearless", "fleet", "gentle", "giddy", "glad", "golden", "grand", "happy",
  "hardy", "humble", "jolly", "keen", "kind", "lively", "lucky", "lunar",
  "mellow", "merry", "mighty", "misty", "nimble", "noble", "patient", "plucky",
  "polite", "proud", "quick", "quiet", "rapid", "ready", "robust", "rustic",
  "shiny", "silent", "sleek", "snappy", "solar", "spry", "steady", "sunny",
  "swift", "tidy", "trusty", "vivid", "wise", "witty", "zany", "zesty",
]; // prettier-ignore
const ANIMALS = [
  "badger", "beaver", "bison", "bobcat", "condor", "corgi", "coyote", "crane",
  "dingo", "dolphin", "eagle", "falcon", "ferret", "finch", "fox", "gecko",
  "gibbon", "heron", "ibis", "impala", "jackal", "jaguar", "koala", "lemur",
  "lynx", "magpie", "marmot", "marten", "mole", "moose", "narwhal", "newt",
  "ocelot", "orca", "osprey", "otter", "owl", "panda", "panther", "pelican",
  "penguin", "puffin", "quail", "raccoon", "raven", "robin", "salmon", "seal",
  "shrike", "sloth", "sparrow", "squid", "stoat", "swan", "tapir", "tiger",
  "toucan", "viper", "walrus", "weasel", "wombat", "wren", "yak", "zebra",
]; // prettier-ignore

function pick<T>(list: readonly T[], random: () => number): T {
  return list[Math.floor(random() * list.length)]!;
}

/** A random name such as "brave-otter". */
export function randomName(random: () => number = Math.random): string {
  return `${pick(ADJECTIVES, random)}-${pick(ANIMALS, random)}`;
}

/** The longest name the API accepts. */
export const MAX_NAME_LENGTH = 64;

/** Why a typed name would be refused, or null when it is fine. */
export function nameProblem(name: string): string | null {
  const trimmed = name.trim();
  if (trimmed === "") return "Enter a name, or reset to the host name.";
  if ([...trimmed].length > MAX_NAME_LENGTH) return `At most ${MAX_NAME_LENGTH} characters.`;
  if (/[\u0000-\u001f\u007f-\u009f]/.test(trimmed)) return "No control characters.";
  return null;
}
