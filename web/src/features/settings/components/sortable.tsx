import {
  closestCenter,
  DndContext,
  type DragEndEvent,
  KeyboardSensor,
  PointerSensor,
  type UniqueIdentifier,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import { restrictToVerticalAxis } from "@dnd-kit/modifiers";
import {
  arrayMove,
  SortableContext,
  sortableKeyboardCoordinates,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { GripVertical, Pencil, Trash2 } from "lucide-react";
import { type ReactNode, useState } from "react";
import { IconButton } from "@/components/icon-button";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

interface Item {
  id: string;
  name: string;
}

interface SortableRowsProps<T extends Item> {
  items: readonly T[];
  disabled: boolean;
  /** The item and what it now follows, "" for the front. */
  onMove: (id: string, afterId: string) => Promise<unknown>;
  onEdit: (item: T) => void;
  onDelete: (item: T) => void;
  children: (item: T) => ReactNode;
}

/** Rows that are reordered by dragging the handle, or with space and the arrow keys. */
export function SortableRows<T extends Item>({
  items,
  disabled,
  onMove,
  onEdit,
  onDelete,
  children,
}: SortableRowsProps<T>) {
  // The order shown until the server has answered.
  const [order, setOrder] = useState<string[] | null>(null);
  const shown = order ? order.flatMap((id) => items.find((item) => item.id === id) ?? []) : items;
  const sensors = useSensors(
    useSensor(PointerSensor),
    useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
  );
  const nameOf = (id: UniqueIdentifier) => items.find((item) => item.id === id)?.name ?? "";

  const drop = async ({ active, over }: DragEndEvent) => {
    if (!over || active.id === over.id) return;
    const ids = shown.map((item) => item.id);
    const next = arrayMove(ids, ids.indexOf(String(active.id)), ids.indexOf(String(over.id)));
    setOrder(next);
    const id = String(active.id);
    try {
      await onMove(id, next[next.indexOf(id) - 1] ?? "");
    } catch {
      // The toast has said why, and the old order comes back.
    }
    setOrder(null);
  };

  return (
    <DndContext
      sensors={sensors}
      collisionDetection={closestCenter}
      modifiers={[restrictToVerticalAxis]}
      onDragEnd={(event) => void drop(event)}
      accessibility={{
        screenReaderInstructions: { draggable: t("settings.drag.help") },
        announcements: {
          onDragStart: ({ active }) => t("settings.drag.started", { name: nameOf(active.id) }),
          onDragOver: ({ active, over }) =>
            over
              ? t("settings.drag.over", { name: nameOf(active.id), target: nameOf(over.id) })
              : undefined,
          onDragEnd: ({ active }) => t("settings.drag.dropped", { name: nameOf(active.id) }),
          onDragCancel: ({ active }) => t("settings.drag.cancelled", { name: nameOf(active.id) }),
        },
      }}
    >
      <SortableContext items={shown.map((item) => item.id)} strategy={verticalListSortingStrategy}>
        <ul className="divide-y border-y">
          {shown.map((item) => (
            <SortableRow key={item.id} item={item} disabled={disabled}>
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
                    label={t("settings.deleteItem", { name: item.name })}
                    onClick={() => onDelete(item)}
                  >
                    <Trash2 aria-hidden="true" />
                  </IconButton>
                </>
              )}
            </SortableRow>
          ))}
        </ul>
      </SortableContext>
    </DndContext>
  );
}

function SortableRow({
  item,
  disabled,
  children,
}: {
  item: Item;
  disabled: boolean;
  children: ReactNode;
}) {
  const sortable = useSortable({ id: item.id, disabled });
  return (
    <li
      ref={sortable.setNodeRef}
      style={{
        transform: CSS.Translate.toString(sortable.transform),
        transition: sortable.transition,
      }}
      className={cn(
        "flex min-h-10 items-center gap-2 bg-background py-1.5",
        sortable.isDragging && "relative z-10 shadow-md",
      )}
    >
      {!disabled && (
        <button
          type="button"
          ref={sortable.setActivatorNodeRef}
          aria-label={t("settings.drag.handle", { name: item.name })}
          className="cursor-grab touch-none rounded-sm p-1 text-muted-foreground outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
          {...sortable.attributes}
          {...sortable.listeners}
        >
          <GripVertical aria-hidden="true" className="size-4" />
        </button>
      )}
      {children}
    </li>
  );
}
