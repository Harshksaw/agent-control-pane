"use client";

import { ChevronRight } from "lucide-react";
import {
  createContext,
  type CSSProperties,
  type KeyboardEvent,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

import { cn } from "./utils";

const MenuContext = createContext<{ close: (refocus: boolean) => void }>({ close: () => {} });

/** What the trigger button needs; spread it onto a <button>. */
export interface MenuTriggerProps {
  ref: (el: HTMLButtonElement | null) => void;
  type: "button";
  "aria-haspopup": "menu";
  "aria-expanded": boolean;
  "aria-controls": string | undefined;
  onClick: () => void;
}

export interface MenuProps {
  /** Renders the button that opens the menu. */
  trigger: (props: MenuTriggerProps) => ReactNode;
  /** The menu's accessible name. */
  label: string;
  /** Which edge of the trigger the menu lines up with. */
  align?: "start" | "end";
  children: ReactNode;
  className?: string;
  "data-testid"?: string;
}

const GAP_PX = 4;
const MARGIN_PX = 8;

function enabledItems(root: HTMLElement | null): HTMLElement[] {
  return root
    ? Array.from(
        root.querySelectorAll<HTMLElement>('[role="menuitem"]:not([aria-disabled="true"])'),
      )
    : [];
}

/**
 * A button that opens a list of actions. Fixed to the viewport, so a
 * scrolling or clipping parent does not cut it off; it closes on a click
 * elsewhere, Escape, Tab, scrolling and resizing. Arrow keys, Home and End
 * move between the items that can be chosen.
 */
export function Menu({
  trigger,
  label,
  align = "start",
  children,
  className,
  "data-testid": testId,
}: MenuProps) {
  const [open, setOpen] = useState(false);
  const [style, setStyle] = useState<CSSProperties>({ visibility: "hidden" });
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const id = useId();

  const close = useCallback((refocus: boolean) => {
    setOpen(false);
    setStyle({ visibility: "hidden" });
    if (refocus) triggerRef.current?.focus();
  }, []);

  // Placed before paint: below the trigger, or above it when there is no
  // room, and never past the viewport's edges.
  useLayoutEffect(() => {
    if (!open) return;
    const t = triggerRef.current?.getBoundingClientRect();
    const m = contentRef.current?.getBoundingClientRect();
    if (!t || !m) return;
    const maxLeft = window.innerWidth - m.width - MARGIN_PX;
    const left = Math.max(
      MARGIN_PX,
      Math.min(align === "end" ? t.right - m.width : t.left, maxLeft),
    );
    const below = t.bottom + GAP_PX;
    const top =
      below + m.height > window.innerHeight - MARGIN_PX
        ? Math.max(MARGIN_PX, t.top - GAP_PX - m.height)
        : below;
    setStyle({ left, top });
  }, [open, align]);

  useEffect(() => {
    if (!open) return;
    // The first item that can be chosen; the menu itself when none can, so
    // Escape and Tab still reach it rather than leaving it open behind the trigger.
    const first = requestAnimationFrame(() =>
      (enabledItems(contentRef.current)[0] ?? contentRef.current)?.focus(),
    );
    const outside = (e: Event) => {
      const target = e.target as Node | null;
      if (contentRef.current?.contains(target) || triggerRef.current?.contains(target)) return;
      close(false);
    };
    const away = () => close(false);
    document.addEventListener("pointerdown", outside, true);
    document.addEventListener("scroll", outside, true);
    window.addEventListener("resize", away);
    return () => {
      cancelAnimationFrame(first);
      document.removeEventListener("pointerdown", outside, true);
      document.removeEventListener("scroll", outside, true);
      window.removeEventListener("resize", away);
    };
  }, [open, close]);

  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const items = enabledItems(contentRef.current);
    const at = items.indexOf(document.activeElement as HTMLElement);
    const move = (i: number) => items[(i + items.length) % items.length]?.focus();
    switch (e.key) {
      case "ArrowDown":
        e.preventDefault();
        move(at + 1);
        break;
      case "ArrowUp":
        e.preventDefault();
        move(at < 0 ? -1 : at - 1);
        break;
      case "Home":
        e.preventDefault();
        move(0);
        break;
      case "End":
        e.preventDefault();
        move(-1);
        break;
      case "Escape":
        e.preventDefault();
        e.stopPropagation();
        close(true);
        break;
      case "Tab":
        close(false);
        break;
    }
  };

  return (
    <MenuContext.Provider value={{ close }}>
      {trigger({
        ref: (el) => {
          triggerRef.current = el;
        },
        type: "button",
        "aria-haspopup": "menu",
        "aria-expanded": open,
        "aria-controls": open ? id : undefined,
        onClick: () => (open ? close(false) : setOpen(true)),
      })}
      {open && (
        <div
          ref={contentRef}
          id={id}
          role="menu"
          aria-label={label}
          tabIndex={-1}
          data-testid={testId}
          onKeyDown={onKeyDown}
          style={style}
          className={cn(
            "fixed z-50 min-w-48 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-zinc-950 dark:focus-visible:ring-zinc-300 max-w-[calc(100vw-16px)] rounded-xl border border-zinc-200 bg-white p-1 text-sm shadow-xl shadow-zinc-950/10 dark:border-zinc-800 dark:bg-zinc-900",
            className,
          )}
        >
          {children}
        </div>
      )}
    </MenuContext.Provider>
  );
}

