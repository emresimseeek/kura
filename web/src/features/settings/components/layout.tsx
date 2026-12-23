import { type LucideIcon, Pencil, Trash2 } from "lucide-react";
import type { ReactNode } from "react";
import { EmptyState } from "@/components/empty-state";
import { ErrorState } from "@/components/error-state";
import { IconButton } from "@/components/icon-button";
import { Actions } from "@/components/layout";
import { t } from "@/i18n";
import { cn } from "@/lib/utils";

interface QueryLike<T> {
  data: T | undefined;
  error: unknown;
  isError: boolean;
  refetch: () => unknown;
}

/** Loading and failure of one query, then its data. */
export function Loaded<T>({
  query,
  skeleton,
  children,
}: {
  query: QueryLike<T>;
  /** The form of what is about to come, see ../skeletons.tsx. */
  skeleton: ReactNode;
  children: (data: T) => ReactNode;
}) {
  if (query.data !== undefined) return children(query.data);
  if (query.isError) {
    return <ErrorState error={query.error} onRetry={() => void query.refetch()} />;
  }
  return skeleton;
}

/** Rows divided by lines, or what to do when there are none. */
export function Rows<T>({
  items,
  rowKey,
  empty,
  below,
  children,
}: {
  items: readonly T[];
  rowKey: (item: T) => string;
  /** With an icon it stands for a whole page, without one it is a quiet line in a part of it. */
  empty: { title: string; description?: string; icon?: LucideIcon; action?: ReactNode };
  /** What belongs to an item and stands under its row, before the line. */
  below?: (item: T) => ReactNode;
  children: (item: T) => ReactNode;
}) {
  if (items.length === 0) {
    return empty.icon ? (
      <EmptyState {...empty} />
    ) : (
      <p className="text-muted-foreground">
        {[empty.title, empty.description].filter(Boolean).join(". ")}
      </p>
    );
  }
  return (
    <ul className={rowsClass}>
      {items.map((item) =>
        below ? (
          <li key={rowKey(item)}>
            <div className={rowClass}>{children(item)}</div>
            {below(item)}
          </li>
        ) : (
          <Row key={rowKey(item)}>{children(item)}</Row>
        ),
      )}
    </ul>
  );
}

/** One line between the rows and one below the last. */
export const rowsClass = "divide-y border-b";

/** One thing: its picture, its text, then Actions. 36 px high with one line of text, 52 with two. */
export const rowClass = "flex min-h-9 min-w-0 items-center gap-2 py-1";

export function Row({ children }: { children: ReactNode }) {
  return <li className={rowClass}>{children}</li>;
}

/** Name and, below it, quieter facts. Takes the free width of a row. */
export function RowText({ title, meta }: { title: ReactNode; meta?: ReactNode }) {
  return (
    <div className={cn("min-w-0 flex-1", meta && "py-1")}>
      <div className="truncate font-medium">{title}</div>
      {meta && <div className="break-words text-muted-foreground text-xs tabular-nums">{meta}</div>}
    </div>
  );
}

/** Keeps the place of a RowMenu free, so that what stands before it does not move. */
export function NoMenu() {
  return <span className="size-7 shrink-0 [--pull:6px]" />;
}

/** Edit and delete, as icons at the end of a row. */
export function EditDelete({
  name,
  onEdit,
  onDelete,
}: {
  name: string;
  onEdit?: () => void;
  onDelete?: () => void;
}) {
  if (!onEdit && !onDelete) return null;
  return (
    <Actions className="text-muted-foreground">
      {onEdit && (
        <IconButton label={t("settings.editItem", { name })} onClick={onEdit}>
          <Pencil aria-hidden="true" />
        </IconButton>
      )}
      {onDelete && (
        <IconButton label={t("settings.deleteItem", { name })} onClick={onDelete}>
          <Trash2 aria-hidden="true" />
        </IconButton>
      )}
    </Actions>
  );
}

export function Facts({ items }: { items: [label: string, value: ReactNode][] }) {
  return (
    <dl className={rowsClass}>
      {items.map(([label, value]) => (
        <div key={label} className="flex min-h-9 items-center justify-between gap-4 py-1.5">
          <dt className="text-muted-foreground">{label}</dt>
          <dd className="min-w-0 break-words text-right tabular-nums">{value}</dd>
        </div>
      ))}
    </dl>
  );
}
