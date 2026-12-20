"use client";

import type { ReactNode } from "react";
import { Dialog, DialogTitle, DrawerContent } from "@ro/ui";

import type { DropHandlers } from "@/lib/hooks/use-context-drop";

/** The Explorer below 1024 px (spec §4.6): a drawer the Files button opens. */
export function ExplorerDrawer({
  open,
  onClose,
  dropHandlers,
  overlay,
  children,
}: {
  open: boolean;
  onClose: () => void;
  dropHandlers: DropHandlers;
  /** Shown over the drawer while a file is dragged. */
  overlay: ReactNode;
  children: ReactNode;
}) {
  return (
    <Dialog open={open} onOpenChange={(next) => !next && onClose()}>
      <DrawerContent
        data-testid="explorer-drawer"
        aria-describedby={undefined}
        // Esc in a folder's menu closes the menu, not the drawer.
        onEscapeKeyDown={(e) => {
          if ((e.target as Element | null)?.closest?.("[role=menu]")) e.preventDefault();
        }}
      >
        <DialogTitle className="sr-only">Files</DialogTitle>
        {/* The drawer takes drops as the panel does (spec §4.6). */}
        <div className="relative h-full" {...dropHandlers}>
          {overlay}
          {children}
        </div>
      </DrawerContent>
    </Dialog>
  );
}
