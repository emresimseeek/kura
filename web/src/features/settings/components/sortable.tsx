import { Pencil, Trash2 } from "lucide-react";
import type { ReactNode } from "react";
import { IconButton } from "@/components/icon-button";
import { SortableList } from "@/components/sortable-list";
import { t } from "@/i18n";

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
      className="divide-y border-y"
      rowClassName="flex min-h-10 items-center gap-2 py-1.5"
    >
      {(item, handle) => (
        <>
          {handle}
          <div className="flex min-w-0 flex-1 items-center gap-2">{children(item)}</div>
          {!disabled && (
            <>
              <IconButton
                label={t("settings.editItem", { name: item.name })}
                onClick={() => onEdit(item)}
              >
                <Pencil aria-hidden="true" />
              </IconButton>
              <IconButton
                edge="end"
                label={t("settings.deleteItem", { name: item.name })}
                onClick={() => onDelete(item)}
              >
                <Trash2 aria-hidden="true" />
              </IconButton>
            </>
          )}
        </>
      )}
    </SortableList>
  );
}
