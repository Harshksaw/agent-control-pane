import { useEffect } from "react";

/**
 * A file dropped where nothing takes it would open in place of the page,
 * ending its uploads and terminals. Drop targets (the Context section,
 * D-069) take their own drops first, by calling preventDefault.
 */
export function useFileDropGuard(): void {
  useEffect(() => {
    const guard = (e: DragEvent) => {
      if (
        e.defaultPrevented ||
        !e.dataTransfer ||
        !Array.from(e.dataTransfer.types).includes("Files")
      )
        return;
      e.preventDefault();
      if (e.type === "dragover") e.dataTransfer.dropEffect = "none";
    };
    window.addEventListener("dragover", guard);
    window.addEventListener("drop", guard);
    return () => {
      window.removeEventListener("dragover", guard);
      window.removeEventListener("drop", guard);
    };
  }, []);
}
