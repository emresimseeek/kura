import { useVirtualizer } from "@tanstack/react-virtual";
import { type ReactNode, useRef } from "react";
import { cn } from "@/lib/utils";

interface VirtualListProps<Item> {
  items: Item[];
  itemKey: (item: Item) => string;
  /** The usual height of an item in pixels, used until it is measured. */
  height: (item: Item) => number;
  /** Pixels between items and around them. */
  gap?: number;
  label: string;
  className?: string;
  children: (item: Item) => ReactNode;
}

/** A scrolling list that renders only what is in view. */
export function VirtualList<Item>({
  items,
  itemKey,
  height,
  gap = 0,
  label,
  className,
  children,
}: VirtualListProps<Item>) {
  const scroller = useRef<HTMLDivElement>(null);
  const virtual = useVirtualizer({
    count: items.length,
    getScrollElement: () => scroller.current,
    estimateSize: (index) => height(items[index] as Item),
    getItemKey: (index) => itemKey(items[index] as Item),
    gap,
    paddingStart: gap,
    paddingEnd: gap,
    overscan: 10,
  });

  return (
    <div ref={scroller} className={cn("min-h-0 overflow-y-auto", className)}>
      <ul aria-label={label} className="relative" style={{ height: virtual.getTotalSize() }}>
        {virtual.getVirtualItems().map((row) => (
          <li
            key={row.key}
            ref={virtual.measureElement}
            data-index={row.index}
            aria-setsize={items.length}
            aria-posinset={row.index + 1}
            className="absolute inset-x-0 top-0"
            style={{ transform: `translateY(${row.start}px)` }}
          >
            {children(items[row.index] as Item)}
          </li>
        ))}
      </ul>
    </div>
  );
}
