import type { ReactNode } from "react";

import { cn } from "./utils";

export interface DataTableColumn<T> {
  key: string;
  header: ReactNode;
  cell: (row: T) => ReactNode;
  /** Classes for the column's header and cells, as `text-right`. */
  className?: string;
  /** Classes for the column's cells only. */
  cellClassName?: string;
}

type DataAttributes = { [key: `data-${string}`]: string | undefined };

export interface DataTableProps<T> {
  columns: DataTableColumn<T>[];
  rows: T[];
  rowKey: (row: T) => string;
  /** `data-*` attributes for a row, as a test id. */
  rowData?: (row: T) => DataAttributes;
  /** Classes for the scrolling box around the table. */
  className?: string;
  /** Classes for the body, as a font every cell shares. */
  bodyClassName?: string;
}

/** A table with a header row and a row per item; scrolls sideways when narrow. */
export function DataTable<T>({
  columns,
  rows,
  rowKey,
  rowData,
  className,
  bodyClassName,
}: DataTableProps<T>) {
  return (
    <div className={cn("overflow-x-auto", className)}>
      <table className="w-full text-left text-xs">
        <thead className="border-b border-zinc-100 bg-zinc-50 text-xs font-medium text-zinc-600 dark:border-zinc-800 dark:bg-zinc-800/50 dark:text-zinc-300">
          <tr>
            {columns.map((c) => (
              <th key={c.key} className={cn("px-4 py-3", c.className)}>
                {c.header}
              </th>
            ))}
          </tr>
        </thead>
        <tbody className={cn("divide-y divide-zinc-100 dark:divide-zinc-800", bodyClassName)}>
          {rows.map((row) => (
            <tr
              key={rowKey(row)}
              {...rowData?.(row)}
              className="hover:bg-zinc-50/50 dark:hover:bg-zinc-800/30"
            >
              {columns.map((c) => (
                <td key={c.key} className={cn("px-4 py-3", c.className, c.cellClassName)}>
                  {c.cell(row)}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
