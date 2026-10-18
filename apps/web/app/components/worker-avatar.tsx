import type { WorkerIcon, WorkerIconColor, WorkerIconGlyph } from "@ro/api-client";
import {
  Anchor,
  Bird,
  Bot,
  Cat,
  Cloud,
  Coffee,
  Compass,
  Cpu,
  Dog,
  Fish,
  Flame,
  Gem,
  HardDrive,
  Laptop,
  Leaf,
  type LucideIcon,
  Monitor,
  Moon,
  Mountain,
  Rocket,
  Server,
  Star,
  Sun,
  Turtle,
  Zap,
  cn,
} from "@ro/ui";

export const GLYPHS: Record<WorkerIconGlyph, LucideIcon> = {
  server: Server,
  laptop: Laptop,
  monitor: Monitor,
  cpu: Cpu,
  "hard-drive": HardDrive,
  cloud: Cloud,
  bot: Bot,
  rocket: Rocket,
  zap: Zap,
  flame: Flame,
  leaf: Leaf,
  mountain: Mountain,
  sun: Sun,
  moon: Moon,
  star: Star,
  gem: Gem,
  anchor: Anchor,
  compass: Compass,
  coffee: Coffee,
  bird: Bird,
  cat: Cat,
  dog: Dog,
  fish: Fish,
  turtle: Turtle,
};

// Whole class names, so Tailwind finds them in the source.
export const COLOR_CLASSES: Record<WorkerIconColor, { tile: string; swatch: string }> = {
  red: {
    tile: "bg-red-100 text-red-700 dark:bg-red-950 dark:text-red-300",
    swatch: "bg-red-500",
  },
  orange: {
    tile: "bg-orange-100 text-orange-700 dark:bg-orange-950 dark:text-orange-300",
    swatch: "bg-orange-500",
  },
  amber: {
    tile: "bg-amber-100 text-amber-800 dark:bg-amber-950 dark:text-amber-300",
    swatch: "bg-amber-500",
  },
  emerald: {
    tile: "bg-emerald-100 text-emerald-700 dark:bg-emerald-950 dark:text-emerald-300",
    swatch: "bg-emerald-500",
  },
  teal: {
    tile: "bg-teal-100 text-teal-700 dark:bg-teal-950 dark:text-teal-300",
    swatch: "bg-teal-500",
  },
  sky: {
    tile: "bg-sky-100 text-sky-700 dark:bg-sky-950 dark:text-sky-300",
    swatch: "bg-sky-500",
  },
  violet: {
    tile: "bg-violet-100 text-violet-700 dark:bg-violet-950 dark:text-violet-300",
    swatch: "bg-violet-500",
  },
  pink: {
    tile: "bg-pink-100 text-pink-700 dark:bg-pink-950 dark:text-pink-300",
    swatch: "bg-pink-500",
  },
};

const SIZES = {
  sm: { tile: "h-5 w-5 rounded", glyph: "h-3 w-3" },
  md: { tile: "h-8 w-8 rounded-lg", glyph: "h-4 w-4" },
  lg: { tile: "h-10 w-10 rounded-lg", glyph: "h-5 w-5" },
} as const;

interface WorkerAvatarProps {
  icon: WorkerIcon;
  size?: keyof typeof SIZES;
  className?: string;
}

/** A worker's icon: its glyph on a tile in its colour (D-032). Decorative. */
export function WorkerAvatar({ icon, size = "md", className }: WorkerAvatarProps) {
  const Glyph = GLYPHS[icon.glyph] ?? Server;
  const colors = COLOR_CLASSES[icon.color] ?? COLOR_CLASSES.sky;
  return (
    <span
      aria-hidden
      data-testid="worker-avatar"
      data-icon={`${icon.glyph}:${icon.color}`}
      className={cn(
        "inline-flex shrink-0 items-center justify-center",
        SIZES[size].tile,
        colors.tile,
        className,
      )}
    >
      <Glyph className={SIZES[size].glyph} strokeWidth={2} />
    </span>
  );
}
