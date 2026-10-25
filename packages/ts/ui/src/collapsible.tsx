import { useId, useState, type ReactNode } from "react";
import { ChevronDown } from "lucide-react";

import { cn } from "./utils";

export interface CollapsibleSectionProps {
  title: ReactNode;
  children: ReactNode;
  /** Uncontrolled starting state. */
  defaultOpen?: boolean;
  /** Controlled state; pass with onOpenChange. */
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  /** Shown at the right of the header row, outside the toggle button. */
  actions?: ReactNode;
  className?: string;
  headerClassName?: string;
  bodyClassName?: string;
  "data-testid"?: string;
}

/**
 * A titled section whose body folds away. The header is a real button, so
 * Enter and Space toggle it and `aria-expanded` tells assistive tech.
 */
export function CollapsibleSection({
  title,
  children,
  defaultOpen = true,
  open,
  onOpenChange,
  actions,
  className,
  headerClassName,
  bodyClassName,
  "data-testid": testId,
}: CollapsibleSectionProps) {
  const [ownOpen, setOwnOpen] = useState(defaultOpen);
  const isOpen = open ?? ownOpen;
  const bodyId = useId();

  const toggle = () => {
    const next = !isOpen;
    if (open === undefined) setOwnOpen(next);
    onOpenChange?.(next);
  };

  return (
    <section className={className} data-testid={testId} data-state={isOpen ? "open" : "closed"}>
      <div className={cn("flex items-center gap-2", headerClassName)}>
        <button
          type="button"
          onClick={toggle}
          aria-expanded={isOpen}
          aria-controls={bodyId}
          data-testid={testId ? `${testId}-toggle` : undefined}
          className="flex min-w-0 flex-1 items-center gap-1.5 rounded text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-blue-500/60"
        >
          <ChevronDown
            aria-hidden="true"
            className={cn(
              "h-3.5 w-3.5 shrink-0 text-zinc-400 transition-transform",
              !isOpen && "-rotate-90",
            )}
          />
          <span className="min-w-0 truncate">{title}</span>
        </button>
        {actions}
      </div>
      <div id={bodyId} hidden={!isOpen} className={bodyClassName}>
        {children}
      </div>
    </section>
  );
}
