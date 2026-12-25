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
import { GripVertical } from "lucide-react";
import { type ReactNode, useState } from "react";
import { t } from "@/i18n";
import { motionDuration, motionEase, prefersReducedMotion } from "@/lib/motion";
import { cn } from "@/lib/utils";

interface Item {
  id: string;
  name: string;
}

interface SortableListProps<T extends Item> {
  items: readonly T[];
  disabled?: boolean;
  /** Items that stay where they are while others move around them. */
  isDisabled?: (item: T) => boolean;
  /** The item and what it now follows, "" for the front. */
  onMove: (id: string, afterId: string) => Promise<unknown>;
  className?: string;
  rowClassName?: string;
  /** Put the handle in front. It is null for an item that cannot move. */
  children: (item: T, handle: ReactNode) => ReactNode;
}

/** A list that is reordered by dragging the handle, or with space and the arrow keys. */
export function SortableList<T extends Item>({
  items,
  disabled = false,
  isDisabled,
  onMove,
  className,
  rowClassName,
  children,
}: SortableListProps<T>) {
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
        screenReaderInstructions: { draggable: t("common.drag.help") },
        announcements: {
          onDragStart: ({ active }) => t("common.drag.started", { name: nameOf(active.id) }),
          onDragOver: ({ active, over }) =>
            over
              ? t("common.drag.over", { name: nameOf(active.id), target: nameOf(over.id) })
              : undefined,
          onDragEnd: ({ active }) => t("common.drag.dropped", { name: nameOf(active.id) }),
          onDragCancel: ({ active }) => t("common.drag.cancelled", { name: nameOf(active.id) }),
        },
      }}
    >
      <SortableContext items={shown.map((item) => item.id)} strategy={verticalListSortingStrategy}>
        <ul className={className}>
          {shown.map((item) => (
            <SortableItem
              key={item.id}
              item={item}
              disabled={disabled || (isDisabled?.(item) ?? false)}
              className={rowClassName}
            >
              {(handle) => children(item, handle)}
            </SortableItem>
          ))}
        </ul>
      </SortableContext>
    </DndContext>
  );
}

function SortableItem({
  item,
  disabled,
  className,
  children,
}: {
  item: Item;
  disabled: boolean;
  className?: string;
  children: (handle: ReactNode) => ReactNode;
}) {
  const [transition] = useState(() =>
    prefersReducedMotion()
      ? null
      : { duration: motionDuration("--motion-card-move", 220), easing: motionEase() },
  );
  const sortable = useSortable({ id: item.id, disabled, transition });
  const handle = disabled ? null : (
    <button
      type="button"
      ref={sortable.setActivatorNodeRef}
      aria-label={t("common.drag.handle", { name: item.name })}
      className="-mx-1 cursor-grab touch-none rounded-sm p-1 text-muted-foreground outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset active:cursor-grabbing"
      {...sortable.attributes}
      {...sortable.listeners}
    >
      <GripVertical aria-hidden="true" className="size-4" />
    </button>
  );
  return (
    <li
      ref={sortable.setNodeRef}
      style={{
        transform: CSS.Translate.toString(sortable.transform),
        transition: sortable.transition,
      }}
      className={cn(className, sortable.isDragging && "relative z-10 bg-background shadow-md")}
    >
      {children(handle)}
    </li>
  );
}
