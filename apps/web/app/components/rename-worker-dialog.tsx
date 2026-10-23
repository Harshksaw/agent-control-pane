"use client";

import { useState } from "react";
import { ApiError, type Worker, type WorkerIcon, type WorkerUpdate } from "@ro/api-client";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Dices,
  Input,
  cn,
} from "@ro/ui";

import { ICON_COLORS, ICON_GLYPHS, iconOf, nameProblem, randomName } from "@/lib/worker-appearance";
import { COLOR_CLASSES, GLYPHS, WorkerAvatar } from "./worker-avatar";

interface RenameWorkerDialogProps {
  worker: Worker;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Sends the change; the dialog closes when it resolves and shows its error when it throws. */
  onSave: (update: WorkerUpdate) => Promise<void>;
}

/** Rename a worker and pick its icon (D-032, spec §12.3). */
export function RenameWorkerDialog({
  worker,
  open,
  onOpenChange,
  onSave,
}: RenameWorkerDialogProps) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent data-testid="rename-worker-dialog">
        {/* Mounted only while open, so each opening starts from the worker as it is. */}
        <RenameForm worker={worker} onCancel={() => onOpenChange(false)} onSave={onSave} />
      </DialogContent>
    </Dialog>
  );
}

function sameIcon(a: WorkerIcon | null | undefined, b: WorkerIcon) {
  return a?.glyph === b.glyph && a?.color === b.color;
}