export interface MenuItemProps {
  children: ReactNode;
  /** Runs when chosen; the menu then closes. */
  onSelect?: () => void;
  /** Disabled items stay visible and say why, here. */
  disabledReason?: string | null;
  /** Shown under the label, muted. */
  hint?: ReactNode;
  icon?: ReactNode;
  tone?: "default" | "danger";
  inset?: boolean;
  "data-testid"?: string;
}

const itemClass =
  "flex w-full items-start gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs outline-none transition-colors";

export function MenuItem({
  children,
  onSelect,
  disabledReason,
  hint,
  icon,
  tone = "default",
  inset = false,
  "data-testid": testId,
}: MenuItemProps) {
  const { close } = useContext(MenuContext);
  const disabled = Boolean(disabledReason);
  return (
    <button
      type="button"
      role="menuitem"
      tabIndex={-1}
      aria-disabled={disabled || undefined}
      title={disabledReason ?? undefined}
      data-testid={testId}
      onClick={() => {
        if (disabled) return;
        close(true);
        onSelect?.();
      }}
      className={cn(
        itemClass,
        inset && "pl-7",
        disabled
          ? "cursor-not-allowed text-zinc-400 dark:text-zinc-500"
          : tone === "danger"
            ? "text-rose-600 hover:bg-rose-50 focus:bg-rose-50 dark:text-rose-400 dark:hover:bg-rose-950/40 dark:focus:bg-rose-950/40"
            : "text-zinc-800 hover:bg-zinc-100 focus:bg-zinc-100 dark:text-zinc-200 dark:hover:bg-zinc-800 dark:focus:bg-zinc-800",
      )}
    >
      {icon && <span className="mt-0.5 shrink-0 [&_svg]:h-3.5 [&_svg]:w-3.5">{icon}</span>}
      <span className="min-w-0 flex-1">
        <span className="block">{children}</span>
        {(hint || disabledReason) && (
          <span className="block text-[11px] text-zinc-400 dark:text-zinc-500">
            {disabledReason ?? hint}
          </span>
        )}
      </span>
    </button>
  );
}

export interface MenuSubProps {
  label: ReactNode;
  icon?: ReactNode;
  children: ReactNode;
  disabledReason?: string | null;
  "data-testid"?: string;
}

/**
 * A group of items that unfolds in place under its label ("Change agent ▸"),
 * which works the same with a finger, a mouse or the keyboard (→ opens it,
 * ← closes it).
 */
export function MenuSub({
  label,
  icon,
  children,
  disabledReason,
  "data-testid": testId,
}: MenuSubProps) {
  const [open, setOpen] = useState(false);
  const labelRef = useRef<HTMLButtonElement>(null);
  const groupRef = useRef<HTMLDivElement>(null);
  const groupId = useId();
  const disabled = Boolean(disabledReason);

  const unfold = () => {
    setOpen(true);
    requestAnimationFrame(() => enabledItems(groupRef.current)[0]?.focus());
  };

  return (
    <div>
      <button
        ref={labelRef}
        type="button"
        role="menuitem"
        tabIndex={-1}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? groupId : undefined}
        aria-disabled={disabled || undefined}
        title={disabledReason ?? undefined}
        data-testid={testId}
        onClick={() => !disabled && (open ? setOpen(false) : unfold())}
        onKeyDown={(e) => {
          if (e.key === "ArrowRight" && !disabled) {
            e.preventDefault();
            unfold();
          }
        }}
        className={cn(
          itemClass,
          disabled
            ? "cursor-not-allowed text-zinc-400 dark:text-zinc-500"
            : "text-zinc-800 hover:bg-zinc-100 focus:bg-zinc-100 dark:text-zinc-200 dark:hover:bg-zinc-800 dark:focus:bg-zinc-800",
        )}
      >
        {icon && <span className="mt-0.5 shrink-0 [&_svg]:h-3.5 [&_svg]:w-3.5">{icon}</span>}
        <span className="min-w-0 flex-1">
          <span className="block">{label}</span>
          {disabledReason && (
            <span className="block text-[11px] text-zinc-400 dark:text-zinc-500">
              {disabledReason}
            </span>
          )}
        </span>
        <ChevronRight
          aria-hidden="true"
          className={cn("mt-0.5 h-3.5 w-3.5 shrink-0 transition-transform", open && "rotate-90")}
        />
      </button>
      {open && (
        <div
          ref={groupRef}
          id={groupId}
          role="group"
          onKeyDown={(e) => {
            if (e.key === "ArrowLeft") {
              e.preventDefault();
              e.stopPropagation();
              setOpen(false);
              labelRef.current?.focus();
            }
          }}
        >
          {children}
        </div>
      )}
    </div>
  );
}

export function MenuSeparator() {
  return <div role="separator" className="my-1 h-px bg-zinc-100 dark:bg-zinc-800" />;
}
