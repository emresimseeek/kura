import type { ReactNode } from "react";
import { SortableList } from "@/components/sortable-list";
import { EditDelete, rowClass, rowsClass } from "./layout";

interface SortableRowsProps<T extends { id: string; name: string }> {
  items: readonly T[];
  disabled: boolean;
  /** The item and what it now follows, "" for the front. */
  onMove: (id: string, afterId: string) => Promise<unknown>;
  onEdit: (item: T) => void;
  onDelete: (item: T) => void;
  children: (item: T) => ReactNode;
}

/** Settings rows that can be reordered, edited and deleted. */
export function SortableRows<T extends { id: string; name: string }>({
  items,
  disabled,
  onMove,
  onEdit,
  onDelete,
  children,
}: SortableRowsProps<T>) {
  return (
    <SortableList
      items={items}
      disabled={disabled}
      onMove={onMove}
      className={rowsClass}
      rowClassName={rowClass}
    >
      {(item, handle) => (
        <>
          {handle}
          <div className="flex min-w-0 flex-1 items-center gap-2">{children(item)}</div>
          {!disabled && (
            <EditDelete
              name={item.name}
              onEdit={() => onEdit(item)}
              onDelete={() => onDelete(item)}
            />
          )}
        </>
      )}
    </SortableList>
  );
}