function RenameForm({
  worker,
  onCancel,
  onSave,
}: {
  worker: Worker;
  onCancel: () => void;
  onSave: (update: WorkerUpdate) => Promise<void>;
}) {
  const [name, setName] = useState(worker.name ?? "");
  // Reset to host name: the field empties and Save sends name: null.
  const [useHostName, setUseHostName] = useState(worker.name === null);
  const [icon, setIcon] = useState<WorkerIcon>(iconOf(worker));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const problem = useHostName ? null : nameProblem(name);
  const shownName = useHostName ? worker.host_name : name.trim() || worker.host_name;

  const update: WorkerUpdate = {};
  if (useHostName) {
    if (worker.name !== null) update.name = null;
  } else if (name.trim() !== (worker.name ?? "")) {
    update.name = name.trim();
  }
  // A worker with no icon shows a derived one; leaving it untouched keeps it derived.
  if (!sameIcon(worker.icon, icon) && !(worker.icon === null && sameIcon(iconOf(worker), icon))) {
    update.icon = icon;
  }
  const changed = Object.keys(update).length > 0;

  const typeName = (value: string) => {
    setName(value);
    setUseHostName(false);
    setError(null);
  };

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    if (problem || !changed) return;
    setSaving(true);
    setError(null);
    try {
      await onSave(update);
    } catch (err) {
      setError(
        err instanceof ApiError && err.problem?.detail
          ? err.problem.detail
          : "Could not save. Try again.",
      );
      setSaving(false);
    }
  };

  return (
    <form onSubmit={save} className="space-y-5">
      <DialogHeader>
        <DialogTitle>Rename worker</DialogTitle>
        <DialogDescription>
          The name and icon are only for the dashboard. The machine keeps its host name,{" "}
          <span className="font-mono">{worker.host_name}</span>.
        </DialogDescription>
      </DialogHeader>

      {/* Preview */}
      <div className="flex items-center gap-3 rounded-lg border border-zinc-200 p-3 dark:border-zinc-800">
        <WorkerAvatar icon={icon} size="lg" />
        <div className="min-w-0">
          <p
            data-testid="rename-preview-name"
            className="truncate font-semibold text-zinc-900 dark:text-zinc-100"
          >
            {shownName}
          </p>
          <p className="truncate font-mono text-xs text-zinc-400">{worker.id}</p>
        </div>
      </div>

      {/* Name */}
      <div className="space-y-1.5">
        <label
          htmlFor="worker-name"
          className="text-xs font-medium text-zinc-600 dark:text-zinc-300"
        >
          Name
        </label>
        <div className="flex gap-2">
          <Input
            id="worker-name"
            data-testid="rename-name-input"
            value={name}
            placeholder={worker.host_name}
            autoComplete="off"
            onChange={(e) => typeName(e.target.value)}
            aria-invalid={problem !== null}
            aria-describedby="worker-name-help"
          />
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-testid="rename-random-button"
            title="Random name"
            aria-label="Random name"
            onClick={() => typeName(randomName())}
            className="h-9 shrink-0 px-2.5"
          >
            <Dices className="h-4 w-4" />
          </Button>
        </div>
        <div id="worker-name-help" className="flex items-center justify-between text-xs">
          <span className={problem ? "text-rose-600 dark:text-rose-400" : "text-zinc-400"}>
            {useHostName ? "Shows the host name." : (problem ?? "Shown on the dashboard.")}
          </span>
          {!useHostName && (
            <button
              type="button"
              data-testid="rename-reset-button"
              onClick={() => {
                setName("");
                setUseHostName(true);
                setError(null);
              }}
              className="font-medium text-zinc-600 underline hover:text-zinc-900 dark:text-zinc-300 dark:hover:text-white"
            >
              Reset to host name
            </button>
          )}
        </div>
      </div>

      {/* Icon */}
      <fieldset className="space-y-2">
        <legend className="text-xs font-medium text-zinc-600 dark:text-zinc-300">Icon</legend>
        <div className="grid grid-cols-6 sm:grid-cols-8 gap-1.5">
          {ICON_GLYPHS.map((glyph) => {
            const Glyph = GLYPHS[glyph];
            const selected = icon.glyph === glyph;
            return (
              <button
                key={glyph}
                type="button"
                data-testid={`rename-glyph-${glyph}`}
                aria-label={glyph}
                aria-pressed={selected}
                title={glyph}
                onClick={() => setIcon({ ...icon, glyph })}
                className={cn(
                  "flex h-9 items-center justify-center rounded-lg border transition-colors touch-manipulation",
                  selected
                    ? cn("border-transparent", COLOR_CLASSES[icon.color].tile)
                    : "border-zinc-200 text-zinc-500 hover:border-zinc-400 hover:text-zinc-800 dark:border-zinc-800 dark:text-zinc-400 dark:hover:border-zinc-600 dark:hover:text-zinc-100",
                )}
              >
                <Glyph className="h-4 w-4" />
              </button>
            );
          })}
        </div>
        <div className="flex flex-wrap gap-2 pt-1">
          {ICON_COLORS.map((color) => {
            const selected = icon.color === color;
            return (
              <button
                key={color}
                type="button"
                data-testid={`rename-color-${color}`}
                aria-label={color}
                aria-pressed={selected}
                title={color}
                onClick={() => setIcon({ ...icon, color })}
                className={cn(
                  "h-6 w-6 rounded-full ring-offset-2 ring-offset-white transition-shadow dark:ring-offset-zinc-950 touch-manipulation",
                  COLOR_CLASSES[color].swatch,
                  selected
                    ? "ring-2 ring-zinc-900 dark:ring-zinc-100"
                    : "hover:ring-2 hover:ring-zinc-300 dark:hover:ring-zinc-600",
                )}
              />
            );
          })}
        </div>
      </fieldset>

      {error && (
        <p
          role="alert"
          data-testid="rename-error"
          className="text-sm text-rose-600 dark:text-rose-400"
        >
          {error}
        </p>
      )}

      <DialogFooter className="gap-2 flex-col-reverse sm:flex-row">
        <Button
          type="button"
          variant="outline"
          onClick={onCancel}
          disabled={saving}
          className="w-full sm:w-auto"
        >
          Cancel
        </Button>
        <Button
          type="submit"
          data-testid="rename-save-button"
          disabled={saving || problem !== null || !changed}
          className="w-full sm:w-auto"
        >
          {saving ? "Saving…" : "Save"}
        </Button>
      </DialogFooter>
    </form>
  );
}
